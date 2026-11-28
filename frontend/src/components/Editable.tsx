import type { ReactNode } from 'react';
import { useCanEdit } from '../api/ConfigContext';

export function Editable({ children, fallback = null }: { children: ReactNode; fallback?: ReactNode }) {
  return <>{useCanEdit() ? children : fallback}</>;
}
