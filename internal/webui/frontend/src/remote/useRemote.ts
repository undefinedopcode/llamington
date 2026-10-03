// useRemote: the phone's connection to the Llamington Remote hub.
//
// One WebSocket, text frames, each a JSON object with a `type`. ACP messages
// travel verbatim inside `acp` frames so the chat reducer is the web UI's
// reducer; six small envelope types carry what ACP does not say (turn state,
// who typed, who answered). See internal/remote/hub.go for the other side.
//
// Module-scoped singleton, like useWebSocket: one connection per page, a
// stable API object, and handler sets so several components can subscribe.

import { useEffect, useState } from 'react';
import type { SessionUpdate } from '../types';

const TOKEN_KEY = 'llamington.remote.token';
const CLIENT = 'remote-pwa/0.1';

export interface Turn {
  active: boolean;
  startedAt?: string;
  stopReason?: string;
  elapsed?: number;
}

export interface Snapshot {
  sessionId: string;
  model: string;
  cwd: string;
  branch?: string;
  host: string;
  turn: Turn;
  pending?: JsonRpcRequest | null;
  plan?: { title: string; steps: { id: string; title: string; status: string }[] } | null;
  seq: number;
  vapidPublicKey?: string;
  pushSubscriptions?: number;
}

export interface JsonRpcRequest {
  jsonrpc?: string;
  id?: number | string | null;
  method?: string;
  params?: unknown;
}

export type Status = 'pairing' | 'connecting' | 'replaying' | 'live' | 'offline';

type Frame = { type: string; seq?: number } & Record<string, unknown>;

type UpdateHandler = (u: SessionUpdate) => void;
type RequestHandler = (method: string, params: unknown, id: number | string | null) => void;
type ClosedHandler = (id: unknown, by: string) => void;
type UserHandler = (text: string, origin: string) => void;
type TurnHandler = (t: Turn) => void;
type SnapshotHandler = (s: Snapshot) => void;
type StatusHandler = (s: Status) => void;
type ErrorHandler = (message: string) => void;
type PushOkHandler = (subscribed: boolean, count: number, sent?: number) => void;

const updateHandlers = new Set<UpdateHandler>();
const requestHandlers = new Set<RequestHandler>();
const closedHandlers = new Set<ClosedHandler>();
const userHandlers = new Set<UserHandler>();
const turnHandlers = new Set<TurnHandler>();
const snapshotHandlers = new Set<SnapshotHandler>();
const statusHandlers = new Set<StatusHandler>();
const errorHandlers = new Set<ErrorHandler>();
const pushOkHandlers = new Set<PushOkHandler>();

let ws: WebSocket | null = null;
let status: Status = 'pairing';
let lastSeq = 0;
let snapshot: Snapshot | null = null;
let shouldRun = false;
let backoff = 1000;
let reconnectTimer: number | null = null;

// ---- token -----------------------------------------------------------------

/** Reads a token from the pairing fragment (#pair=…) into storage and strips
 * it from the address bar, then returns whatever token is stored. */
export function adoptPairingToken(): string | null {
  const m = /[#&]pair=([A-Za-z0-9_-]+)/.exec(window.location.hash);
  if (m) {
    try { localStorage.setItem(TOKEN_KEY, m[1]); } catch { /* private mode */ }
    history.replaceState(null, '', window.location.pathname + window.location.search);
  }
  try { return localStorage.getItem(TOKEN_KEY); } catch { return null; }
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

// ---- connection -------------------------------------------------------------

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
    send({ type: 'hello', token: t, since: lastSeq, client: CLIENT });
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

function handle(f: Frame): void {
  if (typeof f.seq === 'number' && f.seq > lastSeq) lastSeq = f.seq;
  switch (f.type) {
    case 'snapshot': {
      snapshot = f as unknown as Snapshot;
      for (const h of snapshotHandlers) h(snapshot);
      for (const h of turnHandlers) h(snapshot.turn);
      if (snapshot.pending && snapshot.pending.method) {
        for (const h of requestHandlers) h(snapshot.pending.method, snapshot.pending.params, snapshot.pending.id ?? null);
      }
      break;
    }
    case 'live':
      // The replay is older than the snapshot; the snapshot's turn state is
      // the truth once replay has run.
      if (snapshot) for (const h of turnHandlers) h(snapshot.turn);
      setStatus('live');
      break;
    case 'acp': {
      const msg = f.msg as JsonRpcRequest | undefined;
      if (!msg) break;
      if (msg.method === 'session/update') {
        const params = msg.params as { update?: SessionUpdate } | undefined;
        if (params?.update) for (const h of updateHandlers) h(params.update);
      } else if (msg.id !== undefined && msg.id !== null && msg.method) {
        for (const h of requestHandlers) h(msg.method, msg.params, msg.id);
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
      if (snapshot) snapshot.turn = t;
      for (const h of turnHandlers) h(t);
      break;
    }
    case 'user':
      for (const h of userHandlers) h(String(f.text ?? ''), String(f.origin ?? 'tui'));
      break;
    case 'request.closed':
      for (const h of closedHandlers) h(f.id, String(f.by ?? ''));
      break;
    case 'session':
      if (snapshot) {
        snapshot = { ...snapshot, sessionId: String(f.sessionId ?? ''), model: String(f.model ?? ''), cwd: String(f.cwd ?? ''), branch: f.branch as string | undefined };
        for (const h of snapshotHandlers) h(snapshot);
      }
      break;
    case 'error':
      for (const h of errorHandlers) h(String(f.message ?? 'error'));
      break;
    case 'push.ok':
      for (const h of pushOkHandlers) h(f.subscribed === true, Number(f.count ?? 0), f.sent as number | undefined);
      break;
    case 'resync':
      // We fell behind; the hub closes after this and we reconnect with
      // lastSeq, which asks only for what we missed.
      break;
    default:
      break;
  }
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
  prompt(text: string): void { send({ type: 'prompt', text }); },
  cancel(): void { send({ type: 'cancel' }); },
  respond(id: number | string | null, result: unknown): void { send({ type: 'respond', id, result }); },
  pushSubscribe(subscription: unknown): void { send({ type: 'push.subscribe', subscription }); },
  pushUnsubscribe(endpoint: string): void { send({ type: 'push.unsubscribe', endpoint }); },
  pushTest(): void { send({ type: 'push.test' }); },
  get status(): Status { return status; },
  get snapshot(): Snapshot | null { return snapshot; },
  onUpdate(h: UpdateHandler) { updateHandlers.add(h); return () => updateHandlers.delete(h); },
  onRequest(h: RequestHandler) { requestHandlers.add(h); return () => requestHandlers.delete(h); },
  onRequestClosed(h: ClosedHandler) { closedHandlers.add(h); return () => closedHandlers.delete(h); },
  onUser(h: UserHandler) { userHandlers.add(h); return () => userHandlers.delete(h); },
  onTurn(h: TurnHandler) { turnHandlers.add(h); return () => turnHandlers.delete(h); },
  onSnapshot(h: SnapshotHandler) { snapshotHandlers.add(h); return () => snapshotHandlers.delete(h); },
  onStatus(h: StatusHandler) { statusHandlers.add(h); return () => statusHandlers.delete(h); },
  onError(h: ErrorHandler) { errorHandlers.add(h); return () => errorHandlers.delete(h); },
  onPushOk(h: PushOkHandler) { pushOkHandlers.add(h); return () => pushOkHandlers.delete(h); },
};

/** React view of the connection: status, snapshot and turn. */
export function useRemote() {
  const [st, setSt] = useState<Status>(status);
  const [snap, setSnap] = useState<Snapshot | null>(snapshot);
  const [turn, setTurn] = useState<Turn>(snapshot?.turn ?? { active: false });

  useEffect(() => {
    const offStatus = remote.onStatus(setSt);
    const offSnap = remote.onSnapshot((s) => setSnap({ ...s }));
    const offTurn = remote.onTurn((t) => setTurn({ ...t }));
    remote.connect();
    return () => { offStatus(); offSnap(); offTurn(); };
  }, []);

  return { status: st, snapshot: snap, turn };
}
