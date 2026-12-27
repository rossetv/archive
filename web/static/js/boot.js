// The theme, set before the first paint: a plain script, so it runs ahead of every module.
(() => {
  // The modules each page loads, written here by the server. Asked for at once, only for the page in the address.
  const NEEDS = /*needs*/{};
  const [page = 'library', sub] = location.hash.replace(/^#\/?/, '').split('?')[0].split('/').filter(Boolean);
  // The bare address is the Library's, and signed out it shows sign-in: its modules wait unless someone was
  // signed in here last time, which the session cookie cannot tell a script.
  let known = false;
  try { known = localStorage.getItem('archive-signed-in') !== null; } catch { /* private mode */ }
  const needs = page === 'library' && !known ? [] : [page, `${page}/${sub}`].flatMap((key) => (Object.hasOwn(NEEDS, key) ? NEEDS[key] : []));
  for (const name of needs) document.head.append(Object.assign(document.createElement('link'), { rel: 'modulepreload', href: '/js/' + name + '.js' }));

  const KEY = 'archive-theme';
  const lightSystem = matchMedia('(prefers-color-scheme: light)');
  let chosen = 'dark';
  try { chosen = localStorage.getItem(KEY) || chosen; } catch { /* private mode */ }

  function apply() {
    const root = document.documentElement;
    root.dataset.switching = '';
    root.dataset.theme = chosen === 'system' ? (lightSystem.matches ? 'light' : 'dark') : chosen === 'light' ? 'light' : 'dark';
    // Reading a size has the new colours computed while nothing may ease.
    void root.offsetWidth;
    delete root.dataset.switching;
    // The browser's own bars, and the standalone app's, take the page colour.
    document.querySelector('meta[name="theme-color"]').content = getComputedStyle(root).getPropertyValue('--colour-bg').trim();
    // The server renders the Claude connection page, which runs no script, so it reads the theme here.
    document.cookie = `theme=${window.archiveTheme.get()}; Path=/; Max-Age=31536000; SameSite=Lax${location.protocol === 'https:' ? '; Secure' : ''}`;
    dispatchEvent(new Event('archive-theme'));
  }

  lightSystem.addEventListener('change', apply);
  addEventListener('storage', (e) => { if (e.key === KEY) { chosen = e.newValue || 'dark'; apply(); } });
  window.archiveTheme = {
    get: () => (chosen === 'light' || chosen === 'system' ? chosen : 'dark'),
    set: (t) => {
      chosen = t;
      try { localStorage.setItem(KEY, t); } catch { /* private mode: lasts until reload */ }
      // A cross-fade, where the browser can; the choice itself is made already.
      if (!document.startViewTransition || matchMedia('(prefers-reduced-motion: reduce)').matches) {
        apply();
        return;
      }
      // It starts from the next frame drawn, which may be long in coming: skipped, it makes the change at once.
      const late = setTimeout(() => fade.skipTransition(), 300);
      const fade = document.startViewTransition(() => { clearTimeout(late); apply(); });
      // A fade that is skipped, by this or by the next choice, is no error.
      fade.ready.catch(() => {});
    },
  };
  apply();
})();
