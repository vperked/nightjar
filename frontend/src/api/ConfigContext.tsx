import { createContext, useContext } from 'react';
import type { AppConfig } from './types';

export const ConfigContext = createContext<AppConfig | undefined>(undefined);

export const useConfig = () => useContext(ConfigContext);

export const useCanEdit = () => useContext(ConfigContext)?.account?.role !== 'viewer';

export const browserZone = () => {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'your time zone';
  } catch {
    return 'your time zone';
  }
};

export function useServerZone() {
  return zoneOf(useContext(ConfigContext)?.time_zone);
}

export function zoneOf(tz: { name: string; offset: number } | undefined) {
  if (!tz) return undefined;
  const here = -new Date().getTimezoneOffset() * 60;
  return { name: tz.name, shift: Math.round((here - tz.offset) / 60) };
}
