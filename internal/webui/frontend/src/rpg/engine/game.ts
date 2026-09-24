// The game core: one canvas, a scene stack over the world, the player, NPCs
// (fixed ones from the town plus dynamic ones pushed in by the shell), HUD,
// and the dialogue/choice/menu scenes. The engine never touches the
// WebSocket; the shell drives it through the public methods and listens to
// GameEvents.

import { W, H, TS, hash, type Ctx } from './gfx';
import { txt, drawText, textW, panel, wrap, LH } from './font';
import { tiles } from './tiles';
import { sprite, type Dir } from './actors';
import { Input } from './input';
import { blip, isMuted, cycleSound } from './sound';
import { music, type ThemeId } from './music';
import { Dialogue, cycleTextSpeed } from './dialogue';
import { Fx, type FxKind } from './fx';
import { portrait } from './portraits';
import { windowsNear, type TownMap, type Warp } from '../town';

export type Bubble = 'work' | 'done' | 'cast' | null;

export interface Pt { x: number; y: number }

export interface NpcDesc {
  id: string;
  /** map the NPC lives on (default: the starting map) */
  map?: string;
  name: string;
  sprite: string;
  /** home tile; a new NPC walks here from `spawn` if given */
  x: number;
  y: number;
  dir?: Dir;
  bubble?: Bubble;
  /** glyph drawn in a 'cast' bubble */
  glyph?: string;
  /** where a new NPC appears (and where it walks back to when removed) */
  spawn?: Pt;
  /** when the bubble turns from 'work' to 'done', walk here, pause, then go home */
  deliverTo?: Pt;
}

export interface ChoiceOption {
  label: string;
  description?: string;
}

export interface Hud {
  model: string;
  tokens: number;
  maxTokens: number;
  label: string;
  connected: boolean;
  pending: boolean;
}

export interface BookTurn {
  name: string;
  text: string;
}

export interface PlanView {
  title: string;
  steps: { title: string; status: string }[];
}

export interface GameEvents {
  /** the player pressed act while facing an NPC */
  onTalk(id: string): void;
  /** the player pressed act while facing a point of interest */
  onUse(id: string): void;
  /** the player pressed the log key */
  onLog(): void;
  /** the player asked for the full scroll of the dialogue on screen */
  onScroll(title: string, md: string): void;
}

interface Scene {
  kind: 'dialogue' | 'choice' | 'menu' | 'book' | 'fade';
  update(dt: number): void;
  draw(ctx: Ctx): void;
}

const DV: Record<Dir, [number, number]> = { up: [0, -1], down: [0, 1], left: [-1, 0], right: [1, 0] };
const OPPOSITE: Record<Dir, Dir> = { up: 'down', down: 'up', left: 'right', right: 'left' };
const MOVE_TIME = 0.17;
/** seconds between work bursts, by kind */
const WORK_RATE: Partial<Record<FxKind, number>> = { sparks: 0.28, pages: 0.35, bits: 0.2, drops: 0.45, motes: 0.3 };
const rnd = (a: number, b: number): number => a + Math.random() * (b - a);
/** a finished tool call is shown only after the guide has worked this long... */
const MIN_WORK = 1.1;
/** ...or after this long waiting for him to get there */
const MAX_FINISH_WAIT = 8;
const NPC_MOVE_TIME = 0.14;
const BOX = { x: 8, y: 142, w: 240, h: 74 };

interface Actor {
  id: string;
  map: string;
  name: string;
  sprite: string;
  /** logical tile: the one being stood on or stepped into */
  x: number;
  y: number;
  px: number;
  py: number;
  dir: Dir;
  frame: number;
  step: number;
  moving: boolean;
  t: number;
  fx: number;
  fy: number;
  path: Pt[];
  /** what to do on arrival at the end of the path */
  then: 'stay' | 'home' | 'despawn';
  dwell: number;
  home: Pt;
  exit?: Pt;
  /** turn this way on arriving (an errand spot faces its work) */
  face?: Dir;
  bubble: Bubble;
  glyph?: string;
}

function newActor(base: { id: string; name: string; sprite: string; dir?: Dir; bubble?: Bubble; glyph?: string }, map: string, at: Pt, home: Pt): Actor {
  return {
    id: base.id, map, name: base.name, sprite: base.sprite,
    x: at.x, y: at.y, px: at.x * TS, py: at.y * TS, dir: base.dir ?? 'down', frame: 0, step: 0,
    moving: false, t: 0, fx: at.x, fy: at.y, path: [], then: 'stay', dwell: 0,
    home, bubble: base.bubble ?? null, glyph: base.glyph,
  };
}

export class Game {
  private ctx: Ctx;
  private input = new Input();
  private scenes: Scene[] = [];
  private raf = 0;
  private last = 0;
  private animT = 0;
  private blinkT = 0;
  private banner: { text: string; t: number } | null = null;

  private player = { x: 0, y: 0, px: 0, py: 0, dir: 'down' as Dir, moving: false, t: 0, frame: 0, step: 0 };
  private map: TownMap;
  private fixed = new Map<string, Actor[]>();
  private dynamic: Actor[] = [];
  private warden: { x: number; y: number } | null = null;
  private guideBubble: Bubble = null;
  private guideGlyph = '';
  private fx = new Fx();
  /** speaker name -> sprite key whose portrait shows beside their words */
  private faces = new Map<string, string>([['GATE WARDEN', 'warden'], ['YOU', 'player'], ['TOWN CRIER', 'crier']]);
  /** what the guide is doing with his hands right now, or null */
  private guideWork: FxKind | null = null;
  private workT = 0;
  private smokeT = 0;
  /** seconds the guide has stood at the current work */
  private workedFor = 0;
  /** a finished tool call waiting for the guide to be seen doing it */
  private finish: { ok: boolean; label: string; wait: number } | null = null;

  private hud: Hud = { model: '', tokens: 0, maxTokens: 0, label: '', connected: false, pending: false };
  private hourOverride: number | null = null;
  private litHouses = new Set<number>();
  private plan: PlanView | null = null;
  /** the reply currently streaming (or last streamed); survives stepping away */
  private stream: Dialogue | null = null;

  constructor(
    private canvas: HTMLCanvasElement,
    private host: HTMLElement,
    private maps: Record<string, TownMap>,
    startMap: string,
    private events: GameEvents,
  ) {
    this.ctx = canvas.getContext('2d')!;
    this.ctx.imageSmoothingEnabled = false;
    for (const m of Object.values(maps)) {
      this.fixed.set(m.id, m.npcs.map(n => newActor(n, m.id, n, n)));
      for (const n of m.npcs) this.faces.set(n.name, n.sprite);
    }
    this.map = maps[startMap];
    const sp = this.map.spawn;
    this.player.x = sp.x; this.player.y = sp.y; this.player.dir = sp.dir;
    this.player.px = sp.x * TS; this.player.py = sp.y * TS;
  }

  get mapId(): string { return this.map.id; }

  /** Jump to another map at a position, no transition. */
  loadMap(id: string, x: number, y: number, dir: Dir): void {
    const m = this.maps[id];
    if (!m) return;
    this.map = m;
    const p = this.player;
    p.x = x; p.y = y; p.px = x * TS; p.py = y * TS; p.dir = dir; p.moving = false; p.t = 0;
    this.showBanner(m.name);
  }

  /** Fade out, switch map, fade in. */
  warp(w: Warp): void {
    if (this.scenes.some(s => s.kind === 'fade')) return;
    blip(300, 0.08, 0.03);
    this.push(new FadeScene(this, () => this.loadMap(w.to, w.x, w.y, w.dir)));
  }

  // ---- lifecycle ----

  start(): void {
    this.input.attach(this.canvas, () => this.scenes.length === 0);
    this.fit();
    window.addEventListener('resize', this.fit);
    this.last = performance.now();
    this.raf = requestAnimationFrame(this.frame);
    this.showBanner(this.map.name);
    // Reachable from the console for poking at state: window.__rpg.
    (window as unknown as { __rpg?: Game }).__rpg = this;
  }

  stop(): void {
    cancelAnimationFrame(this.raf);
    music.stop();
    window.removeEventListener('resize', this.fit);
    this.input.detach();
  }

  private fit = (): void => {
    const r = this.host.getBoundingClientRect();
    const s = Math.max(1, Math.min(Math.floor(r.width / W), Math.floor(r.height / H)));
    this.canvas.style.width = `${W * s}px`;
    this.canvas.style.height = `${H * s}px`;
    this.host.style.setProperty('--rpg-scale', String(s));
  };

  /** frames rendered since start; a cheap health signal for diagnostics */
  frameCount = 0;
  playerPos(): { x: number; y: number; moving: boolean; dir: Dir } {
    const p = this.player;
    return { x: p.x, y: p.y, moving: p.moving, dir: p.dir };
  }

  private frame = (now: number): void => {
    const dt = Math.min(0.05, (now - this.last) / 1000);
    this.last = now;
    this.frameCount++;
    // Browsers only allow sound after a gesture: the first press starts the music.
    if (!music.started && this.input.pressed.size > 0) music.start();
    music.setTheme(this.theme());
    music.setBusy(this.hud.pending);
    if (this.input.pressed.has('mute')) {
      const m = cycleSound();
      this.showBanner(m === 'all' ? 'SOUND: MUSIC + EFFECTS' : m === 'sfx' ? 'SOUND: EFFECTS ONLY' : 'SOUND: OFF');
    }
    if (this.input.pressed.has('log')) {
      // L unrolls the scroll of the box on screen if it has one, else the transcript.
      const top = this.scenes[this.scenes.length - 1];
      if (top instanceof DialogueScene && top.dlg.scroll) this.events.onScroll(top.dlg.name, top.dlg.scroll);
      else this.events.onLog();
      this.input.pressed.delete('log');
    }
    if (this.input.pressed.has('speed')) {
      this.showBanner(`TEXT SPEED: ${cycleTextSpeed().toUpperCase()}`);
      this.input.pressed.delete('speed');
    }
    this.update(dt);
    this.draw();
    this.input.endFrame();
    this.raf = requestAnimationFrame(this.frame);
  };

  // ---- shell-facing API ----

  /** true when the player cannot walk (a box is open) */
  busy(): boolean { return this.scenes.length > 0; }

  /**
   * Reconcile the dynamic NPCs with the shell's descriptors. New NPCs walk in
   * from their spawn point, removed ones walk back out, and a bubble turning
   * from 'work' to 'done' sends the NPC on its delivery errand. Idempotent,
   * so the shell may call it on every state change.
   */
  setNpcs(list: NpcDesc[]): void {
    const byId = new Map(this.dynamic.map(a => [a.id, a]));
    const next: Actor[] = [];
    for (const d of list) {
      this.faces.set(d.name, d.sprite);
      const map = d.map ?? this.map.id;
      let a = byId.get(d.id);
      if (!a) {
        a = newActor(d, map, d.spawn ?? d, d);
        a.exit = d.spawn;
        if (d.spawn) this.walkTo(a, d, 'stay');
      } else {
        const wasWork = a.bubble === 'work';
        a.name = d.name; a.glyph = d.glyph; a.bubble = d.bubble ?? null;
        if (a.then === 'despawn') { a.then = 'stay'; this.walkTo(a, a.home, 'stay'); }
        if (a.home.x !== d.x || a.home.y !== d.y) { a.home = { x: d.x, y: d.y }; this.walkTo(a, a.home, 'stay'); }
        if (wasWork && d.bubble === 'done' && d.deliverTo) this.walkTo(a, d.deliverTo, 'home', 1.5);
        byId.delete(d.id);
      }
      next.push(a);
    }
    for (const a of byId.values()) {
      if (a.then === 'despawn') { next.push(a); continue; }
      if (!a.exit) continue;
      a.bubble = null;
      this.walkTo(a, a.exit, 'despawn');
      next.push(a);
    }
    this.dynamic = next;
  }

  /**
   * Send a fixed NPC (the guide) on an errand; it stays there, facing `face`,
   * until sent home.
   */
  errand(id: string, to: Pt, face?: Dir): void {
    const a = this.allActors().find(n => n.id === id);
    if (!a) return;
    if (id === 'guide') this.flushFinish(false);
    a.face = face;
    if (a.path.length && a.then === 'stay') {
      const last = a.path[a.path.length - 1];
      if (last.x === to.x && last.y === to.y) return;
    }
    if (!a.path.length && a.x === to.x && a.y === to.y) { if (face && !a.moving) a.dir = face; return; }
    this.walkTo(a, to, 'stay');
  }

  sendHome(id: string): void {
    const a = this.allActors().find(n => n.id === id);
    if (!a) return;
    // a finished call still being shown sends him home itself
    if (id === 'guide' && this.finish) return;
    a.face = 'down';
    if (a.x === a.home.x && a.y === a.home.y && !a.path.length) return;
    this.walkTo(a, a.home, 'stay');
  }

  /**
   * What the guide is working at: while set and he stands still, bursts of
   * that kind rise from the tile he faces (sparks off the anvil, pages at
   * the library door). null stops them.
   */
  setGuideWork(kind: FxKind | null): void {
    if (kind !== null) this.flushFinish(false);
    else if (this.finish) return;
    if (kind !== this.guideWork) { this.workT = 0; this.workedFor = 0; }
    this.guideWork = kind;
  }

  /**
   * A tool call finished. Tools are often quicker than the walk to the
   * forge, so the guide first gets there and works for a moment; then the
   * result rises over him and he heads home.
   */
  finishWork(ok: boolean, label: string): void {
    this.flushFinish(false);
    if (!this.guideWork) { this.toolResult(ok, label); this.sendHome('guide'); return; }
    this.finish = { ok, label, wait: 0 };
  }

  /** Show a waiting result now; `home` also ends the work and walks him back. */
  private flushFinish(home: boolean): void {
    const f = this.finish;
    if (!f) return;
    this.finish = null;
    this.toolResult(f.ok, f.label);
    if (home) { this.guideWork = null; this.sendHome('guide'); }
  }

  /** A tool call finished: its label rises over the guide, with a glint or a puff. */
  toolResult(ok: boolean, label: string): void {
    const a = this.allActors().find(n => n.id === 'guide');
    if (!a) return;
    const cx = a.px + 8;
    this.fx.emit(a.map, ok ? 'glint' : 'puff', cx, a.py + 4);
    if (label) this.fx.float(a.map, label, cx, a.py - 14, ok ? '#b8ffc8' : '#ff9a9a');
    if (a.map !== this.map.id) return;
    if (ok) { blip(880, 0.04, 0.025); setTimeout(() => blip(1175, 0.05, 0.025), 60); }
    else { blip(330, 0.06, 0.03); setTimeout(() => blip(220, 0.09, 0.03), 80); }
  }

  /** live effect counts, for tests and the console */
  fxStats(): { particles: number; floats: number } { return this.fx.stats(); }

  private updateWork(dt: number): void {
    // The forge fire never quite goes out: a wisp now and then, a column
    // while the guide is at the anvil.
    for (const m of Object.values(this.maps)) {
      if (!m.chimney) continue;
      this.smokeT -= dt;
      if (this.smokeT <= 0) {
        this.smokeT = this.guideWork === 'sparks' ? 0.35 : 2.4;
        this.fx.emit(m.id, 'smoke', m.chimney.x * TS + 8, m.chimney.y * TS + 2);
      }
    }
    if (!this.guideWork) return;
    const a = this.allActors().find(n => n.id === 'guide');
    if (this.finish) {
      this.finish.wait += dt;
      if (this.workedFor >= MIN_WORK || this.finish.wait >= MAX_FINISH_WAIT || !a) { this.flushFinish(true); return; }
    }
    if (!a || a.moving || a.path.length) return;
    this.workedFor += dt;
    this.workT -= dt;
    if (this.workT > 0) return;
    this.workT = WORK_RATE[this.guideWork] ?? 0.4;
    const [dx, dy] = DV[a.dir];
    this.fx.emit(a.map, this.guideWork, (a.x + dx) * TS + 8, (a.y + dy) * TS + 8);
    if (this.guideWork === 'sparks' && a.map === this.map.id) blip(rnd(1500, 1900), 0.015, 0.012);
  }

  private walkTo(a: Actor, to: Pt, then: Actor['then'], dwell = 0): void {
    const m = this.maps[a.map];
    const from = { x: a.x, y: a.y };
    a.path = findPath(m, from, to);
    a.then = then;
    a.dwell = dwell;
    if (!a.path.length && (from.x !== to.x || from.y !== to.y)) {
      // unreachable: give up where we stand
      a.then = 'stay';
    }
  }

  /** Every NPC on every map: errands and walk-outs carry on off screen. */
  private allActors(): Actor[] {
    return [...[...this.fixed.values()].flat(), ...this.dynamic];
  }

  private updateActors(dt: number): void {
    for (const a of this.allActors()) {
      if (a.moving) {
        a.t += dt / NPC_MOVE_TIME;
        if (a.t >= 1) {
          a.moving = false; a.t = 0;
          a.px = a.x * TS; a.py = a.y * TS;
          a.step++; a.frame = 0;
        } else {
          a.px = (a.fx + (a.x - a.fx) * a.t) * TS;
          a.py = (a.fy + (a.y - a.fy) * a.t) * TS;
          a.frame = a.t < 0.5 ? a.step % 2 : (a.step + 1) % 2;
        }
        continue;
      }
      if (a.path.length) {
        const n = a.path.shift()!;
        a.fx = a.x; a.fy = a.y;
        a.dir = n.x > a.x ? 'right' : n.x < a.x ? 'left' : n.y > a.y ? 'down' : 'up';
        a.x = n.x; a.y = n.y;
        a.moving = true; a.t = 0;
        continue;
      }
      // arrived
      if (a.face && a.then === 'stay') { a.dir = a.face; a.face = undefined; }
      if (a.dwell > 0) { a.dwell -= dt; continue; }
      if (a.then === 'home') { this.walkTo(a, a.home, 'stay'); a.dir = 'down'; }
      else if (a.then === 'despawn') this.dynamic = this.dynamic.filter(x => x !== a);
    }
  }

  setHud(h: Partial<Hud>): void { Object.assign(this.hud, h); }
  /** The tune for where the player is: interiors have their own, the town follows the sky. */
  theme(): ThemeId {
    if (!this.map.outdoor) return 'interior';
    const h = ((this.hour() % 24) + 24) % 24;
    return h >= 19.5 || h < 6.5 ? 'night' : 'day';
  }
  /** Show `key`'s portrait whenever `name` speaks (null: no portrait). */
  setPortrait(name: string, key: string | null): void {
    if (key) this.faces.set(name, key); else this.faces.delete(name);
  }
  /**
   * The portrait frame for a speaker right now: the mouth flaps while their
   * words are still typing, and every few seconds they blink.
   */
  faceFor(name: string, talking: boolean): HTMLCanvasElement | undefined {
    const key = this.faces.get(name);
    if (!key) return undefined;
    const [rest, talk, blink] = portrait(key);
    if (talking && Math.floor(this.animT * 9) % 2 === 1) return talk;
    return this.animT % 3.3 < 0.13 ? blink : rest;
  }
  /** Pin the clock (for screenshots); null follows the wall clock. */
  setHour(h: number | null): void { this.hourOverride = h; }
  hour(): number {
    if (this.hourOverride !== null) return this.hourOverride;
    const d = new Date();
    return d.getHours() + d.getMinutes() / 60;
  }
  /** Which houses (by index) have their windows lit after dark. */
  setLitHouses(idx: number[]): void { this.litHouses = new Set(idx); }
  setPlan(p: PlanView | null): void { this.plan = p; }
  /** the guide's speech bubble while working on a reply */
  setGuideBubble(b: Bubble, glyph = ''): void { this.guideBubble = b; this.guideGlyph = glyph; }

  showBanner(text: string): void {
    this.banner = { text, t: 0 };
    blip(660, 0.06); setTimeout(() => blip(880, 0.08), 70);
  }

  /** Read a transcript turn by turn in the dialogue box. */
  openBook(turns: BookTurn[]): void {
    if (!turns.length) return;
    this.push(new BookScene(this, turns));
  }

  /** Static dialogue, finalized; `scroll` is markdown the L key unrolls. */
  say(name: string, text: string, scroll: string | null = null): void {
    const d = new Dialogue(name, text, true);
    d.scroll = scroll;
    this.push(new DialogueScene(this, d));
  }

  /** Begin a streamed reply: opens the box and returns its buffer. */
  openStream(name: string): void {
    this.stream = new Dialogue(name, '', false);
    this.closeStreamScene();
    this.push(new DialogueScene(this, this.stream));
  }
  appendStream(text: string): void { this.stream?.append(text); }
  setStreamText(text: string): void { this.stream?.replace(text); }
  setInputBlocker(fn: () => boolean): void { this.input.blocker = fn; }
  finalizeStream(scroll: string | null): void { this.stream?.finalize(scroll); }
  /** Re-open the current reply after the player stepped away. */
  resumeStream(): boolean {
    if (!this.stream) return false;
    if (this.scenes.some(s => s instanceof DialogueScene && s.dlg === this.stream)) return true;
    this.push(new DialogueScene(this, this.stream));
    return true;
  }
  streamOpen(): boolean { return !!this.stream && !this.stream.finalized; }
  private closeStreamScene(): void {
    this.scenes = this.scenes.filter(s => !(s instanceof DialogueScene && s.isStream()));
  }

  /**
   * Ask the player to pick one option. Resolves with the index, or null on
   * cancel. With `warden`, the Gate Warden steps onto the path first.
   */
  choose(name: string, prompt: string, options: ChoiceOption[], warden = false): Promise<number | null> {
    return new Promise(resolve => {
      if (warden) {
        const [dx, dy] = DV[this.player.dir];
        this.warden = { x: this.player.x + dx, y: this.player.y + dy };
        blip(300, 0.08, 0.03);
      }
      this.push(new ChoiceScene(this, name, prompt, options, (i) => {
        if (warden) this.warden = null;
        resolve(i);
      }));
    });
  }

  // ---- scene stack ----

  push(s: Scene): void { this.scenes.push(s); }
  pop(s: Scene): void { this.scenes = this.scenes.filter(x => x !== s); }
  get inputRef(): Input { return this.input; }
  get time(): number { return this.animT; }
  get blink(): number { return this.blinkT; }
  get planView(): PlanView | null { return this.plan; }
  get hudView(): Hud { return this.hud; }

  // ---- world ----

  private tileAt(x: number, y: number): string {
    if (x < 0 || y < 0 || x >= this.map.w || y >= this.map.h) return 'T';
    return this.map.grid[y][x];
  }
  private actors(): Actor[] {
    const here = this.map.id;
    return [...(this.fixed.get(here) ?? []), ...this.dynamic.filter(n => n.map === here)];
  }
  private actorAt(x: number, y: number): Actor | undefined {
    return this.actors().find(n => n.x === x && n.y === y);
  }
  private walkable(x: number, y: number): boolean {
    if (this.map.solid.has(this.tileAt(x, y))) return false;
    if (this.actorAt(x, y)) return false;
    if (this.warden && this.warden.x === x && this.warden.y === y) return false;
    return true;
  }

  private interact(): void {
    const [dx, dy] = DV[this.player.dir];
    const tx = this.player.x + dx, ty = this.player.y + dy;
    const npc = this.actorAt(tx, ty);
    if (npc) {
      if (npc.sprite !== 'cat' && !npc.moving) npc.dir = OPPOSITE[this.player.dir];
      blip(520, 0.05);
      this.events.onTalk(npc.id);
      return;
    }
    const poi = this.map.pois.get(`${tx},${ty}`);
    if (poi?.warp) { this.warp(poi.warp); return; }
    if (poi) { blip(520, 0.05); this.events.onUse(poi.id); }
  }

  private update(dt: number): void {
    this.animT += dt; this.blinkT += dt;
    if (this.banner) { this.banner.t += dt; if (this.banner.t > 3) this.banner = null; }
    this.updateActors(dt);
    this.updateWork(dt);
    this.fx.update(dt);

    const top = this.scenes[this.scenes.length - 1];
    if (top) { top.update(dt); return; }

    const p = this.player, inp = this.input;
    if (inp.pressed.has('menu')) { this.push(new MenuScene(this)); blip(560, 0.05); return; }
    if (inp.pressed.has('act')) { this.interact(); return; }

    if (p.moving) {
      p.t += dt / MOVE_TIME;
      const [dx, dy] = DV[p.dir];
      if (p.t >= 1) {
        p.x += dx; p.y += dy;
        p.px = p.x * TS; p.py = p.y * TS;
        p.moving = false; p.t = 0;
        p.step++; p.frame = p.step % 2;
        const w = this.map.warps.get(`${p.x},${p.y}`);
        if (w) this.warp(w);
      } else {
        p.px = (p.x + dx * p.t) * TS;
        p.py = (p.y + dy * p.t) * TS;
        p.frame = p.t < 0.5 ? p.step % 2 : (p.step + 1) % 2;
      }
    } else {
      let d: Dir | null = null;
      for (const k of ['up', 'down', 'left', 'right'] as Dir[]) if (inp.held.has(k)) { d = k; break; }
      if (d) {
        p.dir = d;
        const [dx, dy] = DV[d];
        if (this.walkable(p.x + dx, p.y + dy)) { p.moving = true; p.t = 0; }
      } else p.frame = 0;
    }
  }

  // ---- draw ----

  private draw(): void {
    const ctx = this.ctx;
    this.drawWorld(ctx);
    for (const s of this.scenes) s.draw(ctx);
    const top = this.scenes[this.scenes.length - 1];
    if (!top || top.kind !== 'menu') this.drawHud(ctx);
    if (this.banner && (!top || top.kind !== 'menu')) this.drawBanner(ctx);
    if (isMuted()) txt(ctx, 'MUTED', 4, 14, '#ffe06a');
  }

  private drawWorld(ctx: Ctx): void {
    const m = this.map, T = tiles(), p = this.player;
    const camX = Math.max(0, Math.min(m.w * TS - W, Math.round(p.px + 8 - W / 2)));
    const camY = Math.max(0, Math.min(m.h * TS - H, Math.round(p.py + 8 - H / 2)));
    const x0 = Math.floor(camX / TS), y0 = Math.floor(camY / TS);
    const af = Math.floor(this.animT * 6) % 4;

    for (let y = y0; y <= y0 + H / TS; y++) {
      for (let x = x0; x <= x0 + W / TS; x++) {
        let ch = this.tileAt(x, y);
        const rules = m.sprinkle[ch];
        if (rules) {
          const hv = hash(x, y);
          for (const [thr, sub] of rules) if (hv > thr) { ch = sub; break; }
        }
        const set = T[ch] || T['.'];
        let fr = 0;
        if (set.length > 1) {
          fr = m.wave.has(ch) ? Math.floor(this.animT * 7 + x * 0.8 + y * 0.35) % set.length : af;
        }
        ctx.drawImage(set[fr], x * TS - camX, y * TS - camY);
      }
    }

    interface Drawn { px: number; py: number; img: HTMLCanvasElement; bubble: Bubble; glyph?: string }
    const actors: Drawn[] = [];
    for (const n of this.actors()) {
      const isGuide = n.id === 'guide';
      // Once the guide stands at his work, the work itself (sparks, pages)
      // says what he is doing; the bubble would only cover it.
      const atWork = isGuide && this.guideWork !== null && !n.moving && !n.path.length;
      actors.push({
        px: n.px, py: n.py, img: sprite(n.sprite)[n.dir][n.frame],
        bubble: isGuide ? (atWork ? null : this.guideBubble) : n.bubble, glyph: isGuide ? this.guideGlyph : n.glyph,
      });
    }
    if (this.warden) actors.push({ px: this.warden.x * TS, py: this.warden.y * TS, img: sprite('warden')[OPPOSITE[p.dir]][0], bubble: null });
    actors.push({ px: p.px, py: p.py, img: sprite('player')[p.dir][p.frame], bubble: null });
    actors.sort((a, b) => a.py - b.py);
    for (const a of actors) {
      const sx = Math.round(a.px - camX), sy = Math.round(a.py - camY);
      ctx.globalAlpha = 0.22;
      ctx.fillStyle = '#000'; ctx.fillRect(sx + 4, sy + 14, 8, 3);
      ctx.globalAlpha = 1;
      ctx.drawImage(a.img, sx, sy);
    }
    if (m.outdoor) this.drawSky(ctx, camX, camY);
    this.fx.draw(ctx, m.id, camX, camY);
    for (const a of actors) if (a.bubble) this.drawBubble(ctx, Math.round(a.px - camX), Math.round(a.py - camY), a.bubble, a.glyph);
  }

  /** Day/night tint from the clock, then lit windows glowing through it. */
  private drawSky(ctx: Ctx, camX: number, camY: number): void {
    const m = this.map;
    const [r, g, b] = skyTint(this.hour());
    if (r === 255 && g === 255 && b === 255) return;
    ctx.globalCompositeOperation = 'multiply';
    ctx.fillStyle = `rgb(${r},${g},${b})`;
    ctx.fillRect(0, 0, W, H);
    ctx.globalCompositeOperation = 'source-over';

    const dark = 1 - (0.299 * r + 0.587 * g + 0.114 * b) / 255;
    if (dark < 0.15) return;
    const lit: Pt[] = [...m.lamps];
    if (this.dynamic.some(a => a.map === m.id)) lit.push(...m.guildWindows);
    for (const i of this.litHouses) {
      const door = m.houses[i];
      if (door) lit.push(...windowsNear(m.grid, door));
    }
    const flicker = 1 + Math.sin(this.animT * 9) * 0.04 + Math.sin(this.animT * 17.3) * 0.03;
    for (const w of lit) {
      const sx = w.x * TS - camX, sy = w.y * TS - camY;
      if (sx < -TS || sy < -TS || sx > W || sy > H) continue;
      if (m.grid[w.y]?.[w.x] === 'W') {
        ctx.fillStyle = '#ffd86a';
        ctx.fillRect(sx + 5, sy + 5, 6, 5);
        ctx.fillStyle = '#fff2c0';
        ctx.fillRect(sx + 6, sy + 6, 2, 2);
      }
      ctx.globalCompositeOperation = 'lighter';
      const gr = ctx.createRadialGradient(sx + 8, sy + 8, 2, sx + 8, sy + 8, 22 * flicker);
      gr.addColorStop(0, `rgba(255,190,90,${0.42 * dark})`);
      gr.addColorStop(1, 'rgba(255,190,90,0)');
      ctx.fillStyle = gr;
      ctx.fillRect(sx - 16, sy - 16, 48, 48);
      ctx.globalCompositeOperation = 'source-over';
    }
  }

  private drawBubble(ctx: Ctx, sx: number, sy: number, b: Bubble, glyph?: string): void {
    const bx = sx + 2, by = sy - 10;
    ctx.fillStyle = '#0a0a14'; ctx.fillRect(bx - 1, by - 1, 14, 11);
    ctx.fillStyle = '#f4f4ff'; ctx.fillRect(bx, by, 12, 9);
    ctx.fillStyle = '#f4f4ff'; ctx.fillRect(bx + 4, by + 9, 2, 1);
    if (b === 'work') {
      const n = Math.floor(this.animT * 3) % 4;
      for (let i = 0; i < n; i++) { ctx.fillStyle = '#2a3a94'; ctx.fillRect(bx + 2 + i * 3, by + 6, 2, 2); }
    } else if (b === 'done') {
      drawText(ctx, '!', bx + 3, by + 1, '#c0392b');
    } else if (b === 'cast') {
      drawText(ctx, (glyph || '*').slice(0, 1), bx + 3, by + 1, '#2a3a94');
    }
  }

  private drawHud(ctx: Ctx): void {
    const h = this.hud;
    if (!h.connected) {
      if (Math.floor(this.blinkT * 2) % 2 === 0) txt(ctx, 'NO SIGNAL', 4, 4, '#ff6a6a');
    }
    if (h.maxTokens > 0) {
      const w = 84, x = W - w - 4, y = 3;
      panel(ctx, x, y, w, 15);
      txt(ctx, 'MP', x + 5, y + 4, '#a8c0ff');
      // Mana is the context left: the bar drains as the conversation grows.
      const bw = w - 26, frac = manaLeft(h.tokens, h.maxTokens) / h.maxTokens;
      ctx.fillStyle = '#0a0a14'; ctx.fillRect(x + 19, y + 5, bw, 5);
      ctx.fillStyle = frac < 0.2 ? '#e0566f' : frac < 0.5 ? '#e8c46a' : '#6ee0b8';
      ctx.fillRect(x + 20, y + 6, Math.round((bw - 2) * frac), 3);
    }
  }

  private drawBanner(ctx: Ctx): void {
    const b = this.banner!;
    const a = b.t < 0.3 ? b.t / 0.3 : b.t > 2.5 ? (3 - b.t) / 0.5 : 1;
    const w = textW(b.text) + 20;
    ctx.globalAlpha = Math.max(0, Math.min(1, a));
    panel(ctx, (W - w) / 2, 22, w, 17);
    txt(ctx, b.text, (W - textW(b.text)) / 2, 28, '#ffe06a');
    ctx.globalAlpha = 1;
  }
}

// ---- sky ----

type RGB = [number, number, number];
/** Multiply-tint keyframes by hour; the last entry wraps to the first. */
const SKY: [number, RGB][] = [
  [5, [88, 104, 176]],      // deep night
  [6.5, [232, 176, 128]],   // dawn
  [8, [255, 255, 255]],     // day
  [18, [255, 255, 255]],
  [19.5, [232, 176, 128]],  // dusk
  [21, [88, 104, 176]],     // night
];

export function skyTint(hour: number): RGB {
  const h = ((hour % 24) + 24) % 24;
  for (let i = 0; i < SKY.length; i++) {
    const [h0, c0] = SKY[i];
    const [h1raw, c1] = SKY[(i + 1) % SKY.length];
    const h1 = h1raw <= h0 ? h1raw + 24 : h1raw;
    const hh = h < h0 ? h + 24 : h;
    if (hh >= h0 && hh <= h1) {
      const t = (hh - h0) / (h1 - h0);
      return [0, 1, 2].map(k => Math.round(c0[k] + (c1[k] - c0[k]) * t)) as RGB;
    }
  }
  return [255, 255, 255];
}

function skyWord(hour: number): string {
  const h = ((hour % 24) + 24) % 24;
  if (h < 5 || h >= 21) return 'NIGHT';
  if (h < 8) return 'DAWN';
  if (h < 18) return 'DAY';
  return 'DUSK';
}

// ---- pathfinding ----

/** 4-neighbour BFS over non-solid tiles; the target tile is allowed even if solid (benches, counters). */
function findPath(m: TownMap, from: Pt, to: Pt): Pt[] {
  if (from.x === to.x && from.y === to.y) return [];
  const key = (x: number, y: number): number => y * m.w + x;
  const prev = new Int32Array(m.w * m.h).fill(-1);
  const seen = new Uint8Array(m.w * m.h);
  const q: Pt[] = [from];
  seen[key(from.x, from.y)] = 1;
  const passable = (x: number, y: number): boolean => {
    if (x < 0 || y < 0 || x >= m.w || y >= m.h) return false;
    if (x === to.x && y === to.y) return true;
    return !m.solid.has(m.grid[y][x]);
  };
  while (q.length) {
    const c = q.shift()!;
    if (c.x === to.x && c.y === to.y) {
      const out: Pt[] = [];
      let k = key(c.x, c.y);
      while (k !== key(from.x, from.y)) {
        out.push({ x: k % m.w, y: Math.floor(k / m.w) });
        k = prev[k];
      }
      return out.reverse();
    }
    for (const [dx, dy] of [[0, -1], [0, 1], [-1, 0], [1, 0]]) {
      const nx = c.x + dx, ny = c.y + dy;
      if (!passable(nx, ny)) continue;
      const nk = key(nx, ny);
      if (seen[nk]) continue;
      seen[nk] = 1; prev[nk] = key(c.x, c.y);
      q.push({ x: nx, y: ny });
    }
  }
  return [];
}

export { findPath };

// ---- scenes ----

function drawBox(ctx: Ctx, name: string, lines: string[], budget: number, face?: HTMLCanvasElement): void {
  const { x, y, w, h } = BOX;
  panel(ctx, x, y, w, h);
  // The portrait sits in its own frame above the box's left corner, so the
  // text keeps its full width; the nameplate moves over beside it.
  let nx = x + 4;
  if (face) {
    panel(ctx, x + 2, y - 40, 38, 38);
    ctx.drawImage(face, x + 5, y - 37);
    nx = x + 44;
  }
  if (name) {
    const nw = textW(name) + 10;
    panel(ctx, nx, y - 11, nw, 15);
    txt(ctx, name, nx + 5, y - 7, '#ffe06a');
  }
  let ly = y + 10;
  for (const line of lines) {
    txt(ctx, line.slice(0, Math.max(0, budget)), x + 10, ly, '#ffffff', false);
    budget -= line.length + 1;
    ly += LH + 2;
    if (budget <= 0) break;
  }
}

function drawMore(ctx: Ctx, blinkT: number): void {
  if (Math.floor(blinkT * 3) % 2 !== 0) return;
  const { x, y, w, h } = BOX;
  ctx.fillStyle = '#ffe06a';
  ctx.beginPath();
  ctx.moveTo(x + w - 16, y + h - 14);
  ctx.lineTo(x + w - 8, y + h - 14);
  ctx.lineTo(x + w - 12, y + h - 8);
  ctx.fill();
}

/**
 * Holding act hurries the typewriter, but only once act has been let go
 * inside the scene: the press that opened the box must not skim it.
 */
class Hurry {
  private armed = false;
  held(inp: Input): boolean {
    const down = inp.held.has('act');
    if (!down) this.armed = true;
    return this.armed && down;
  }
}

class DialogueScene implements Scene {
  kind = 'dialogue' as const;
  private hurry = new Hurry();
  constructor(private game: Game, public dlg: Dialogue) {}

  isStream(): boolean { return !this.dlg.finalized || this.dlg === (this.game as unknown as { stream: Dialogue | null }).stream; }

  update(dt: number): void {
    const inp = this.game.inputRef;
    if (this.dlg.tick(dt, this.hurry.held(inp))) blip(700 + Math.random() * 90, 0.012, 0.02);
    if (inp.pressed.has('cancel') || inp.pressed.has('menu')) { this.game.pop(this); blip(400, 0.05); return; }
    if (inp.pressed.has('act') && this.dlg.advance() === 'close') {
      this.game.pop(this);
      blip(400, 0.05);
    }
  }

  draw(ctx: Ctx): void {
    drawBox(ctx, this.dlg.name, this.dlg.current(), Math.floor(this.dlg.chars), this.game.faceFor(this.dlg.name, !this.dlg.done()));
    if (this.dlg.scroll) {
      const tag = 'L SCROLL';
      txt(ctx, tag, BOX.x + BOX.w - 8 - textW(tag), BOX.y - 7, '#a8c0ff');
    }
    if (this.dlg.waiting()) {
      const n = Math.floor(this.game.time * 3) % 4;
      const { x, y, w, h } = BOX;
      for (let i = 0; i < n; i++) { ctx.fillStyle = '#ffe06a'; ctx.fillRect(x + w - 18 + i * 4, y + h - 10, 2, 2); }
    } else if (this.dlg.canAdvance()) {
      drawMore(ctx, this.game.blink);
    }
  }
}

class ChoiceScene implements Scene {
  kind = 'choice' as const;
  private cursor = 0;
  private scroll = 0;
  private promptLines: string[];
  private readonly visible = 6;

  constructor(
    private game: Game,
    private name: string,
    prompt: string,
    private options: ChoiceOption[],
    private resolve: (i: number | null) => void,
  ) {
    this.promptLines = wrap(prompt, 36).slice(0, 3);
  }

  update(): void {
    const inp = this.game.inputRef;
    if (inp.pressed.has('cancel')) { this.finish(null); return; }
    if (inp.pressed.has('down')) { this.cursor = (this.cursor + 1) % this.options.length; blip(600, 0.02); }
    if (inp.pressed.has('up')) { this.cursor = (this.cursor - 1 + this.options.length) % this.options.length; blip(600, 0.02); }
    if (this.cursor < this.scroll) this.scroll = this.cursor;
    if (this.cursor >= this.scroll + this.visible) this.scroll = this.cursor - this.visible + 1;
    if (inp.pressed.has('act')) this.finish(this.cursor);
  }

  private finish(i: number | null): void {
    this.game.pop(this);
    blip(i === null ? 300 : 760, 0.05);
    this.resolve(i);
  }

  draw(ctx: Ctx): void {
    const focused = this.options[this.cursor];
    // The box holds four lines: the prompt (up to three) and then as much of
    // the focused option's description as fits.
    const lines = [...this.promptLines];
    if (focused?.description) {
      const top = Math.max(2, lines.length);
      while (lines.length < top) lines.push('');
      lines.push(...wrap(focused.description, 36).slice(0, 4 - top));
    }
    drawBox(ctx, this.name, lines, 9999, this.game.faceFor(this.name, false));

    const labels = this.options.map(o => o.label.slice(0, 30));
    const lw = Math.max(...labels.map(l => textW(l)), textW('Cancel')) + 22;
    const shown = labels.slice(this.scroll, this.scroll + this.visible);
    const lh = shown.length * LH + 12;
    const x = W - 8 - lw, y = BOX.y - lh - 14;
    panel(ctx, x, y, lw, lh);
    let ly = y + 6;
    shown.forEach((l, k) => {
      const idx = this.scroll + k;
      if (idx === this.cursor) txt(ctx, '✦', x + 6, ly, '#ffe06a');
      txt(ctx, l, x + 16, ly, idx === this.cursor ? '#ffffff' : '#c8d4ff');
      ly += LH;
    });
    if (this.scroll > 0) txt(ctx, '▲', x + lw - 10, y + 4, '#ffe06a');
    if (this.scroll + this.visible < labels.length) txt(ctx, '▼', x + lw - 10, y + lh - 10, '#ffe06a');
  }
}

class FadeScene implements Scene {
  kind = 'fade' as const;
  private t = 0;
  private phase: 'out' | 'in' = 'out';
  constructor(private game: Game, private onDark: () => void) {}

  update(dt: number): void {
    this.t += dt / 0.32;
    if (this.t < 1) return;
    if (this.phase === 'out') { this.onDark(); this.phase = 'in'; this.t = 0; }
    else this.game.pop(this);
  }

  draw(ctx: Ctx): void {
    ctx.globalAlpha = this.phase === 'out' ? Math.min(1, this.t) : Math.max(0, 1 - this.t);
    ctx.fillStyle = '#000'; ctx.fillRect(0, 0, W, H);
    ctx.globalAlpha = 1;
  }
}

class BookScene implements Scene {
  kind = 'book' as const;
  private hurry = new Hurry();
  private idx = 0;
  private dlg: Dialogue;
  constructor(private game: Game, private turns: BookTurn[]) {
    this.dlg = new Dialogue(turns[0].name, turns[0].text);
  }

  update(dt: number): void {
    const inp = this.game.inputRef;
    if (this.dlg.tick(dt, this.hurry.held(inp))) blip(700 + Math.random() * 90, 0.012, 0.02);
    if (inp.pressed.has('cancel') || inp.pressed.has('menu')) { this.game.pop(this); blip(400, 0.05); return; }
    if (inp.pressed.has('act')) {
      if (this.dlg.advance() !== 'close') return;
      this.idx++;
      if (this.idx >= this.turns.length) { this.game.pop(this); blip(400, 0.05); return; }
      const t = this.turns[this.idx];
      this.dlg = new Dialogue(t.name, t.text);
      blip(520, 0.03);
    }
  }

  draw(ctx: Ctx): void {
    drawBox(ctx, this.dlg.name, this.dlg.current(), Math.floor(this.dlg.chars), this.game.faceFor(this.dlg.name, !this.dlg.done()));
    const counter = `${this.idx + 1}/${this.turns.length}`;
    txt(ctx, counter, BOX.x + BOX.w - 8 - textW(counter), BOX.y - 7, '#a8c0ff');
    if (this.dlg.canAdvance()) drawMore(ctx, this.game.blink);
  }
}

const STEP_GLYPH: Record<string, string> = { pending: '[ ]', in_progress: '[>]', completed: '[x]', skipped: '[-]' };

class MenuScene implements Scene {
  kind = 'menu' as const;
  private scroll = 0;
  constructor(private game: Game) {}

  update(): void {
    const inp = this.game.inputRef;
    if (inp.pressed.has('menu') || inp.pressed.has('act') || inp.pressed.has('cancel')) { this.game.pop(this); blip(400, 0.05); return; }
    if (inp.pressed.has('down')) this.scroll++;
    if (inp.pressed.has('up')) this.scroll = Math.max(0, this.scroll - 1);
  }

  draw(ctx: Ctx): void {
    panel(ctx, 16, 12, 224, 200);
    txt(ctx, 'QUEST LOG', 28, 22, '#ffe06a');
    const h = this.game.hudView;
    txt(ctx, h.pending ? 'WORKING' : 'IDLE', 190, 22, '#a8c0ff');
    ctx.fillStyle = '#5a6ac0'; ctx.fillRect(28, 34, 200, 1);

    const rows: { t: string; c: string }[] = [];
    const plan = this.game.planView;
    if (plan) {
      for (const l of wrap(plan.title, 32)) rows.push({ t: l, c: '#ffffff' });
      for (const s of plan.steps) {
        const g = STEP_GLYPH[s.status] ?? '[ ]';
        const ls = wrap(s.title, 28);
        rows.push({ t: `${g} ${ls[0]}`, c: s.status === 'completed' ? '#7f8fd8' : s.status === 'in_progress' ? '#ffe06a' : '#c8d4ff' });
        for (const l of ls.slice(1)) rows.push({ t: `    ${l}`, c: '#9fb4ff' });
      }
    } else {
      rows.push({ t: 'No quest has been posted yet.', c: '#c8d4ff' });
      rows.push({ t: 'Ask Llamington for a plan.', c: '#c8d4ff' });
    }
    rows.push({ t: '', c: '' });
    rows.push({ t: '— STATUS —', c: '#7f8fd8' });
    rows.push({ t: `CLASS  ${h.model || 'unknown'}`.slice(0, 32), c: '#ffffff' });
    if (h.maxTokens > 0) rows.push({ t: `MP     ${fmtK(manaLeft(h.tokens, h.maxTokens))} / ${fmtK(h.maxTokens)}`, c: '#ffffff' });
    if (h.label) for (const l of wrap(`PLACE  ${h.label}`, 32)) rows.push({ t: l, c: '#ffffff' });
    const hr = this.game.hour();
    const hh = String(Math.floor(hr)).padStart(2, '0'), mm = String(Math.floor((hr % 1) * 60)).padStart(2, '0');
    rows.push({ t: `TIME   ${hh}:${mm}  ${skyWord(hr)}`, c: '#ffffff' });

    const per = 14;
    this.scroll = Math.max(0, Math.min(this.scroll, Math.max(0, rows.length - per)));
    let y = 44;
    for (const r of rows.slice(this.scroll, this.scroll + per)) { txt(ctx, r.t, 28, y, r.c); y += LH; }
    if (this.scroll > 0) txt(ctx, '▲', 224, 44, '#ffe06a');
    if (this.scroll + per < rows.length) txt(ctx, '▼', 224, 190, '#ffe06a');
    txt(ctx, 'X / ESC close   L transcript', 28, 200, '#7f8fd8');
  }
}

/** Context tokens still free, clamped to [0, max]. */
export function manaLeft(used: number, max: number): number {
  return Math.max(0, Math.min(max, max - used));
}

function fmtK(n: number): string {
  return n >= 1000 ? `${Math.round(n / 1000)}k` : String(n);
}
