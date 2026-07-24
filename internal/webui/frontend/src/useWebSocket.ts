// useWebSocket: a stable JSON-RPC-over-WebSocket client.
//
// The actual transport + pending-request map live at module scope (one
// connection per browser tab), so the hook returns a referentially-stable
// API object and avoids the re-render storm the old hook caused by
// returning a new object every render.

import { useCallback, useEffect, useState } from 'react';
import type {
  JSONRPCResponse, SessionUpdate, InitializeResponse,
} from './types';

type MessageHandler = (msg: SessionUpdate) => void;
type RequestHandler = (method: string, params: unknown, id: number | string | null) => void;
type ReadyHandler = (sessionId: string) => void;
type StatusHandler = (connected: boolean) => void;

interface Client {
  connect(): void;
  disconnect(): void;
  call(method: string, params?: unknown): Promise<JSONRPCResponse>;
  notify(method: string, params?: unknown): void;
  sendResponse(id: number | string | null, result: unknown): void;
  onMessage(h: MessageHandler): () => void;
  onRequest(h: RequestHandler): () => void;
  onReady(h: ReadyHandler): () => void;
  onStatus(h: StatusHandler): () => void;
  readonly sessionId: string | null;
}

const pending = new Map<string, (resp: JSONRPCResponse) => void>();

// Module-scoped singleton state. Handlers are Sets so multiple components
// (and multiple effects in one component) can subscribe without one
// clobbering another — the original single-slot design silently dropped the
// status handler that drove `setIsConnected`, leaving the UI stuck on
// "disconnected".
let ws: WebSocket | null = null;
let sessionId: string | null = null;
let ready = false; // session/new has completed — we can actually send prompts
let shouldRun = false;
let backoff = 1000;
const msgHandlers = new Set<MessageHandler>();
const reqHandlers = new Set<RequestHandler>();
const readyHandlers = new Set<ReadyHandler>();
const statusHandlers = new Set<StatusHandler>();

function emitReady(): void {
  for (const h of readyHandlers) h(sessionId!);
}
function emitStatus(): void {
  for (const h of statusHandlers) h(ready);
}

function send(raw: unknown): void {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(raw));
  }
}

function rpcCall(method: string, params?: unknown): Promise<JSONRPCResponse> {
  return new Promise((resolve) => {
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      resolve({ jsonrpc: '2.0', id: null, error: { code: -1, message: 'not connected' } });
      return;
    }
    const id = `${Date.now()}-${Math.random().toString(36).slice(2)}`;
    const timeout = setTimeout(() => {
      pending.delete(id);
      resolve({ jsonrpc: '2.0', id, error: { code: -1, message: 'timeout' } });
    }, 120000); // prompts can take a while; allow up to 2 min.
    pending.set(id, (resp) => {
      clearTimeout(timeout);
      resolve(resp);
    });
    send({ jsonrpc: '2.0', id, method, params });
  });
}

async function handshake(): Promise<void> {
  const initResp = await rpcCall('initialize', {
    protocolVersion: '2024-11-05',
    clientCapabilities: {
      fs: { readTextFile: true, writeTextFile: true },
      terminal: true,
    },
    clientInfo: { name: 'llamington-webui', version: '0.2.0' },
  });
  if (initResp.error) {
    console.error('initialize failed:', initResp.error);
    return;
  }
  // Stash commands/agentInfo for the UI via a synthetic notification.
  const init = initResp.result as InitializeResponse;
  for (const h of msgHandlers) {
    h({
      sessionUpdate: '__initialize__',
      content: init as unknown as SessionUpdate['content'],
    });
  }

  const sessResp = await rpcCall('session/new', { cwd: '/' });
  if (sessResp.error) {
    console.error('session/new failed:', sessResp.error);
    return;
  }
  sessionId = (sessResp.result as { sessionId: string }).sessionId;
  ready = true; // handshake complete — UI may enable the composer
  emitReady();
  emitStatus();
}

function open(): void {
  const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const wsUrl = `${protocol}//${window.location.host}/ws`;
  try {
    ws = new WebSocket(wsUrl);
  } catch (e) {
    console.error('ws open failed', e);
    scheduleReconnect();
    return;
  }

  ws.onopen = () => {
    backoff = 1000;
    // Note: `ready` is only set true after session/new completes in
    // handshake(); the socket being open alone isn't enough to send prompts.
    handshake().catch((e) => console.error('handshake error', e));
  };

  ws.onmessage = (event) => {
    const msg = JSON.parse(event.data) as JSONRPCResponse & {
      method?: string;
      params?: unknown;
    };
    const hasId = msg.id !== undefined && msg.id !== null;
    const hasMethod = !!msg.method;

    // 1. Response to one of our requests.
    if (hasId && !hasMethod) {
      const resolve = pending.get(String(msg.id));
      if (resolve) {
        pending.delete(String(msg.id));
        resolve(msg);
      }
      return;
    }

    // 2. Server-initiated request (needs a response from us).
    if (hasId && hasMethod) {
      for (const h of reqHandlers) h(msg.method!, msg.params, msg.id ?? null);
      return;
    }

    // 3. Notification (no id): session/update.
    if (!hasId && hasMethod && msg.method === 'session/update') {
      const params = msg.params as { update?: SessionUpdate } | undefined;
      if (params?.update) for (const h of msgHandlers) h(params.update);
      return;
    }
  };

  ws.onclose = () => {
    ready = false;
    sessionId = null;
    emitStatus();
    // Drop any in-flight requests so callers get errors, not hangs.
    for (const [, resolve] of pending) {
      resolve({ jsonrpc: '2.0', id: null, error: { code: -1, message: 'disconnected' } });
    }
    pending.clear();
    if (shouldRun) scheduleReconnect();
  };

  ws.onerror = () => { /* onclose will handle reconnect */ };
}

function scheduleReconnect(): void {
  if (!shouldRun) return;
  setTimeout(() => {
    if (shouldRun && (!ws || ws.readyState === WebSocket.CLOSED)) open();
  }, backoff);
  backoff = Math.min(backoff * 2, 15000);
}

const client: Client = {
  connect() {
    if (shouldRun) return;
    shouldRun = true;
    backoff = 1000;
    open();
  },
  disconnect() {
    shouldRun = false;
    if (ws) ws.close();
    ws = null;
  },
  call: rpcCall,
  // notify sends a JSON-RPC notification (no id, no response expected) —
  // used for session/cancel, which the agent handles as a fire-and-forget.
  notify(method, params) { send({ jsonrpc: '2.0', method, params }); },
  sendResponse(id, result) {
    if (id === null) return;
    send({ jsonrpc: '2.0', id, result });
  },
  onMessage(h) { msgHandlers.add(h); return () => msgHandlers.delete(h); },
  onRequest(h) { reqHandlers.add(h); return () => reqHandlers.delete(h); },
  onReady(h) { readyHandlers.add(h); return () => readyHandlers.delete(h); },
  onStatus(h) { statusHandlers.add(h); return () => statusHandlers.delete(h); },
  get sessionId() { return sessionId; },
};

export function useWebSocket() {
  const [isConnected, setIsConnected] = useState(ready);
  const [sess, setSess] = useState<string | null>(sessionId);

  // Subscribe to status + session changes once. Each onX returns an
  // unsubscribe; we collect them and tear down on unmount.
  useEffect(() => {
    const offStatus = client.onStatus((c) => setIsConnected(c));
    const offReady = client.onReady((s) => setSess(s));
    const offDown = client.onStatus((c) => { if (!c) setSess(null); });
    client.connect();
    return () => { offStatus(); offReady(); offDown(); };
  }, []);

  const call = useCallback((m: string, p?: unknown) => client.call(m, p), []);
  const notify = useCallback((m: string, p?: unknown) => client.notify(m, p), []);
  const sendResponse = useCallback((id: number | string | null, r: unknown) => client.sendResponse(id, r), []);
  // Expose the raw client subscribers so callers can actually unsubscribe.
  const onMessage = useCallback((h: MessageHandler) => client.onMessage(h), []);
  const onRequest = useCallback((h: RequestHandler) => client.onRequest(h), []);

  return {
    connected: isConnected,
    sessionId: sess,
    call,
    notify,
    sendResponse,
    onMessage,
    onRequest,
  };
}