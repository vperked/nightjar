import { useRef } from 'react';

export function useArrivals(rows: readonly { key: string; at?: number }[], scope = ''): ReadonlySet<string> {
  const seen = useRef<{ scope: string; known: Set<string>; newest: number; arrived: Set<string> } | null>(null);
  let s = seen.current;
  if (!s || s.scope !== scope) {
    s = { scope, known: new Set(rows.map((r) => r.key)), newest: Math.max(0, ...rows.map((r) => r.at ?? 0)), arrived: new Set() };
    seen.current = s;
    return s.arrived;
  }
  for (const r of rows) {
    if (s.known.has(r.key)) continue;
    s.known.add(r.key);
    if (r.at === undefined || r.at > s.newest) s.arrived.add(r.key);
  }
  s.newest = Math.max(s.newest, ...rows.map((r) => r.at ?? 0));
  if (s.arrived.size) {
    const here = new Set(rows.map((r) => r.key));
    for (const k of s.arrived) if (!here.has(k)) s.arrived.delete(k);
  }
  return s.arrived;
}
