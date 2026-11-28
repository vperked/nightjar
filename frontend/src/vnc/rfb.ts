// VNC viewer: the RFB protocol (RFC 6143, versions 3.3–3.8) over the dashboard's WebSocket.
// Supports no-auth and VNC password logins and the Raw, CopyRect, RRE and Hextile encodings.

import { vncAuthResponse } from './des';
import { charKeysym, keysym, XK } from './keysym';

/** Session state reported through {@link RfbEvents.state}. */
export type RfbState = 'connecting' | 'password' | 'connected' | 'closed';

/** Callbacks for session events. */
export interface RfbEvents {
  /** detail explains an unrequested close. */
  state: (state: RfbState, detail?: string) => void;
  resize: (width: number, height: number) => void;
  name: (name: string) => void;
  clipboard: (text: string) => void;
  bell: () => void;
}

const Enc = { Raw: 0, CopyRect: 1, RRE: 2, Hextile: 5, LastRect: -224, DesktopSize: -223, Cursor: -239 } as const;

const ENCODINGS = [Enc.CopyRect, Enc.Hextile, Enc.RRE, Enc.Raw, Enc.DesktopSize, Enc.LastRect, Enc.Cursor];

const SEC_NONE = 1;
const SEC_VNC = 2;

/** Byte buffer of received, unparsed data. Views it returns are valid until the next push. */
export class Queue {
  private buf = new Uint8Array(64 << 10);
  private start = 0;
  private end = 0;

  get length() {
    return this.end - this.start;
  }

  push(chunk: Uint8Array) {
    if (this.end + chunk.length > this.buf.length) {
      const len = this.length;
      if (len + chunk.length > this.buf.length) {
        const bigger = new Uint8Array(Math.max(this.buf.length * 2, len + chunk.length));
        bigger.set(this.buf.subarray(this.start, this.end));
        this.buf = bigger;
      } else {
        this.buf.copyWithin(0, this.start, this.end);
      }
      this.start = 0;
      this.end = len;
    }
    this.buf.set(chunk, this.end);
    this.end += chunk.length;
  }

  u8(at = 0) {
    return this.buf[this.start + at];
  }
  u16(at = 0) {
    return (this.u8(at) << 8) | this.u8(at + 1);
  }
  u32(at = 0) {
    return ((this.u8(at) << 24) | (this.u8(at + 1) << 16) | (this.u8(at + 2) << 8) | this.u8(at + 3)) >>> 0;
  }
  s32(at = 0) {
    return this.u32(at) | 0;
  }
  view(n: number, at = 0) {
    return this.buf.subarray(this.start + at, this.start + at + n);
  }
  skip(n: number) {
    this.start += n;
    if (this.start === this.end) this.start = this.end = 0;
  }
  take(n: number) {
    const v = this.view(n);
    this.skip(n);
    return v;
  }
}

const latin1 = (b: Uint8Array) => Array.from(b, (c) => String.fromCharCode(c)).join('');

interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
  enc: number;
  done: number;
  // Hextile colours carry over from tile to tile.
  bg: [number, number, number];
  fg: [number, number, number];
}

type Stage = 'version' | 'security-types' | 'security-33' | 'challenge' | 'password' | 'security-result' | 'failure-reason' | 'server-init' | 'normal';

/** A VNC session drawing to a canvas and taking its mouse and keyboard input. */
export class RfbClient {
  width = 0;
  height = 0;
  name = '';

  private ws: WebSocket;
  private q = new Queue();
  private stage: Stage = 'version';
  private minor = 8;
  private secType = 0;
  private challenge?: Uint8Array;
  private ctx: CanvasRenderingContext2D;
  private rects = 0;
  private rect: Rect | null = null;
  private closedWhy = '';
  private finished = false;
  private pressed = new Map<string, number>();
  private mask = 0;
  private lastMove = { x: -1, y: -1 };
  private off: (() => void)[] = [];

  constructor(
    url: string,
    private canvas: HTMLCanvasElement,
    private on: Partial<RfbEvents> = {},
    socket?: WebSocket,
  ) {
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('This browser cannot draw the desktop');
    this.ctx = ctx;
    this.ws = socket ?? new WebSocket(url, ['binary']);
    this.ws.binaryType = 'arraybuffer';
    this.ws.onmessage = (e) => this.receive(e.data);
    this.ws.onclose = () => this.closed(this.closedWhy || (this.stage === 'normal' ? 'The remote desktop closed' : 'The connection closed before the desktop opened'));
    this.ws.onerror = () => (this.closedWhy ||= 'Could not reach the dashboard’s remote-desktop connection');
    this.on.state?.('connecting');
  }

  /** Feeds incoming data: binary RFB bytes, or a JSON `{error}` text message from the dashboard. */
  receive(data: ArrayBuffer | string) {
    if (this.finished) return;
    if (typeof data === 'string') {
      try {
        const msg = JSON.parse(data) as { error?: string };
        if (msg.error) this.fail(msg.error);
      } catch {}
      return;
    }
    this.q.push(new Uint8Array(data));
    try {
      while (!this.finished && this.step()) {}
    } catch (e) {
      this.fail(e instanceof Error ? e.message : String(e));
    }
  }

  private step(): boolean {
    const q = this.q;
    switch (this.stage) {
      case 'version': {
        if (q.length < 12) return false;
        const v = latin1(q.take(12));
        const m = /^RFB (\d{3})\.(\d{3})\n$/.exec(v);
        if (!m) throw new Error('That port did not answer like a VNC server');
        const major = Number(m[1]);
        const minor = Number(m[2]);
        this.minor = major > 3 || minor >= 8 ? 8 : minor >= 7 ? 7 : 3;
        this.send(new TextEncoder().encode(`RFB 003.00${this.minor}\n`));
        this.stage = this.minor === 3 ? 'security-33' : 'security-types';
        return true;
      }
      case 'security-33': {
        if (q.length < 4) return false;
        const t = q.u32();
        q.skip(4);
        if (t === 0) {
          this.stage = 'failure-reason';
          return true;
        }
        return this.chooseSecurity([t]);
      }
      case 'security-types': {
        if (q.length < 1) return false;
        const n = q.u8();
        if (n === 0) {
          q.skip(1);
          this.stage = 'failure-reason';
          return true;
        }
        if (q.length < 1 + n) return false;
        q.skip(1);
        return this.chooseSecurity(Array.from(q.take(n)));
      }
      case 'challenge': {
        if (q.length < 16) return false;
        this.challenge = q.take(16).slice();
        this.stage = 'password';
        this.on.state?.('password');
        return false;
      }
      case 'password':
        return false;
      case 'security-result': {
        if (q.length < 4) return false;
        const r = q.u32();
        q.skip(4);
        if (r === 0) {
          this.send(new Uint8Array([1]));
          this.stage = 'server-init';
          return true;
        }
        if (this.minor === 8) {
          this.stage = 'failure-reason';
          return true;
        }
        throw new Error(this.secType === SEC_VNC ? 'Wrong password' : 'The VNC server turned the login down');
      }
      case 'failure-reason': {
        if (q.length < 4) return false;
        const n = q.u32();
        if (q.length < 4 + n) return false;
        q.skip(4);
        const why = latin1(q.take(n)).trim();
        throw new Error(this.secType === SEC_VNC && /auth|password/i.test(why) ? `Wrong password (${why})` : why || 'The VNC server turned the login down');
      }
      case 'server-init': {
        if (q.length < 24) return false;
        const n = q.u32(20);
        if (q.length < 24 + n) return false;
        this.resize(q.u16(0), q.u16(2));
        q.skip(24);
        this.name = new TextDecoder().decode(q.take(n));
        this.on.name?.(this.name);
        this.setPixelFormat();
        this.setEncodings();
        this.requestUpdate(false);
        this.stage = 'normal';
        this.attach();
        this.on.state?.('connected');
        return true;
      }
      case 'normal':
        return this.rects > 0 || this.rect ? this.stepUpdate() : this.stepMessage();
    }
  }

  private chooseSecurity(types: number[]): boolean {
    const t = types.includes(SEC_NONE) ? SEC_NONE : types.includes(SEC_VNC) ? SEC_VNC : 0;
    if (!t) {
      throw new Error(
        `The VNC server only offers logins this viewer cannot do (security types ${types.join(', ')}). Set it to use a VNC password: for TigerVNC, -SecurityTypes VncAuth; for x11vnc, -rfbauth.`,
      );
    }
    this.secType = t;
    if (this.minor !== 3) this.send(new Uint8Array([t]));
    if (t === SEC_VNC) this.stage = 'challenge';
    else this.stage = this.minor === 8 ? 'security-result' : 'server-init';
    if (this.stage === 'server-init') this.send(new Uint8Array([1]));
    return true;
  }

  /** Answers the server's VNC password challenge. */
  sendPassword(password: string) {
    if (this.stage !== 'password' || !this.challenge) return;
    this.send(vncAuthResponse(password, this.challenge));
    this.challenge = undefined;
    this.stage = 'security-result';
    this.on.state?.('connecting');
    this.receive(new ArrayBuffer(0));
  }

  private stepMessage(): boolean {
    const q = this.q;
    if (q.length < 1) return false;
    switch (q.u8()) {
      case 0:
        if (q.length < 4) return false;
        this.rects = q.u16(2);
        q.skip(4);
        if (this.rects === 0) this.requestUpdate(true);
        return true;
      case 1: {
        if (q.length < 6) return false;
        const n = q.u16(4);
        if (q.length < 6 + n * 6) return false;
        q.skip(6 + n * 6);
        return true;
      }
      case 2:
        q.skip(1);
        this.on.bell?.();
        return true;
      case 3: {
        if (q.length < 8) return false;
        const n = q.u32(4);
        if (q.length < 8 + n) return false;
        q.skip(8);
        this.on.clipboard?.(latin1(q.take(n)));
        return true;
      }
      default:
        throw new Error(`The VNC server sent a message this viewer does not know (${q.u8()})`);
    }
  }

  private stepUpdate(): boolean {
    const q = this.q;
    if (!this.rect) {
      if (q.length < 12) return false;
      this.rect = { x: q.u16(0), y: q.u16(2), w: q.u16(4), h: q.u16(6), enc: q.s32(8), done: 0, bg: [0, 0, 0], fg: [0, 0, 0] };
      q.skip(12);
    }
    const r = this.rect;
    let finished: boolean | 'more';
    switch (r.enc) {
      case Enc.Raw:
        finished = this.raw(r);
        break;
      case Enc.CopyRect:
        if (q.length < 4) return false;
        if (r.w && r.h) this.ctx.drawImage(this.canvas, q.u16(0), q.u16(2), r.w, r.h, r.x, r.y, r.w, r.h);
        q.skip(4);
        finished = true;
        break;
      case Enc.RRE:
        finished = this.rre(r);
        break;
      case Enc.Hextile:
        finished = this.hextile(r);
        break;
      case Enc.DesktopSize:
        this.resize(r.w, r.h);
        finished = true;
        break;
      case Enc.Cursor:
        finished = this.cursor(r);
        break;
      case Enc.LastRect:
        this.rects = 1;
        finished = true;
        break;
      default:
        throw new Error(`The VNC server sent pixels in an encoding this viewer did not ask for (${r.enc})`);
    }
    if (finished === 'more') return true;
    if (!finished) return false;
    this.rect = null;
    this.rects--;
    if (this.rects === 0) this.requestUpdate(true);
    return true;
  }

  private raw(r: Rect): boolean | 'more' {
    const row = r.w * 4;
    if (row === 0 || r.h === 0) return true;
    const rows = Math.min(r.h - r.done, Math.floor(this.q.length / row));
    if (rows === 0) return false;
    const px = new Uint8ClampedArray(this.q.take(rows * row));
    for (let i = 3; i < px.length; i += 4) px[i] = 255;
    this.ctx.putImageData(new ImageData(px, r.w, rows), r.x, r.y + r.done);
    r.done += rows;
    return r.done === r.h ? true : 'more';
  }

  private rre(r: Rect): boolean {
    const q = this.q;
    if (q.length < 8) return false;
    const n = q.u32();
    if (q.length < 8 + n * 12) return false;
    this.fill(r.x, r.y, r.w, r.h, q.u8(4), q.u8(5), q.u8(6));
    for (let i = 0, at = 8; i < n; i++, at += 12) {
      this.fill(r.x + q.u16(at + 4), r.y + q.u16(at + 6), q.u16(at + 8), q.u16(at + 10), q.u8(at), q.u8(at + 1), q.u8(at + 2));
    }
    q.skip(8 + n * 12);
    return true;
  }

  private fill(x: number, y: number, w: number, h: number, red: number, green: number, blue: number) {
    this.ctx.fillStyle = `rgb(${red},${green},${blue})`;
    this.ctx.fillRect(x, y, w, h);
  }

  private hextile(r: Rect): boolean | 'more' {
    const q = this.q;
    const across = Math.ceil(r.w / 16);
    const total = across * Math.ceil(r.h / 16);
    let progressed = false;
    while (r.done < total) {
      const tx = (r.done % across) * 16;
      const ty = Math.floor(r.done / across) * 16;
      const tw = Math.min(16, r.w - tx);
      const th = Math.min(16, r.h - ty);
      if (q.length < 1) break;
      const sub = q.u8();
      let need = 1;
      if (sub & 1) {
        need += tw * th * 4;
      } else {
        if (sub & 2) need += 4;
        if (sub & 4) need += 4;
        if (sub & 8) {
          if (q.length < need + 1) break;
          need += 1 + q.u8(need) * (sub & 16 ? 6 : 2);
        }
      }
      if (q.length < need) break;
      const px = new Uint8ClampedArray(tw * th * 4);
      if (sub & 1) {
        px.set(q.view(tw * th * 4, 1));
        for (let i = 3; i < px.length; i += 4) px[i] = 255;
      } else {
        let at = 1;
        if (sub & 2) {
          r.bg = [q.u8(at), q.u8(at + 1), q.u8(at + 2)];
          at += 4;
        }
        if (sub & 4) {
          r.fg = [q.u8(at), q.u8(at + 1), q.u8(at + 2)];
          at += 4;
        }
        paint(px, tw, 0, 0, tw, th, r.bg);
        if (sub & 8) {
          const n = q.u8(at++);
          for (let i = 0; i < n; i++) {
            let c = r.fg;
            if (sub & 16) {
              c = [q.u8(at), q.u8(at + 1), q.u8(at + 2)];
              at += 4;
            }
            const xy = q.u8(at);
            const wh = q.u8(at + 1);
            at += 2;
            paint(px, tw, xy >> 4, xy & 15, (wh >> 4) + 1, (wh & 15) + 1, c);
          }
        }
      }
      q.skip(need);
      this.ctx.putImageData(new ImageData(px, tw, th), r.x + tx, r.y + ty);
      r.done++;
      progressed = true;
    }
    if (r.done === total) return true;
    return progressed ? 'more' : false;
  }

  private cursor(r: Rect): boolean {
    const bytes = r.w * r.h * 4;
    const maskRow = (r.w + 7) >> 3;
    if (this.q.length < bytes + maskRow * r.h) return false;
    if (r.w === 0 || r.h === 0) {
      this.canvas.style.cursor = 'none';
      return true;
    }
    const px = new Uint8ClampedArray(this.q.take(bytes));
    const mask = this.q.take(maskRow * r.h);
    for (let y = 0; y < r.h; y++) {
      for (let x = 0; x < r.w; x++) {
        px[(y * r.w + x) * 4 + 3] = mask[y * maskRow + (x >> 3)] & (0x80 >> (x & 7)) ? 255 : 0;
      }
    }
    try {
      const c = document.createElement('canvas');
      c.width = r.w;
      c.height = r.h;
      c.getContext('2d')?.putImageData(new ImageData(px, r.w, r.h), 0, 0);
      this.canvas.style.cursor = `url(${c.toDataURL()}) ${r.x} ${r.y}, default`;
    } catch {
      this.canvas.style.cursor = 'default';
    }
    return true;
  }

  private resize(w: number, h: number) {
    this.width = w;
    this.height = h;
    this.canvas.width = w;
    this.canvas.height = h;
    this.ctx.fillStyle = '#000';
    this.ctx.fillRect(0, 0, w, h);
    this.on.resize?.(w, h);
  }

  private send(b: Uint8Array) {
    if (this.ws.readyState === WebSocket.OPEN) this.ws.send(b);
  }

  private setPixelFormat() {
    // 32bpp little-endian, red in the low byte, so pixels land in canvas RGBA order.
    this.send(new Uint8Array([0, 0, 0, 0, 32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0]));
  }

  private setEncodings() {
    const b = new DataView(new ArrayBuffer(4 + ENCODINGS.length * 4));
    b.setUint8(0, 2);
    b.setUint16(2, ENCODINGS.length);
    ENCODINGS.forEach((e, i) => b.setInt32(4 + i * 4, e));
    this.send(new Uint8Array(b.buffer));
  }

  private requestUpdate(incremental: boolean) {
    const b = new DataView(new ArrayBuffer(10));
    b.setUint8(0, 3);
    b.setUint8(1, incremental ? 1 : 0);
    b.setUint16(6, this.width);
    b.setUint16(8, this.height);
    this.send(new Uint8Array(b.buffer));
  }

  /** Presses or releases a key by X11 keysym. */
  key(sym: number, down: boolean) {
    if (this.stage !== 'normal') return;
    const b = new DataView(new ArrayBuffer(8));
    b.setUint8(0, 4);
    b.setUint8(1, down ? 1 : 0);
    b.setUint32(4, sym);
    this.send(new Uint8Array(b.buffer));
  }

  /** Moves the pointer with a VNC button mask (1 left, 2 middle, 4 right, 8/16 wheel). */
  pointer(x: number, y: number, buttons: number) {
    if (this.stage !== 'normal') return;
    const b = new DataView(new ArrayBuffer(6));
    b.setUint8(0, 5);
    b.setUint8(1, buttons);
    b.setUint16(2, Math.max(0, Math.min(this.width - 1, x)));
    b.setUint16(4, Math.max(0, Math.min(this.height - 1, y)));
    this.send(new Uint8Array(b.buffer));
  }

  /** Sets the remote clipboard. RFB carries Latin-1, so other characters become "?". */
  sendClipboard(text: string) {
    if (this.stage !== 'normal') return;
    const chars = Array.from(text, (c) => (c.codePointAt(0)! <= 0xff ? c.codePointAt(0)! : 0x3f));
    const b = new Uint8Array(8 + chars.length);
    new DataView(b.buffer).setUint32(4, chars.length);
    b[0] = 6;
    b.set(chars, 8);
    this.send(b);
  }

  /** Types text key by key, for places where pasting doesn't work. */
  typeText(text: string) {
    for (const ch of text) {
      const sym = charKeysym(ch.codePointAt(0)!);
      this.key(sym, true);
      this.key(sym, false);
    }
  }

  ctrlAltDel() {
    for (const k of [XK.Control_L, XK.Alt_L, XK.Delete]) this.key(k, true);
    for (const k of [XK.Delete, XK.Alt_L, XK.Control_L]) this.key(k, false);
  }

  private attach() {
    const c = this.canvas;
    const at = (e: MouseEvent) => {
      const box = c.getBoundingClientRect();
      return { x: Math.floor(((e.clientX - box.left) * this.width) / box.width), y: Math.floor(((e.clientY - box.top) * this.height) / box.height) };
    };
    // Browser buttons (left 1, right 2, middle 4) to VNC's (left 1, middle 2, right 4).
    const vncButtons = (b: number) => (b & 1) | ((b & 4) >> 1) | ((b & 2) << 1);
    const move = (e: PointerEvent) => {
      const p = at(e);
      const mask = vncButtons(e.buttons);
      if (p.x === this.lastMove.x && p.y === this.lastMove.y && mask === this.mask) return;
      this.lastMove = p;
      this.mask = mask;
      this.pointer(p.x, p.y, mask);
    };
    const press = (e: PointerEvent) => {
      c.focus();
      c.setPointerCapture?.(e.pointerId);
      e.preventDefault();
      move(e);
    };
    const release = (e: PointerEvent) => {
      e.preventDefault();
      move(e);
    };
    let wheelAcc = 0;
    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      wheelAcc += e.deltaMode === 1 ? e.deltaY * 40 : e.deltaY;
      const p = at(e);
      while (Math.abs(wheelAcc) >= 50) {
        const bit = wheelAcc < 0 ? 8 : 16;
        this.pointer(p.x, p.y, this.mask | bit);
        this.pointer(p.x, p.y, this.mask);
        wheelAcc -= Math.sign(wheelAcc) * 50;
      }
    };
    const keydown = (e: KeyboardEvent) => {
      const sym = keysym(e);
      if (sym === undefined) return;
      e.preventDefault();
      this.pressed.set(e.code || e.key, sym);
      this.key(sym, true);
    };
    const keyup = (e: KeyboardEvent) => {
      const id = e.code || e.key;
      const sym = this.pressed.get(id) ?? keysym(e);
      if (sym === undefined) return;
      e.preventDefault();
      this.pressed.delete(id);
      this.key(sym, false);
    };
    // Release held keys on blur, or they stay down on the server.
    const blur = () => this.releaseKeys();
    const noMenu = (e: Event) => e.preventDefault();
    const listen = <K extends keyof HTMLElementEventMap>(type: K, fn: (e: HTMLElementEventMap[K]) => void, opts?: AddEventListenerOptions) => {
      c.addEventListener(type, fn, opts);
      this.off.push(() => c.removeEventListener(type, fn, opts));
    };
    listen('pointermove', move);
    listen('pointerdown', press);
    listen('pointerup', release);
    listen('wheel', wheel, { passive: false });
    listen('keydown', keydown);
    listen('keyup', keyup);
    listen('blur', blur);
    listen('contextmenu', noMenu);
  }

  releaseKeys() {
    for (const sym of this.pressed.values()) this.key(sym, false);
    this.pressed.clear();
  }

  disconnect() {
    if (this.finished) return;
    this.releaseKeys();
    this.closedWhy = '';
    this.finish('closed');
    this.ws.close();
  }

  private fail(why: string) {
    this.closedWhy = why;
    this.finish('closed', why);
    this.ws.close();
  }

  private closed(why: string) {
    this.finish('closed', why);
  }

  private finish(state: RfbState, detail?: string) {
    if (this.finished) return;
    this.finished = true;
    this.stage = 'version';
    for (const off of this.off) off();
    this.off = [];
    this.canvas.style.cursor = '';
    this.on.state?.(state, detail);
  }
}

function paint(px: Uint8ClampedArray, tw: number, x: number, y: number, w: number, h: number, [red, green, blue]: [number, number, number]) {
  for (let row = y; row < y + h; row++) {
    for (let col = x; col < x + w; col++) {
      const i = (row * tw + col) * 4;
      px[i] = red;
      px[i + 1] = green;
      px[i + 2] = blue;
      px[i + 3] = 255;
    }
  }
}
