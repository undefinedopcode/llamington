// Procedural 16x16 tiles, baked once on first use. A subset of the
// frontier-fantasy set plus a few town-specific tiles (bench, notice board,
// bookshelf). Keys are the characters used in the map's raw rows.

import { bake, R, type Ctx } from './gfx';

const grassBase = (g: Ctx): void => {
  R(g, 0, 0, 16, 16, '#4c8c3f');
  R(g, 0, 0, 16, 1, '#57a04a');
  for (const [x, y] of [[2, 3], [9, 2], [13, 6], [5, 9], [11, 12], [3, 13], [7, 6]]) R(g, x, y, 2, 1, '#3d7534');
};
const wallBase = (g: Ctx): void => {
  R(g, 0, 0, 16, 16, '#ddcaa2'); R(g, 0, 0, 16, 1, '#8a7550');
  for (let y = 5; y < 16; y += 6) R(g, 0, y, 16, 1, '#c0ac86');
};

let cache: Record<string, HTMLCanvasElement[]> | null = null;

export function tiles(): Record<string, HTMLCanvasElement[]> {
  if (cache) return cache;
  cache = {
    '.': bake(grassBase),
    'f': bake(g => { grassBase(g); R(g, 3, 5, 2, 2, '#e8d24a'); R(g, 10, 10, 2, 2, '#e07ab0'); R(g, 12, 3, 2, 2, '#e8d24a'); }),
    'r': bake(g => { grassBase(g); R(g, 4, 6, 4, 3, '#6b6b78'); R(g, 5, 5, 2, 1, '#8a8a99'); R(g, 4, 9, 4, 1, '#4a4a55'); }),
    'T': bake(g => {
      grassBase(g);
      R(g, 7, 11, 3, 5, '#5c3a1e'); R(g, 7, 11, 1, 5, '#7a5028');
      R(g, 3, 2, 11, 9, '#1f5c2a'); R(g, 2, 4, 13, 5, '#1f5c2a');
      R(g, 4, 1, 9, 2, '#2a7a37'); R(g, 4, 3, 7, 3, '#2a7a37');
      R(g, 5, 2, 4, 2, '#3d9c4a'); R(g, 4, 9, 9, 2, '#164a20');
    }),
    // apple tree
    'o': bake(g => {
      grassBase(g);
      R(g, 7, 11, 3, 5, '#6b4a28'); R(g, 7, 11, 1, 5, '#8a6238');
      R(g, 3, 2, 11, 9, '#2f7a38'); R(g, 2, 4, 13, 5, '#2f7a38');
      R(g, 4, 1, 9, 2, '#3d9445'); R(g, 5, 2, 5, 3, '#4fae56');
      R(g, 4, 9, 9, 2, '#215c28');
      R(g, 5, 5, 2, 2, '#d84a3a'); R(g, 10, 3, 2, 2, '#d84a3a'); R(g, 8, 8, 2, 2, '#e0604a');
    }),
    // dirt road
    '=': bake(g => {
      R(g, 0, 0, 16, 16, '#c2a870');
      for (const [x, y] of [[2, 2], [7, 4], [12, 3], [4, 9], [10, 11], [14, 7], [1, 13]]) R(g, x, y, 2, 1, '#ab9160');
      R(g, 0, 0, 16, 1, '#d4bb84');
    }),
    // plaza paving
    'p': bake(g => {
      R(g, 0, 0, 16, 16, '#b8b0a0'); R(g, 0, 0, 16, 1, '#cec6b6');
      R(g, 0, 7, 16, 1, '#9a9284'); R(g, 7, 0, 1, 16, '#9a9284');
    }),
    // water (4 animated frames)
    '~': bake((g, f) => {
      R(g, 0, 0, 16, 16, '#2a5fa8');
      for (let y = 0; y < 16; y++) if ((y + f) % 4 === 0) R(g, 0, y, 16, 1, '#3a76c4');
      R(g, (2 + f * 4) % 16, 4, 5, 1, '#7fb0e6');
      R(g, (9 + f * 4) % 16, 11, 4, 1, '#7fb0e6');
    }, 4),
    // bridge planks over water
    'B': bake(g => {
      R(g, 0, 0, 16, 16, '#2a5fa8');
      R(g, 0, 2, 16, 12, '#8a6238'); R(g, 0, 2, 16, 1, '#a87a48');
      for (let x = 0; x < 16; x += 4) R(g, x, 2, 1, 12, '#6b4a28');
      R(g, 0, 1, 16, 2, '#c9a06a'); R(g, 0, 12, 16, 2, '#c9a06a');
      R(g, 0, 0, 16, 1, '#6b4a28'); R(g, 0, 14, 16, 1, '#6b4a28');
    }),
    // red roof
    'R': bake(g => {
      R(g, 0, 0, 16, 16, '#a63e3e'); R(g, 0, 0, 16, 2, '#c25353');
      for (let y = 3; y < 16; y += 4) R(g, 0, y, 16, 1, '#7d2c2c');
      for (let y = 3; y < 16; y += 4) for (let x = 3; x < 16; x += 6) R(g, x, y - 3, 1, 3, '#7d2c2c');
    }),
    // blue roof (guild)
    'U': bake(g => {
      R(g, 0, 0, 16, 16, '#3e5aa8'); R(g, 0, 0, 16, 2, '#5372c4');
      for (let y = 3; y < 16; y += 4) R(g, 0, y, 16, 1, '#2c4080');
      for (let y = 3; y < 16; y += 4) for (let x = 3; x < 16; x += 6) R(g, x, y - 3, 1, 3, '#2c4080');
    }),
    // green roof (library)
    'V': bake(g => {
      R(g, 0, 0, 16, 16, '#3e8a5a'); R(g, 0, 0, 16, 2, '#56a872');
      for (let y = 3; y < 16; y += 4) R(g, 0, y, 16, 1, '#2c6640');
      for (let y = 3; y < 16; y += 4) for (let x = 3; x < 16; x += 6) R(g, x, y - 3, 1, 3, '#2c6640');
    }),
    // slate roof (the forge)
    'G': bake(g => {
      R(g, 0, 0, 16, 16, '#4a4e5c'); R(g, 0, 0, 16, 2, '#5e6374');
      for (let y = 3; y < 16; y += 4) R(g, 0, y, 16, 1, '#363a46');
      for (let y = 3; y < 16; y += 4) for (let x = 3; x < 16; x += 6) R(g, x, y - 3, 1, 3, '#363a46');
    }),
    // brick chimney on the slate roof, embers glowing in its mouth
    'H': bake(g => {
      R(g, 0, 0, 16, 16, '#4a4e5c'); R(g, 0, 0, 16, 2, '#5e6374');
      for (let y = 3; y < 16; y += 4) R(g, 0, y, 16, 1, '#363a46');
      R(g, 4, 1, 8, 13, '#8a3a2a'); R(g, 4, 1, 8, 2, '#a84a36');
      for (const [x, y] of [[4, 5], [8, 5], [6, 9], [10, 9], [4, 12]]) R(g, x, y, 3, 1, '#6a2a1e');
      R(g, 5, 1, 6, 1, '#2a1a14'); R(g, 6, 1, 4, 1, '#e0602a');
    }),
    // anvil on a stump, on grass
    'A': bake(g => {
      grassBase(g);
      R(g, 5, 10, 6, 5, '#6b4423'); R(g, 5, 10, 6, 1, '#8a5a2b'); R(g, 5, 14, 6, 1, '#4a2e17');
      R(g, 2, 5, 12, 3, '#4a4a55'); R(g, 2, 5, 12, 1, '#8a8a99'); R(g, 1, 5, 2, 2, '#4a4a55');
      R(g, 5, 8, 6, 2, '#3a3a44'); R(g, 11, 4, 2, 1, '#ffb040');
    }),
    // wall with window
    'W': bake(g => {
      wallBase(g);
      R(g, 4, 4, 8, 7, '#2c4a7a'); R(g, 5, 5, 6, 5, '#5b8fd0'); R(g, 8, 4, 1, 7, '#2c4a7a'); R(g, 4, 7, 8, 1, '#2c4a7a');
    }),
    // plain wall
    'w': bake(wallBase),
    // door
    'D': bake(g => {
      R(g, 0, 0, 16, 16, '#ddcaa2'); R(g, 2, 1, 12, 15, '#3a2416'); R(g, 3, 2, 10, 14, '#6b4423');
      R(g, 7, 2, 2, 14, '#553618'); R(g, 10, 8, 2, 2, '#e8c96a');
    }),
    // signpost
    'S': bake(g => {
      grassBase(g);
      R(g, 7, 9, 2, 7, '#6b4423');
      R(g, 2, 3, 12, 7, '#8a5a2b'); R(g, 3, 4, 10, 5, '#b07a3e');
      R(g, 4, 5, 8, 1, '#6b4423'); R(g, 4, 7, 6, 1, '#6b4423');
    }),
    // notice board (quest board) on paving
    'Q': bake(g => {
      R(g, 0, 0, 16, 16, '#b8b0a0'); R(g, 0, 0, 16, 1, '#cec6b6');
      R(g, 3, 12, 2, 4, '#5c3a1e'); R(g, 11, 12, 2, 4, '#5c3a1e');
      R(g, 1, 1, 14, 11, '#6b4423'); R(g, 2, 2, 12, 9, '#c9a870');
      R(g, 3, 3, 4, 3, '#f0e6c8'); R(g, 8, 3, 5, 4, '#f0e6c8'); R(g, 3, 7, 6, 3, '#f0e6c8');
      R(g, 4, 4, 2, 1, '#8a5a2b'); R(g, 9, 4, 3, 1, '#8a5a2b'); R(g, 9, 6, 2, 1, '#8a5a2b'); R(g, 4, 8, 4, 1, '#8a5a2b');
    }),
    // well on paving
    'O': bake(g => {
      R(g, 0, 0, 16, 16, '#b8b0a0'); R(g, 0, 0, 16, 1, '#cec6b6');
      R(g, 1, 3, 14, 12, '#7e7a72'); R(g, 2, 4, 12, 10, '#9b968c'); R(g, 3, 5, 10, 7, '#2a2a30');
      for (let y = 5; y < 15; y += 3) R(g, 1, y, 14, 1, '#6a665f');
      R(g, 0, 2, 16, 2, '#5c3a1e');
    }),
    // wooden bench on grass (apprentices sit here)
    'b': bake(g => {
      grassBase(g);
      R(g, 2, 11, 2, 4, '#5c3a1e'); R(g, 12, 11, 2, 4, '#5c3a1e');
      R(g, 1, 8, 14, 3, '#a87a48'); R(g, 1, 8, 14, 1, '#c9a06a');
    }),
    // fence
    '|': bake(g => {
      grassBase(g);
      R(g, 2, 4, 2, 10, '#8a6238'); R(g, 12, 4, 2, 10, '#8a6238');
      R(g, 0, 6, 16, 2, '#a87a48'); R(g, 0, 10, 16, 2, '#a87a48');
    }),
    // haystack
    'k': bake(g => {
      grassBase(g);
      for (let i = 0; i < 6; i++) R(g, 2 + i, 15 - i * 2, 12 - i * 2, 2, '#d9bb63');
      R(g, 4, 5, 3, 2, '#ead08a'); R(g, 8, 9, 4, 1, '#c4a052'); R(g, 5, 12, 5, 1, '#c4a052');
    }),
    // flowerbed / hedge
    'h': bake(g => {
      grassBase(g);
      R(g, 1, 3, 14, 11, '#2f7a38'); R(g, 1, 3, 14, 2, '#3d9445');
      R(g, 3, 6, 2, 2, '#e07ab0'); R(g, 8, 8, 2, 2, '#e8d24a'); R(g, 11, 5, 2, 2, '#e07ab0'); R(g, 5, 10, 2, 2, '#f0f0f0');
    }),
    // shrine: a stone plinth with a candle and a violet gem
    'Y': bake(g => {
      grassBase(g);
      R(g, 2, 9, 12, 6, '#6b6b78'); R(g, 3, 8, 10, 1, '#8a8a99'); R(g, 2, 14, 12, 1, '#4a4a55');
      R(g, 5, 4, 6, 5, '#8a8a99'); R(g, 5, 4, 6, 1, '#a8a8b8');
      R(g, 7, 2, 2, 2, '#b06ae0'); R(g, 7, 1, 2, 1, '#f4d8ff');
      R(g, 3, 6, 1, 3, '#f4f4ff'); R(g, 3, 5, 1, 1, '#f2b03a');
      R(g, 12, 6, 1, 3, '#f4f4ff'); R(g, 12, 5, 1, 1, '#f2b03a');
    }),
    // ── interiors
    // notice board on a wooden floor
    'q': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      for (let y = 0; y < 16; y += 4) R(g, 0, y, 16, 1, '#7a5230');
      R(g, 3, 12, 2, 4, '#5c3a1e'); R(g, 11, 12, 2, 4, '#5c3a1e');
      R(g, 1, 1, 14, 11, '#6b4423'); R(g, 2, 2, 12, 9, '#c9a870');
      R(g, 3, 3, 4, 3, '#f0e6c8'); R(g, 8, 3, 5, 4, '#f0e6c8'); R(g, 3, 7, 6, 3, '#f0e6c8');
      R(g, 4, 4, 2, 1, '#8a5a2b'); R(g, 9, 4, 3, 1, '#8a5a2b'); R(g, 9, 6, 2, 1, '#8a5a2b'); R(g, 4, 8, 4, 1, '#8a5a2b');
    }),
    // barrel
    'j': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      for (let y = 0; y < 16; y += 4) R(g, 0, y, 16, 1, '#7a5230');
      R(g, 3, 2, 10, 13, '#7a5028'); R(g, 4, 1, 8, 1, '#7a5028'); R(g, 4, 15, 8, 1, '#5c3a1e');
      R(g, 3, 4, 10, 1, '#3a3446'); R(g, 3, 11, 10, 1, '#3a3446');
      R(g, 5, 2, 1, 13, '#a87a48'); R(g, 9, 2, 1, 13, '#5c3a1e');
    }),
    // table
    't': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      for (let y = 0; y < 16; y += 4) R(g, 0, y, 16, 1, '#7a5230');
      R(g, 1, 5, 14, 7, '#7a5028'); R(g, 1, 5, 14, 1, '#a87a48');
      R(g, 2, 12, 2, 3, '#5c3a1e'); R(g, 12, 12, 2, 3, '#5c3a1e');
      R(g, 6, 7, 4, 3, '#c0392b'); R(g, 7, 6, 2, 1, '#e8e8f4');
    }),
    // stone wall
    '#': bake(g => {
      R(g, 0, 0, 16, 16, '#4e4759'); R(g, 0, 0, 16, 3, '#6a6274'); R(g, 0, 3, 16, 1, '#3a3446');
      for (const [x, y, w] of [[2, 6, 5], [9, 9, 5], [3, 12, 5], [11, 5, 3]]) R(g, x, y, w, 1, '#3a3446');
      R(g, 0, 0, 16, 1, '#867d92');
    }),
    // wooden floor
    'F': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c'); R(g, 0, 0, 16, 1, '#b07f49');
      for (let y = 0; y < 16; y += 4) R(g, 0, y, 16, 1, '#7a5230');
      R(g, 5, 1, 1, 3, '#7a5230'); R(g, 12, 5, 1, 3, '#7a5230'); R(g, 3, 9, 1, 3, '#7a5230'); R(g, 10, 13, 1, 3, '#7a5230');
    }),
    // bookshelf
    'L': bake(g => {
      R(g, 0, 0, 16, 16, '#5c3a1e'); R(g, 0, 0, 16, 1, '#7a5028');
      const spines = ['#c0392b', '#2e86c1', '#27ae60', '#d4ac0d', '#8e44ad', '#e67e22', '#ecf0f1'];
      for (let row = 0; row < 3; row++) {
        const y = 2 + row * 5;
        R(g, 1, y + 4, 14, 1, '#3a2416');
        let x = 1;
        let i = row * 3;
        while (x < 15) {
          const w = 1 + ((i * 7 + row) % 3);
          const h = 3 + ((i + row) % 2);
          R(g, x, y + 4 - h, Math.min(w, 15 - x), h, spines[i % spines.length]);
          x += w + (i % 2);
          i++;
        }
      }
    }),
    // counter
    'C': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      R(g, 0, 4, 16, 12, '#5c3a1e'); R(g, 0, 4, 16, 1, '#3a2416');
      R(g, 0, 2, 16, 3, '#c9a06a'); R(g, 0, 2, 16, 1, '#e0bb80');
      for (let x = 2; x < 16; x += 5) R(g, x, 8, 2, 6, '#4a2e17');
    }),
    // reading desk with a candle
    'd': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      for (let y = 0; y < 16; y += 4) R(g, 0, y, 16, 1, '#7a5230');
      R(g, 2, 6, 12, 6, '#7a5028'); R(g, 2, 6, 12, 1, '#a87a48');
      R(g, 3, 12, 2, 3, '#5c3a1e'); R(g, 11, 12, 2, 3, '#5c3a1e');
      R(g, 4, 8, 5, 3, '#f0e6c8'); R(g, 11, 4, 1, 3, '#f4f4ff'); R(g, 11, 3, 1, 1, '#f2b03a');
    }),
    // exit mat
    'e': bake(g => {
      R(g, 0, 0, 16, 16, '#9a6b3c');
      R(g, 1, 2, 14, 12, '#8a3a3a'); R(g, 2, 3, 12, 10, '#a64a4a'); R(g, 3, 4, 10, 8, '#8a3a3a');
      R(g, 7, 6, 2, 5, '#e0bb80'); R(g, 5, 9, 6, 1, '#e0bb80'); R(g, 6, 10, 4, 1, '#e0bb80');
    }),
    // server rack (the inference farm, animated LEDs)
    'c': bake((g, f) => {
      R(g, 0, 0, 16, 16, '#5f6773'); R(g, 0, 0, 16, 2, '#727b88');
      R(g, 2, 3, 12, 11, '#22262c'); R(g, 3, 4, 10, 9, '#161a1f');
      const on = [[1, 0, 1, 0], [1, 1, 0, 0], [0, 1, 1, 0], [1, 0, 0, 1]][f];
      for (let i = 0; i < 4; i++) {
        R(g, 4, 5 + i * 2, 2, 1, on[i] ? '#4fe08a' : '#1f5a3a');
        R(g, 8, 5 + i * 2, 4, 1, on[(i + f) % 4] ? '#4fb8e0' : '#1f4a5a');
      }
      R(g, 0, 14, 16, 2, '#3e444c');
    }, 4),
  };
  return cache;
}
