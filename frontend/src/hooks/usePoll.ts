import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { UnauthorizedError } from '../api/client';

export interface Poll<T> {
  data: T | undefined;
  error: Error | undefined;
  unauthorized: boolean;
  loading: boolean;
  /**
   * True while data is the last fetcher's (a range just changed and the reply is not in), so a page
   * labelling data with its range can show loading instead of old numbers under a new label.
   */
  stale: boolean;
  refresh: () => void;
}

// remembered is each poll's last answer by key, so a page opened again shows it at once while a
// fresh answer is fetched. Answers older than rememberFor are not shown. Emptied on sign-in or
// sign-out so one account never sees another's data.
const remembered = new Map<unknown, { data: unknown; at: number }>();
const rememberFor = 10 * 60_000;

export function forgetPolls() {
  remembered.clear();
  asking.clear();
}

// asking is each poll's in-flight request by key, so components polling the same thing share one
// request. A refresh sends its own: one already out may predate the change.
const asking = new Map<unknown, Promise<unknown>>();

function ask<T>(key: unknown, fetcher: () => Promise<T>, fresh: boolean): Promise<T> {
  const out = asking.get(key) as Promise<T> | undefined;
  if (out && !fresh) return out;
  const p = fetcher();
  asking.set(key, p);
  const done = () => {
    if (asking.get(key) === p) asking.delete(key);
  };
  p.then(done, done);
  return p;
}

const recall = <T>(key: unknown): T | undefined => {
  const hit = remembered.get(key);
  return hit && Date.now() - hit.at < rememberFor ? (hit.data as T) : undefined;
};

/**
 * Fetches now and every intervalMs, pausing while the tab is hidden. fetcher must be stable; key
 * identifies the data for caching between visits (pass one for fetchers created in a component).
 */
export function usePoll<T>(fetcher: () => Promise<T>, intervalMs: number, enabled = true, key: unknown = fetcher): Poll<T> {
  // data remembers which fetcher it came from, for stale.
  const [got, setGot] = useState<{ data: T; from: () => Promise<T> } | undefined>(() => {
    const data = recall<T>(key);
    return data === undefined ? undefined : { data, from: fetcher };
  });
  const [error, setError] = useState<Error>();
  const [unauthorized, setUnauthorized] = useState(false);
  const [loading, setLoading] = useState(() => recall(key) === undefined);
  const current = useRef(fetcher);
  const keyOf = useRef(key);
  const lastRun = useRef(0);
  const inFlight = useRef<() => Promise<T>>();
  const again = useRef(false);

  // Fetches unless a request for this fetcher is already out. A refresh asked for meanwhile goes
  // out once that one settles, since its reply may predate the change.
  const run = useCallback(async (refresh = false) => {
    const f = current.current;
    if (inFlight.current === f) {
      if (refresh) again.current = true;
      return;
    }
    inFlight.current = f;
    again.current = false;
    lastRun.current = Date.now();
    const k = keyOf.current;
    try {
      const next = await ask(k, f, refresh);
      if (current.current !== f || again.current) return;
      remembered.set(k, { data: next, at: Date.now() });
      setGot({ data: next, from: f });
      setError(undefined);
      setUnauthorized(false);
    } catch (e) {
      if (current.current !== f || again.current) return;
      if (e instanceof UnauthorizedError) setUnauthorized(true);
      setError(e as Error);
    } finally {
      if (inFlight.current === f) inFlight.current = undefined;
      if (current.current === f) {
        if (again.current) void run(true);
        else setLoading(false);
      }
    }
  }, []);
  const refresh = useCallback(() => void run(true), [run]);

  useEffect(() => {
    const changed = current.current !== fetcher;
    current.current = fetcher;
    keyOf.current = key;
    // A new fetcher whose answer was seen before shows it now, rather than the last fetcher's as
    // stale.
    if (changed) {
      const data = recall<T>(key);
      if (data !== undefined) setGot({ data, from: fetcher });
    }
    if (!enabled) return;
    run();
    const id = setInterval(() => {
      if (document.visibilityState !== 'hidden') run();
    }, intervalMs);
    // Coming back to the tab after missing a turn fetches at once.
    const shown = () => {
      if (document.visibilityState === 'visible' && Date.now() - lastRun.current >= intervalMs) run();
    };
    document.addEventListener('visibilitychange', shown);
    return () => {
      clearInterval(id);
      document.removeEventListener('visibilitychange', shown);
    };
    // key goes with the fetcher: a new key alone (same fetcher) asks for nothing new.
  }, [fetcher, run, intervalMs, enabled]);

  // Data is kept when the fetcher changes, so pages that ignore stale do not flicker. The result
  // only changes with what it says, so a context passing it on does not redraw every reader.
  const data = got?.data;
  const stale = got !== undefined && got.from !== fetcher;
  return useMemo(() => ({ data, error, unauthorized, loading, stale, refresh }), [data, error, unauthorized, loading, stale, refresh]);
}
