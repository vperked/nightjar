import { useSyncExternalStore } from 'react';
import { useConfig } from './api/ConfigContext';
import type { Appearance } from './api/types';

export const DEFAULT_APPEARANCE: Appearance = { style: 'matrix', charts: '', density: 'comfortable', css: '' };

let preview: Appearance | null = null;
const listeners = new Set<() => void>();

export function previewAppearance(a: Appearance | null) {
  preview = a;
  listeners.forEach((l) => l());
}

const subscribe = (l: () => void) => {
  listeners.add(l);
  return () => listeners.delete(l);
};

export function useAppearance(): Appearance {
  const saved = useConfig()?.appearance;
  const draft = useSyncExternalStore(subscribe, () => preview);
  return draft ?? saved ?? DEFAULT_APPEARANCE;
}

export const chartsOf = (a: Appearance): 'dots' | 'lines' => a.charts || 'lines';

export const useCharts = () => chartsOf(useAppearance());
