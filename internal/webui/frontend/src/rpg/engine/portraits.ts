// Speaker portraits: 16x16 busts drawn at 2x beside the dialogue box, in the
// same palettes as the walking sprites. Three frames each: at rest, mouth
// open (flapped while the typewriter runs), and eyes shut (a blink).

import { makeCanvas, strHash } from './gfx';

/** o outline, h hair, s skin, k eye, w glint, m mouth, n nose, c coat, e inner ear, b beard, a helmet, C fur */
const HUMAN = [
  '................',
  '.....oooooo.....',
  '....ohhhhhho....',
  '...ohhhhhhhho...',
  '...ohhhhhhhho...',
  '...ohssssssho...',
  '..osssssssssso..',
  '..osskssssksso..',
  '..osssssssssso..',
  '...osssmmssso...',
  '....osssssso....',
  '......osso......',
  '..ooccccccccoo..',
  '.occcccccccccco.',
  '.occcccccccccco.',
  '.occcccccccccco.',
];

const LLAMA = [
  '...oo......oo...',
  '..oeeo....oeeo..',
  '..oeeo....oeeo..',
  '..oeohhhhhhoeo..',
  '..ohhhhhhhhhho..',
  '..ohhhhhhhhhho..',
  '..osssssssssso..',
  '..osskssssksso..',
  '..osssssssssso..',
  '...osssssssso...',
  '...ossmssmsso...',
  '....ossmmsso....',
  '....ohhhhhho....',
  '..oocchhhhccoo..',
  '.occcchhhhcccco.',
  '.occcccccccccco.',
];

const CAT = [
  '................',
  '................',
  '..oo........oo..',
  '..oCo......oCo..',
  '..oCCo....oCCo..',
  '..oCCCooooCCCo..',
  '.oCCCCCCCCCCCCo.',
  '.oCCkkCCCCkkCCo.',
  '.oCCkwCCCCkwCCo.',
  '.oCCCCCnnCCCCCo.',
  '.oCCCCmCCmCCCCo.',
  '..oCCCCCCCCCCo..',
  '...oCCCCCCCCo...',
  '..oCCCCCCCCCCo..',
  '.oCCCCCCCCCCCCo.',
  '.oCCCCCCCCCCCCo.',
];

type Grid = string[];
type Style = 'short' | 'long' | 'helmet' | 'llama' | 'cat';

interface Look {
  style: Style;
  beard?: boolean;
  hair: string;
  coat: string;
  skin?: string;
  eye?: string;
}

const LOOKS: Record<string, Look> = {
  player: { style: 'short', hair: '#4a2c12', coat: '#3f7fd4' },
  guide: { style: 'llama', hair: '#f4e6c0', coat: '#c9963a', skin: '#f0d8a8', eye: '#3a2a1a' },
  warden: { style: 'helmet', hair: '#8a8e9c', coat: '#b0b6c4' },
  keeper: { style: 'long', hair: '#d8d8e0', coat: '#7a4fa8' },
  crier: { style: 'short', hair: '#2a2a30', coat: '#8a3a3a' },
  innkeeper: { style: 'short', hair: '#4a3020', coat: '#e8dcc4' },
  guildmaster: { style: 'short', beard: true, hair: '#5a5a5a', coat: '#8a3a3a' },
  sage: { style: 'long', beard: true, hair: '#e8e8f0', coat: '#e0e0e8' },
  smith: { style: 'short', beard: true, hair: '#2a1a10', coat: '#7a5028', skin: '#c98a5a' },
  cat: { style: 'cat', hair: '#d8a04a', coat: '#d8a04a' },
};

// Same coat/hair pairs the apprentices walk in (actors.ts), so the face
// matches the body on the bench.
const APPRENTICE_LOOKS: [string, string][] = [
  ['#e0a33a', '#e0d24a'], ['#7a3a12', '#2f9c6a'], ['#3a2a5a', '#8a4fd4'],
  ['#c05a2a', '#3a7a9c'], ['#5a3a6a', '#c04a7a'], ['#8a6a3a', '#c9c2b0'],
];

function lookFor(key: string): Look {
  if (LOOKS[key]) return LOOKS[key];
  const h = strHash(key);
  const [hair, coat] = APPRENTICE_LOOKS[h % APPRENTICE_LOOKS.length];
  return { style: (h >> 3) % 2 ? 'long' : 'short', hair, coat };
}

const set = (g: string[], y: number, x: number, ch: string): void => {
  g[y] = g[y].slice(0, x) + ch + g[y].slice(x + 1);
};

/** The bust for a look, before colouring. */
export function portraitGrid(look: Pick<Look, 'style' | 'beard'>): Grid {
  if (look.style === 'llama') return [...LLAMA];
  if (look.style === 'cat') return [...CAT];
  const g = [...HUMAN];
  if (look.style === 'long') {
    // hair falls past the cheeks
    for (let y = 5; y <= 10; y++) {
      const row = g[y];
      const l = row.indexOf('o'), r = row.lastIndexOf('o');
      if (l >= 0 && r > l + 2) { set(g, y, l + 1, 'h'); set(g, y, r - 1, 'h'); }
    }
  }
  if (look.style === 'helmet') {
    for (let y = 1; y <= 4; y++) g[y] = g[y].replace(/h/g, 'a');
    g[5] = '..oaaaaaaaaaao..';
  }
  if (look.beard) {
    g[9] = '...obbbmmbbbo...';
    g[10] = '....obbbbbbo....';
    g[11] = '.....obbbbo.....';
  }
  return g;
}

/** Frame 1: mouth open. Frame 2: eyes shut. */
export function portraitFrames(grid: Grid): [Grid, Grid, Grid] {
  const talk = [...grid], blink = [...grid];
  const flesh = (y: number, x: number): boolean => y < grid.length && (grid[y][x] === 's' || grid[y][x] === 'b');
  const mouthRow = grid.findIndex(r => r.includes('mm'));
  if (mouthRow >= 0) {
    // a closed mouth widens and drops open
    const i = grid[mouthRow].indexOf('mm');
    for (const x of [i - 1, i + 2]) if (flesh(mouthRow, x)) set(talk, mouthRow, x, 'm');
    for (const x of [i, i + 1]) if (flesh(mouthRow + 1, x)) set(talk, mouthRow + 1, x, 'm');
  } else {
    // the cat: the space between the mouth's corners opens below them
    for (let y = grid.length - 1; y >= 0; y--) {
      const a = grid[y].indexOf('m'), b = grid[y].lastIndexOf('m');
      if (a >= 0 && b > a + 1 && y + 1 < grid.length) { for (let x = a + 1; x < b; x++) set(talk, y + 1, x, 'm'); break; }
    }
  }
  for (let y = 0; y < grid.length; y++) blink[y] = blink[y].replace(/[kw]/g, 'o');
  return [grid, talk, blink];
}

function shade(hex: string, f: number): string {
  const n = parseInt(hex.slice(1), 16);
  const c = [n >> 16, (n >> 8) & 255, n & 255].map(v => Math.max(0, Math.min(255, Math.round(v * f))));
  return `#${c.map(v => v.toString(16).padStart(2, '0')).join('')}`;
}

function paint(grid: Grid, look: Look): HTMLCanvasElement {
  const pal: Record<string, string> = {
    o: '#20141c', h: look.hair, s: look.skin ?? '#e8b98a', k: look.eye ?? '#20141c', w: '#ffffff',
    m: '#7a2a2a', n: '#e07a9a', c: look.coat, e: '#e0a890', b: shade(look.hair, 0.9), a: look.hair, C: look.hair,
  };
  const [c, g] = makeCanvas(32, 32);
  for (let y = 0; y < grid.length; y++) {
    for (let x = 0; x < grid[y].length; x++) {
      const col = pal[grid[y][x]];
      if (!col) continue;
      g.fillStyle = col;
      g.fillRect(x * 2, y * 2, 2, 2);
    }
  }
  // one row of highlight on the hair and coat, for a little volume
  g.globalCompositeOperation = 'source-atop';
  g.fillStyle = 'rgba(255,255,255,0.12)';
  g.fillRect(0, 2, 32, 4);
  g.fillRect(0, 24, 32, 2);
  g.globalCompositeOperation = 'source-over';
  return c;
}

const cache = new Map<string, HTMLCanvasElement[]>();

/** The three portrait frames for a sprite key (fixed NPCs, 'player', or an apprentice's key). */
export function portrait(key: string): HTMLCanvasElement[] {
  let p = cache.get(key);
  if (!p) {
    const look = lookFor(key);
    p = portraitFrames(portraitGrid(look)).map(gr => paint(gr, look));
    cache.set(key, p);
  }
  return p;
}
