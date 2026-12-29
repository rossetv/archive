// The frame every screen sits in: glass top bar and navigation, theme, keyboard.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, emptyCache, setMode } from './api.js';
import { navigate, canLeave } from './router.js';
import { leaveFor, reloadAt } from './steps.js';
import { openMenu, closeMenu } from './menu.js';
import { sheet, closeSheet, closeSheetOnMove } from './sheet.js';
import { toast, host as messageHost } from './toast.js';
import { libraryAddress } from './library/context.js';
import { openPicker, uploadFiles, listenForUploads, uploading, unsent } from './upload.js';

export { openMenu, closeMenu, sheet, closeSheet, toast, uploadFiles };

const state = { me: null, route: { name: '' }, waiting: 0, searching: null };
const phone = matchMedia('(width < 700px)');
const parts = {};

/* ---------- who may do what ---------- */

// /api/me sends perms as a list of names: view, download, upload, edit, trash, restore, empty_trash, manage_settings, manage_users.
export function can(perm) {
  const p = state.me && state.me.perms;
  return Array.isArray(p) && p.includes(perm);
}

export const me = () => state.me;
export const isAdmin = () => can('manage_settings');

/* ---------- theme ---------- */

// boot.js holds the choice: 'dark', 'light' or 'system'.
export const theme = () => window.archiveTheme.get();
export const setTheme = (t) => window.archiveTheme.set(t);

const styles = new Map();

// A link that failed has no sheet, or one whose rules may not be read.
function loaded(link) {
  try { return link.sheet.cssRules.length > 0; } catch { return false; }
}

// A screen's own stylesheet, added once the first time it is shown; one that failed is asked for again.
export function loadStyles(name) {
  const href = `/css/${name}.css`;
  if (!styles.has(href)) {
    const old = document.querySelector(`link[href="${href}"]`);
    if (old && loaded(old)) return Promise.resolve();
    styles.set(href, new Promise((resolve) => {
      // WebKit hands a second link to the same address the first one's failure without asking again.
      const link = h('link', { rel: 'stylesheet', href: old ? href + '?again' : href });
      link.onload = resolve;
      link.onerror = () => { styles.delete(href); link.remove(); resolve(); };
      // In its old place, so that the order of the rules stays.
      if (old) old.replaceWith(link);
      else document.head.append(link);
    }));
  }
  return styles.get(href);
}

/* ---------- the frame ---------- */

// Resolves true to go on; every other way of closing the question keeps the uploads.
function askToStop(going, lost) {
  return new Promise((resolve) => {
    let stop = false;
    let box;
    const close = () => box.close();
    const files = (n) => `${n} ${n === 1 ? 'file' : 'files'}`;
    const was = lost === 1 ? 'was' : 'were';
    let title = `${files(lost)} ${was} not sent`;
    if (going) title = `${files(going)} ${going === 1 ? 'is' : 'are'} still uploading${lost ? ` and ${lost} ${was} not sent` : ''}`;
    const content = document.createDocumentFragment();
    content.append(
      h('div', { class: 'panel-head' }, h('h2', null, title), h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close'))),
      h('p', { class: 'desc' }, going ? 'Signing out stops the upload.' : 'Signing out means choosing them again to send them.'),
      h('div', { class: 'panel-foot' },
        h('button', { type: 'button', class: 'btn', onclick: close }, going ? 'Keep uploading' : 'Stay signed in'),
        h('button', { type: 'button', class: 'btn danger', onclick: () => { stop = true; close(); } }, going ? 'Sign out and stop them' : 'Sign out anyway')));
    box = sheet(content, { label: title, onClose: () => resolve(stop) });
  });
}

// The gateway's own sign-out; only there behind one.
export const GATEWAY_SIGN_OUT = '/cdn-cgi/access/logout';

// The message about a sign-out that failed: one at a time.
let failure;

export async function signOut(then = '#/login') {
  const going = uploading();
  const lost = unsent();
  if ((going || lost) && !await askToStop(going, lost)) return;
  // Asked before the session ends: afterwards nothing could be saved, and staying would mean signed out.
  if (!await canLeave()) return;
  // A session already over is signed out: no reason to ask to sign in again.
  try {
    await api.post('/api/logout', {}, { ask: false });
  } catch (e) {
    if (e.status !== 401) {
      failure?.close();
      failure = toast('Signing out failed. You’re still signed in.', { kind: 'bad', sticky: true, dismiss: () => {}, action: { label: 'Try again', fn: () => signOut(then) } });
      return;
    }
  }
  emptyCache();
  // The next person to sign in here does not carry on someone else's setup.
  try { localStorage.removeItem('archive-setup'); } catch { /* nothing kept */ }
  const gateway = state.me?.mode === 'sso';
  // Stops uploads and drops unsaved changes, and with them their leave-page questions.
  dispatchEvent(new Event('archive:signout'));
  state.me = null;
  renderChrome();
  // Behind a gateway, ending only our session would sign the person straight back in.
  if (gateway) {
    // Back may bring this page out of the browser's cache, with what it showed.
    addEventListener('pageshow', (e) => { if (e.persisted) location.reload(); });
    await leaveFor(GATEWAY_SIGN_OUT);
  } else await reloadAt(then);
}

function accountMenu(e) {
  const u = state.me.user || {};
  const t = theme();
  const recovering = Boolean(state.me.recovery);
  // A phone's bar has no room for these.
  const rare = phone.matches && !recovering ? [
    mayTrash() && { label: 'Trash', icon: 'trash', fn: () => navigate('#/trash') },
    { label: 'Settings', icon: 'settings', fn: () => navigate('#/settings') },
    { sep: true },
  ] : [];
  openMenu(e.currentTarget, [
    ...rare,
    { label: 'You', icon: 'user', fn: () => navigate('#/settings/account') },
    recovering && isAdmin() && { label: 'Sign-in', icon: 'key', fn: () => navigate('#/settings/signin') },
    { sep: true },
    { title: 'Appearance' },
    { row: 'Appearance', items: [['dark', 'Dark'], ['light', 'Light'], ['system', 'System']].map(([v, label]) => ({ label, checked: t === v, fn: () => setTheme(v) })) },
    { sep: true },
    { label: 'Sign out', icon: 'sign-out', fn: () => signOut() },
  ].filter(Boolean), h('div', { class: 'm-head' }, h('div', { class: 'strong' }, u.name || ''), h('div', { class: 'fn t2' }, u.email || '')));
  // A menu starts on its checked item, which here would skip past the account.
  document.querySelector('.menu .m-item').focus();
}

function initials(u) {
  if (u.initials) return u.initials;
  return (u.name || '?').split(/\s+/).map((w) => Array.from(w)[0]).slice(0, 2).join('').toUpperCase();
}

function healthPill() {
  // Activity and Settings say it themselves, at the head of the page.
  if (['activity', 'review', 'settings'].includes(state.route.name)) return null;
  const w = state.me.warnings || [];
  if (!w.length) return null;
  const one = w.length === 1;
  const text = one ? w[0].summary : `${w.length} things need attention`;
  const href = (one && w[0].link) || '#/settings/overview';
  return h('a', { class: 'top-tool glass health', href, title: text },
    h('span', { class: 'dot' }), h('span', { class: 'lbl health-lbl' }, text), h('span', { class: 'vh' }, text));
}

const mayTrash = () => can('view') && (can('restore') || can('empty_trash'));

// The Library with the keyboard in its search box, from any page.
function openSearch() {
  const there = state.route.name === 'library';
  // Pressed again while it is held already.
  if (there && state.searching) return;
  // Nobody takes it up while the Library is still on its way.
  if (there && !dispatchEvent(new CustomEvent('archive:search', { cancelable: true }))) return;
  // A phone raises its keyboard only for a box focused by the press itself: this one holds it until the Library's is there.
  const hold = h('input', { class: 'vh', type: 'search', 'aria-label': 'Search', style: 'position:fixed;top:0;font-size:16px' });
  let asking = false;
  hold.addEventListener('blur', (e) => {
    if (asking) return;
    const box = e.relatedTarget;
    // The page being left asks first: the wish to search waits for the answer.
    if (box?.closest?.('.overlay, .asked')) {
      asking = true;
      // A turn later, when the question up is the one canLeave() answers with: asked at once, it puts a second.
      Promise.resolve().then(canLeave).then((ok) => {
        asking = false;
        if (ok) return hold.focus({ preventScroll: true });
        // Whoever asked may have put the keyboard back where it was typing.
        if ([hold, document.body].includes(document.activeElement)) parts.page.focus({ preventScroll: true });
        state.searching = null;
        hold.remove();
      });
      return;
    }
    state.searching = null;
    hold.remove();
    // What was typed before the box was there goes into it, after it has selected what it held.
    if (box?.id === 'q' && hold.value) {
      queueMicrotask(() => {
        box.value = hold.value;
        box.dispatchEvent(new Event('input'));
      });
    }
  });
  document.body.append(hold);
  state.searching = hold;
  hold.focus({ preventScroll: true });
  // From a document's page, to where its way back to the Library leads.
  if (!there) navigate(state.route.name === 'doc' ? libraryAddress() : '#/library');
  // Should the Library's code not load, no keyboard is left up over the card that says so.
  import('./library.js').catch(() => hold.blur());
}

// Whether the Library is being opened to search it.
export const searchAsked = () => state.searching !== null;

// One button for the life of the page: an open menu hangs from it across redraws.
function accountButton(u) {
  parts.account ||= h('button', { type: 'button', class: 'user-trigger glass', 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: accountMenu });
  parts.account.setAttribute('aria-label', 'Account: ' + (u.name || ''));
  parts.account.textContent = initials(u);
  const on = ['trash', 'settings'].includes(state.route.name);
  parts.account.classList.toggle('on', on);
  // A phone's bar has no link to these, so the button that leads there says it is the current one.
  if (on && phone.matches) parts.account.setAttribute('aria-current', 'page');
  else parts.account.removeAttribute('aria-current');
  return parts.account;
}

function renderChrome() {
  const { chrome, nav, entry } = parts;
  const route = state.route.name;
  const entryMode = !state.me || route === 'login' || route === 'setup' || route === 'invite' || route === 'recover';
  document.body.classList.toggle('on-doc', route === 'doc');
  entry.hidden = !entryMode;
  parts.page.hidden = entryMode;
  chrome.hidden = entryMode;
  if (entryMode) return;

  const u = state.me.user || {};
  const recovering = Boolean(state.me.recovery);
  // What has the keyboard in the bar keeps it: the account button is put back, the others are made anew.
  const held = parts.top.contains(document.activeElement) && [...document.activeElement.classList].filter((c) => c !== 'on');
  const topbar = clear(parts.top);
  topbar.append(h('a', { class: 'brand', href: recovering ? '#/settings/account' : '#/library' }, h('span', { class: 'brand-mark', 'aria-hidden': 'true' }), 'Archive'));
  topbar.append(h('div', { class: 'top-end' },
    !recovering && healthPill(),
    !recovering && can('upload') && h('button', { type: 'button', class: 'top-tool glass add', 'aria-label': 'Upload', onclick: openPicker }, icon('upload', 's'), h('span', { class: 'lbl' }, 'Upload')),
    accountButton(u)));
  if (held) topbar.querySelector(`.${held.join('.')}`)?.focus({ preventScroll: true });

  // A recovery session may fix sign-in and nothing else.
  const tabs = recovering ? [['settings', 'Settings']] : [['library', 'Library']];
  if (!recovering && can('view')) tabs.push(['activity', 'Activity']);
  if (!recovering && can('view')) tabs.push(['search', 'Search', openSearch]);
  if (!recovering && can('upload')) tabs.push(['plus', 'Add', openPicker]);
  if (!recovering && mayTrash()) tabs.push(['trash', 'Trash']);
  if (!recovering) tabs.push(['settings', 'Settings']);
  drawNav(nav, tabs);
}

// The tab to light. A document lies under Trash where its line above the title leads back there, which is so only
// for whoever may open the Trash. A phone's bar has no Trash.
function tabOn() {
  const route = state.route.name;
  if (route !== 'doc') return route === 'review' ? 'activity' : route;
  if (phone.matches) return 'library';
  const back = parts.page.querySelector('.along .back');
  if (back) return back.getAttribute('href').startsWith('#/trash') ? 'trash' : 'library';
  // Not drawn yet: the light stays where it is, so that it does not slide away and back.
  const gone = parts.page.querySelector('.column > .empty');
  return (!gone && parts.nav.querySelector('a.on')?.dataset.tab) || 'library';
}

// On a phone the buttons take the place of the pages seldom opened, which the account menu then holds.
// The tabs stay the same elements from page to page, so that the lit piece can slide and the focus stays.
function drawNav(nav, tabs) {
  const names = tabs.map(([k]) => k).join();
  if (nav.dataset.tabs !== names) {
    nav.dataset.tabs = names;
    const rare = tabs.length > 1 ? ['trash', 'settings'] : [];
    const links = tabs.map(([k, label, fn]) => (fn ? h('button', { type: 'button', class: 'phone-only', onclick: fn }, icon(k), h('span', null, label))
      : h('a', { href: '#/' + k, 'data-tab': k, class: rare.includes(k) && 'wide-only' }, icon(k), h('span', null, label))));
    // Only the row is emptied: the line above it is a page's to fill.
    clear(parts.row).append(parts.lit, ...links);
    // Their sizes change with the window's width and the arrival of a font.
    for (const a of links) parts.sizes.observe(a);
  }
  const activity = nav.querySelector('a[data-tab="activity"]');
  activity?.querySelector('.n')?.remove();
  if (state.waiting > 0) activity?.append(h('span', { class: 'n', 'aria-label': state.waiting + ' waiting' }, state.waiting));
  mark();
}

function mark() {
  const on = tabOn();
  for (const a of parts.nav.querySelectorAll('a')) {
    const lit = a.dataset.tab === on;
    a.classList.toggle('on', lit);
    if (lit) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  light();
}

// Puts the lit piece under the tab that is on; it slides there only from another tab.
function light() {
  const { nav, lit } = parts;
  const a = nav.querySelector('a.on');
  if (!a?.offsetWidth) {
    lit.hidden = true;
    lit.classList.remove('slides');
    return;
  }
  lit.hidden = false;
  lit.style.width = `${a.offsetWidth}px`;
  lit.style.transform = `translateX(${a.offsetLeft}px)`;
  if (lit.classList.contains('slides')) return;
  // Placed before it may ease.
  void lit.offsetWidth;
  lit.classList.add('slides');
}

export function setActivityCount(n) {
  // Said by a page that has just asked the server what is new.
  dispatchEvent(new Event('archive:count'));
  // A redraw on every poll would be for nothing.
  if (n === state.waiting) return;
  state.waiting = n;
  if (parts.nav) renderChrome();
}

export function setMe(me) {
  state.me = me;
  if (me) {
    state.waiting = me.activity_count || 0;
    setMode(me.mode);
  }
  renderChrome();
  // A page that marks what is failing marks it again.
  dispatchEvent(new Event('archive:me'));
}

const TITLES = {
  library: 'Library', doc: 'Document', activity: 'Activity', review: 'Review', trash: 'Trash', settings: 'Settings',
  login: 'Sign in', setup: 'Set up', invite: 'Join', recover: 'Recover access',
};

// same: the screen stays, and only its address is another. It moves the focus and scrolls itself.
export function routeChanged(r, same = false) {
  // The same page drawn again, as after a save, leaves the account menu to whoever opened it.
  const keep = r.hash === state.route.hash && parts.account?.getAttribute('aria-expanded') === 'true';
  state.route = r;
  // The document screen replaces its title once it has the document.
  document.title = TITLES[r.name] ? `${TITLES[r.name]} · Archive` : 'Archive';
  if (state.me && state.me.recovery && !['settings', 'login', 'setup', 'invite', 'recover'].includes(r.name)) navigate('#/settings/account');
  if (!keep) closeMenu();
  closeSheetOnMove();
  renderChrome();
  // A search given up for another page: the box holding the keyboard for it goes.
  if (r.name !== 'library') state.searching?.blur();
  if (same) return;
  if (!keep && !searchAsked() && !document.querySelector('.sheet-layer.overlay')) parts.page.focus({ preventScroll: true });
  scrollTo(0, 0);
}

function onKey(e) {
  if (e.key === 'Escape') {
    if (!closeMenu()) closeSheet();
  } else if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey) {
    const t = e.target;
    if (t.closest && t.closest('input,textarea,select,[contenteditable="true"]')) return;
    e.preventDefault();
    if (['library', 'doc'].includes(state.route.name) && !document.querySelector('.menu, .overlay')) openSearch();
    else dispatchEvent(new CustomEvent('archive:search'));
  }
}

// The on-screen keyboard covers the foot of the page: the bar goes from under it and the search box rides on it.
function onKeyboard() {
  const v = window.visualViewport;
  // A zoom shortens what is seen too, and pans it, neither of which is a keyboard.
  const covered = v.scale < 1.01 ? Math.max(0, Math.round(innerHeight - v.height - v.offsetTop)) : 0;
  const root = document.documentElement;
  const up = v.scale < 1.01 && innerHeight - v.height > 100;
  root.style.setProperty('--keyboard', `${covered}px`);
  // Put away without a word to the page, as by Back on some phones, it takes the search box along.
  if (root.classList.contains('typing') && !up && v.scale < 1.01) document.querySelector('.bar.finding input:focus')?.blur();
  root.classList.toggle('typing', up);
}

// Builds the frame inside #app. Returns the element screens render into and the host for their floating bars.
export function mount(app) {
  parts.top = h('header', { class: 'top' });
  parts.nav = h('nav', { class: 'nav glass', 'aria-label': 'Main' });
  parts.lit = h('span', { class: 'lit', 'aria-hidden': 'true', hidden: true });
  parts.navLine = h('div', { class: 'nav-line' });
  parts.row = h('div', { class: 'tabs-row' });
  parts.nav.append(parts.navLine, parts.row);
  parts.sizes = new ResizeObserver(light);
  parts.page = h('main', { class: 'page', id: 'page', tabindex: '-1' });
  parts.barHost = h('div', { id: 'barhost' });
  parts.chrome = h('div', null, h('div', { class: 'fade-top' }), parts.top, parts.nav, h('div', { class: 'fade-bottom' }));
  parts.entry = h('div', { class: 'entry-screen', hidden: true },
    h('div', { class: 'top static' }, h('span', { class: 'brand' }, h('span', { class: 'brand-mark', 'aria-hidden': 'true' }), 'Archive')));
  parts.entryMain = h('main', { class: 'entry-col rise-in', tabindex: '-1' });
  parts.entry.append(parts.entryMain);
  app.append(parts.chrome, parts.page, parts.entry, parts.barHost);
  messageHost();
  addEventListener('keydown', onKey);
  // Past the very top, the ground behind the frame hides what scrolls under it.
  const scrolled = () => document.documentElement.classList.toggle('scrolled', scrollY > 6);
  addEventListener('scroll', scrolled, { passive: true });
  scrolled();
  for (const type of ['resize', 'scroll']) window.visualViewport?.addEventListener(type, onKeyboard);
  phone.addEventListener('change', renderChrome);
  // A document moves into or out of the Trash with its page still open.
  new MutationObserver(() => { if (state.route.name === 'doc' && tabOn() !== parts.nav.querySelector('a.on')?.dataset.tab) mark(); })
    .observe(parts.page, { childList: true, subtree: true, attributeFilter: ['href'] });
  listenForUploads();
  loadStyles('shell');
  return { page: parts.page, entryRoot: parts.entryMain, barHost: parts.barHost, navLine: parts.navLine };
}

// Login and setup screens render into the centred column; the rest into the page.
export function rootFor(route) {
  return ['login', 'setup', 'invite', 'recover'].includes(route.name) ? parts.entryMain : parts.page;
}
