import { describe, it, expect } from 'vitest';
import {
  toPlain, apprentices, apprenticeNpcs, houseSessions, lastExchange, castGlyph,
  bookTurns, shelfSessions, searchSessions, sessionLabel, errandFor, litHouses,
  ago, memoryLabel, memoryText, apprenticeBook, wardenDetail, workFx, toolLabel, forgedItems,
} from './bind';
import { MAPS } from './town';
import { findPath, skyTint, manaLeft } from './engine/game';
import { windowsNear } from './town';
import { wrap, paginate } from './engine/font';
import { Dialogue, setTextSpeed, cycleTextSpeed, CHARS_PER_SEC, HOLD_BOOST } from './engine/dialogue';
import { TOWN } from './town';
import { portraitGrid, portraitFrames } from './engine/portraits';
import { compile, noteFreq, THEMES } from './engine/music';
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
    d.finalize(null);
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
  it('types faster while hurried and at once when instant', () => {
    setTextSpeed('normal');
    const text = 'x'.repeat(100);
    const slow = new Dialogue('X', text);
    slow.tick(0.5);
    expect(Math.floor(slow.chars)).toBe(CHARS_PER_SEC / 2);
    const hurried = new Dialogue('X', text);
    hurried.tick(0.1, true);
    expect(Math.round(hurried.chars)).toBe(Math.min(100, Math.round(CHARS_PER_SEC * HOLD_BOOST * 0.1)));
    setTextSpeed('instant');
    const instant = new Dialogue('X', text);
    instant.tick(0.001);
    expect(instant.done()).toBe(true);
    expect(cycleTextSpeed()).toBe('normal');
  });
  it('keeps the scroll markdown given at finalize', () => {
    const d = new Dialogue('X', 'short', false);
    d.finalize('# long\n\n```\ncode\n```');
    expect(d.scroll).toContain('code');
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
  it('sends the guide on errands by tool kind', () => {
    expect(errandFor('read', 'read_file')).toBe('library');
    expect(errandFor('execute', 'bash')).toBe('farm');
    expect(errandFor('other', 'subagent')).toBe('guild');
    expect(errandFor('other', 'memory_list')).toBeNull();
    expect(errandFor('edit', 'edit_file')).toBe('forge');
    expect(TOWN.errands.forge).toBeDefined();
  });
  it('gives apprentices a spawn point and a delivery spot', () => {
    const npcs = apprenticeNpcs(apprentices([tool('t9', 'subagent', 'in_progress')], 4), TOWN);
    expect(npcs[0].spawn).toEqual(TOWN.guildDoor);
    expect(npcs[0].deliverTo).toEqual(TOWN.deliver);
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

describe('the library', () => {
  const day = 86400000;
  const now = Date.parse('2026-09-10T12:00:00Z');
  const at = (daysAgo: number, id: string, preview = 'tale ' + id): SessionSummary =>
    ({ id, startTime: new Date(now - daysAgo * day).toISOString(), preview });

  it('shelves sessions by age, newest first, skipping empty ones', () => {
    const s = [at(1, 'a'), at(3, 'b'), at(10, 'c'), at(45, 'd'), at(2, 'e', '  ')];
    expect(shelfSessions(s, 'week', now).map(x => x.id)).toEqual(['a', 'b']);
    expect(shelfSessions(s, 'month', now).map(x => x.id)).toEqual(['c']);
    expect(shelfSessions(s, 'old', now).map(x => x.id)).toEqual(['d']);
  });
  it('searches previews case-insensitively', () => {
    const s = [at(1, 'a', 'Fix the Parser'), at(2, 'b', 'write docs'), at(0, 'c', 'parser tests')];
    expect(searchSessions(s, 'PARSER').map(x => x.id)).toEqual(['c', 'a']);
    expect(searchSessions(s, '  ')).toEqual([]);
  });
  it('labels a shelf entry with day, month and a preview stub', () => {
    expect(sessionLabel({ id: 'x', startTime: '2026-09-09T10:00:00', preview: 'Say   hello in one short sentence please' }))
      .toBe('09 Sep Say hello in one sho');
  });
  it('turns a transcript into book turns with merged marginalia', () => {
    const msgs: ChatMessage[] = [
      { id: '1', role: 'user', content: 'q', timestamp: 0 },
      tool('t1', 'read_file', 'completed'),
      tool('t2', 'grep', 'failed'),
      { id: '2', role: 'assistant', content: '**a**', timestamp: 0 },
      { id: '3', role: 'assistant', content: '', timestamp: 0 },
    ];
    expect(bookTurns(msgs, 'Llamington')).toEqual([
      { name: 'YOU', text: 'q' },
      { name: 'MARGINALIA', text: '✦ read_file\n✦ grep (failed)' },
      { name: 'LLAMINGTON', text: 'a' },
    ]);
  });
});

describe('night', () => {
  it('lights the houses whose session is from today', () => {
    const now = new Date('2026-09-10T21:00:00');
    const s: SessionSummary[] = [
      { id: 'a', startTime: '2026-09-10T08:00:00', preview: 'today' },
      { id: 'b', startTime: '2026-09-09T23:00:00', preview: 'yesterday' },
      { id: 'c', startTime: '2026-09-10T20:00:00', preview: 'also today' },
    ];
    // houses are newest first: c, a, b
    expect(litHouses(s, 4, now)).toEqual([0, 1]);
  });
  it('finds the window tiles beside a door', () => {
    expect(windowsNear(TOWN.grid, TOWN.houses[0])).toEqual([{ x: 4, y: 21 }, { x: 5, y: 21 }, { x: 7, y: 21 }, { x: 8, y: 21 }]);
    expect(TOWN.lamps.length).toBe(17); // 12 windows, the shrine, and the forge's 4
    expect(TOWN.guildWindows.length).toBe(6);
  });
  it('tints white by day, warm at dusk, blue at night', () => {
    expect(skyTint(12)).toEqual([255, 255, 255]);
    const dusk = skyTint(19.5);
    expect(dusk[0]).toBeGreaterThan(dusk[2]);
    const night = skyTint(1);
    expect(night[2]).toBeGreaterThan(night[0]);
    expect(skyTint(3)).toEqual(skyTint(27));
  });
});

describe('shrine, guild and inn', () => {
  const now = Date.parse('2026-09-10T12:00:00Z');
  it('describes memories', () => {
    const e = { id: 'x', kind: 'fact' as const, content: 'The **parser** is in pkg/parse.', importance: 0.7, createdAt: '2026-09-07T12:00:00Z', lastAccessed: '', accessCount: 3, origin: '', tags: ['parser'] };
    expect(memoryLabel(e)).toBe('F The **parser** is in pkg/p');
    expect(memoryText(e, now)).toBe('The parser is in pkg/parse.\n\nfact, importance 70%, 3 days ago, recalled 3x.\nTags: parser');
    expect(ago('2026-09-10T11:59:30Z', now)).toBe('just now');
    expect(ago('2026-07-01T00:00:00Z', now)).toBe('2 moons ago');
  });
  it('turns an apprentice into a task and a report', () => {
    const a = apprentices([tool('t1', 'subagent', 'completed', '{"prompt":"count lines"}')], 4)[0];
    a.rawOutput = '213';
    expect(apprenticeBook(a)).toEqual([{ name: 'THE TASK', text: 'count lines' }, { name: 'APPRENTICE 1', text: '213' }]);
  });
  it('puts every point of interest on a solid tile and every spawn and exit on open floor', () => {
    for (const m of Object.values(MAPS)) {
      for (const poi of m.pois.values()) {
        expect(m.solid.has(m.grid[poi.y][poi.x]), `${m.id} poi ${poi.id} at ${poi.x},${poi.y}`).toBe(true);
      }
      expect(m.solid.has(m.grid[m.spawn.y][m.spawn.x]), `${m.id} spawn`).toBe(false);
      for (const [k, w] of m.warps) {
        const [x, y] = k.split(',').map(Number);
        expect(m.solid.has(m.grid[y][x]), `${m.id} warp tile ${k}`).toBe(false);
        expect(MAPS[w.to].solid.has(MAPS[w.to].grid[w.y][w.x]), `${m.id} warp target ${k}`).toBe(false);
      }
      for (const n of m.npcs) expect(m.solid.has(m.grid[n.y][n.x]), `${m.id} npc ${n.id}`).toBe(false);
    }
  });
  it('has interiors reachable from their doors and back', () => {
    for (const id of ['guild', 'inn', 'library']) {
      const m = MAPS[id];
      const door = [...TOWN.pois.values()].find(p => p.warp?.to === id)!;
      expect(door).toBeDefined();
      expect(m.grid[door.warp!.y][door.warp!.x]).toBe('F');
      const exit = [...m.warps.values()][0];
      expect(TOWN.solid.has(TOWN.grid[exit.y][exit.x])).toBe(false);
      expect(findPath(m, m.spawn, [...m.warps.keys()][0].split(',').map(Number) as unknown as { x: number; y: number }).length).toBe(0);
    }
  });
});

describe('findPath', () => {
  it('routes around solid tiles and may end on a solid target', () => {
    const path = findPath(TOWN, TOWN.guildDoor, TOWN.benches[0]);
    expect(path.length).toBeGreaterThan(0);
    expect(path[path.length - 1]).toEqual(TOWN.benches[0]);
    for (const p of path.slice(0, -1)) expect(TOWN.solid.has(TOWN.grid[p.y][p.x])).toBe(false);
    for (let i = 1; i < path.length; i++) {
      expect(Math.abs(path[i].x - path[i - 1].x) + Math.abs(path[i].y - path[i - 1].y)).toBe(1);
    }
  });
  it('reaches every errand spot from the square', () => {
    const guide = TOWN.npcs.find(n => n.id === 'guide')!;
    for (const spot of Object.values(TOWN.errands)) {
      expect(findPath(TOWN, guide, spot).length).toBeGreaterThan(0);
    }
  });
  it('returns an empty path when already there or unreachable', () => {
    expect(findPath(TOWN, { x: 20, y: 18 }, { x: 20, y: 18 })).toEqual([]);
    expect(findPath(TOWN, { x: 20, y: 18 }, { x: 19, y: 9 }).length).toBeGreaterThan(0); // the well is solid but a valid target
    expect(findPath(TOWN, { x: 20, y: 18 }, { x: 0, y: 0 })).toEqual([]); // corner tree boxed in by trees
    expect(findPath(TOWN, { x: 20, y: 18 }, { x: -5, y: 0 })).toEqual([]);
  });
});

describe('the gate warden', () => {
  it('names the command, file or URL a request would touch', () => {
    expect(wardenDetail(JSON.stringify({ command: 'rm  -rf\n build' }))).toBe('$ rm -rf build');
    expect(wardenDetail(JSON.stringify({ file_path: '/home/x/proj/internal/rpg/bind.ts' }))).toBe('.../rpg/bind.ts');
    expect(wardenDetail(JSON.stringify({ url: 'https://example.com' }))).toBe('https://example.com');
    expect(wardenDetail(JSON.stringify({ other: 1 }))).toBe('');
    expect(wardenDetail('not json')).toBe('');
    expect(wardenDetail(undefined)).toBe('');
  });
  it('clips a long command', () => {
    const d = wardenDetail(JSON.stringify({ command: 'x'.repeat(200) }));
    expect(d.length).toBe(70);
    expect(d.endsWith('...')).toBe(true);
  });
});

describe('mana', () => {
  it('is the context left, clamped', () => {
    expect(manaLeft(3000, 8000)).toBe(5000);
    expect(manaLeft(9000, 8000)).toBe(0);
    expect(manaLeft(-5, 8000)).toBe(8000);
  });
});

describe('the forge and tool effects', () => {
  it('picks an effect per kind, none for subagents', () => {
    expect(workFx('edit', 'edit_file')).toBe('sparks');
    expect(workFx('read', 'read_file')).toBe('pages');
    expect(workFx('execute', 'bash')).toBe('bits');
    expect(workFx('fetch', 'fetch')).toBe('drops');
    expect(workFx('other', 'memory_list')).toBe('motes');
    expect(workFx('other', 'subagent')).toBeNull();
  });
  it('labels a finished call by file, command, host or pattern', () => {
    expect(toolLabel('edit', JSON.stringify({ file_path: '/a/b/bind.ts' }))).toBe('bind.ts');
    expect(toolLabel('bash', JSON.stringify({ command: 'go  test ./... -run X' }))).toBe('go test');
    expect(toolLabel('fetch', JSON.stringify({ url: 'https://example.com/x?y' }))).toBe('example.com');
    expect(toolLabel('grep', JSON.stringify({ pattern: 'TODO' }))).toBe('"TODO"');
    expect(toolLabel('memory_list', '')).toBe('memory_list');
    expect(toolLabel('x', JSON.stringify({ path: '/p/a_very_long_file_name_indeed.go' }))).toBe('a_very_long_fil~');
  });
  it('keeps a ledger of edits, newest first', () => {
    const e1 = tool('e1', 'edit_file', 'completed');
    const r1 = tool('r1', 'read_file', 'completed');
    const e2 = tool('e2', 'write_file', 'failed');
    e1.toolCall!.kind = 'edit'; r1.toolCall!.kind = 'read'; e2.toolCall!.kind = 'edit';
    expect(forgedItems([e1, r1, e2]).map(t => t.id)).toEqual(['e2', 'e1']);
  });
  it('builds the forge where the map says: smith and anvil reachable, chimney on the roof', () => {
    expect(TOWN.grid[TOWN.chimney!.y][TOWN.chimney!.x]).toBe('H');
    expect(TOWN.grid[14][33]).toBe('A');
    expect(TOWN.grid[14][28]).toBe('D');
    const f = TOWN.errands.forge;
    expect(findPath(TOWN, { x: 18, y: 12 }, f).length).toBeGreaterThan(0);
    expect(TOWN.grid[f.y][f.x - 1]).toBe('A'); // facing left at the spot means facing the anvil
    expect(TOWN.solid.has(TOWN.grid[f.y][f.x])).toBe(false);
  });
});

describe('portraits', () => {
  const rows = (g: string[]): void => { expect(g).toHaveLength(16); for (const r of g) expect(r).toHaveLength(16); };
  it('draws every style on a 16x16 grid, with a talking and a blinking frame', () => {
    for (const style of ['short', 'long', 'helmet', 'llama', 'cat'] as const) {
      for (const beard of [false, true]) {
        const [rest, talk, blink] = portraitFrames(portraitGrid({ style, beard }));
        rows(rest); rows(talk); rows(blink);
        expect(talk, `${style} talks`).not.toEqual(rest);
        expect(blink.join('')).not.toMatch(/[kw]/);
      }
    }
  });
  it('opens the mouth where the mouth is', () => {
    const [rest, talk] = portraitFrames(portraitGrid({ style: 'short' }));
    const count = (g: string[]): number => g.join('').split('m').length - 1;
    expect(count(talk)).toBeGreaterThan(count(rest));
    // nothing above the mouth row changes
    const mouth = rest.findIndex(r => r.includes('mm'));
    expect(talk.slice(0, mouth)).toEqual(rest.slice(0, mouth));
  });
  it('keeps the cat nose out of its mouth', () => {
    const [rest, talk] = portraitFrames(portraitGrid({ style: 'cat' }));
    expect(rest.join('')).toContain('nn');
    expect(talk.join('').split('n').length).toBe(rest.join('').split('n').length);
  });
});

describe('music', () => {
  it('reads note names', () => {
    expect(noteFreq('A4')).toBeCloseTo(440);
    expect(noteFreq('C4')).toBeCloseTo(261.63, 1);
    expect(noteFreq('F#5')).toBeCloseTo(739.99, 1);
    expect(noteFreq('-')).toBeNull();
  });
  it('compiles every theme into one loop where melody and bass agree', () => {
    for (const [id, t] of Object.entries(THEMES)) {
      const c = compile(t);
      expect(c.steps, id).toBe(64);
      expect(c.notes.length, id).toBeGreaterThan(20);
      for (const n of c.notes) expect(n.step + n.len, `${id} note at ${n.step}`).toBeLessThanOrEqual(c.steps);
    }
  });
  it('rejects a bar with the wrong count', () => {
    expect(() => compile({ bpm: 100, lead: 'square', melody: ['C5 - -'], bass: ['C3 - - -'] })).toThrow(/bar 1/);
  });
});
