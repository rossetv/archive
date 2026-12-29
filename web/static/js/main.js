import { h } from './dom.js';
import { api, ENTRY, onSignedOut, session, setMode, toSignIn } from './api.js';
import { register, start, navigate, current, waiting } from './router.js';
import * as shell from './shell.js';
import { forget, nowFor } from './library/context.js';

// Each screen is its own module, loaded when first visited.
register('library', () => import('./library.js'));
register('doc/:id', () => import('./document.js'));
// The pile of papers grown large is Activity too, by an address of its own.
const activity = () => import('./activity.js');
register('activity/:what?/:id?', activity);
register('review/:id?', activity);
register('trash', () => import('./trash.js'));
register('settings/:page?/:key?', () => import('./settings.js'));
register('login/:step?', () => import('./signin.js'));
register('setup/link/:link', () => import('./setup.js'));
register('setup/:step?', () => import('./setup.js'));
register('recover/:recovery', () => import('./setup.js'));
register('invite/:token', () => import('./setup.js'));

const frame = shell.mount(document.getElementById('app'));

// Whoever this page has shown. Its screens and pending requests hold what they saw, so anyone else gets a fresh page.
let person = null;

function setMe(me) {
  if (me && person && me.user.id !== person) {
    // Stops uploads, drops unsaved changes and empties the page: a leave-page question from any of them would
    // keep the old page up.
    dispatchEvent(new Event('archive:signout'));
    document.body.replaceChildren();
    if (!location.hash.startsWith('#/login')) history.replaceState(null, '', '#/library');
    location.reload();
    return new Promise(() => {});
  }
  if (me) {
    person = me.user.id;
    // A page left by one person is opened plain for the next.
    if (nowFor(person) && !ENTRY.test(location.hash)) history.replaceState(null, '', '#/library');
  }
  shell.setMe(me);
  // Read by boot.js on the next load.
  try {
    if (me) localStorage.setItem('archive-signed-in', '1');
    else localStorage.removeItem('archive-signed-in');
  } catch { /* private mode */ }
  return undefined;
}

// Only a 401 means signed out; any other failure keeps who is signed in, or is the caller's to show.
async function loadMe() {
  let me = null;
  try {
    me = await api.get('/api/me');
  } catch (e) {
    if (e.status !== 401) {
      if (shell.me()) return;
      throw e;
    }
  }
  await setMe(me);
}

onSignedOut(() => {
  const was = shell.me();
  if (!was) return null;
  return import('./signin.js').then(async (signin) => {
    if (was.mode === 'sso') return signin.offerReload();
    // The gateway may have been switched on since this page asked who is signed in.
    const on = await signin.methods();
    if (on.mode === 'sso') {
      setMode(on.mode);
      return signin.offerReload();
    }
    if (!await signin.signInAgain(was, on)) {
      toSignIn(was.user.id);
      shell.setMe(null);
      // Last: changing the address has the Library keep its place while someone is still signed in.
      forget();
      return false;
    }
    await setMe(await api.get('/api/me', { ask: false }));
    return true;
  });
});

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
  // The line over a phone's tabs, for the page that has something to put there.
  navLine: frame.navLine,
  // Screens that change who is signed in (sign-in, setup) or what is flagged call this.
  refreshMe: loadMe,
};

// The count in the navigation follows what a rules page finds and settles.
addEventListener('archive:rules', () => { loadMe().catch(() => {}); });
// And what was settled meanwhile, on coming back to the window. Only the count is taken, unless somebody else has
// signed in since; a session that has ended is left to the page's own requests to say.
document.addEventListener('visibilitychange', () => {
  if (document.hidden || !shell.me()) return;
  api.get('/api/me', { ask: false })
    .then((me) => (me.user.id === person ? shell.setActivityCount(me.activity_count || 0) : setMe(me)), () => {});
});

let pause = 2000;
let failedAt = 0;

// Keeps asking, less often each time, until the server answers; then runs back.
function cantReach(back) {
  if (Date.now() - failedAt > 60000) pause = 2000;
  failedAt = Date.now();
  let timer;
  let trying = false;
  const show = (on) => {
    trying = on;
    again.setAttribute('aria-disabled', on);
    again.setAttribute('aria-busy', on);
    if (on) again.prepend(spinner);
    else spinner.remove();
  };
  const attempt = async () => {
    if (trying || !el.isConnected) return;
    clearTimeout(timer);
    show(true);
    try {
      await api.get('/healthz');
    } catch {
      failedAt = Date.now();
      show(false);
      wait();
      return;
    }
    // Left trying: what comes back takes this screen's place.
    back();
  };
  const wait = () => {
    timer = setTimeout(attempt, pause);
    pause = Math.min(pause * 2, 30000);
  };
  const spinner = h('span', { class: 'spinner', 'aria-hidden': 'true' });
  const again = h('button', { type: 'button', class: 'btn', onclick: attempt }, 'Try again');
  const el = h('div', { class: 'column' }, h('div', { class: 'empty', role: 'alert' },
    h('h2', null, 'Can’t reach the archive'),
    h('p', null, 'It may be restarting. This page keeps trying and comes back by itself.'),
    h('div', { class: 'actions' }, again)));
  wait();
  return el;
}

function unavailable(problem, retry) {
  if (problem === 'unreachable') return cantReach(retry);
  const unknown = problem === 'unknown';
  return h('div', { class: 'column' }, h('div', { class: 'empty' },
    h('h2', null, unknown ? 'There’s no page here' : 'This page couldn’t load'),
    h('p', null, unknown ? 'Check the address, or go back to the library.' : 'Try again, or go back to the library.'),
    h('div', { class: 'actions' },
      !unknown && h('button', { type: 'button', class: 'btn', onclick: retry }, 'Try again'),
      h('a', { class: 'btn', href: '#/library' }, 'Go to the library'))));
}

// The address that was opened, when setting up a way to sign in was put in its place.
const OPENED = 'archive-opened';

const allow = (next, newlyOpened) => {
  // An entry somebody else left opens plain: the words and filters in its address and state are theirs.
  const who = shell.me()?.user.id;
  if (who && !ENTRY.test('#/' + next.name)) {
    if ((history.state.person ?? who) !== who) {
      history.replaceState({ n: history.state.n }, '', location.hash.split('?')[0]);
      next.hash = location.hash;
    }
    history.replaceState({ ...history.state, person: who }, '');
  }
  // Setup ends at the library, finished or put off: go on to what was opened instead.
  if (next.hash === '#/library' && current()?.name === 'setup') {
    const opened = session.get(OPENED);
    session.drop(OPENED);
    if (opened && opened !== next.hash) {
      location.replace(opened);
      return false;
    }
  }
  if (shell.me() || ENTRY.test('#/' + next.name)) return true;
  toSignIn(undefined, newlyOpened);
  return false;
};

const styled = shell.loadStyles('signin');

async function boot() {
  const spinner = waiting();
  let settled = false;
  styled.then(() => { if (!settled) document.body.append(spinner); });
  try {
    await loadMe();
  } catch {
    spinner.remove();
    shell.setMe(null);
    frame.entryRoot.replaceChildren(cantReach(boot));
    return;
  } finally {
    settled = true;
  }
  await styled;
  frame.entryRoot.replaceChildren();
  // With no way to sign in again, setting one up comes before the page that was asked for.
  const who = shell.me();
  if (who?.needs_method && !who.recovery && !ENTRY.test(location.hash)) {
    session.set(OPENED, location.hash);
    history.replaceState(null, '', '#/setup');
  }
  await start({ root: shell.rootFor, ctx, onChange: shell.routeChanged, allow, unavailable, spinner });
}

await boot();
