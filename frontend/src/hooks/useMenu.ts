import { useEffect, type FocusEvent, type KeyboardEvent, type RefObject } from 'react';

// The items of a menu, in order, skipping disabled ones.
const items = (menu: HTMLElement | null) => Array.from(menu?.querySelectorAll<HTMLElement>('[role^="menuitem"]:not([disabled])') ?? []);

/**
 * useMenu gives a menu button menu keyboard behaviour: opening focuses the first item, arrows, Home
 * and End move between items, Escape closes back onto the button, Tab closes and continues from the
 * button, and focus leaving closes it. done() closes after choosing an item, returning focus to the
 * button.
 */
export function useMenu(menu: RefObject<HTMLElement>, button: RefObject<HTMLElement>, open: boolean, setOpen: (open: boolean) => void) {
  useEffect(() => {
    if (open) items(menu.current)[0]?.focus({ preventScroll: true });
  }, [open]);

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
      // Only this menu closes, not a sheet or row it sits in.
      e.preventDefault();
      e.stopPropagation();
      done();
    } else if (e.key === 'Tab') {
      // The Tab itself then moves on from the button, as from a closed menu.
      done();
    }
  };

  // Focus leaving for somewhere else closes the menu. Focus going nowhere (a click on the menu's
  // text, the window losing focus) does not; click-away is handled separately.
  const onBlur = (e: FocusEvent) => {
    const to = e.relatedTarget as Node | null;
    if (!open || !to || menu.current?.contains(to) || button.current?.contains(to)) return;
    setOpen(false);
  };

  return { onKeyDown, onBlur, done };
}
