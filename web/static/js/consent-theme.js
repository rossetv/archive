// A classic script so the theme is set before the first paint; the key is the shell's.
let chosen = null;
try { chosen = localStorage.getItem('archive-theme'); } catch { /* private mode: dark */ }
document.documentElement.dataset.theme = chosen === 'light' ? 'light' : 'dark';
