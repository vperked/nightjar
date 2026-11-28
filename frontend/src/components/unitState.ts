import type { Unit } from '../api/types';

export type Tone = 'good' | 'warn' | 'crit' | 'busy' | 'idle';

export function verdict(u: Unit): [Tone, string] {
  if (u.sub === 'auto-restart') return ['crit', 'Restarting'];
  if (u.active === 'failed') return [u.ignored ? 'idle' : 'crit', u.ignored ? 'Failed (ignored)' : 'Failed'];
  if (u.flapping) return ['warn', 'Unstable'];
  if (u.active === 'activating' || u.active === 'reloading') return ['busy', 'Starting'];
  if (u.active === 'deactivating') return ['busy', 'Stopping'];
  if (u.active === 'active') return u.sub === 'exited' ? ['idle', 'Done'] : ['good', 'Running'];
  return ['idle', 'Stopped'];
}

export const isProblem = (u: Unit) => !u.ignored && (u.active === 'failed' || u.sub === 'auto-restart' || !!u.flapping);
