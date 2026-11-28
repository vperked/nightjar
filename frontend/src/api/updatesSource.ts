import { useEffect, useState } from 'react';
import { usePoll, type Poll } from '../hooks/usePoll';
import { api } from './client';
import type { UpdateSettings, UpdateSpec, UpdateTarget, UpdatesResponse } from './types';
import { useRunToasts, useUpdates } from './UpdatesContext';

export interface UpdatesSource {
  key: string;
  name: string;
  host?: string;
  load: () => Promise<UpdatesResponse>;
  save: (spec: UpdateSpec, isNew: boolean) => Promise<{ target: UpdateTarget }>;
  remove: (id: string) => Promise<void>;
  check: (id?: string) => Promise<{ queued: boolean }>;
  apply: (id: string) => Promise<{ queued: boolean }>;
  detect: () => Promise<{ added: UpdateTarget[] | null }>;
  saveSettings?: (s: UpdateSettings) => Promise<UpdatesResponse>;
}

export const localUpdates: UpdatesSource = {
  key: 'local',
  name: 'this machine',
  load: api.updates,
  save: api.saveUpdate,
  remove: api.deleteUpdate,
  check: api.checkUpdates,
  apply: api.applyUpdate,
  detect: api.detectUpdates,
};

export const hostUpdates = (h: { id: string; name: string }): UpdatesSource => ({
  key: h.id,
  name: h.name,
  host: h.id,
  load: () => api.hostUpdates(h.id),
  save: (spec, isNew) => api.saveHostUpdate(h.id, spec, isNew),
  remove: (id) => api.deleteHostUpdate(h.id, id),
  check: (id) => api.checkHostUpdates(h.id, id),
  apply: (id) => api.applyHostUpdate(h.id, id),
  detect: () => api.detectHostUpdates(h.id),
  saveSettings: (s) => api.saveHostUpdateSettings(h.id, s),
});

export function useUpdatesOf(source: UpdatesSource): Poll<UpdatesResponse> {
  const local = useUpdates();
  const remote = !!source.host;
  const [fast, setFast] = useState(false);
  const poll = usePoll(source.load, fast ? 5000 : 30000, remote);
  const busy = remote && !!poll.data && (poll.data.checking || poll.data.targets.some((t) => t.busy));
  useEffect(() => setFast(busy), [busy]);
  useRunToasts(remote ? poll.data : undefined, source.name);
  return remote ? poll : local;
}
