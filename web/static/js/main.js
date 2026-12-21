import { h } from './dom.js';
import { api } from './api.js';
import { register, start, navigate } from './router.js';
import * as shell from './shell.js';

// Each screen is its own module, loaded when first visited.
register('library', () => import('./library.js'));
register('doc/:id', () => import('./document.js'));
register('activity', () => import('./activity.js'));
register('trash', () => import('./trash.js'));
register('settings/:page?', () => import('./settings.js'));
register('login/:step?', () => import('./signin.js'));
register('setup/link/:link', () => import('./setup.js'));
register('setup/:step?', () => import('./setup.js'));
register('recover/:recovery', () => import('./setup.js'));
register('invite/:token', () => import('./setup.js'));

const frame = shell.mount(document.getElementById('app'));

async function loadMe() {
  try {
    shell.setMe(await api.get('/api/me'));
  } catch {
    shell.setMe(null);
  }
}

const ctx = {
  api,
  navigate,
  toast: shell.toast,
  sheet: shell.sheet,
  menu: shell.openMenu,
  can: shell.can,
  me: shell.me,
  isAdmin: shell.isAdmin,
  theme: shell.theme,
  setTheme: shell.setTheme,
  setActivityCount: shell.setActivityCount,
  barHost: frame.barHost,
  // Screens that change who is signed in (sign-in, setup) or what is flagged call this.
  refreshMe: loadMe,
};

function unavailable() {
  return h('div', { class: 'column' }, h('div', { class: 'empty' },
    h('h2', null, 'This page isn’t available'),
    h('p', null, 'It may not be set up yet. You can go back to the library.'),
    h('a', { class: 'btn', href: '#/library' }, 'Go to the library')));
}

await loadMe();
await start({ root: shell.rootFor, ctx, onChange: shell.routeChanged, unavailable });
