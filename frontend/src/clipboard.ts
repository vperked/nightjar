import { useCallback, useEffect, useRef, useState, type RefObject } from 'react';

export type Copied = 'copied' | 'selected' | 'failed';

function viaTextarea(text: string): boolean {
  if (typeof document.execCommand !== 'function') return false;
  const active = document.activeElement as HTMLElement | null;
  const ta = document.createElement('textarea');
  ta.value = text;
  ta.setAttribute('readonly', '');
  ta.setAttribute('aria-hidden', 'true');
  Object.assign(ta.style, { position: 'fixed', top: '0', left: '0', width: '1px', height: '1px', opacity: '0', pointerEvents: 'none' });
  document.body.appendChild(ta);
  ta.focus({ preventScroll: true });
  ta.select();
  let ok = false;
  try {
    ok = document.execCommand('copy');
  } catch {
    ok = false;
  }
  ta.remove();
  active?.focus?.({ preventScroll: true });
  return ok;
}

function selectText(el: Element): boolean {
  const sel = window.getSelection();
  if (!sel) return false;
  const range = document.createRange();
  range.selectNodeContents(el);
  sel.removeAllRanges();
  sel.addRange(range);
  return true;
}

export async function copyText(text: string, show?: Element | null): Promise<Copied> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text);
      return 'copied';
    }
  } catch {}
  if (viaTextarea(text)) return 'copied';
  return show && selectText(show) ? 'selected' : 'failed';
}

const copyKeys = () => (/Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent) ? '⌘C' : 'Ctrl+C');

export function useCopy(text: string, show?: RefObject<Element | null>) {
  const [state, setState] = useState<Copied | ''>('');
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = useCallback(async () => {
    const got = await copyText(text, show?.current);
    setState(got);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState(''), got === 'copied' ? 1600 : 4000);
    return got;
  }, [text, show]);
  const label = (idle = 'Copy') => (state === 'copied' ? 'Copied' : state === 'selected' ? `Press ${copyKeys()}` : state === 'failed' ? 'Could not copy' : idle);
  return { state, copy, label };
}
