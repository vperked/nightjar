(function () {
  var d = document.documentElement;
  var status = location.pathname === '/status' || d.dataset.page === 'status';
  var theme = 'dark';
  try {
    var saved = localStorage.getItem('nightjar.theme');
    if (saved === 'light' || saved === 'dark') theme = saved;
    else if (status && window.matchMedia && matchMedia('(prefers-color-scheme: light)').matches) theme = 'light';
  } catch (e) {}
  d.dataset.theme = theme;
  if (!status && window.fetch) {
    try {
      var early = fetch('/api/config', { cache: 'no-store', credentials: 'same-origin' });
      early['catch'](function () {});
      window.__nightjarConfig = early;
    } catch (e) {}
  }
})();
