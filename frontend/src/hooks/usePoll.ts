import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { UnauthorizedError } from '../api/client';

export interface Poll<T> {
  data: T | undefined;
  error: Error | undefined;
  unauthorized: boolean;
  loading: boolean;
  stale: boolean;
  refresh: () => void;
}

const remembered = new Map<unknown, { data: unknown; at: number }>();
const rememberFor = 10 * 60_000;

export function forgetPolls() {
  remembered.clear();
  asking.clear();
}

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

export function usePoll<T>(fetcher: () => Promise<T>, intervalMs: number, enabled = true, key: unknown = fetcher): Poll<T> {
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
    if (changed) {
      const data = recall<T>(key);
      if (data !== undefined) setGot({ data, from: fetcher });
    }
    if (!enabled) return;
    run();
    const id = setInterval(() => {
      if (document.visibilityState !== 'hidden') run();
    }, intervalMs);
    const shown = () => {
      if (document.visibilityState === 'visible' && Date.now() - lastRun.current >= intervalMs) run();
    };
    document.addEventListener('visibilitychange', shown);
    return () => {
      clearInterval(id);
      document.removeEventListener('visibilitychange', shown);
    };
  }, [fetcher, run, intervalMs, enabled]);

  const data = got?.data;
  const stale = got !== undefined && got.from !== fetcher;
  return useMemo(() => ({ data, error, unauthorized, loading, stale, refresh }), [data, error, unauthorized, loading, stale, refresh]);
}
