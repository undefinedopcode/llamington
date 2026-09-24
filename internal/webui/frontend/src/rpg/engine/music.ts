// A tiny chiptune sequencer: a lead voice and a bass over eight-bar loops,
// scheduled a little ahead on the shared audio context. A soft hi-hat joins
// while Llamington is working. The themes are data; compile() turns them
// into timed notes and is pure, so the tests can check every bar adds up.

import { audioCtx, musicOn } from './sound';

export type ThemeId = 'day' | 'night' | 'interior';

interface Theme {
  bpm: number;
  lead: OscillatorType;
  /** eight eighth-note tokens per bar: a note (C5, F#4), '-' holds, '.' rests */
  melody: string[];
  /** four quarter-note tokens per bar, same alphabet */
  bass: string[];
}

export const THEMES: Record<ThemeId, Theme> = {
  // C major, I-vi-IV-V: a bright square-wave town
  day: {
    bpm: 112,
    lead: 'square',
    melody: [
      'E5 - G5 - C6 - B5 A5', 'A5 - E5 - C5 - E5 -', 'F5 - A5 - C6 - A5 G5', 'G5 - - - D5 - B4 -',
      'E5 - G5 - C6 - D6 E6', 'C6 - A5 - E5 - A5 -', 'F5 - A5 - G5 - F5 E5', 'D5 - G4 - C5 - - -',
    ],
    bass: [
      'C3 C3 G2 C3', 'A2 A2 E2 A2', 'F2 F2 C3 F2', 'G2 G2 D3 G2',
      'C3 C3 G2 C3', 'A2 A2 E2 A2', 'F2 F2 G2 G2', 'G2 G2 C3 -',
    ],
  },
  // A minor, slower, a triangle lead under the stars
  night: {
    bpm: 76,
    lead: 'triangle',
    melody: [
      'A4 - C5 - E5 - - -', 'F4 - A4 - C5 - - -', 'E4 - G4 - C5 - B4 -', 'D5 - - - B4 - - -',
      'A4 - E5 - A5 - G5 -', 'F5 - E5 - C5 - A4 -', 'D5 - F5 - E5 - D5 -', 'B4 - - - E4 - - -',
    ],
    bass: [
      'A2 - E2 -', 'F2 - C3 -', 'C3 - G2 -', 'G2 - D3 -',
      'A2 - E2 -', 'F2 - C3 -', 'D3 - A2 -', 'E2 - - -',
    ],
  },
  // G major, warm and close, for the library, guild and inn
  interior: {
    bpm: 96,
    lead: 'triangle',
    melody: [
      'B4 - D5 - G5 - D5 -', 'E5 - G5 - B5 - G5 -', 'C5 - E5 - G5 - E5 D5', 'F#5 - - - A5 - - -',
      'G5 - B5 - D6 - B5 -', 'B5 - G5 - E5 - G5 -', 'E5 - D5 - C5 - B4 -', 'A4 - D5 - G4 - - -',
    ],
    bass: [
      'G2 D3 G2 D3', 'E2 B2 E2 B2', 'C3 G2 C3 G2', 'D3 A2 D3 A2',
      'G2 D3 G2 D3', 'E2 B2 E2 B2', 'C3 G2 D3 A2', 'D3 - G2 -',
    ],
  },
};

const SEMI: Record<string, number> = { C: 0, D: 2, E: 4, F: 5, G: 7, A: 9, B: 11 };

/** 'A4' -> 440, 'F#5' -> 739.99; null for anything else. */
export function noteFreq(tok: string): number | null {
  const m = /^([A-G])(#|b)?(\d)$/.exec(tok);
  if (!m) return null;
  const midi = 12 * (Number(m[3]) + 1) + SEMI[m[1]] + (m[2] === '#' ? 1 : m[2] === 'b' ? -1 : 0);
  return 440 * Math.pow(2, (midi - 69) / 12);
}

export interface Note {
  voice: 'lead' | 'bass';
  /** start, in eighth-note steps from the top of the loop */
  step: number;
  /** length in steps */
  len: number;
  freq: number;
}

/** A theme as timed notes over a loop of `steps` eighths. Throws on a malformed bar. */
export function compile(t: Theme): { steps: number; notes: Note[] } {
  const notes: Note[] = [];
  const lay = (voice: Note['voice'], bars: string[], per: number, stride: number): number => {
    const toks: string[] = [];
    bars.forEach((bar, i) => {
      const b = bar.trim().split(/\s+/);
      if (b.length !== per) throw new Error(`${voice} bar ${i + 1} has ${b.length} tokens, want ${per}`);
      toks.push(...b);
    });
    toks.forEach((tok, i) => {
      if (tok === '-' || tok === '.') return;
      const freq = noteFreq(tok);
      if (freq === null) throw new Error(`${voice} token ${i}: "${tok}" is not a note`);
      let n = 1;
      while (toks[i + n] === '-') n++;
      notes.push({ voice, step: i * stride, len: n * stride, freq });
    });
    return toks.length * stride;
  };
  const a = lay('lead', t.melody, 8, 1);
  const b = lay('bass', t.bass, 4, 2);
  if (a !== b) throw new Error(`melody runs ${a} steps but bass runs ${b}`);
  return { steps: a, notes };
}

const LOOKAHEAD = 0.12;
const VOLUME = 0.32;

class Music {
  private theme: ThemeId | null = null;
  private loop: { steps: number; byStep: Note[][] } | null = null;
  private stepDur = 0.25;
  private lead: OscillatorType = 'square';
  private step = 0;
  private next = 0;
  private timer: ReturnType<typeof setInterval> | null = null;
  private master: GainNode | null = null;
  private noise: AudioBuffer | null = null;
  private busy = false;

  get started(): boolean { return this.timer !== null; }

  /** Begin playing (call from a user gesture). Safe to call repeatedly. */
  start(): void {
    if (this.timer) return;
    const a = audioCtx();
    if (!a) return;
    try {
      this.master = a.createGain();
      this.master.gain.value = 0;
      this.master.connect(a.destination);
      this.next = a.currentTime + 0.1;
      this.timer = setInterval(() => this.tick(), 25);
    } catch { /* audio is a luxury */ }
  }

  stop(): void {
    if (this.timer) clearInterval(this.timer);
    this.timer = null;
    try { this.master?.disconnect(); } catch { /* already gone */ }
    this.master = null;
  }

  setTheme(id: ThemeId): void {
    if (id === this.theme) return;
    this.theme = id;
    const t = THEMES[id];
    const c = compile(t);
    const byStep: Note[][] = Array.from({ length: c.steps }, () => []);
    for (const n of c.notes) byStep[n.step].push(n);
    this.loop = { steps: c.steps, byStep };
    this.stepDur = 60 / t.bpm / 2;
    this.lead = t.lead;
    this.step = 0;
  }

  /** a quiet hi-hat on the off-beats while the agent works */
  setBusy(b: boolean): void { this.busy = b; }

  private tick(): void {
    const a = audioCtx(), m = this.master;
    if (!a || !m || !this.loop) return;
    const now = a.currentTime;
    const audible = musicOn() && !(typeof document !== 'undefined' && document.hidden);
    const target = audible ? VOLUME : 0;
    if (Math.abs(m.gain.value - target) > 0.001) m.gain.setTargetAtTime(target, now, 0.15);
    // Throttled background timers fall behind: skip what was missed.
    if (this.next < now - 0.2) this.next = now + 0.05;
    if (!audible) { this.next = Math.max(this.next, now + 0.05); return; }
    while (this.next < now + LOOKAHEAD) {
      for (const n of this.loop.byStep[this.step]) this.play(n, this.next);
      if (this.busy && this.step % 2 === 1) this.hat(this.next);
      this.next += this.stepDur;
      this.step = (this.step + 1) % this.loop.steps;
    }
  }

  private play(n: Note, at: number): void {
    const a = audioCtx()!, dur = n.len * this.stepDur;
    try {
      const o = a.createOscillator(), g = a.createGain();
      o.type = n.voice === 'lead' ? this.lead : 'triangle';
      o.frequency.value = n.freq;
      const peak = n.voice === 'lead' ? (this.lead === 'square' ? 0.05 : 0.11) : 0.16;
      g.gain.setValueAtTime(0.0001, at);
      g.gain.linearRampToValueAtTime(peak, at + 0.01);
      g.gain.setTargetAtTime(peak * 0.6, at + 0.02, 0.08);
      g.gain.setTargetAtTime(0.0001, at + dur * 0.85, 0.03);
      o.connect(g); g.connect(this.master!);
      o.start(at); o.stop(at + dur + 0.1);
    } catch { /* audio is a luxury */ }
  }

  private hat(at: number): void {
    const a = audioCtx()!;
    try {
      if (!this.noise) {
        this.noise = a.createBuffer(1, Math.floor(a.sampleRate * 0.05), a.sampleRate);
        const d = this.noise.getChannelData(0);
        for (let i = 0; i < d.length; i++) d[i] = Math.random() * 2 - 1;
      }
      const s = a.createBufferSource(), f = a.createBiquadFilter(), g = a.createGain();
      s.buffer = this.noise;
      f.type = 'highpass'; f.frequency.value = 7000;
      g.gain.setValueAtTime(0.05, at);
      g.gain.exponentialRampToValueAtTime(0.0001, at + 0.04);
      s.connect(f); f.connect(g); g.connect(this.master!);
      s.start(at); s.stop(at + 0.05);
    } catch { /* audio is a luxury */ }
  }
}

export const music = new Music();
