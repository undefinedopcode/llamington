// Glue between the chat reducer's state and what the game shows. Pure
// functions only: no React, no WebSocket, no canvas.

import type { ChatMessage, SessionSummary, PlanState, MemoryEntry, ToolCallState } from '../types';
import type { FxKind } from './engine/fx';
import type { NpcDesc, PlanView, BookTurn } from './engine/game';
import type { TownMap } from './town';
import { shortPath } from '../toolRender';

export interface PlainText {
  text: string;
  /** the markdown had structure the dialogue box cannot show */
  hasScroll: boolean;
}

const UNICODE_SUBS: [RegExp, string][] = [
  [/[‘’‚]/g, "'"],
  [/[“”„]/g, '"'],
  [/…/g, '...'],
  [/–/g, '-'],
  [/→/g, '->'],
  [/←/g, '<-'],
  [/ /g, ' '],
];

/**
 * Reduce markdown to something a 36x4 bitmap box can show. Code fences and
 * tables are replaced with a short marker and flag the reply as scroll-worthy.
 */
export function toPlain(md: string): PlainText {
  let hasScroll = false;
  let s = md.replace(/\r/g, '');
  s = s.replace(/```[^\n]*\n([\s\S]*?)(```|$)/g, (_m, body: string) => {
    hasScroll = true;
    const n = body.split('\n').filter(l => l.trim()).length;
    return `[code: ${n} line${n === 1 ? '' : 's'}]`;
  });
  const lines = s.split('\n').map(line => {
    if (/^\s*\|.*\|\s*$/.test(line)) {
      hasScroll = true;
      if (/^\s*\|[\s:|-]+\|\s*$/.test(line)) return null;
      return line.replace(/^\s*\||\|\s*$/g, '').split('|').map(c => c.trim()).join(' | ');
    }
    return line
      .replace(/^\s{0,3}#{1,6}\s+/, '')
      .replace(/^\s*[-*+]\s+/, '• ')
      .replace(/^\s*>\s?/, '');
  });
  s = lines.filter((l): l is string => l !== null).join('\n')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '[image]')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/`([^`]*)`/g, '$1')
    .replace(/\*\*([^*]+)\*\*/g, '$1')
    .replace(/__([^_]+)__/g, '$1')
    .replace(/(^|\s)\*([^*\n]+)\*(?=\s|[.,;:!?]|$)/g, '$1$2')
    .replace(/<[^>]+>/g, '');
  for (const [re, rep] of UNICODE_SUBS) s = s.replace(re, rep);
  // The 5x7 font has no emoji; drop pictographs (and their joiners) outright.
  s = s.replace(/[\p{Extended_Pictographic}\u{FE0F}\u{200D}]/gu, '').replace(/ {2,}/g, ' ').replace(/^• +/gm, '• ');
  s = s.replace(/[ \t]+\n/g, '\n').replace(/\n{3,}/g, '\n\n').trim();
  if (s.length > 1400) hasScroll = true;
  return { text: s, hasScroll };
}

/**
 * One line naming what a permission request would touch, for the Gate
 * Warden's challenge: the command for a shell call, else the file or URL.
 * Empty when the input says nothing recognisable.
 */
export function wardenDetail(rawInput: string | undefined, max = 70): string {
  let obj: Record<string, unknown>;
  try { obj = JSON.parse(rawInput || '') as Record<string, unknown>; } catch { return ''; }
  if (!obj || typeof obj !== 'object') return '';
  const str = (k: string): string => (typeof obj[k] === 'string' ? (obj[k] as string).replace(/\s+/g, ' ').trim() : '');
  let d = '';
  if (str('command')) d = `$ ${str('command')}`;
  else if (str('file_path') || str('path')) d = shortPath(str('file_path') || str('path'));
  else if (str('url')) d = str('url');
  return d.length > max ? `${d.slice(0, max - 3)}...` : d;
}

/** Glyph shown in the guide's casting bubble for a tool kind. */
export function castGlyph(kind: string, title: string): string {
  if (title.startsWith('subagent') || title.startsWith('task_')) return '+';
  switch (kind) {
    case 'read': return 'R';
    case 'edit': return 'E';
    case 'delete': return 'D';
    case 'execute': return '>';
    case 'search': return '?';
    case 'fetch': return '@';
    default: return '*';
  }
}

/** Which errand spot the guide walks to for a tool call, or null to stay put. */
export function errandFor(kind: string, title: string): string | null {
  if (isSubagentCall(title)) return 'guild';
  switch (kind) {
    case 'read':
    case 'search': return 'library';
    case 'execute': return 'farm';
    case 'edit':
    case 'delete': return 'forge';
    case 'fetch': return 'well';
    default: return null;
  }
}

/** What rises from the guide's work for a tool call; null for none (apprentices show their own). */
export function workFx(kind: string, title: string): FxKind | null {
  if (isSubagentCall(title)) return null;
  switch (kind) {
    case 'read':
    case 'search': return 'pages';
    case 'edit':
    case 'delete': return 'sparks';
    case 'execute': return 'bits';
    case 'fetch': return 'drops';
    default: return 'motes';
  }
}

const baseName = (p: string): string => p.replace(/\/+$/, '').split('/').pop() || p;

/**
 * The word that rises over the guide when a tool call finishes: the file's
 * name, the command's first words, the host fetched, else the tool's title.
 * Short enough to float over the town.
 */
export function toolLabel(title: string, rawInput: string, max = 16): string {
  let obj: Record<string, unknown> = {};
  try { obj = (JSON.parse(rawInput || '{}') ?? {}) as Record<string, unknown>; } catch { /* not JSON */ }
  const str = (k: string): string => (typeof obj[k] === 'string' ? (obj[k] as string).trim() : '');
  let l = '';
  if (str('file_path') || str('path')) l = baseName(str('file_path') || str('path'));
  else if (str('command')) l = str('command').split(/\s+/).slice(0, 2).join(' ');
  else if (str('url')) { try { l = new URL(str('url')).host; } catch { l = str('url'); } }
  else if (str('pattern')) l = `"${str('pattern')}"`;
  else l = title;
  return l.length > max ? `${l.slice(0, max - 1)}~` : l;
}

/** Tool calls that changed files this tale, newest first: the forge's ledger. */
export function forgedItems(messages: ChatMessage[]): ToolCallState[] {
  const out: ToolCallState[] = [];
  for (let i = messages.length - 1; i >= 0; i--) {
    const tc = messages[i].toolCall;
    if (tc && (tc.kind === 'edit' || tc.kind === 'delete')) out.push(tc);
  }
  return out;
}

export function isSubagentCall(title: string): boolean {
  return title === 'subagent' || title.startsWith('subagent_') || title === 'task_start';
}

/** Short display name for an apprentice, from the tool call's input. */
export function apprenticeName(rawInput: string, fallback: number): string {
  try {
    const obj = JSON.parse(rawInput) as Record<string, unknown>;
    const cand = obj.name ?? obj.label ?? obj.description ?? obj.task;
    if (typeof cand === 'string' && cand.trim()) {
      const first = cand.trim().split(/\s+/).slice(0, 2).join(' ');
      return first.toUpperCase().slice(0, 14);
    }
  } catch { /* not JSON */ }
  return `APPRENTICE ${fallback + 1}`;
}

export interface Apprentice {
  msgId: string;
  toolCallId: string;
  name: string;
  status: string;
  rawInput: string;
  rawOutput: string;
}

/** The most recent subagent calls, newest first, capped at the bench count. */
export function apprentices(messages: ChatMessage[], max: number): Apprentice[] {
  const out: Apprentice[] = [];
  for (let i = messages.length - 1; i >= 0 && out.length < max; i--) {
    const tc = messages[i].toolCall;
    if (!tc || !isSubagentCall(tc.title)) continue;
    out.push({
      msgId: messages[i].id, toolCallId: tc.id,
      name: apprenticeName(tc.rawInput, out.length),
      status: tc.status, rawInput: tc.rawInput, rawOutput: tc.rawOutput,
    });
  }
  return out;
}

/** Apprentices sitting on the guild benches. */
export function apprenticeNpcs(list: Apprentice[], town: TownMap): NpcDesc[] {
  return list.slice(0, town.benches.length).map((a, i) => ({
    id: `apprentice:${a.toolCallId}`,
    map: town.id,
    name: a.name,
    sprite: `apprentice-${a.toolCallId}`,
    x: town.benches[i].x,
    y: town.benches[i].y,
    dir: 'down' as const,
    spawn: town.guildDoor,
    deliverTo: town.deliver,
    bubble: a.status === 'completed' ? 'done' as const : a.status === 'failed' ? null : 'work' as const,
  }));
}

export function planView(plan: PlanState | null): PlanView | null {
  if (!plan) return null;
  return { title: plan.title, steps: plan.steps.map(s => ({ title: s.title, status: s.status })) };
}

/** House index -> session, most recent first. */
export function houseSessions(sessions: SessionSummary[], houses: number): (SessionSummary | null)[] {
  const sorted = sessions.filter(s => s.preview.trim() !== '').sort((a, b) => b.startTime.localeCompare(a.startTime));
  return Array.from({ length: houses }, (_, i) => sorted[i] ?? null);
}

const KIND_GLYPH: Record<string, string> = { fact: 'F', preference: 'P', decision: 'D', task: 'T', episode: 'E' };

/** "3 days ago" style age. */
export function ago(iso: string, now = Date.now()): string {
  const ms = now - Date.parse(iso);
  const m = Math.floor(ms / 60000);
  if (m < 1) return 'just now';
  if (m < 60) return `${m} min ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h} hour${h === 1 ? '' : 's'} ago`;
  const d = Math.floor(h / 24);
  if (d < 30) return `${d} day${d === 1 ? '' : 's'} ago`;
  const mo = Math.floor(d / 30);
  return `${mo} moon${mo === 1 ? '' : 's'} ago`;
}

/** Choice label for a memory: kind glyph plus the opening words. */
export function memoryLabel(e: MemoryEntry): string {
  return `${KIND_GLYPH[e.kind] ?? '?'} ${e.content.replace(/\s+/g, ' ').trim().slice(0, 26)}`;
}

/** Full dialogue text for a memory. */
export function memoryText(e: MemoryEntry, now = Date.now()): string {
  const tags = (e.tags ?? []).length ? `\nTags: ${(e.tags ?? []).join(', ')}` : '';
  return `${toPlain(e.content).text}\n\n${e.kind}, importance ${Math.round(e.importance * 100)}%, ${ago(e.createdAt, now)}, recalled ${e.accessCount}x.${tags}`;
}

/** An apprentice's task and report as book turns. */
export function apprenticeBook(a: Apprentice): BookTurn[] {
  let task = a.rawInput;
  try {
    const obj = JSON.parse(a.rawInput) as Record<string, unknown>;
    const t = obj.prompt ?? obj.task ?? obj.description;
    if (typeof t === 'string') task = t;
  } catch { /* not JSON */ }
  const turns: BookTurn[] = [{ name: 'THE TASK', text: toPlain(task).text || '(no task recorded)' }];
  if (a.status === 'completed') turns.push({ name: a.name, text: toPlain(a.rawOutput).text || 'Done. Nothing to report.' });
  else if (a.status === 'failed') turns.push({ name: a.name, text: 'I could not finish it.' });
  else turns.push({ name: a.name, text: 'Still working on it.' });
  return turns;
}

/** Indices of houses whose session started today (local date). */
export function litHouses(sessions: SessionSummary[], houses: number, now = new Date()): number[] {
  const today = now.toDateString();
  return houseSessions(sessions, houses)
    .map((s, i) => (s && new Date(s.startTime).toDateString() === today ? i : -1))
    .filter(i => i >= 0);
}

/** The last exchange in a loaded session, for the "you settle in" recap. */
export function lastExchange(messages: ChatMessage[]): { user: string; assistant: string } | null {
  let assistant = '', user = '';
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i];
    if (!assistant && m.role === 'assistant' && m.content.trim()) assistant = m.content;
    else if (assistant && m.role === 'user') { user = m.content; break; }
  }
  if (!assistant) return null;
  return { user, assistant };
}

/** A transcript as dialogue turns for the in-world book. Consecutive tool calls merge into one marginalia turn. */
export function bookTurns(messages: ChatMessage[], agentName: string): BookTurn[] {
  const out: BookTurn[] = [];
  const who = agentName.toUpperCase();
  for (const m of messages) {
    if (m.role === 'user' && m.content.trim()) out.push({ name: 'YOU', text: toPlain(m.content).text });
    else if (m.role === 'assistant' && m.content.trim()) out.push({ name: who, text: toPlain(m.content).text });
    else if (m.role === 'command' && m.content.trim()) out.push({ name: 'TOWN CRIER', text: toPlain(m.content).text });
    else if (m.role === 'tool' && m.toolCall) {
      const line = `✦ ${m.toolCall.title}${m.toolCall.status === 'failed' ? ' (failed)' : ''}`;
      const last = out[out.length - 1];
      if (last && last.name === 'MARGINALIA') last.text += `\n${line}`;
      else out.push({ name: 'MARGINALIA', text: line });
    }
  }
  return out;
}

export type Shelf = 'week' | 'month' | 'old';
const DAY = 86400000;

/** Non-empty sessions on a shelf, newest first: week = last 7 days, month = 7 to 30 days, old = the rest. */
export function shelfSessions(sessions: SessionSummary[], shelf: Shelf, now = Date.now()): SessionSummary[] {
  return sessions
    .filter(s => s.preview.trim() !== '')
    .filter(s => {
      const age = now - Date.parse(s.startTime);
      if (shelf === 'week') return age < 7 * DAY;
      if (shelf === 'month') return age >= 7 * DAY && age < 30 * DAY;
      return age >= 30 * DAY;
    })
    .sort((a, b) => b.startTime.localeCompare(a.startTime));
}

/** Case-insensitive search over session previews, newest first. */
export function searchSessions(sessions: SessionSummary[], query: string): SessionSummary[] {
  const q = query.trim().toLowerCase();
  if (!q) return [];
  return sessions
    .filter(s => s.preview.toLowerCase().includes(q))
    .sort((a, b) => b.startTime.localeCompare(a.startTime));
}

/** "09 Sep" style label for a shelf entry. */
export function sessionLabel(s: SessionSummary): string {
  const d = new Date(s.startTime);
  const day = String(d.getDate()).padStart(2, '0');
  const mon = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'][d.getMonth()];
  return `${day} ${mon} ${s.preview.replace(/\s+/g, ' ').trim().slice(0, 20)}`;
}
