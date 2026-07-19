// localStorage-backed conversation store. Conversations are fully persisted
// (including tool calls) so a refresh or reconnect restores the full history
// and reloads it into the agent via session/load_context.

import type { Conversation, PersistedMessage, ChatMessage } from './types';

const KEY = 'llamington.conversations.v1';

function safeRead(): Conversation[] {
  try {
    const raw = localStorage.getItem(KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((c): c is Conversation =>
      c && typeof c.id === 'string' && Array.isArray(c.messages));
  } catch {
    return [];
  }
}

function safeWrite(convs: Conversation[]): void {
  try {
    localStorage.setItem(KEY, JSON.stringify(convs));
  } catch {
    // quota / disabled storage — best effort, swallow.
  }
}

export function listConversations(): Conversation[] {
  return safeRead().sort((a, b) => b.updatedAt - a.updatedAt);
}

export function getConversation(id: string): Conversation | undefined {
  return safeRead().find(c => c.id === id);
}

export function newConversation(): Conversation {
  const conv: Conversation = {
    id: `c-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    title: 'New chat',
    createdAt: Date.now(),
    updatedAt: Date.now(),
    messages: [],
  };
  const convs = safeRead();
  convs.push(conv);
  safeWrite(convs);
  return conv;
}

export function saveConversation(conv: Conversation): void {
  conv.updatedAt = Date.now();
  const convs = safeRead();
  const idx = convs.findIndex(c => c.id === conv.id);
  if (idx >= 0) convs[idx] = conv;
  else convs.push(conv);
  safeWrite(convs);
}

export function deleteConversation(id: string): void {
  const convs = safeRead().filter(c => c.id !== id);
  safeWrite(convs);
}

/** Derive a short title from the first user prompt. */
export function titleFromPrompt(prompt: string): string {
  const clean = prompt.replace(/\s+/g, ' ').trim();
  if (!clean) return 'New chat';
  return clean.length > 42 ? clean.slice(0, 42) + '…' : clean;
}

/** Snapshot a live ChatMessage[] (including streaming state) for storage. */
export function snapshotMessages(messages: ChatMessage[]): PersistedMessage[] {
  return messages
    .filter(m => m.role !== 'command' && m.role !== 'system') // ephemeral
    .map(m => ({
      id: m.id,
      role: m.role,
      content: m.content,
      timestamp: m.timestamp,
      toolCall: m.toolCall ? { ...m.toolCall, expanded: false } : undefined,
      images: m.images?.slice(),
    }));
}