// Keyboard + pointer input as per-frame `held` and `pressed` sets. Keys are
// ignored while a text field has focus so the DOM composer can take over.

export type Action = 'up' | 'down' | 'left' | 'right' | 'act' | 'menu' | 'mute' | 'log' | 'cancel' | 'speed';

const KEYMAP: Record<string, Action> = {
  ArrowUp: 'up', ArrowDown: 'down', ArrowLeft: 'left', ArrowRight: 'right',
  KeyW: 'up', KeyS: 'down', KeyA: 'left', KeyD: 'right',
  KeyZ: 'act', Space: 'act', Enter: 'act',
  KeyX: 'menu', Escape: 'cancel', KeyM: 'mute', KeyL: 'log', KeyT: 'speed',
};

function textFieldFocused(): boolean {
  const el = document.activeElement;
  if (!el) return false;
  const tag = el.tagName;
  return tag === 'TEXTAREA' || tag === 'INPUT' || (el as HTMLElement).isContentEditable;
}

export class Input {
  readonly held = new Set<Action>();
  readonly pressed = new Set<Action>();
  private canvas: HTMLCanvasElement | null = null;
  private inWorld: () => boolean = () => true;
  /** when true, all input is swallowed (a DOM modal is open) */
  blocker: () => boolean = () => false;

  private onKeyDown = (e: KeyboardEvent): void => {
    if (textFieldFocused() || this.blocker()) return;
    const k = KEYMAP[e.code];
    if (!k) return;
    e.preventDefault();
    if (!this.held.has(k)) this.pressed.add(k);
    this.held.add(k);
  };
  private onKeyUp = (e: KeyboardEvent): void => {
    const k = KEYMAP[e.code];
    if (k) this.held.delete(k);
  };
  private onPointer = (e: PointerEvent): void => {
    if (this.blocker()) return;
    const cv = this.canvas!;
    const r = cv.getBoundingClientRect();
    const px = (e.clientX - r.left) / r.width, py = (e.clientY - r.top) / r.height;
    const dx = px - 0.5, dy = py - 0.5;
    if (Math.hypot(dx, dy) < 0.14 || !this.inWorld()) { this.pressed.add('act'); this.held.add('act'); }
    else {
      const d: Action = Math.abs(dx) > Math.abs(dy) ? (dx > 0 ? 'right' : 'left') : (dy > 0 ? 'down' : 'up');
      this.pressed.add(d); this.held.add(d);
    }
    setTimeout(() => this.held.clear(), 140);
  };
  private onBlur = (): void => { this.held.clear(); };

  attach(canvas: HTMLCanvasElement, inWorld: () => boolean): void {
    this.canvas = canvas;
    this.inWorld = inWorld;
    window.addEventListener('keydown', this.onKeyDown);
    window.addEventListener('keyup', this.onKeyUp);
    window.addEventListener('blur', this.onBlur);
    canvas.addEventListener('pointerdown', this.onPointer);
  }

  detach(): void {
    window.removeEventListener('keydown', this.onKeyDown);
    window.removeEventListener('keyup', this.onKeyUp);
    window.removeEventListener('blur', this.onBlur);
    this.canvas?.removeEventListener('pointerdown', this.onPointer);
    this.canvas = null;
  }

  endFrame(): void { this.pressed.clear(); }
}
