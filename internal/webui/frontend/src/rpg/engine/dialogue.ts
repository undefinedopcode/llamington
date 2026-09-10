// A dialogue box whose text may still be arriving. Pages are recomputed on
// every append; because wrapping is per paragraph, only the tail can change,
// so the page the reader is on stays stable.

import { wrap, paginate, MAXCOLS, LINES_PER_PAGE } from './font';

export const CHARS_PER_SEC = 52;

export class Dialogue {
  text = '';
  pages: string[][] = [[]];
  page = 0;
  chars = 0;
  /** stream has ended; the last page closes the box */
  finalized: boolean;
  /** a longer/richer version exists (markdown scroll) */
  hasScroll = false;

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

  finalize(hasScroll = false): void {
    this.finalized = true;
    this.hasScroll = hasScroll;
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

  /** Advance the typewriter; returns true on ticks that should blip. */
  tick(dt: number): boolean {
    const total = this.total();
    if (this.chars >= total) { this.chars = total; return false; }
    const before = Math.floor(this.chars);
    this.chars = Math.min(total, this.chars + dt * CHARS_PER_SEC);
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
