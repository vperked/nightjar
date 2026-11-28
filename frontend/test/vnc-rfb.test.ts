import { RfbClient, Queue, type RfbState } from '../src/vnc/rfb';
import { vncAuthResponse } from '../src/vnc/des';
import { keysym } from '../src/vnc/keysym';

class FakeImageData {
  constructor(
    public data: Uint8ClampedArray,
    public width: number,
    public height: number,
  ) {}
}

function fakeCanvas() {
  const canvas = document.createElement('canvas');
  let px = new Uint8ClampedArray(0);
  const ctx = {
    fillStyle: '#000',
    fillRect(x: number, y: number, w: number, h: number) {
      const m = /rgb\((\d+),(\d+),(\d+)\)/.exec(this.fillStyle);
      const c = m ? [Number(m[1]), Number(m[2]), Number(m[3])] : [0, 0, 0];
      for (let row = y; row < y + h; row++) for (let col = x; col < x + w; col++) set(col, row, c);
    },
    putImageData(img: FakeImageData, x: number, y: number) {
      for (let row = 0; row < img.height; row++)
        for (let col = 0; col < img.width; col++) {
          const i = (row * img.width + col) * 4;
          set(x + col, y + row, [img.data[i], img.data[i + 1], img.data[i + 2]]);
        }
    },
    drawImage(_src: unknown, sx: number, sy: number, w: number, h: number, dx: number, dy: number) {
      const copy = Array.from({ length: h }, (_, row) => Array.from({ length: w }, (_, col) => at(sx + col, sy + row)));
      copy.forEach((r, row) => r.forEach((c, col) => set(dx + col, dy + row, c)));
    },
  };
  const set = (x: number, y: number, c: number[]) => {
    const i = (y * canvas.width + x) * 4;
    px[i] = c[0];
    px[i + 1] = c[1];
    px[i + 2] = c[2];
  };
  const at = (x: number, y: number) => {
    const i = (y * canvas.width + x) * 4;
    return [px[i], px[i + 1], px[i + 2]];
  };
  let w = 0;
  let h = 0;
  Object.defineProperty(canvas, 'width', { get: () => w, set: (v) => ((w = v), (px = new Uint8ClampedArray(w * h * 4))) });
  Object.defineProperty(canvas, 'height', { get: () => h, set: (v) => ((h = v), (px = new Uint8ClampedArray(w * h * 4))) });
  canvas.getContext = (() => ctx) as unknown as HTMLCanvasElement['getContext'];
  return { canvas, at };
}

class FakeSocket {
  readyState = 1;
  binaryType = '';
  sent: Uint8Array[] = [];
  onmessage: ((e: { data: ArrayBuffer | string }) => void) | null = null;
  onclose: (() => void) | null = null;
  onerror: (() => void) | null = null;
  send(b: Uint8Array) {
    this.sent.push(new Uint8Array(b));
  }
  close() {
    this.readyState = 3;
    this.onclose?.();
  }
  server(bytes: number[] | Uint8Array, oneByOne = false) {
    const b = Uint8Array.from(bytes);
    if (oneByOne) b.forEach((x) => this.onmessage?.({ data: Uint8Array.of(x).buffer }));
    else this.onmessage?.({ data: b.buffer });
  }
}

const u16 = (n: number) => [n >> 8, n & 255];
const u32 = (n: number) => [(n >>> 24) & 255, (n >> 16) & 255, (n >> 8) & 255, n & 255];
const s32 = (n: number) => u32(n >>> 0);
const ascii = (s: string) => Array.from(s, (c) => c.charCodeAt(0));
const px = (r: number, g: number, b: number) => [r, g, b, 0];

function open(width = 32, height = 16, oneByOne = false) {
  (globalThis as unknown as { ImageData: unknown }).ImageData = FakeImageData;
  (globalThis as unknown as { WebSocket: { OPEN: number } }).WebSocket ??= { OPEN: 1 } as never;
  const { canvas, at } = fakeCanvas();
  const sock = new FakeSocket();
  const states: [RfbState, string | undefined][] = [];
  const client = new RfbClient('', canvas, { state: (s, d) => states.push([s, d]) }, sock as unknown as WebSocket);
  sock.server(ascii('RFB 003.008\n'), oneByOne);
  sock.server([2, 1, 2], oneByOne);
  sock.server(u32(0), oneByOne);
  sock.server([...u16(width), ...u16(height), ...new Array(16).fill(0), ...u32(4), ...ascii('desk')], oneByOne);
  return { client, sock, canvas, at, states };
}

describe('the VNC viewer', () => {
  it('opens a 3.8 session with no password, and asks for the screen', () => {
    const { client, sock, states } = open();
    expect(new TextDecoder().decode(sock.sent[0])).toBe('RFB 003.008\n');
    expect(Array.from(sock.sent[1])).toEqual([1]);
    expect(Array.from(sock.sent[2])).toEqual([1]);
    expect(sock.sent[3][0]).toBe(0);
    expect(sock.sent[4][0]).toBe(2);
    expect(Array.from(sock.sent[5])).toEqual([3, 0, 0, 0, 0, 0, ...u16(32), ...u16(16)]);
    expect(client.name).toBe('desk');
    expect(states.at(-1)).toEqual(['connected', undefined]);
  });

  it('logs in with a VNC password', () => {
    (globalThis as unknown as { ImageData: unknown }).ImageData = FakeImageData;
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    const states: RfbState[] = [];
    const client = new RfbClient('', canvas, { state: (s) => states.push(s) }, sock as unknown as WebSocket);
    sock.server(ascii('RFB 003.008\n'));
    sock.server([1, 2]);
    expect(Array.from(sock.sent[1])).toEqual([2]);
    const challenge = Uint8Array.from({ length: 16 }, (_, i) => i * 7);
    sock.server(challenge);
    expect(states.at(-1)).toBe('password');
    client.sendPassword('hunter2');
    expect(Array.from(sock.sent[2])).toEqual(Array.from(vncAuthResponse('hunter2', challenge)));
    sock.server(u32(0));
    sock.server([...u16(8), ...u16(8), ...new Array(16).fill(0), ...u32(0)]);
    expect(states.at(-1)).toBe('connected');
  });

  it('says so when the password is wrong', () => {
    (globalThis as unknown as { ImageData: unknown }).ImageData = FakeImageData;
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    const states: [RfbState, string | undefined][] = [];
    const client = new RfbClient('', canvas, { state: (s, d) => states.push([s, d]) }, sock as unknown as WebSocket);
    sock.server(ascii('RFB 003.008\n'));
    sock.server([1, 2]);
    sock.server(new Uint8Array(16));
    client.sendPassword('nope');
    sock.server([...u32(1), ...u32(21), ...ascii('Authentication failed')]);
    expect(states.at(-1)?.[0]).toBe('closed');
    expect(states.at(-1)?.[1]).toMatch(/Wrong password/);
  });

  it('turns down a server with only logins it cannot do, saying how to fix it', () => {
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    const states: [RfbState, string | undefined][] = [];
    new RfbClient('', canvas, { state: (s, d) => states.push([s, d]) }, sock as unknown as WebSocket);
    sock.server(ascii('RFB 003.008\n'));
    sock.server([1, 19]);
    expect(states.at(-1)?.[1]).toMatch(/SecurityTypes VncAuth/);
  });

  it('speaks 3.3 to an old server', () => {
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    const states: RfbState[] = [];
    new RfbClient('', canvas, { state: (s) => states.push(s) }, sock as unknown as WebSocket);
    sock.server(ascii('RFB 003.003\n'));
    expect(new TextDecoder().decode(sock.sent[0])).toBe('RFB 003.003\n');
    sock.server(u32(1));
    expect(Array.from(sock.sent[1])).toEqual([1]); // RFB 3.3 has no SecurityResult for None
    sock.server([...u16(4), ...u16(4), ...new Array(16).fill(0), ...u32(0)]);
    expect(states.at(-1)).toBe('connected');
  });

  it('shows the dashboard’s reason when the session could not open', () => {
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    const states: [RfbState, string | undefined][] = [];
    new RfbClient('', canvas, { state: (s, d) => states.push([s, d]) }, sock as unknown as WebSocket);
    sock.onmessage?.({ data: JSON.stringify({ error: 'nothing answers on port 5900' }) });
    expect(states.at(-1)).toEqual(['closed', 'nothing answers on port 5900']);
  });

  it('draws Raw, RRE, Hextile and CopyRect, however the bytes are split', () => {
    for (const oneByOne of [false, true]) {
      const { sock, at } = open(32, 16, oneByOne);
      const before = sock.sent.length;
      const raw = [...u16(0), ...u16(0), ...u16(2), ...u16(1), ...s32(0), ...px(255, 0, 0), ...px(0, 255, 0)];
      const rre = [...u16(4), ...u16(0), ...u16(4), ...u16(4), ...s32(2), ...u32(1), ...px(0, 0, 255), ...px(9, 9, 9), ...u16(1), ...u16(1), ...u16(2), ...u16(2)];
      const tile1 = [2 | 4 | 8, ...px(10, 20, 30), ...px(200, 100, 50), 1, (3 << 4) | 4, (1 << 4) | 0];
      const tile2 = [1, ...Array.from({ length: 4 * 8 }, () => px(7, 8, 9)).flat()];
      const hextile = [...u16(8), ...u16(8), ...u16(20), ...u16(8), ...s32(5), ...tile1, ...tile2];
      const copy = [...u16(0), ...u16(10), ...u16(2), ...u16(1), ...s32(1), ...u16(0), ...u16(0)];
      sock.server([0, 0, ...u16(4), ...raw, ...rre, ...hextile, ...copy], oneByOne);

      expect(at(0, 0)).toEqual([255, 0, 0]);
      expect(at(1, 0)).toEqual([0, 255, 0]);
      expect(at(4, 0)).toEqual([0, 0, 255]);
      expect(at(5, 1)).toEqual([9, 9, 9]);
      expect(at(6, 2)).toEqual([9, 9, 9]);
      expect(at(7, 3)).toEqual([0, 0, 255]);
      expect(at(8, 8)).toEqual([10, 20, 30]);
      expect(at(11, 12)).toEqual([200, 100, 50]);
      expect(at(12, 12)).toEqual([200, 100, 50]);
      expect(at(13, 12)).toEqual([10, 20, 30]);
      expect(at(24, 8)).toEqual([7, 8, 9]);
      expect(at(27, 9)).toEqual([7, 8, 9]);
      expect(at(0, 10)).toEqual([255, 0, 0]);
      expect(at(1, 10)).toEqual([0, 255, 0]);
      expect(Array.from(sock.sent.at(-1)!)).toEqual([3, 1, 0, 0, 0, 0, ...u16(32), ...u16(16)]);
      expect(sock.sent.length).toBe(before + 1);
    }
  });

  it('follows the desktop changing size', () => {
    const { sock, canvas, client } = open(32, 16);
    sock.server([0, 0, ...u16(1), ...u16(0), ...u16(0), ...u16(64), ...u16(48), ...s32(-223)]);
    expect([client.width, client.height, canvas.width, canvas.height]).toEqual([64, 48, 64, 48]);
    expect(Array.from(sock.sent.at(-1)!)).toEqual([3, 1, 0, 0, 0, 0, ...u16(64), ...u16(48)]);
  });

  it('passes on the remote clipboard and the bell, and sends keys and Ctrl+Alt+Del', () => {
    (globalThis as unknown as { ImageData: unknown }).ImageData = FakeImageData;
    const { canvas } = fakeCanvas();
    const sock = new FakeSocket();
    let clip = '';
    let bells = 0;
    const client = new RfbClient('', canvas, { clipboard: (t) => (clip = t), bell: () => bells++ }, sock as unknown as WebSocket);
    sock.server(ascii('RFB 003.008\n'));
    sock.server([1, 1]);
    sock.server(u32(0));
    sock.server([...u16(8), ...u16(8), ...new Array(16).fill(0), ...u32(0)]);
    sock.server([3, 0, 0, 0, ...u32(5), ...ascii('héllo'.normalize('NFC')).map((c) => c & 255), 2]);
    expect(clip).toBe('héllo');
    expect(bells).toBe(1);
    const n = sock.sent.length;
    client.ctrlAltDel();
    const keys = sock.sent.slice(n).map((b) => [b[1], new DataView(b.buffer).getUint32(4)]);
    expect(keys).toEqual([
      [1, 0xffe3],
      [1, 0xffe9],
      [1, 0xffff],
      [0, 0xffff],
      [0, 0xffe9],
      [0, 0xffe3],
    ]);
    client.sendClipboard('a€');
    expect(Array.from(sock.sent.at(-1)!)).toEqual([6, 0, 0, 0, ...u32(2), 97, 0x3f]);
  });
});

describe('keysyms', () => {
  it('sends characters as typed and other keys by name', () => {
    expect(keysym({ key: 'a', code: 'KeyA' })).toBe(0x61);
    expect(keysym({ key: 'A', code: 'KeyA' })).toBe(0x41);
    expect(keysym({ key: 'é', code: 'Digit2' })).toBe(0xe9);
    expect(keysym({ key: '€', code: 'KeyE' })).toBe(0x010020ac);
    expect(keysym({ key: 'Enter', code: 'Enter' })).toBe(0xff0d);
    expect(keysym({ key: 'Enter', code: 'NumpadEnter' })).toBe(0xff8d);
    expect(keysym({ key: 'Shift', code: 'ShiftRight' })).toBe(0xffe2);
    expect(keysym({ key: 'F5', code: 'F5' })).toBe(0xffc2);
    expect(keysym({ key: 'Dead', code: 'Quote' })).toBeUndefined();
  });
});

describe('the byte queue', () => {
  it('keeps bytes across pushes that wrap and grow', () => {
    const q = new Queue();
    q.push(new Uint8Array(60000).fill(1));
    q.skip(59990);
    q.push(new Uint8Array(10000).fill(2));
    expect(q.length).toBe(10010);
    expect(q.u8(9)).toBe(1);
    expect(q.u8(10)).toBe(2);
    q.push(new Uint8Array(200000).fill(3));
    expect(q.length).toBe(210010);
    expect(q.u8(10010)).toBe(3);
  });
});
