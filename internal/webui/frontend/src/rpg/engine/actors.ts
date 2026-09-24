// Palette-swapped ASCII actors. One body mesh, two walk frames, four
// facings; `mirror()` derives left from right. Ported from frontier-fantasy.

import { makeCanvas, strHash } from './gfx';

export type Dir = 'up' | 'down' | 'left' | 'right';
export type Sprite = Record<Dir, HTMLCanvasElement[]>;

const BODY_DOWN = [
  '................', '.....oooooo.....', '....ohhhhhho....', '....ohhhhhho....',
  '....ohssssho....', '....osksskso....', '....osssssso....', '....osskksso....',
  '...occcccccco...', '...osccccccso...', '...osccccccso...', '....oddddddo....', '....oddddddo....',
];
const BODY_UP = [
  '................', '.....oooooo.....', '....ohhhhhho....', '....ohhhhhho....',
  '....ohhhhhho....', '....ohhhhhho....', '....ohhhhhho....', '....ohhhhhho....',
  '...occcccccco...', '...osccccccso...', '...osccccccso...', '....oddddddo....', '....oddddddo....',
];
const BODY_SIDE = [
  '................', '.....oooooo.....', '....ohhhhhho....', '....ohhhhhho....',
  '....ohhsssso....', '....ohssksso....', '....ohssssso....', '....ohssssko....',
  '...occcccccco...', '...occcccccso...', '...occcccccso...', '....oddddddo....', '....oddddddo....',
];
const LEGS_A = ['.....odoodo.....', '.....odoodo.....', '.....kk..kk.....'];
const LEGS_B = ['.....odoodo.....', '....odo..odo....', '...kk.....kk....'];
const CAT = [
  '................', '................', '................', '................',
  '................', '................',
  '....o......o....', '...oCo....oCo...', '...oCCooooCCo...', '..oCCCCCCCCCCo..',
  '..oCkCCCCCCkCo..', '..oCCCCCCCCCCo..', '..oCCCoooCCCCo..', '..oCCCCCCCCCCo..',
  '...oCCCCCCCCo...', '....oooooooo....',
];

type Pal = Record<string, string>;

function drawGrid(rows: string[], pal: Pal): HTMLCanvasElement {
  const [c, g] = makeCanvas(16, 16);
  for (let y = 0; y < rows.length; y++) {
    const row = rows[y];
    for (let x = 0; x < row.length; x++) {
      const ch = row[x];
      if (ch === '.' || !pal[ch]) continue;
      g.fillStyle = pal[ch];
      g.fillRect(x, y, 1, 1);
    }
  }
  return c;
}
function mirror(src: HTMLCanvasElement): HTMLCanvasElement {
  const [c, g] = makeCanvas(16, 16);
  g.translate(16, 0); g.scale(-1, 1);
  g.drawImage(src, 0, 0);
  return c;
}
function makeActor(pal: Pal): Sprite {
  const mk = (body: string[]): HTMLCanvasElement[] => [drawGrid(body.concat(LEGS_A), pal), drawGrid(body.concat(LEGS_B), pal)];
  const side = mk(BODY_SIDE);
  return { down: mk(BODY_DOWN), up: mk(BODY_UP), right: side, left: side.map(mirror) };
}
/** hair, coat, trousers, skin, eyes */
const P = (h: string, c: string, d: string, s = '#e8b98a', k = '#20141c'): Pal => ({ o: '#20141c', h, s, c, d, k });

// Coat/trouser pairs handed out to generated apprentices by name hash.
const APPRENTICE_PALS: [string, string, string][] = [
  ['#e0a33a', '#e0d24a', '#b0a233'],
  ['#7a3a12', '#2f9c6a', '#1f6e4a'],
  ['#3a2a5a', '#8a4fd4', '#5f3499'],
  ['#c05a2a', '#3a7a9c', '#265a75'],
  ['#5a3a6a', '#c04a7a', '#8a3055'],
  ['#8a6a3a', '#c9c2b0', '#9a9282'],
];

let cache: Record<string, Sprite> | null = null;
function base(): Record<string, Sprite> {
  if (cache) return cache;
  const catC = drawGrid(CAT, { o: '#20141c', C: '#d8a04a', k: '#20141c' });
  cache = {
    player: makeActor(P('#4a2c12', '#3f7fd4', '#2b5a9c')),
    // the guide: white robe, gold trim — a wizardly llama-ish look
    guide: makeActor(P('#f4e6c0', '#c9963a', '#8f6a24', '#f0d8a8', '#ffe9a8')),
    warden: makeActor(P('#3a3a48', '#b0b6c4', '#7d8390')),
    keeper: makeActor(P('#d8d8e0', '#7a4fa8', '#573778')),
    crier: makeActor(P('#2a2a30', '#8a3a3a', '#5f2727')),
    innkeeper: makeActor(P('#4a3020', '#e8dcc4', '#c0b298')),
    guildmaster: makeActor(P('#5a5a5a', '#8a3a3a', '#5f2727')),
    // the smith: soot-dark hair, leather apron, sun-browned
    smith: makeActor(P('#2a1a10', '#7a5028', '#3a3446', '#c98a5a')),
    sage: makeActor(P('#e8e8f0', '#e0e0e8', '#a8a8c0')),
    cat: { down: [catC, catC], up: [catC, catC], left: [catC, catC], right: [catC, catC] },
  };
  return cache;
}

/** Sprite by key; unknown keys derive a stable apprentice palette from the key. */
export function sprite(key: string): Sprite {
  const b = base();
  if (b[key]) return b[key];
  const [h, c, d] = APPRENTICE_PALS[strHash(key) % APPRENTICE_PALS.length];
  b[key] = makeActor(P(h, c, d));
  return b[key];
}
