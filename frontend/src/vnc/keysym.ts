const NAMED: Record<string, number> = {
  Backspace: 0xff08,
  Tab: 0xff09,
  Enter: 0xff0d,
  Escape: 0xff1b,
  Delete: 0xffff,
  Home: 0xff50,
  ArrowLeft: 0xff51,
  ArrowUp: 0xff52,
  ArrowRight: 0xff53,
  ArrowDown: 0xff54,
  PageUp: 0xff55,
  PageDown: 0xff56,
  End: 0xff57,
  Insert: 0xff63,
  Pause: 0xff13,
  ScrollLock: 0xff14,
  PrintScreen: 0xff61,
  ContextMenu: 0xff67,
  NumLock: 0xff7f,
  CapsLock: 0xffe5,
  AltGraph: 0xfe03,
};

const BY_CODE: Record<string, number> = {
  ShiftLeft: 0xffe1,
  ShiftRight: 0xffe2,
  ControlLeft: 0xffe3,
  ControlRight: 0xffe4,
  AltLeft: 0xffe9,
  AltRight: 0xffea,
  MetaLeft: 0xffeb,
  MetaRight: 0xffec,
  OSLeft: 0xffeb,
  OSRight: 0xffec,
  NumpadEnter: 0xff8d,
};

export const XK = { Control_L: 0xffe3, Alt_L: 0xffe9, Delete: 0xffff, Super_L: 0xffeb, Tab: 0xff09, Escape: 0xff1b, Return: 0xff0d };

export function keysym(e: { key: string; code: string }): number | undefined {
  if (e.code === 'AltRight' && e.key === 'AltGraph') return NAMED.AltGraph;
  const byCode = BY_CODE[e.code];
  if (byCode !== undefined) return byCode;
  const named = NAMED[e.key];
  if (named !== undefined) return named;
  const f = /^F(\d{1,2})$/.exec(e.key);
  if (f) {
    const n = Number(f[1]);
    if (n >= 1 && n <= 24) return 0xffbe + n - 1;
  }
  const chars = [...e.key];
  if (chars.length === 1) return charKeysym(chars[0].codePointAt(0)!);
  return undefined;
}

export function charKeysym(cp: number): number {
  if ((cp >= 0x20 && cp <= 0x7e) || (cp >= 0xa0 && cp <= 0xff)) return cp;
  if (cp === 0x0a || cp === 0x0d) return XK.Return;
  if (cp === 0x09) return XK.Tab;
  return 0x01000000 | cp;
}
