import { useEffect, type FocusEvent, type KeyboardEvent, type RefObject } from 'react';

const items = (menu: HTMLElement | null) => Array.from(menu?.querySelectorAll<HTMLElement>('[role^="menuitem"]:not([disabled])') ?? []);

export function useMenu(menu: RefObject<HTMLElement>, button: RefObject<HTMLElement>, open: boolean, setOpen: (open: boolean) => void) {
  useEffect(() => {
    if (open) items(menu.current)[0]?.focus({ preventScroll: true });
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps

  const done = () => {
    setOpen(false);
    button.current?.focus({ preventScroll: true });
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const list = items(menu.current);
    const at = list.indexOf(document.activeElement as HTMLElement);
    const go = (i: number) => {
      e.preventDefault();
      e.stopPropagation();
      list[(i + list.length) % list.length]?.focus();
    };
    if (e.key === 'ArrowDown') go(at + 1);
    else if (e.key === 'ArrowUp') go(at < 0 ? -1 : at - 1);
    else if (e.key === 'Home') go(0);
    else if (e.key === 'End') go(-1);
    else if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      done();
    } else if (e.key === 'Tab') {
      done();
    }
  };

  const onBlur = (e: FocusEvent) => {
    const to = e.relatedTarget as Node | null;
    if (!open || !to || menu.current?.contains(to) || button.current?.contains(to)) return;
    setOpen(false);
  };

  return { onKeyDown, onBlur, done };
}
