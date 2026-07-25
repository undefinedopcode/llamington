// useSessions: session cache utilities and context-message conversion helpers.

import type { ChatMessage, ContextMessage } from './types';
import { nextId } from './useMessages';

/** localStorage cache for the currently-loaded session's rendered messages. */
const CACHE_KEY = 'llamington.sessionCache.v1';

export function loadCache(sessionId: string): ChatMessage[] {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    if (!raw) return [];
    const map = JSON.parse(raw) as Record<string, ChatMessage[]>;
    return map[sessionId] ?? [];
  } catch { return []; }
}

export function saveCache(sessionId: string, msgs: ChatMessage[]): void {
  try {
    const raw = localStorage.getItem(CACHE_KEY);
    const map = raw ? (JSON.parse(raw) as Record<string, ChatMessage[]>) : {};
    map[sessionId] = msgs.filter(m => m.role !== 'command' && m.role !== 'system');
    localStorage.setItem(CACHE_KEY, JSON.stringify(map));
  } catch { /* quota / disabled — best effort */ }
}

/** Convert ContextMessages (from session/load) into renderable ChatMessages. */
export function contextToChatMessages(msgs: ContextMessage[]): ChatMessage[] {
  const out: ChatMessage[] = [];
  for (const m of msgs) {
    if (m.role === 'user') {
      out.push({ id: nextId(), role: 'user', content: m.content, timestamp: Date.now() });
    } else if (m.role === 'assistant') {
      out.push({ id: nextId(), role: 'assistant', content: m.content, timestamp: Date.now() });
    } else if (m.role === 'tool') {
      out.push({
        id: nextId(), role: 'tool', content: '', timestamp: Date.now(),
        toolCall: {
          id: m.toolName ?? '',
          title: m.toolName ?? '',
          kind: '',
          status: 'completed',
          rawInput: m.toolInput ?? '',
          rawOutput: m.toolOutput ?? '',
          expanded: false,
        },
      });
    }
  }
  return out;
}

/** Build ContextMessage[] for session/load_context from rendered ChatMessages. */
export function toContextMessages(msgs: ChatMessage[]): ContextMessage[] {
  const out: ContextMessage[] = [];
  for (const m of msgs) {
    if (m.role === 'user') out.push({ role: 'user', content: m.content });
    else if (m.role === 'assistant') out.push({ role: 'assistant', content: m.content });
    else if (m.role === 'tool' && m.toolCall) {
      out.push({
        role: 'tool',
        content: '',
        toolName: m.toolCall.title,
        toolInput: m.toolCall.rawInput,
        toolOutput: m.toolCall.rawOutput,
      });
    }
  }
  return out;
}
