// Runs before first paint so the loading screen has the right colours: the toggle's theme, else
// night for the dashboard and the visitor's setting on the status page (as startingTheme in
// src/theme.ts). A file because the page's policy allows no inline script.
(function () {
  var d = document.documentElement;
  // The status page: /status, or wherever the server marked it (its own domain or a chosen path).
  var status = location.pathname === '/status' || d.dataset.page === 'status';
  var theme = 'dark';
  try {
    var saved = localStorage.getItem('nightjar.theme');
    if (saved === 'light' || saved === 'dark') theme = saved;
    else if (status && window.matchMedia && matchMedia('(prefers-color-scheme: light)').matches) theme = 'light';
  } catch (e) {
    /* storage unavailable */
  }
  d.dataset.theme = theme;
  // Ask for the config here so the request runs alongside the app's script download; the app takes
  // this answer for its first look (earlyConfig in src/api/client.ts). The status page needs no
  // config.
  if (!status && window.fetch) {
    try {
      var early = fetch('/api/config', { cache: 'no-store', credentials: 'same-origin' });
      early['catch'](function () {});
      window.__nightjarConfig = early;
    } catch (e) {
      /* no fetch: the app asks itself */
    }
  }
})();
