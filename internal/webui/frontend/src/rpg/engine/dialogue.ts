// A dialogue box whose text may still be arriving. Pages are recomputed on
// every append; because wrapping is per paragraph, only the tail can change,
// so the page the reader is on stays stable.

import { wrap, paginate, MAXCOLS, LINES_PER_PAGE } from './font';

export const CHARS_PER_SEC = 52;
/** holding the act key speeds the typewriter up by this much */
export const HOLD_BOOST = 8;

export type TextSpeed = 'normal' | 'fast' | 'instant';
const SPEEDS: TextSpeed[] = ['normal', 'fast', 'instant'];
const RATE: Record<TextSpeed, number> = { normal: CHARS_PER_SEC, fast: CHARS_PER_SEC * 3, instant: Infinity };
const SPEED_KEY = 'rpg.textSpeed';

function initialSpeed(): TextSpeed {
  try {
    const v = localStorage.getItem(SPEED_KEY);
    if (v && (SPEEDS as string[]).includes(v)) return v as TextSpeed;
  } catch { /* storage unavailable */ }
  try {
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return 'instant';
  } catch { /* no matchMedia (tests) */ }
  return 'normal';
}

let speed: TextSpeed | null = null;
export function textSpeed(): TextSpeed { return (speed ??= initialSpeed()); }
export function setTextSpeed(s: TextSpeed): void {
  speed = s;
  try { localStorage.setItem(SPEED_KEY, s); } catch { /* storage unavailable */ }
}
/** Step to the next speed and remember it; returns the new one. */
export function cycleTextSpeed(): TextSpeed {
  const next = SPEEDS[(SPEEDS.indexOf(textSpeed()) + 1) % SPEEDS.length];
  setTextSpeed(next);
  return next;
}

export class Dialogue {
  text = '';
  pages: string[][] = [[]];
  page = 0;
  chars = 0;
  /** stream has ended; the last page closes the box */
  finalized: boolean;
  /** markdown of a longer/richer version (the scroll), if there is one */
  scroll: string | null = null;

  constructor(public name: string, text = '', finalized = true) {
    this.finalized = finalized;
    if (text) this.append(text);
  }

  append(t: string): void {
    this.text += t;
    this.pages = paginate(wrap(this.text, MAXCOLS), LINES_PER_PAGE);
    if (this.page >= this.pages.length) this.page = this.pages.length - 1;
  }

  /** Replace the whole text (streams are re-rendered from markdown each chunk). */
  replace(t: string): void {
    this.text = '';
    this.append(t);
  }

  finalize(scroll: string | null = null): void {
    this.finalized = true;
    this.scroll = scroll;
    if (!this.text.trim()) {
      this.text = '';
      this.append('...');
    }
  }

  current(): string[] { return this.pages[this.page]; }
  total(): number { return this.current().join('\n').length; }
  isLast(): boolean { return this.page >= this.pages.length - 1; }
  /** typewriter has caught up with everything on this page */
  done(): boolean { return this.chars >= this.total(); }
  /** on the last page, caught up, and still waiting for more text */
  waiting(): boolean { return this.isLast() && this.done() && !this.finalized; }
  /** the reader can move on: a next page exists, or the stream is finished */
  canAdvance(): boolean { return this.done() && (!this.isLast() || this.finalized); }

  /**
   * Advance the typewriter at the current text speed (times HOLD_BOOST while
   * `boost`); returns true on ticks that should blip.
   */
  tick(dt: number, boost = false): boolean {
    const total = this.total();
    if (this.chars >= total) { this.chars = total; return false; }
    const before = Math.floor(this.chars);
    const rate = RATE[textSpeed()] * (boost ? HOLD_BOOST : 1);
    this.chars = Math.min(total, this.chars + dt * rate);
    if (this.chars >= total) return false;
    return Math.floor(this.chars) !== before && Math.floor(this.chars) % 3 === 0;
  }

  /** Act key: snap, next page, or close. */
  advance(): 'snap' | 'next' | 'close' | 'wait' {
    if (!this.done()) { this.chars = this.total(); return 'snap'; }
    if (!this.isLast()) { this.page++; this.chars = 0; return 'next'; }
    if (this.finalized) return 'close';
    return 'wait';
  }
}
