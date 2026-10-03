// useRemote: the phone's connection to the Llamington Remote hub.
//
// One WebSocket to the machine's leader, text frames, each a JSON object
// with a `type`. The leader speaks for every llamington session on the
// machine: sequenced frames carry a `session` id and a per-session `seq`, a
// `sessions` frame announces the list, and phone input names the session it
// is for. ACP messages travel verbatim inside `acp` frames so the chat
// reducer is the web UI's reducer. See internal/remote for the other side.
//
// Module-scoped singleton, like useWebSocket: one connection per page, a
// stable API object, and handler sets so several components can subscribe.

import { useEffect, useState } from 'react';
import type { SessionUpdate, WorkflowInstance, WorkflowSummary } from '../types';

const TOKEN_KEY = 'llamington.remote.token';
const ACTIVE_KEY = 'llamington.remote.active';
const CLIENT = 'remote-pwa/0.3';

export interface Turn {
  active: boolean;
  startedAt?: string;
  stopReason?: string;
  elapsed?: number;
}

export interface JsonRpcRequest {
  jsonrpc?: string;
  id?: number | string | null;
  method?: string;
  params?: unknown;
}

export interface SessionState {
  id: string;
  host: string;
  cwd: string;
  name: string;
  model: string;
  branch?: string;
  acpSessionId: string;
  turn: Turn;
  pending?: JsonRpcRequest | null;
  plan?: { title: string; steps: { id: string; title: string; status: string }[] } | null;
  workflows?: WorkflowSummary[];
  seq: number;
  startedAt: string;
}

export interface Snapshot {
  host: string;
  sessions: SessionState[];
  vapidPublicKey?: string;
  pushSubscriptions?: number;
}

export type Status = 'pairing' | 'connecting' | 'replaying' | 'live' | 'offline';

type Frame = { type: string; seq?: number; session?: string } & Record<string, unknown>;

type UpdateHandler = (session: string, u: SessionUpdate) => void;
type RequestHandler = (session: string, method: string, params: unknown, id: number | string | null) => void;
type ClosedHandler = (session: string, id: unknown, by: string) => void;
type UserHandler = (session: string, text: string, origin: string) => void;
type SessionsHandler = (sessions: SessionState[]) => void;
type StatusHandler = (s: Status) => void;
type ErrorHandler = (message: string) => void;
type PushOkHandler = (subscribed: boolean, count: number, sent?: number) => void;
type ActiveHandler = (id: string | null) => void;

const updateHandlers = new Set<UpdateHandler>();
const requestHandlers = new Set<RequestHandler>();
const closedHandlers = new Set<ClosedHandler>();
const userHandlers = new Set<UserHandler>();
const sessionsHandlers = new Set<SessionsHandler>();
const statusHandlers = new Set<StatusHandler>();
const errorHandlers = new Set<ErrorHandler>();
const pushOkHandlers = new Set<PushOkHandler>();
const activeHandlers = new Set<ActiveHandler>();

let ws: WebSocket | null = null;
let status: Status = 'pairing';
// Requests waiting on a session's answer (workflow detail, cancel), by the
// request id we sent.
const waiting = new Map<string, { resolve: (v: unknown) => void; reject: (e: Error) => void; timer: number }>();
let reqSeq = 0;
let snapshot: Snapshot | null = null;
const sessions = new Map<string, SessionState>();
const lastSeq: Record<string, number> = {};
let activeId: string | null = null;
let shouldRun = false;
let backoff = 1000;
let reconnectTimer: number | null = null;

// ---- token and the session named in the address ------------------------------

/** Reads a token from the pairing fragment (#pair=…) into storage and strips
 * it from the address bar, then returns whatever token is stored. A session
 * named in the fragment (#s=…) becomes the active one. */
export function adoptPairingToken(): string | null {
  const pair = /[#&]pair=([A-Za-z0-9_-]+)/.exec(window.location.hash);
  if (pair) {
    try { localStorage.setItem(TOKEN_KEY, pair[1]); } catch { /* private mode */ }
  }
  adoptSessionFromHash(window.location.hash);
  if (pair || /[#&]s=/.test(window.location.hash)) {
    history.replaceState(null, '', window.location.pathname + window.location.search);
  }
  try { return localStorage.getItem(TOKEN_KEY); } catch { return null; }
}

export function adoptSessionFromHash(hash: string): void {
  const m = /[#&]s=([A-Za-z0-9]+)/.exec(hash);
  if (m) setActive(m[1]);
}

export function setToken(token: string): void {
  // Accept a whole pairing link pasted by hand.
  const m = /pair=([A-Za-z0-9_-]+)/.exec(token);
  const t = (m ? m[1] : token).trim();
  try { localStorage.setItem(TOKEN_KEY, t); } catch { /* ignore */ }
}

export function clearToken(): void {
  try { localStorage.removeItem(TOKEN_KEY); } catch { /* ignore */ }
}

function token(): string | null {
  try { return localStorage.getItem(TOKEN_KEY); } catch { return null; }
}

function setActive(id: string | null): void {
  if (activeId === id) return;
  activeId = id;
  try { if (id) localStorage.setItem(ACTIVE_KEY, id); } catch { /* ignore */ }
  for (const h of activeHandlers) h(id);
}

/** Picks an active session when none is set or the set one is gone: the
 * remembered one if it is back, else the oldest. */
function ensureActive(): void {
  if (activeId && sessions.has(activeId)) return;
  let remembered: string | null = null;
  try { remembered = localStorage.getItem(ACTIVE_KEY); } catch { /* ignore */ }
  if (remembered && sessions.has(remembered)) { setActive(remembered); return; }
  const list = sessionList();
  setActive(list.length ? list[0].id : null);
}

function sessionList(): SessionState[] {
  return [...sessions.values()].sort((a, b) => a.startedAt.localeCompare(b.startedAt));
}

function emitSessions(): void {
  ensureActive();
  const list = sessionList();
  for (const h of sessionsHandlers) h(list);
}

// ---- connection --------------------------------------------------------------

function setStatus(s: Status): void {
  if (status === s) return;
  status = s;
  for (const h of statusHandlers) h(s);
}

function send(v: unknown): void {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(v));
}

function open(): void {
  const t = token();
  if (!t) { setStatus('pairing'); return; }
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  setStatus('connecting');
  try {
    ws = new WebSocket(`${protocol}//${window.location.host}/ws`);
  } catch {
    scheduleReconnect();
    return;
  }
  ws.onopen = () => {
    backoff = 1000;
    send({ type: 'hello', token: t, since: { ...lastSeq }, client: CLIENT });
    setStatus('replaying');
  };
  ws.onmessage = (ev) => {
    let f: Frame;
    try { f = JSON.parse(ev.data) as Frame; } catch { return; }
    handle(f);
  };
  ws.onclose = (ev) => {
    ws = null;
    if (ev.code === 1008) {
      // Policy violation: the hub refused the token. Pair again.
      clearToken();
      setStatus('pairing');
      for (const h of errorHandlers) h('The pairing code was refused. Scan the code in the terminal again.');
      return;
    }
    setStatus('offline');
    if (shouldRun) scheduleReconnect();
  };
  ws.onerror = () => { /* onclose follows */ };
}

function scheduleReconnect(): void {
  if (!shouldRun || reconnectTimer !== null) return;
  reconnectTimer = window.setTimeout(() => {
    reconnectTimer = null;
    if (shouldRun && !ws) open();
  }, backoff);
  backoff = Math.min(backoff * 2, 15000);
}

function upsertSessions(list: SessionState[]): void {
  const seen = new Set<string>();
  for (const s of list) {
    seen.add(s.id);
    const prev = sessions.get(s.id);
    // Keep turn and pending as the frames left them: the list is about
    // identity, and the frames are newer than any list the leader sends.
    sessions.set(s.id, prev ? { ...s, turn: prev.turn, pending: prev.pending } : s);
  }
  for (const id of [...sessions.keys()]) if (!seen.has(id)) sessions.delete(id);
  emitSessions();
}

function handle(f: Frame): void {
  const sid = typeof f.session === 'string' ? f.session : '';
  if (sid && typeof f.seq === 'number' && f.seq > (lastSeq[sid] ?? 0)) lastSeq[sid] = f.seq;
  const sess = sid ? sessions.get(sid) : undefined;

  switch (f.type) {
    case 'snapshot': {
      snapshot = f as unknown as Snapshot;
      // The snapshot is the truth for state; replay that follows is older.
      sessions.clear();
      for (const s of snapshot.sessions ?? []) sessions.set(s.id, s);
      emitSessions();
      for (const s of snapshot.sessions ?? []) {
        if (s.pending && s.pending.method) {
          for (const h of requestHandlers) h(s.id, s.pending.method, s.pending.params, s.pending.id ?? null);
        }
      }
      break;
    }
    case 'live':
      // Replayed turn frames may have moved state backwards; the snapshot
      // said where each session really is.
      if (snapshot) {
        for (const s of snapshot.sessions ?? []) {
          const cur = sessions.get(s.id);
          if (cur) sessions.set(s.id, { ...cur, turn: s.turn, pending: s.pending });
        }
        emitSessions();
      }
      setStatus('live');
      break;
    case 'sessions':
      upsertSessions((f.sessions as SessionState[]) ?? []);
      break;
    case 'session':
      if (sess) {
        sessions.set(sid, {
          ...sess,
          acpSessionId: String(f.acpSessionId ?? sess.acpSessionId),
          model: String(f.model ?? sess.model),
          cwd: String(f.cwd ?? sess.cwd),
          name: String(f.name ?? sess.name),
          branch: (f.branch as string | undefined) ?? sess.branch,
        });
        emitSessions();
      }
      break;
    case 'acp': {
      const msg = f.msg as JsonRpcRequest | undefined;
      if (!msg) break;
      if (msg.method === 'session/update') {
        const params = msg.params as { update?: SessionUpdate } | undefined;
        if (params?.update) for (const h of updateHandlers) h(sid, params.update);
      } else if (msg.id !== undefined && msg.id !== null && msg.method) {
        if (sess) { sessions.set(sid, { ...sess, pending: msg }); emitSessions(); }
        for (const h of requestHandlers) h(sid, msg.method, msg.params, msg.id);
      }
      break;
    }
    case 'turn': {
      const t: Turn = {
        active: f.state === 'started',
        stopReason: f.stopReason as string | undefined,
        elapsed: f.elapsed as number | undefined,
        startedAt: f.state === 'started' ? new Date().toISOString() : undefined,
      };
      if (sess) { sessions.set(sid, { ...sess, turn: t, pending: t.active ? sess.pending : null }); emitSessions(); }
      break;
    }
    case 'user':
      for (const h of userHandlers) h(sid, String(f.text ?? ''), String(f.origin ?? 'tui'));
      break;
    case 'request.closed':
      if (sess) { sessions.set(sid, { ...sess, pending: null }); emitSessions(); }
      for (const h of closedHandlers) h(sid, f.id, String(f.by ?? ''));
      break;
    case 'error':
      for (const h of errorHandlers) h(String(f.message ?? 'error'));
      break;
    case 'push.ok':
      for (const h of pushOkHandlers) h(f.subscribed === true, Number(f.count ?? 0), f.sent as number | undefined);
      break;
    case 'workflows':
      if (sess) { sessions.set(sid, { ...sess, workflows: (f.workflows as WorkflowSummary[]) ?? [] }); emitSessions(); }
      break;
    case 'workflow.result': {
      const w = waiting.get(String(f.req ?? ''));
      if (!w) break;
      waiting.delete(String(f.req));
      clearTimeout(w.timer);
      if (f.error) w.reject(new Error(String(f.error)));
      else w.resolve(f.instance ?? null);
      break;
    }
    case 'resync':
      // We fell behind; the hub closes after this and we reconnect with
      // the per-session sequence numbers, asking only for what we missed.
      break;
    default:
      break;
  }
}

function ask(frame: Record<string, unknown>): Promise<unknown> {
  return new Promise((resolve, reject) => {
    if (!ws || ws.readyState !== WebSocket.OPEN) { reject(new Error('not connected')); return; }
    const req = `q${++reqSeq}`;
    const timer = window.setTimeout(() => {
      waiting.delete(req);
      reject(new Error('the session did not answer in time'));
    }, 15000);
    waiting.set(req, { resolve, reject, timer });
    send({ ...frame, req });
  });
}

export const remote = {
  connect(): void {
    if (shouldRun) return;
    shouldRun = true;
    backoff = 1000;
    open();
  },
  /** Drops the connection and reconnects; used after pairing. */
  reconnect(): void {
    shouldRun = true;
    if (ws) { const w = ws; ws = null; w.onclose = null; w.close(); }
    if (reconnectTimer !== null) { clearTimeout(reconnectTimer); reconnectTimer = null; }
    backoff = 1000;
    open();
  },
  setActive(id: string): void { if (sessions.has(id)) setActive(id); },
  get activeId(): string | null { return activeId; },
  get sessions(): SessionState[] { return sessionList(); },
  prompt(text: string, session = activeId): void { send({ type: 'prompt', session, text }); },
  cancel(session = activeId): void { send({ type: 'cancel', session }); },
  respond(id: number | string | null, result: unknown, session = activeId): void { send({ type: 'respond', session, id, result }); },
  pushSubscribe(subscription: unknown): void { send({ type: 'push.subscribe', subscription }); },
  pushUnsubscribe(endpoint: string): void { send({ type: 'push.unsubscribe', endpoint }); },
  pushTest(): void { send({ type: 'push.test' }); },
  /** Asks a session for one workflow instance. */
  workflowStatus(session: string, id: string): Promise<WorkflowInstance> {
    return ask({ type: 'workflow.status', session, workflow: id }) as Promise<WorkflowInstance>;
  },
  /** Cancels a running or paused workflow in a session. */
  workflowCancel(session: string, id: string): Promise<void> {
    return ask({ type: 'workflow.cancel', session, workflow: id }).then(() => undefined);
  },
  get status(): Status { return status; },
  get snapshot(): Snapshot | null { return snapshot; },
  onUpdate(h: UpdateHandler) { updateHandlers.add(h); return () => updateHandlers.delete(h); },
  onRequest(h: RequestHandler) { requestHandlers.add(h); return () => requestHandlers.delete(h); },
  onRequestClosed(h: ClosedHandler) { closedHandlers.add(h); return () => closedHandlers.delete(h); },
  onUser(h: UserHandler) { userHandlers.add(h); return () => userHandlers.delete(h); },
  onSessions(h: SessionsHandler) { sessionsHandlers.add(h); return () => sessionsHandlers.delete(h); },
  onActive(h: ActiveHandler) { activeHandlers.add(h); return () => activeHandlers.delete(h); },
  onStatus(h: StatusHandler) { statusHandlers.add(h); return () => statusHandlers.delete(h); },
  onError(h: ErrorHandler) { errorHandlers.add(h); return () => errorHandlers.delete(h); },
  onPushOk(h: PushOkHandler) { pushOkHandlers.add(h); return () => pushOkHandlers.delete(h); },
};

/** React view of the connection: status, host, the session list and which
 * one is active. */
export function useRemote() {
  const [st, setSt] = useState<Status>(status);
  const [list, setList] = useState<SessionState[]>(sessionList());
  const [active, setActiveState] = useState<string | null>(activeId);
  const [snap, setSnap] = useState<Snapshot | null>(snapshot);

  useEffect(() => {
    const offStatus = remote.onStatus((s) => { setSt(s); setSnap(snapshot); });
    const offSessions = remote.onSessions((l) => { setList(l); setSnap(snapshot); });
    const offActive = remote.onActive(setActiveState);
    remote.connect();
    return () => { offStatus(); offSessions(); offActive(); };
  }, []);

  return { status: st, sessions: list, activeId: active, host: snap?.host ?? '', vapidPublicKey: snap?.vapidPublicKey ?? '' };
}
