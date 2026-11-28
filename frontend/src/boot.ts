export function bootDone(): void {
  const el = document.getElementById('boot');
  if (!el || el.classList.contains('gone')) return;
  el.classList.add('gone');
  el.removeAttribute('role');
  const remove = () => el.remove();
  el.addEventListener('transitionend', remove, { once: true });
  window.setTimeout(remove, 600);
}

export function onStatusPage(path: string): boolean {
  return path === '/status' || document.documentElement.dataset.page === 'status';
}
