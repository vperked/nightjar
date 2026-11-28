export type Theme = 'light' | 'dark';

export function startingTheme(): Theme {
  try {
    const saved = localStorage.getItem('nightjar.theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {}
  if (window.location.pathname === '/status') return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
  return 'dark';
}
