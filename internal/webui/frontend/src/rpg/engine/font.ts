// Bitmap text. The atlas starts as frontier-fantasy's 5x7 string font and is
// replaced by a TrueType pixel face (Minecraft Standard) once that loads:
// each glyph is rendered at 10x and sampled at pixel centres into a fixed
// 6x9 cell, so the canvas and the DOM composer share one face. Glyphs are
// tinted per colour via a source-in composite. No antialiasing, ever.

import { makeCanvas, type Ctx } from './gfx';

/** advance per character and line height; fixed, the layout depends on them */
export const ADV = 6, LH = 10;
/** current atlas cell; the bitmap font is 5x7, the TrueType bake is 6x9 */
let FW = 5, FH = 7;
export function cell(): { w: number; h: number } { return { w: FW, h: FH }; }
const FCHARS = " !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}~—✦▲▼•©";
const FDATA = "00000004444040::00000::O:O::4?D>5N4HI248C3<BD8EB=<4800002488842842224804E>E40044O4400000<48000O00000000<<01248@0>ACEIA>4<4444>>A1248OO2421A>26:BO22O@N11A>68@NAA>OA12444>AA>AA>>AA?12<0<<0<<00<<0<48248@84200O0O008421248>A12404>A1=EE>4:AAOAANAANAAN>A@@@A>LBAAABLO@@N@@OO@@N@@@>A@GAA?AAAOAAA>44444>72222B<ABDHDBA@@@@@@OAKEEAAAAAIECAA>AAAAA>NAAN@@@>AAAEB=NAANDBA?@@>11NO444444AAAAAA>AAAAA:4AAAEEE:AA:4:AAAA:4444O1248@O>88888>0@84210>22222>4:A0000000000O842000000>1?A?@@FIAAN00>@@A>11=CAA?00>AO@>698L8880?AA?1>@@FIAAA40<444>20622B<@@BDHDB<44444>00JEEAA00FIAAA00>AAA>0NAAN@@0=CA?1100FI@@@00>@>1N88L889600AAAC=00AAA:400AAEE:00A:4:A0AAA?1>00O248O244844244444448442448008E200000O00044E>E44044>>O00O>>44000>>>00>AFJFA>";

const CHARIDX: Record<string, number> = {};
for (let i = 0; i < FCHARS.length; i++) CHARIDX[FCHARS[i]] = i;

let fontAtlas: HTMLCanvasElement | null = null;
const tintCache = new Map<string, HTMLCanvasElement>();

/**
 * Rebuild the atlas from a loaded TrueType pixel face. The face must be
 * designed on a 1px grid at 6px (5-wide glyphs, 6 advance, 7 above the
 * baseline, 2 below). Narrow glyphs are centred in the cell; wider ones are
 * squeezed to fit. Returns false when the face is not usable.
 */
export function installTrueTypeAtlas(family: string): boolean {
  const SCALE = 10, W = 6, H = 9, BASE = 7;
  const [hi, hg] = makeCanvas(FCHARS.length * W * SCALE, H * SCALE);
  hg.textBaseline = 'alphabetic';
  hg.fillStyle = '#fff';
  const probe = `${6 * SCALE}px "${family}"`;
  hg.font = probe;
  // If the family did not resolve, the browser falls back and 'H' stops being 6 wide.
  const advH = hg.measureText('H').width / SCALE;
  if (Math.abs(advH - 6) > 0.6) return false;
  for (let i = 0; i < FCHARS.length; i++) {
    const ch = FCHARS[i];
    hg.font = probe;
    let adv = hg.measureText(ch).width / SCALE;
    let px = 6 * SCALE;
    if (adv > W) { px = Math.floor(6 * SCALE * W / adv); hg.font = `${px}px "${family}"`; adv = W; }
    const off = adv < W ? Math.floor((W - adv) / 2) : 0;
    hg.fillText(ch, (i * W + off) * SCALE, BASE * SCALE);
  }
  const src = hg.getImageData(0, 0, hi.width, hi.height).data;
  const [c, g] = makeCanvas(FCHARS.length * W, H);
  const img = g.createImageData(c.width, H);
  for (let y = 0; y < H; y++) {
    for (let x = 0; x < c.width; x++) {
      const sx = x * SCALE + SCALE / 2, sy = y * SCALE + SCALE / 2;
      if (src[(sy * hi.width + sx) * 4 + 3] > 127) {
        const p = (y * c.width + x) * 4;
        img.data[p] = 255; img.data[p + 1] = 255; img.data[p + 2] = 255; img.data[p + 3] = 255;
      }
    }
  }
  g.putImageData(img, 0, 0);
  fontAtlas = c;
  FW = W; FH = H;
  tintCache.clear();
  return true;
}

function atlas(): HTMLCanvasElement {
  if (fontAtlas) return fontAtlas;
  const BW = 5, BH = 7; // the string font's own cell
  FW = BW; FH = BH;
  const [c, g] = makeCanvas(FCHARS.length * BW, BH);
  const img = g.createImageData(c.width, BH);
  for (let i = 0; i < FCHARS.length; i++) {
    for (let r = 0; r < BH; r++) {
      const bits = FDATA.charCodeAt(i * BH + r) - 48;
      for (let col = 0; col < BW; col++) {
        if (bits & (1 << (BW - 1 - col))) {
          const px = ((r * c.width) + i * BW + col) * 4;
          img.data[px] = 255; img.data[px + 1] = 255; img.data[px + 2] = 255; img.data[px + 3] = 255;
        }
      }
    }
  }
  g.putImageData(img, 0, 0);
  fontAtlas = c;
  return c;
}

function tinted(col: string): HTMLCanvasElement {
  let t = tintCache.get(col);
  if (!t) {
    const src = atlas();
    const [c, g] = makeCanvas(src.width, FH);
    g.drawImage(src, 0, 0);
    g.globalCompositeOperation = 'source-in';
    g.fillStyle = col;
    g.fillRect(0, 0, c.width, FH);
    tintCache.set(col, c);
    t = c;
  }
  return t;
}

export function drawText(ctx: Ctx, str: string, x: number, y: number, col: string, sc = 1): void {
  const at = tinted(col);
  let cx = Math.round(x);
  const cy = Math.round(y);
  for (let i = 0; i < str.length; i++) {
    const ch = str[i];
    let idx = CHARIDX[ch];
    if (idx === undefined && ch !== ' ' && ch.charCodeAt(0) > 127) idx = CHARIDX['?'];
    if (idx !== undefined && ch !== ' ') {
      ctx.drawImage(at, idx * FW, 0, FW, FH, cx, cy, FW * sc, FH * sc);
    }
    cx += ADV * sc;
  }
}

/** Text with a one-pixel drop shadow. */
export function txt(ctx: Ctx, s: string, x: number, y: number, col = '#ffffff', shadow = true, sc = 1): void {
  if (shadow) drawText(ctx, s, x + 1, y + 1, '#0a0a14', sc);
  drawText(ctx, s, x, y, col, sc);
}

export const textW = (str: string, sc = 1): number => str.length * ADV * sc;

export const MAXCOLS = 36;
export const LINES_PER_PAGE = 4;

/** Greedy word wrap. Words longer than `cols` are hard-split. */
export function wrap(str: string, cols = MAXCOLS): string[] {
  const out: string[] = [];
  for (const para of str.split('\n')) {
    if (!para.trim()) { out.push(''); continue; }
    let line = '';
    for (const word of para.split(' ')) {
      if (word.length > cols) {
        if (line.length) { out.push(line); line = ''; }
        for (let i = 0; i < word.length; i += cols) out.push(word.slice(i, i + cols));
        continue;
      }
      if (!line.length) line = word;
      else if ((line + ' ' + word).length <= cols) line += ' ' + word;
      else { out.push(line); line = word; }
    }
    if (line.length) out.push(line);
  }
  return out;
}

export function paginate(lines: string[], per = LINES_PER_PAGE): string[][] {
  const pages: string[][] = [];
  for (let i = 0; i < lines.length; i += per) pages.push(lines.slice(i, i + per));
  return pages.length ? pages : [[]];
}

/** The four-ring SNES dialogue frame with the blue gradient. */
export function panel(ctx: Ctx, x: number, y: number, w: number, h: number): void {
  ctx.fillStyle = '#0a0a14'; ctx.fillRect(x, y, w, h);
  ctx.fillStyle = '#e8e8f4'; ctx.fillRect(x + 1, y + 1, w - 2, h - 2);
  ctx.fillStyle = '#0a0a14'; ctx.fillRect(x + 2, y + 2, w - 4, h - 4);
  const g = ctx.createLinearGradient(0, y, 0, y + h);
  g.addColorStop(0, '#2a3a94'); g.addColorStop(1, '#141c58');
  ctx.fillStyle = g;
  ctx.fillRect(x + 3, y + 3, w - 6, h - 6);
}
