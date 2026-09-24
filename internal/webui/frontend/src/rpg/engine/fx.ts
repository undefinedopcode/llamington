// Particles and floating labels: the visible side of tool calls. Sparks fly
// off the anvil while Llamington edits, pages flutter at the library door,
// and a finished call rises over his head as a word. Everything lives in
// world pixels on one map and fades on its own; nothing here is interactive.

import { txt, textW } from './font';
import type { Ctx } from './gfx';

export type FxKind = 'sparks' | 'pages' | 'bits' | 'drops' | 'motes' | 'smoke' | 'puff' | 'glint';

interface Particle {
  map: string;
  x: number;
  y: number;
  vx: number;
  vy: number;
  /** downward acceleration, px/s² (negative drifts up) */
  g: number;
  life: number;
  max: number;
  color: string;
  w: number;
  h: number;
  /** drawn additively, so it glows after dark */
  glow: boolean;
  /** side-to-side flutter amplitude, px/s */
  sway: number;
  /** grows by this many px over its life (smoke) */
  grow: number;
}

interface Floater {
  map: string;
  x: number;
  y: number;
  text: string;
  color: string;
  t: number;
}

const FLOAT_TIME = 1.6;
const MAX_PARTICLES = 400;

const rnd = (a: number, b: number): number => a + Math.random() * (b - a);
const pick = <T>(xs: T[]): T => xs[Math.floor(Math.random() * xs.length)];

type Spec = Omit<Particle, 'map' | 'x' | 'y' | 'max'>;

/** One burst of a kind: the particles to add, relative to the emit point. */
function burst(kind: FxKind): (Spec & { dx: number; dy: number })[] {
  const out: (Spec & { dx: number; dy: number })[] = [];
  const add = (n: number, f: () => Spec & { dx?: number; dy?: number }): void => {
    for (let i = 0; i < n; i++) { const p = f(); out.push({ dx: 0, dy: 0, ...p }); }
  };
  const base = { glow: false, sway: 0, grow: 0, w: 1, h: 1 };
  switch (kind) {
    case 'sparks':
      add(8, () => ({ ...base, vx: rnd(-45, 45), vy: rnd(-70, -25), g: 170, life: rnd(0.35, 0.7), color: pick(['#ffe06a', '#ffb040', '#fff2c0']), glow: true, dy: -3, w: Math.random() < 0.25 ? 2 : 1 }));
      break;
    case 'pages':
      add(2, () => ({ ...base, vx: rnd(-14, 14), vy: rnd(-26, -16), g: -4, life: rnd(1.0, 1.4), color: pick(['#f4f0e0', '#e8dcc0']), w: 3, h: 2, sway: 18, dx: rnd(-5, 5), dy: rnd(-4, 2) }));
      break;
    case 'bits':
      add(2, () => ({ ...base, vx: rnd(-4, 4), vy: rnd(-34, -22), g: 0, life: rnd(0.7, 1.0), color: pick(['#4fe08a', '#4fb8e0']), glow: true, dx: rnd(-6, 6) }));
      break;
    case 'drops':
      add(3, () => ({ ...base, vx: rnd(-18, 18), vy: rnd(-60, -35), g: 160, life: rnd(0.4, 0.6), color: pick(['#7fb0e6', '#b8d8ff']) }));
      break;
    case 'motes':
      add(2, () => ({ ...base, vx: rnd(-6, 6), vy: rnd(-18, -10), g: 0, life: rnd(0.8, 1.2), color: pick(['#e8d8ff', '#fff6c0']), glow: true, dx: rnd(-6, 6) }));
      break;
    case 'smoke':
      add(1, () => ({ ...base, vx: rnd(2, 7), vy: rnd(-16, -10), g: 0, life: rnd(1.6, 2.2), color: pick(['#8a8a99', '#9a9aa8']), w: 2, h: 2, grow: 3, sway: 4 }));
      break;
    case 'puff':
      add(8, () => {
        const a = rnd(0, Math.PI * 2), s = rnd(10, 26);
        return { ...base, vx: Math.cos(a) * s, vy: Math.sin(a) * s - 8, g: -10, life: rnd(0.5, 0.8), color: pick(['#6a6a78', '#8a8a99', '#e0566f']), w: 2, h: 2, grow: 2 };
      });
      break;
    case 'glint':
      add(6, () => {
        const a = rnd(0, Math.PI * 2), s = rnd(25, 45);
        return { ...base, vx: Math.cos(a) * s, vy: Math.sin(a) * s, g: 0, life: rnd(0.3, 0.5), color: pick(['#fff6c0', '#ffe06a', '#ffffff']), glow: true };
      });
      break;
  }
  return out;
}

export class Fx {
  private parts: Particle[] = [];
  private floats: Floater[] = [];

  /** One burst of `kind` centred on world pixel (x, y) of `map`. */
  emit(map: string, kind: FxKind, x: number, y: number): void {
    for (const s of burst(kind)) {
      if (this.parts.length >= MAX_PARTICLES) this.parts.shift();
      this.parts.push({ ...s, map, x: x + s.dx, y: y + s.dy, max: s.life });
    }
  }

  /** A word that rises from (x, y) and fades. */
  float(map: string, text: string, x: number, y: number, color: string): void {
    this.floats.push({ map, text, x, y, color, t: 0 });
  }

  update(dt: number): void {
    for (const p of this.parts) {
      p.life -= dt;
      p.vy += p.g * dt;
      p.x += p.vx * dt + (p.sway ? Math.sin(p.life * 9) * p.sway * dt : 0);
      p.y += p.vy * dt;
    }
    this.parts = this.parts.filter(p => p.life > 0);
    for (const f of this.floats) f.t += dt;
    this.floats = this.floats.filter(f => f.t < FLOAT_TIME);
  }

  /** Particles (additive ones glowing through the night tint) then labels. */
  draw(ctx: Ctx, map: string, camX: number, camY: number): void {
    for (const p of this.parts) {
      if (p.map !== map) continue;
      const k = Math.max(0, p.life / p.max);
      const grow = p.grow * (1 - k);
      ctx.globalAlpha = Math.min(1, k * 1.5);
      if (p.glow) ctx.globalCompositeOperation = 'lighter';
      ctx.fillStyle = p.color;
      ctx.fillRect(Math.round(p.x - camX - grow / 2), Math.round(p.y - camY - grow / 2), p.w + grow, p.h + grow);
      ctx.globalCompositeOperation = 'source-over';
    }
    ctx.globalAlpha = 1;
    for (const f of this.floats) {
      if (f.map !== map) continue;
      const rise = Math.min(1, f.t / 0.6);
      const a = f.t > FLOAT_TIME - 0.4 ? (FLOAT_TIME - f.t) / 0.4 : 1;
      const x = Math.round(f.x - camX - textW(f.text) / 2), y = Math.round(f.y - camY - 12 * rise);
      ctx.globalAlpha = Math.max(0, a);
      // a dark outline keeps the word legible on grass, road and roof alike
      for (const [ox, oy] of [[-1, 0], [1, 0], [0, -1], [0, 1]]) txt(ctx, f.text, x + ox, y + oy, '#0a0a14', false);
      txt(ctx, f.text, x, y, f.color, false);
    }
    ctx.globalAlpha = 1;
  }

  /** live counts, for tests and the console */
  stats(): { particles: number; floats: number } {
    return { particles: this.parts.length, floats: this.floats.length };
  }
}
