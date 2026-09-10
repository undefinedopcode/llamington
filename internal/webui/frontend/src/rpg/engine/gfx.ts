// Low-level canvas helpers shared by the RPG engine. Ported from
// frontier-fantasy: everything is drawn with fillRect into small offscreen
// canvases that are baked once and blitted per frame.

export const W = 256;
export const H = 224;
export const TS = 16;

export type Ctx = CanvasRenderingContext2D;

export function makeCanvas(w: number, h: number): [HTMLCanvasElement, Ctx] {
  const c = document.createElement('canvas');
  c.width = w;
  c.height = h;
  const g = c.getContext('2d')!;
  g.imageSmoothingEnabled = false;
  return [c, g];
}

/** Bake `frames` 16x16 canvases by calling fn(g, frameIndex) on each. */
export function bake(fn: (g: Ctx, f: number) => void, frames = 1): HTMLCanvasElement[] {
  const out: HTMLCanvasElement[] = [];
  for (let f = 0; f < frames; f++) {
    const [c, g] = makeCanvas(TS, TS);
    fn(g, f);
    out.push(c);
  }
  return out;
}

export const R = (g: Ctx, x: number, y: number, w: number, h: number, col: string): void => {
  g.fillStyle = col;
  g.fillRect(x, y, w, h);
};

/** Deterministic 2D hash in [0,1) used to sprinkle decoration tiles. */
export function hash(x: number, y: number): number {
  let h = (Math.imul(x, 374761393) + Math.imul(y, 668265263)) | 0;
  h = Math.imul(h ^ (h >>> 13), 1274126177);
  return ((h ^ (h >>> 16)) >>> 0) / 4294967296;
}

/** Stable string hash used to pick palettes for generated NPCs. */
export function strHash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) {
    h ^= s.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  return h >>> 0;
}
