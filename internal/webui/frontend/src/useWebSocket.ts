import { useRef, useCallback, useState } from 'react';
import type { JSONRPCResponse, SessionUpdate } from './types';

type MessageHandler = (msg: SessionUpdate) => void;
type RequestHandler = (method: string, params: unknown, id: number | string | null) => void;

// Module-level pending map shared between the connect handler and call().
const pending = new Map<string, (resp: JSONRPCResponse) => void>();

export function useWebSocket() {
  const wsRef = useRef<WebSocket | null>(null);
  const [connected, setConnected] = useState(false);
  const [sessionId, setSessionId] = useState<string | null>(null);
  const messageHandlerRef = useRef<MessageHandler | null>(null);
  const requestHandlerRef = useRef<RequestHandler | null>(null);

  const onMessage = useCallback((handler: MessageHandler) => {
    messageHandlerRef.current = handler;
  }, []);

  const onRequest = useCallback((handler: RequestHandler) => {
    requestHandlerRef.current = handler;
  }, []);

  const connect = useCallback(() => {
    const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsUrl = `${protocol}//${window.location.host}/ws`;
    const ws = new WebSocket(wsUrl);
    wsRef.current = ws;

    ws.onopen = async () => {
      const initResp = await call(ws, 'initialize', {
        protocolVersion: '2024-11-05',
        clientCapabilities: {
          fs: { readTextFile: true, writeTextFile: true },
          terminal: true,
        },
        clientInfo: { name: 'llamington-webui', version: '0.1.0' },
      });

      if (initResp.error) {
        console.error('Initialize failed:', initResp.error);
        return;
      }

      const sessResp = await call(ws, 'session/new', { cwd: '/' });
      if (sessResp.error) {
        console.error('Session creation failed:', sessResp.error);
        return;
      }

      const result = sessResp.result as { sessionId: string };
      setSessionId(result.sessionId);
      setConnected(true);
    };

    ws.onmessage = (event) => {
      const msg: JSONRPCResponse = JSON.parse(event.data);
      const hasId = msg.id !== undefined && msg.id !== null;
      const req = msg as unknown as { method?: string; params?: unknown; id?: number | string | null };
      const hasMethod = !!req.method;

      // 1. Response to our call: has id, no method
      if (hasId && !hasMethod) {
        const idStr = String(msg.id);
        const resolve = pending.get(idStr);
        if (resolve) {
          pending.delete(idStr);
          resolve(msg);
        }
        return;
      }

      // 2. Server request (needs our response): has both id and method
      if (hasId && hasMethod) {
        requestHandlerRef.current?.(req.method!, req.params, req.id ?? null);
        return;
      }

      // 3. Notification (no id, has method): session/update
      if (!hasId && hasMethod) {
        if (req.method === 'session/update') {
          const params = req.params as { update?: SessionUpdate } | undefined;
          if (params?.update) messageHandlerRef.current?.(params.update);
        }
        return;
      }
    };

    ws.onclose = () => {
      setConnected(false);
      setSessionId(null);
    };

    ws.onerror = (err) => console.error('WebSocket error:', err);
  }, []);

  const callWs = useCallback((method: string, params?: unknown): Promise<JSONRPCResponse> => {
    const ws = wsRef.current;
    if (!ws) return Promise.reject(new Error('Not connected'));
    return call(ws, method, params);
  }, []);

  const sendResponse = useCallback((id: number | string | null, result: unknown) => {
    if (!wsRef.current || id === null) return;
    wsRef.current.send(JSON.stringify({ jsonrpc: '2.0', id, result }));
  }, []);

  const sendError = useCallback((id: number | string | null, code: number, message: string) => {
    if (!wsRef.current || id === null) return;
    wsRef.current.send(JSON.stringify({ jsonrpc: '2.0', id, error: { code, message } }));
  }, []);

  return { connected, sessionId, connect, call: callWs, sendResponse, sendError, onMessage, onRequest };
}

function call(ws: WebSocket, method: string, params?: unknown): Promise<JSONRPCResponse> {
  return new Promise((resolve) => {
    const id = String(Date.now()) + '-' + Math.random().toString(36).slice(2);
    const timeout = setTimeout(() => {
      pending.delete(id);
      resolve({ jsonrpc: '2.0', id, error: { code: -1, message: 'timeout' } });
    }, 30000);

    pending.set(id, (resp) => {
      clearTimeout(timeout);
      resolve(resp);
    });

    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });
}
