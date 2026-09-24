// The town: one 40x26 map. The guild hall, library and inn open into
// interiors; the other doors (houses, the forge) are points of interest that
// the React shell turns into protocol calls.

import type { Dir } from './engine/actors';

export interface Warp {
  to: string;
  x: number;
  y: number;
  dir: Dir;
}

export interface Poi {
  id: string;
  name: string;
  x: number;
  y: number;
  /** using this POI walks the player through a door into another map */
  warp?: Warp;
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
  id: string;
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
  /** tiles that warp when stepped on (interior exits) */
  warps: Map<string, Warp>;
  npcs: FixedNpc[];
  spawn: { x: number; y: number; dir: Dir };
  /** bench tiles in front of the guild hall, where apprentices sit */
  benches: { x: number; y: number }[];
  /** where apprentices come out of the guild hall */
  guildDoor: { x: number; y: number };
  /** where an apprentice brings its finished work */
  deliver: { x: number; y: number };
  /** where the guide walks for each kind of tool call, and which way he then faces */
  errands: Record<string, { x: number; y: number; dir?: Dir }>;
  /** a chimney that smokes (the forge) */
  chimney?: { x: number; y: number };
  /** the sky applies: day/night tint and lit windows */
  outdoor: boolean;
  /** windows that are always lit after dark */
  lamps: { x: number; y: number }[];
  /** windows lit while apprentices are about */
  guildWindows: { x: number; y: number }[];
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
  'T' + d(13) + 'ppppppppp' + 'Q' + '..' + 'GGGHG' + '..' + '|||||' + '.' + 'T',
  'T' + d(13) + 'pppppppppp' + '..' + 'GGGGG' + d(8) + 'T',
  'T' + d(13) + 'pppppppppp' + '..' + 'WWDWW' + '..' + 'A' + d(5) + 'T',
  'T' + '='.repeat(38) + 'T',
  'T' + '='.repeat(38) + 'T',
  'T' + d(21) + 'S' + d(16) + 'T',
  'T' + d(18) + '==' + d(18) + 'T',
  'T' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + '==' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + 'T',
  'T' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + '==' + '...' + 'RRRRR' + '..' + 'RRRRR' + '...' + 'T',
  'T' + '...' + 'WWDWW' + '..' + 'WWDWW' + '...' + '==' + '...' + 'WWDWW' + '..' + 'WWDWW' + '...' + 'T',
  'T' + d(18) + '==' + d(18) + 'T',
  'T' + '~~~~' + d(5) + 'Y' + d(8) + '==' + d(15) + 'kk' + '.' + 'T',
  'T' + '~~~~~' + d(30) + 'k' + '..' + 'T',
  'T'.repeat(40),
];

for (let i = 0; i < ROWS.length; i++) {
  if (ROWS[i].length !== 40) throw new Error(`town row ${i} is ${ROWS[i].length} wide, want 40`);
}

const POIS: Poi[] = [
  { id: 'guild', name: 'GUILD HALL', x: 6, y: 4, warp: { to: 'guild', x: 7, y: 11, dir: 'up' } },
  { id: 'library', name: 'LIBRARY', x: 33, y: 4, warp: { to: 'library', x: 7, y: 11, dir: 'up' } },
  { id: 'inn', name: 'THE INN', x: 6, y: 11, warp: { to: 'inn', x: 7, y: 11, dir: 'up' } },
  { id: 'shrine', name: 'SHRINE', x: 10, y: 23 },
  { id: 'board', name: 'QUEST BOARD', x: 23, y: 12 },
  { id: 'sign', name: 'SIGNPOST', x: 22, y: 17 },
  { id: 'well', name: 'THE WELL', x: 19, y: 9 },
  { id: 'well', name: 'THE WELL', x: 20, y: 9 },
  { id: 'well', name: 'THE WELL', x: 19, y: 10 },
  { id: 'well', name: 'THE WELL', x: 20, y: 10 },
  { id: 'forge', name: 'THE FORGE', x: 28, y: 14 },
  { id: 'forge', name: 'ANVIL', x: 33, y: 14 },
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

/** The 'W' window tiles in the wall row around a door. */
export function windowsNear(grid: string[], door: { x: number; y: number }, reach = 3): { x: number; y: number }[] {
  const out: { x: number; y: number }[] = [];
  for (let x = door.x - reach; x <= door.x + reach; x++) {
    if (grid[door.y]?.[x] === 'W') out.push({ x, y: door.y });
  }
  return out;
}

export const TOWN: TownMap = {
  id: 'town',
  name: 'LLAMINGTON',
  w: 40,
  h: 26,
  grid: ROWS,
  solid: new Set('T~RUVWwDSQOb|khcYGHA'.split('')),
  sprinkle: { '.': [[0.93, 'f'], [0.90, 'r']] },
  wave: new Set(['~']),
  pois: new Map(POIS.map(p => [`${p.x},${p.y}`, p])),
  warps: new Map(),
  npcs: [
    { id: 'guide', name: 'LLAMINGTON', sprite: 'guide', x: 18, y: 12, dir: 'down' },
    { id: 'sage', name: 'SAGE', sprite: 'sage', x: 12, y: 23, dir: 'left' },
    { id: 'cat', name: 'CAT', sprite: 'cat', x: 36, y: 6, dir: 'down' },
    { id: 'smith', name: 'SMITH', sprite: 'smith', x: 32, y: 14, dir: 'right' },
  ],
  spawn: { x: 20, y: 18, dir: 'up' },
  benches: [{ x: 3, y: 6 }, { x: 5, y: 6 }, { x: 7, y: 6 }, { x: 9, y: 6 }],
  guildDoor: { x: 6, y: 5 },
  deliver: { x: 17, y: 12 },
  errands: {
    library: { x: 33, y: 5, dir: 'up' },
    farm: { x: 35, y: 13, dir: 'up' },
    forge: { x: 34, y: 14, dir: 'left' },
    guild: { x: 6, y: 5, dir: 'up' },
    well: { x: 19, y: 11, dir: 'up' },
    board: { x: 23, y: 13, dir: 'up' },
  },
  chimney: { x: 29, y: 12 },
  houses: [{ x: 6, y: 21 }, { x: 13, y: 21 }, { x: 26, y: 21 }, { x: 33, y: 21 }],
  outdoor: true,
  // the library, the inn, the shrine's candles, and the forge fire that never goes out
  lamps: [...windowsNear(ROWS, { x: 33, y: 4 }), ...windowsNear(ROWS, { x: 6, y: 11 }), { x: 10, y: 23 }, ...windowsNear(ROWS, { x: 28, y: 14 }, 2)],
  guildWindows: windowsNear(ROWS, { x: 6, y: 4 }),
};

// ---- the library interior ----
//
// Shelves are the session archive, grouped by age; the top-right shelves hold
// the illuminated manuscripts (artifacts). The Keeper stands behind the
// counter; the counter tiles themselves are how you talk to her.

const LIB_ROWS = [
  '################',
  '#LLLLLLLLLLLLLL#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFCCCCCCFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#LFFFFFFFFFFFFL#',
  '#LFFFdFFFFdFFFL#',
  '#LFFFFFFFFFFFFL#',
  '#LFFFdFFFFdFFFL#',
  '#LFFFFFFFFFFFFL#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#######ee#######',
  '################',
];
for (let i = 0; i < LIB_ROWS.length; i++) {
  if (LIB_ROWS[i].length !== 16) throw new Error(`library row ${i} is ${LIB_ROWS[i].length} wide, want 16`);
}

const LIB_POIS: Poi[] = [];
for (let x = 1; x <= 7; x++) LIB_POIS.push({ id: 'shelf-month', name: 'THIS MOON', x, y: 1 });
for (let x = 8; x <= 14; x++) LIB_POIS.push({ id: 'shelf-manuscripts', name: 'MANUSCRIPTS', x, y: 1 });
for (let y = 5; y <= 9; y++) {
  LIB_POIS.push({ id: 'shelf-week', name: 'RECENT TALES', x: 1, y });
  LIB_POIS.push({ id: 'shelf-old', name: 'OLDER TALES', x: 14, y });
}
for (let x = 5; x <= 10; x++) LIB_POIS.push({ id: 'keeper-counter', name: 'COUNTER', x, y: 3 });
for (const [x, y] of [[5, 6], [10, 6], [5, 8], [10, 8]]) LIB_POIS.push({ id: 'desk', name: 'READING DESK', x, y });

export const LIBRARY: TownMap = {
  id: 'library',
  name: 'THE LIBRARY',
  w: 16,
  h: 14,
  grid: LIB_ROWS,
  solid: new Set('#LCd'.split('')),
  sprinkle: {},
  wave: new Set(),
  pois: new Map(LIB_POIS.map(p => [`${p.x},${p.y}`, p])),
  warps: new Map([
    ['7,12', { to: 'town', x: 33, y: 5, dir: 'down' }],
    ['8,12', { to: 'town', x: 33, y: 5, dir: 'down' }],
  ]),
  npcs: [
    { id: 'keeper', name: 'KEEPER', sprite: 'keeper', x: 7, y: 2, dir: 'down' },
  ],
  spawn: { x: 7, y: 11, dir: 'up' },
  benches: [],
  guildDoor: { x: 7, y: 11 },
  deliver: { x: 7, y: 4 },
  errands: {},
  houses: [],
  outdoor: false,
  lamps: [],
  guildWindows: [],
};

// ---- the guild hall ----
//
// The roster board lists this session's apprentices; reading an entry opens
// the apprentice's task and report as a book. The guildmaster keeps count.

const GUILD_ROWS = [
  '################',
  '#LLLLqqqLLLLLLL#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FdFFFFFFFFFFdF#',
  '#FFFFFFFFFFFFFF#',
  '#FFttttFttttFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FdFFFFFFFFFFdF#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#######ee#######',
  '################',
];
const GUILD_POIS: Poi[] = [];
for (let x = 5; x <= 7; x++) GUILD_POIS.push({ id: 'roster', name: 'ROSTER', x, y: 1 });
for (const x of [3, 4, 5, 6, 8, 9, 10, 11]) GUILD_POIS.push({ id: 'guild-table', name: 'LONG TABLE', x, y: 6 });
for (const [x, y] of [[2, 4], [13, 4], [2, 8], [13, 8]]) GUILD_POIS.push({ id: 'guild-desk', name: 'WRITING DESK', x, y });

export const GUILD: TownMap = {
  id: 'guild',
  name: 'THE GUILD HALL',
  w: 16,
  h: 14,
  grid: GUILD_ROWS,
  solid: new Set('#LqCdt'.split('')),
  sprinkle: {},
  wave: new Set(),
  pois: new Map(GUILD_POIS.map(p => [`${p.x},${p.y}`, p])),
  warps: new Map([
    ['7,12', { to: 'town', x: 6, y: 5, dir: 'down' }],
    ['8,12', { to: 'town', x: 6, y: 5, dir: 'down' }],
  ]),
  npcs: [
    { id: 'guildmaster', name: 'GUILDMASTER', sprite: 'guildmaster', x: 6, y: 2, dir: 'down' },
  ],
  spawn: { x: 7, y: 11, dir: 'up' },
  benches: [],
  guildDoor: { x: 7, y: 11 },
  deliver: { x: 7, y: 4 },
  errands: {},
  houses: [],
  outdoor: false,
  lamps: [],
  guildWindows: [],
};

// ---- the inn ----
//
// The innkeeper offers a fresh room (a new chat). The menu board lists the
// slash commands; ordering one sends it, or opens the composer for its args.

const INN_ROWS = [
  '################',
  '#jjjLLLLLLLLjjj#',
  '#FFFFFFFFFFFFFF#',
  '#FFCCCCCCCCCCFF#',
  '#FFFFFFFFFFFFFF#',
  '#qFFFFFFFFFFFFF#',
  '#FtFFFtFFFtFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FtFFFtFFFtFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#FFFFFFFFFFFFFF#',
  '#######ee#######',
  '################',
];
const INN_POIS: Poi[] = [{ id: 'menu', name: 'MENU', x: 1, y: 5 }];
for (let x = 3; x <= 12; x++) INN_POIS.push({ id: 'bar', name: 'THE BAR', x, y: 3 });
for (const [x, y] of [[2, 6], [6, 6], [10, 6], [2, 8], [6, 8], [10, 8]]) INN_POIS.push({ id: 'inn-table', name: 'TABLE', x, y });
for (const x of [1, 2, 3, 12, 13, 14]) INN_POIS.push({ id: 'barrel', name: 'BARREL', x, y: 1 });

export const INN: TownMap = {
  id: 'inn',
  name: 'THE INN',
  w: 16,
  h: 14,
  grid: INN_ROWS,
  solid: new Set('#LqCjt'.split('')),
  sprinkle: {},
  wave: new Set(),
  pois: new Map(INN_POIS.map(p => [`${p.x},${p.y}`, p])),
  warps: new Map([
    ['7,12', { to: 'town', x: 6, y: 12, dir: 'down' }],
    ['8,12', { to: 'town', x: 6, y: 12, dir: 'down' }],
  ]),
  npcs: [
    { id: 'innkeeper', name: 'INNKEEPER', sprite: 'innkeeper', x: 7, y: 2, dir: 'down' },
  ],
  spawn: { x: 7, y: 11, dir: 'up' },
  benches: [],
  guildDoor: { x: 7, y: 11 },
  deliver: { x: 7, y: 4 },
  errands: {},
  houses: [],
  outdoor: false,
  lamps: [],
  guildWindows: [],
};

for (const [name, rows] of [['guild', GUILD_ROWS], ['inn', INN_ROWS]] as const) {
  for (let i = 0; i < rows.length; i++) {
    if (rows[i].length !== 16) throw new Error(`${name} row ${i} is ${rows[i].length} wide, want 16`);
  }
}

export const MAPS: Record<string, TownMap> = { town: TOWN, library: LIBRARY, guild: GUILD, inn: INN };
