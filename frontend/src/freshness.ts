import { useEffect, useRef, useState } from 'react';
import { writesPending } from './api/client';

const ENTRY = /\/assets\/index-[\w-]+\.js/;
const EVERY = 10 * 60_000;

export const buildIn = (text: string | null | undefined) => text?.match(ENTRY)?.[0] ?? '';

const loadedBuild = () => buildIn(document.querySelector<HTMLScriptElement>('script[type="module"][src*="/assets/index-"]')?.getAttribute('src'));

async function liveBuild(): Promise<string> {
  const res = await fetch(import.meta.env.BASE_URL || '/', { cache: 'no-store', credentials: 'same-origin' });
  return res.ok ? buildIn(await res.text()) : '';
}

let typed = false;
const onInput = (e: Event) => {
  const t = e.target as HTMLElement | null;
  if (t && (t.matches('input, textarea, select') || t.isContentEditable)) typed = true;
};
const onPick = (e: Event) => {
  const t = e.target as HTMLElement | null;
  if (t?.closest?.('form')) typed = true;
};

let drafts = 0;

export function useUnsaved(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return;
    drafts++;
    return () => {
      drafts--;
    };
  }, [dirty]);
}

export const safe = () => !typed && drafts === 0 && !writesPending();

export function useNewBuild(path: string): boolean {
  const [stale, setStale] = useState(false);
  const staleRef = useRef(false);

  useEffect(() => {
    const mine = loadedBuild();
    if (!mine) return;
    let busy = false;
    const check = async () => {
      if (busy || staleRef.current) return;
      busy = true;
      try {
        const live = await liveBuild();
        if (live && live !== mine) {
          staleRef.current = true;
          setStale(true);
          if (document.visibilityState === 'hidden' && safe()) window.location.reload();
        }
      } catch {
      } finally {
        busy = false;
      }
    };
    const onVisible = () => {
      if (document.visibilityState !== 'visible') return;
      if (staleRef.current && safe()) window.location.reload();
      else void check();
    };
    const timer = window.setInterval(check, EVERY);
    document.addEventListener('visibilitychange', onVisible);
    document.addEventListener('input', onInput, true);
    document.addEventListener('change', onInput, true);
    document.addEventListener('pointerdown', onPick, true);
    document.addEventListener('click', onPick, true);
    window.addEventListener('online', check);
    void check();
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisible);
      document.removeEventListener('input', onInput, true);
      document.removeEventListener('change', onInput, true);
      document.removeEventListener('pointerdown', onPick, true);
      document.removeEventListener('click', onPick, true);
      window.removeEventListener('online', check);
    };
  }, []);

  const first = useRef(true);
  useEffect(() => {
    if (first.current) {
      first.current = false;
      return;
    }
    if (staleRef.current && !writesPending()) window.location.reload();
    typed = false;
  }, [path]);

  return stale;
}
