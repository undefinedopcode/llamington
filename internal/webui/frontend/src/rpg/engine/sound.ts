// Square-wave blips and the shared audio context. Audio is a luxury: every
// failure is swallowed.
//
// M cycles three modes: music and effects, effects only, and silence. The
// choice is remembered per browser.

export type SoundMode = 'all' | 'sfx' | 'off';
const MODES: SoundMode[] = ['all', 'sfx', 'off'];
const MODE_KEY = 'rpg.sound';

let audio: AudioContext | null = null;
let mode: SoundMode | null = null;

function initialMode(): SoundMode {
  try {
    const v = localStorage.getItem(MODE_KEY);
    if (v && (MODES as string[]).includes(v)) return v as SoundMode;
  } catch { /* storage unavailable */ }
  return 'all';
}

export function soundMode(): SoundMode { return (mode ??= initialMode()); }
/** effects are silenced */
export function isMuted(): boolean { return soundMode() === 'off'; }
/** the music plays */
export function musicOn(): boolean { return soundMode() === 'all'; }

/** Step to the next mode and remember it; returns the new one. */
export function cycleSound(): SoundMode {
  mode = MODES[(MODES.indexOf(soundMode()) + 1) % MODES.length];
  try { localStorage.setItem(MODE_KEY, mode); } catch { /* storage unavailable */ }
  return mode;
}

/**
 * The shared context, created on first use. One made before any gesture
 * (the opening banner's chime) starts suspended; once the page has been
 * pressed, resuming it succeeds, so every use tries.
 */
export function audioCtx(): AudioContext | null {
  try {
    if (!audio) audio = new AudioContext();
    if (audio.state === 'suspended') audio.resume().catch(() => {});
    return audio;
  } catch {
    return null;
  }
}

export function blip(freq = 720, dur = 0.035, vol = 0.035): void {
  if (isMuted()) return;
  const a = audioCtx();
  if (!a) return;
  try {
    const o = a.createOscillator(), g = a.createGain();
    o.type = 'square'; o.frequency.value = freq;
    g.gain.value = vol;
    g.gain.exponentialRampToValueAtTime(0.0001, a.currentTime + dur);
    o.connect(g); g.connect(a.destination);
    o.start(); o.stop(a.currentTime + dur);
  } catch { /* audio is a luxury */ }
}
