import { useEffect, useRef, type RefObject } from 'react';

const FOCUSABLE = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'iframe',
  '[tabindex]:not([tabindex="-1"])',
  '[contenteditable="true"]',
].join(',');

function focusables(root: HTMLElement): HTMLElement[] {
  const all = Array.from(root.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((el) => !el.closest('fieldset:disabled, [inert], [hidden]'));
  const shown = all.filter((el) => el.getClientRects().length > 0);
  return shown.length ? shown : all;
}

const stack: object[] = [];

let locks = 0;
let saved = { overflow: '', paddingRight: '' };
function lockScroll(): () => void {
  const body = document.body;
  if (locks++ === 0) {
    saved = { overflow: body.style.overflow, paddingRight: body.style.paddingRight };
    const bar = window.innerWidth - document.documentElement.clientWidth;
    body.style.overflow = 'hidden';
    if (bar > 0) body.style.paddingRight = `${bar}px`;
  }
  return () => {
    if (--locks === 0) Object.assign(body.style, saved);
  };
}

export interface DialogOptions {
  modal?: boolean;
  focus?: 'first' | 'self';
}

export function useDialog(ref: RefObject<HTMLElement>, open: boolean, { modal = true, focus = 'first' }: DialogOptions = {}) {
  const opener = useRef<HTMLElement | null>(null);
  if (!open) opener.current = null;
  else if (!opener.current && typeof document !== 'undefined') opener.current = document.activeElement as HTMLElement | null;

  useEffect(() => {
    const el = ref.current;
    if (!open || !el) return;
    const before = opener.current;

    if (!el.contains(document.activeElement)) {
      const first = focus === 'first' ? focusables(el)[0] : undefined;
      if (first) first.focus();
      else {
        if (!el.hasAttribute('tabindex')) el.setAttribute('tabindex', '-1');
        el.focus();
      }
    }

    const entry = {};
    let unlock = () => {};
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Tab' || e.defaultPrevented || stack[stack.length - 1] !== entry) return;
      const list = focusables(el);
      const active = document.activeElement as HTMLElement | null;
      if (!list.length) {
        e.preventDefault();
        el.focus();
        return;
      }
      const inside = !!active && active !== el && el.contains(active);
      const first = list[0];
      const last = list[list.length - 1];
      if (e.shiftKey ? !inside || active === first : !inside || active === last) {
        e.preventDefault();
        (e.shiftKey ? last : first).focus();
      }
    };
    if (modal) {
      stack.push(entry);
      unlock = lockScroll();
      document.addEventListener('keydown', onKey);
    }

    return () => {
      if (modal) {
        stack.splice(stack.indexOf(entry), 1);
        unlock();
        document.removeEventListener('keydown', onKey);
      }
      const now = document.activeElement;
      if (before?.isConnected && before !== document.body && (!now || now === document.body || el.contains(now))) before.focus({ preventScroll: true });
    };
  }, [open, modal, focus]); // eslint-disable-line react-hooks/exhaustive-deps
}
