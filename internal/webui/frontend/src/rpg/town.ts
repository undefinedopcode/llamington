// The town: one 40x26 map. Buildings are never entered; their doors are
// points of interest that the React shell turns into protocol calls
// (sessions, artifacts, workflows, new chat).

import type { Dir } from './engine/actors';

export interface Poi {
  id: string;
  name: string;
  x: number;
  y: number;
}

export interface FixedNpc {
  id: string;
  name: string;
  sprite: string;
  x: number;
  y: number;
  dir: Dir;
}

export interface TownMap {
  name: string;
  w: number;
  h: number;
  grid: string[];
  solid: Set<string>;
  /** decoration sprinkle: base tile -> [threshold, replacement][] */
  sprinkle: Record<string, [number, string][]>;
  /** tiles whose animation frame is offset by position (water) */
  wave: Set<string>;
  pois: Map<string, Poi>;
  npcs: FixedNpc[];
  spawn: { x: number; y: number; dir: Dir };
  /** bench tiles in front of the guild hall, where apprentices sit */
  benches: { x: number; y: number }[];
  /** house doors, in the order sessions are assigned to them */
  houses: { x: number; y: number }[];
}

const d = (n: number): string => '.'.repeat(n);

const ROWS = [
  'T'.repeat(40),
  'T' + d(38) + 'T',
  'T' + '..' + 'UUUUUUU' + d(20) + 'VVVVVVV' + '..' + 'T',
  'T' + '..' + 'UUUUUUU' + d(20) + 'VVVVVVV' + '..' + 'T',
  'T' + '..' + 'WWWDWWW' + d(20) + 'WWWDWWW' + '..' + 'T',
  'T' + d(38) + 'T',
  'T' + '..' + 'b.b.b.b' + d(22) + 'h.h' + d(4) + 'T',
  'T' + d(38) + 'T',
  'T' + d(13) + 'pppppppppp' + d(15) + 'T',
  'T' + '..' + 'RRRRRRR' + d(4) + 'ppppp' + 'OO' + 'ppp' + d(9) + '|||||' + '.' + 'T',
  'T' + '..' + 'RRRRRRR' + d(4) + 'ppppp' + 'OO' + 'ppp' + d(9) + '|ccc|' + '.' + 'T',
  'T' + '..' + 'WWWDWWW' + d(4) + 'pppppppppp' + d(9) + '|ccc|' + '.' + 'T',
  'T' + d(13) + 'ppppppppp' + 'Q' + d(9) + '|||||' + '.' + 'T',
  'T' + d(13) + 'pppppppppp' + d(15) + 'T',
  'T' + d(13) + 'pppppppppp' + d(15) + 'T',
  'T' + '='.repeat(38) + 'T',
  'T' + '='.repeat(38) + 'T',
  'T' + d(21) + 'S' + d(16) + 'T',
  'T' + d(18) + '==' + d(18) + 'T',
  'T' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + '==' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + 'T',
  'T' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + '==' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + 'T',
  'T' + '...' + 'WWDWW' + '..' + 'WWDWW' + '...' + '==' + '...' + 'WWDWW' + '..' + 'WWDWW' + '...' + 'T',
  'T' + d(18) + '==' + d(18) + 'T',
  'T' + '~~~~' + d(14) + '==' + d(15) + 'kk' + '.' + 'T',
  'T' + '~~~~~' + d(30) + 'k' + '..' + 'T',
  'T'.repeat(40),
];

for (let i = 0; i < ROWS.length; i++) {
  if (ROWS[i].length !== 40) throw new Error(`town row ${i} is ${ROWS[i].length} wide, want 40`);
}

const POIS: Poi[] = [
  { id: 'guild', name: 'GUILD HALL', x: 6, y: 4 },
  { id: 'library', name: 'LIBRARY', x: 33, y: 4 },
  { id: 'inn', name: 'THE INN', x: 6, y: 11 },
  { id: 'board', name: 'QUEST BOARD', x: 23, y: 12 },
  { id: 'sign', name: 'SIGNPOST', x: 22, y: 17 },
  { id: 'well', name: 'THE WELL', x: 19, y: 9 },
  { id: 'well', name: 'THE WELL', x: 20, y: 9 },
  { id: 'well', name: 'THE WELL', x: 19, y: 10 },
  { id: 'well', name: 'THE WELL', x: 20, y: 10 },
  { id: 'farm', name: 'INFERENCE FARM', x: 34, y: 10 },
  { id: 'farm', name: 'INFERENCE FARM', x: 35, y: 10 },
  { id: 'farm', name: 'INFERENCE FARM', x: 36, y: 10 },
  { id: 'farm', name: 'INFERENCE FARM', x: 34, y: 11 },
  { id: 'farm', name: 'INFERENCE FARM', x: 35, y: 11 },
  { id: 'farm', name: 'INFERENCE FARM', x: 36, y: 11 },
  { id: 'house-0', name: 'HOUSE', x: 6, y: 21 },
  { id: 'house-1', name: 'HOUSE', x: 13, y: 21 },
  { id: 'house-2', name: 'HOUSE', x: 26, y: 21 },
  { id: 'house-3', name: 'HOUSE', x: 33, y: 21 },
];

export const TOWN: TownMap = {
  name: 'LLAMINGTON',
  w: 40,
  h: 26,
  grid: ROWS,
  solid: new Set('T~RUVWwDSQOb|khc'.split('')),
  sprinkle: { '.': [[0.93, 'f'], [0.90, 'r']] },
  wave: new Set(['~']),
  pois: new Map(POIS.map(p => [`${p.x},${p.y}`, p])),
  npcs: [
    { id: 'guide', name: 'LLAMINGTON', sprite: 'guide', x: 18, y: 12, dir: 'down' },
    { id: 'keeper', name: 'KEEPER', sprite: 'keeper', x: 31, y: 5, dir: 'down' },
    { id: 'innkeeper', name: 'INNKEEPER', sprite: 'innkeeper', x: 4, y: 12, dir: 'right' },
    { id: 'cat', name: 'CAT', sprite: 'cat', x: 36, y: 6, dir: 'down' },
  ],
  spawn: { x: 20, y: 18, dir: 'up' },
  benches: [{ x: 3, y: 6 }, { x: 5, y: 6 }, { x: 7, y: 6 }, { x: 9, y: 6 }],
  houses: [{ x: 6, y: 21 }, { x: 13, y: 21 }, { x: 26, y: 21 }, { x: 33, y: 21 }],
};
