// Square-wave blips. Audio is a luxury: every failure is swallowed.

let audio: AudioContext | null = null;
let muted = false;

export function isMuted(): boolean { return muted; }
export function toggleMute(): boolean { muted = !muted; return muted; }

export function blip(freq = 720, dur = 0.035, vol = 0.035): void {
  if (muted) return;
  try {
    if (!audio) audio = new AudioContext();
    const o = audio.createOscillator(), g = audio.createGain();
    o.type = 'square'; o.frequency.value = freq;
    g.gain.value = vol;
    g.gain.exponentialRampToValueAtTime(0.0001, audio.currentTime + dur);
    o.connect(g); g.connect(audio.destination);
    o.start(); o.stop(audio.currentTime + dur);
  } catch { /* audio is a luxury */ }
}
