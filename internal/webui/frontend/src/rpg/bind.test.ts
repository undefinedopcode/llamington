import { describe, it, expect } from 'vitest';
import { toPlain, apprentices, apprenticeNpcs, houseSessions, lastExchange, castGlyph } from './bind';
import { wrap, paginate } from './engine/font';
import { Dialogue } from './engine/dialogue';
import { TOWN } from './town';
import type { ChatMessage, SessionSummary } from '../types';

describe('toPlain', () => {
  it('replaces code fences with a marker and flags a scroll', () => {
    const p = toPlain('Here:\n```go\nfunc main() {}\nfmt.Println()\n```\nDone.');
    expect(p.text).toBe('Here:\n[code: 2 lines]\nDone.');
    expect(p.hasScroll).toBe(true);
  });
  it('strips inline markdown without flagging', () => {
    const p = toPlain('# Title\n\nSee **bold**, `code`, [link](http://x) and *em*.');
    expect(p.text).toBe('Title\n\nSee bold, code, link and em.');
    expect(p.hasScroll).toBe(false);
  });
  it('flattens tables and bullets', () => {
    const p = toPlain('| a | b |\n|---|---|\n| 1 | 2 |\n\n- one\n- two');
    expect(p.text).toBe('a | b\n1 | 2\n\n• one\n• two');
    expect(p.hasScroll).toBe(true);
  });
  it('handles an unterminated fence mid-stream', () => {
    const p = toPlain('Look:\n```py\nprint(1)');
    expect(p.text).toBe('Look:\n[code: 1 line]');
  });
  it('drops emoji the font cannot draw', () => {
    expect(toPlain('- 🍎 Apple\n- 🍌 Banana ✨').text).toBe('• Apple\n• Banana');
  });
  it('replaces smart punctuation the font lacks', () => {
    expect(toPlain('“hi” — it’s… → ok').text).toBe('"hi" — it\'s... -> ok');
  });
});

describe('wrap/paginate', () => {
  it('wraps to columns and hard-splits long words', () => {
    expect(wrap('aaaa bbbb cccc', 9)).toEqual(['aaaa bbbb', 'cccc']);
    expect(wrap('abcdefghijkl', 5)).toEqual(['abcde', 'fghij', 'kl']);
  });
  it('paginates four lines per page', () => {
    expect(paginate(['1', '2', '3', '4', '5'])).toEqual([['1', '2', '3', '4'], ['5']]);
    expect(paginate([])).toEqual([[]]);
  });
});

describe('Dialogue streaming', () => {
  it('keeps the page stable while text arrives, then closes only when finalized', () => {
    const d = new Dialogue('X', '', false);
    d.append('one two three');
    expect(d.waiting()).toBe(false);
    d.tick(10);
    expect(d.done()).toBe(true);
    expect(d.waiting()).toBe(true);
    expect(d.advance()).toBe('wait');
    d.replace('one two three four');
    expect(d.page).toBe(0);
    d.finalize(false);
    d.tick(10);
    expect(d.advance()).toBe('close');
  });
  it('advances pages before closing', () => {
    const d = new Dialogue('X', Array.from({ length: 6 }, (_, i) => `line ${i}`).join('\n'));
    expect(d.pages.length).toBe(2);
    expect(d.advance()).toBe('snap');
    expect(d.advance()).toBe('next');
    expect(d.advance()).toBe('snap');
    expect(d.advance()).toBe('close');
  });
  it('shows an ellipsis for an empty finalized reply', () => {
    const d = new Dialogue('X', '', false);
    d.finalize();
    expect(d.text).toBe('...');
  });
});

function tool(id: string, title: string, status: ChatMessage['toolCall'] extends infer T ? T extends { status: infer S } ? S : never : never, rawInput = '{}'): ChatMessage {
  return { id: `m-${id}`, role: 'tool', content: '', timestamp: 0, toolCall: { id, title, kind: 'other', status, rawInput, rawOutput: '', expanded: false } };
}

describe('apprentices', () => {
  it('lists subagent calls newest first and seats them on benches', () => {
    const msgs: ChatMessage[] = [
      tool('t1', 'subagent', 'completed', '{"name":"fix tests"}'),
      tool('t2', 'read_file', 'completed'),
      tool('t3', 'subagent', 'in_progress', '{"description":"review the diff please"}'),
    ];
    const list = apprentices(msgs, 4);
    expect(list.map(a => a.toolCallId)).toEqual(['t3', 't1']);
    expect(list[0].name).toBe('REVIEW THE');
    expect(list[1].name).toBe('FIX TESTS');
    const npcs = apprenticeNpcs(list, TOWN);
    expect(npcs[0]).toMatchObject({ id: 'apprentice:t3', x: TOWN.benches[0].x, bubble: 'work' });
    expect(npcs[1]).toMatchObject({ id: 'apprentice:t1', x: TOWN.benches[1].x, bubble: 'done' });
  });
  it('picks casting glyphs by kind, with subagents as +', () => {
    expect(castGlyph('read', 'read_file')).toBe('R');
    expect(castGlyph('other', 'subagent')).toBe('+');
  });
});

describe('houses and recap', () => {
  it('assigns the most recent sessions to houses', () => {
    const s: SessionSummary[] = [
      { id: 'a', startTime: '2026-09-01T00:00:00Z', preview: 'old' },
      { id: 'b', startTime: '2026-09-08T00:00:00Z', preview: 'new' },
      { id: 'c', startTime: '2026-09-09T00:00:00Z', preview: '' },
    ];
    expect(houseSessions(s, 4).map(x => x?.id ?? null)).toEqual(['b', 'a', null, null]);
  });
  it('finds the last user/assistant exchange', () => {
    const msgs: ChatMessage[] = [
      { id: '1', role: 'user', content: 'q1', timestamp: 0 },
      { id: '2', role: 'assistant', content: 'a1', timestamp: 0 },
      { id: '3', role: 'user', content: 'q2', timestamp: 0 },
      { id: '4', role: 'assistant', content: 'a2', timestamp: 0 },
    ];
    expect(lastExchange(msgs)).toEqual({ user: 'q2', assistant: 'a2' });
    expect(lastExchange([])).toBeNull();
  });
});
