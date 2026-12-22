// The frame every screen sits in: glass top bar and navigation, menus, sheets, toasts, theme, keyboard.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, setMode } from './api.js';
import { navigate } from './router.js';

const state = { me: null, route: { name: '' }, waiting: 0 };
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

const THEME_KEY = 'archive-theme';

function chosenTheme() {
  try {
    const v = localStorage.getItem(THEME_KEY);
    return v === 'dark' || v === 'light' ? v : null;
  } catch { return null; }
}

export function theme() {
  return chosenTheme() || 'dark';
}

// The server renders the Claude connection page, which runs no script, so it reads the theme here.
function rememberTheme(t) {
  document.cookie = `theme=${t}; Path=/; Max-Age=31536000; SameSite=Lax${location.protocol === 'https:' ? '; Secure' : ''}`;
}

export function applyTheme() {
  document.documentElement.dataset.theme = theme();
  rememberTheme(theme());
}

export function setTheme(t) {
  try { localStorage.setItem(THEME_KEY, t); } catch { /* private mode: lasts until reload */ }
  document.documentElement.dataset.theme = t;
  rememberTheme(t);
}

/* ---------- menus ---------- */

let menu = null;

export function closeMenu() {
  if (!menu) return;
  menu.layer.remove();
  menu.el.remove();
  menu.anchor.setAttribute('aria-expanded', 'false');
  menu.anchor.focus();
  menu = null;
}

// items: {label, icon, fn, danger, checked, count} | {sep: true} | {title}. head: a node shown above the items.
export function openMenu(anchor, items, head) {
  closeMenu();
  anchor.setAttribute('aria-expanded', 'true');
  const layer = h('div', { class: 'menu-layer scrim', onclick: closeMenu });
  const entries = items.map((it) => {
    if (it.sep) return h('div', { class: 'm-sep' });
    if (it.title) return h('div', { class: 'm-title' }, it.title);
    const radio = it.checked !== undefined;
    return h('button', {
      type: 'button',
      class: ['m-item', it.danger && 'danger'],
      role: radio ? 'menuitemradio' : 'menuitem',
      'aria-checked': radio ? String(it.checked) : null,
      onclick: () => { closeMenu(); if (it.fn) it.fn(); },
    },
    radio && h('span', { class: 'ck' }, icon('check')),
    !radio && it.icon && icon(it.icon),
    h('span', null, it.label),
    it.count != null && h('span', { class: 'c' }, it.count));
  });
  const el = h('div', { class: 'menu glass solid sheetable pop-in', role: 'menu' }, head, entries);
  el.addEventListener('keydown', (e) => {
    const bs = [...el.querySelectorAll('.m-item')];
    const i = bs.indexOf(document.activeElement);
    if (e.key === 'ArrowDown') { e.preventDefault(); bs[(i + 1) % bs.length].focus(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); bs[(i - 1 + bs.length) % bs.length].focus(); }
    else if (e.key === 'Tab') closeMenu();
  });
  document.body.append(layer, el);
  menu = { layer, el, anchor };
  const r = anchor.getBoundingClientRect();
  const left = Math.min(Math.max(12, r.right - el.offsetWidth), innerWidth - el.offsetWidth - 12);
  let top = r.bottom + 8;
  let origin = 'top right';
  if (top + el.offsetHeight > innerHeight - 12) { top = r.top - el.offsetHeight - 8; origin = 'bottom right'; }
  Object.assign(el.style, { left: left + 'px', top: Math.max(12, top) + 'px' });
  el.style.setProperty('--origin', origin);
  (el.querySelector('.m-item[aria-checked="true"]') || el.querySelector('.m-item'))?.focus();
}

/* ---------- sheets (a centred panel on large screens, a bottom sheet on phones) ---------- */

let top = null;

// content: a node. Returns {close, panel}. onClose runs once however it closes.
export function sheet(content, { label = '', wide = false, onClose } = {}) {
  closeSheet();
  const opener = document.activeElement;
  const close = () => closeSheet();
  const panel = h('div', {
    class: ['panel glass solid', wide && 'wide'], role: 'dialog', 'aria-modal': 'true', 'aria-label': label || null, tabindex: '-1',
  }, h('div', { class: 'grabber' }), content);
  const el = h('div', { class: 'overlay' }, h('div', { class: 'scrim', onclick: close }), panel);
  panel.addEventListener('keydown', (e) => {
    if (e.key !== 'Tab') return;
    const f = [...panel.querySelectorAll('a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex="0"]')];
    if (!f.length) { e.preventDefault(); return; }
    const first = f[0], last = f[f.length - 1];
    if (e.shiftKey && (document.activeElement === first || document.activeElement === panel)) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  });
  document.body.appendChild(el);
  top = { el, opener, onClose };
  (panel.querySelector('input,select,textarea,.btn.primary') || panel).focus();
  return { close, panel };
}

export function closeSheet() {
  if (!top) return;
  const { el, opener, onClose } = top;
  top = null;
  el.remove();
  if (opener && opener.isConnected) opener.focus();
  if (onClose) onClose();
}

/* ---------- toast ---------- */

let toastTimer;

export function toast(text, { undo, kind = '', sticky = false } = {}) {
  document.getElementById('toast')?.remove();
  const el = h('div', { id: 'toast', class: ['toast glass solid', kind], role: 'status' },
    h('span', { class: 'dot' }), h('span', { class: 'msg' }, text),
    undo && h('button', { type: 'button', class: 'btn small', onclick: () => { el.remove(); undo(); } }, 'Undo'));
  document.body.appendChild(el);
  clearTimeout(toastTimer);
  if (!sticky) toastTimer = setTimeout(() => el.remove(), undo ? 7000 : 3500);
}

/* ---------- upload ---------- */

let picker;

function openPicker() {
  if (!picker) {
    // No capture attribute: phones offer the camera and the library, and nothing is forced.
    picker = h('input', {
      type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
      onchange: () => {
        const files = [...picker.files];
        picker.value = '';
        if (files.length) dispatchEvent(new CustomEvent('archive:upload', { detail: { files } }));
      },
    });
    document.body.appendChild(picker);
  }
  picker.click();
}

// A screen's own stylesheet, added once the first time it is shown.
export function loadStyles(name) {
  const href = `/css/${name}.css`;
  if (document.querySelector(`link[href="${href}"]`)) return Promise.resolve();
  return new Promise((resolve) => {
    const link = h('link', { rel: 'stylesheet', href });
    link.onload = link.onerror = resolve;
    document.head.append(link);
  });
}

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const BIG_BATCH = 5 * 1024 * 1024;

// Lists which files went in and which were refused. Files the server stopped before reaching have no result.
function uploadReport(files, results, stopped) {
  const rows = files.map((f, i) => {
    const r = results[i];
    if (!r) return { name: f.name, ok: false, text: stopped ? `Not sent: ${stopped.replace(/[.!]+$/, '')}` : 'Not sent: the upload stopped before this file' };
    if (r.error) return { name: r.name, ok: false, text: r.error };
    return { name: r.name, ok: true, text: r.duplicate ? 'Already in the archive' : 'Added' };
  });
  const bad = rows.filter((r) => !r.ok);
  rows.sort((a, b) => a.ok - b.ok);
  document.getElementById('toast')?.remove();
  clearTimeout(toastTimer);
  let box;
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, 'Some files weren’t added'),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => box.close() }, icon('close'))),
    h('div', { class: 'panel-body' }, bad.length > 0 && h('p', { class: 'strong' }, `${bad.length} not sent`), h('ul', { class: 'upload-report' }, rows.map((r) => h('li', { class: r.ok ? 'ok' : 'bad' },
      icon(r.ok ? 'check' : 'warning', 's'), h('div', null, h('div', { class: 't' }, r.name), h('div', { class: 'fn t2' }, r.text)))))),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn primary', onclick: () => box.close() }, 'Done')));
  box = sheet(content, { label: 'Upload results' });
}

// What the server takes in one file and in one request; larger files and longer lists are refused there.
const MAX_FILE = 100 * 1024 * 1024;
const MAX_BATCH = 50;

// Sends files from anywhere in the app. As soon as a request returns, `archive:uploaded` tells the open screen to refresh.
export async function uploadFiles(files) {
  if (!can('upload') || !files.length) return;
  const label = files.length === 1 ? `Uploading ${files[0].name}…` : `Uploading ${files.length} files…`;
  const big = files.length > 3 || files.reduce((n, f) => n + f.size, 0) > BIG_BATCH;
  toast(label, { sticky: big });
  // results lines up with files: a missing entry means the file was not sent.
  const results = new Array(files.length);
  const sendable = [];
  files.forEach((f, i) => {
    if (f.size > MAX_FILE) results[i] = { name: f.name, error: 'Too large: files over 100 MB can’t be added' };
    else sendable.push(i);
  });
  const batches = [];
  for (let i = 0; i < sendable.length; i += MAX_BATCH) batches.push(sendable.slice(i, i + MAX_BATCH));
  let shownPct = -1;
  let failure = null;
  let sent = false;
  for (const [n, batch] of batches.entries()) {
    const progress = big ? (frac) => {
      const pct = Math.floor(((n + frac) / batches.length) * 100);
      if (pct === shownPct || (pct < 100 && pct - shownPct < 5)) return;
      shownPct = pct;
      toast(pct >= 100 ? 'Filing…' : `${label.slice(0, -1)} ${pct}%`, { sticky: true });
    } : undefined;
    try {
      const reply = await api.upload('/api/documents', batch.map((i) => files[i]), progress);
      sent = true;
      (reply && reply.results || []).forEach((r, k) => { if (k < batch.length) results[batch[k]] = r; });
    } catch (e) {
      failure = e;
      break;
    }
  }
  if (failure && !sent) {
    toast(failure.message, { kind: 'bad' });
    if (!results.some(Boolean)) return;
  }
  if (sent) {
    dispatchEvent(new CustomEvent('archive:uploaded'));
    api.get('/api/me').then(setMe).catch(() => {});
  }
  const done = [...results].filter(Boolean);
  const added = done.filter((r) => r.document_id && !r.duplicate).length;
  const dupes = done.filter((r) => r.duplicate).length;
  if (failure || done.length < files.length || done.some((r) => r.error)) {
    uploadReport(files, results, failure && failure.message);
    return;
  }
  const out = [];
  if (added) out.push(`${plural(added, 'file', 'files')} added`);
  if (dupes) out.push(`${dupes} already in the archive`);
  toast(out.join(', ') || 'Nothing was added', { kind: added ? 'ok' : '' });
}

const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes('Files');

/* ---------- the frame ---------- */

function signOut() {
  api.post('/api/logout').catch(() => {}).finally(() => {
    state.me = null;
    renderChrome();
    navigate('#/login');
  });
}

function accountMenu(e) {
  const u = state.me.user || {};
  const t = theme();
  const recovering = Boolean(state.me.recovery);
  openMenu(e.currentTarget, [
    { label: 'Your account', icon: 'user', fn: () => navigate('#/settings/account') },
    recovering && isAdmin() && { label: 'Sign-in', icon: 'key', fn: () => navigate('#/settings/signin') },
    { label: t === 'dark' ? 'Light appearance' : 'Dark appearance', icon: 'sun', fn: () => { setTheme(t === 'dark' ? 'light' : 'dark'); renderChrome(); } },
    { sep: true },
    { label: 'Sign out', icon: 'sign-out', fn: signOut },
  ].filter(Boolean), h('div', { class: 'm-head' }, h('div', { class: 'strong' }, u.name || ''), h('div', { class: 'fn t2' }, u.email || '')));
}

function initials(u) {
  if (u.initials) return u.initials;
  return (u.name || '?').split(/\s+/).map((w) => Array.from(w)[0]).slice(0, 2).join('').toUpperCase();
}

function healthPill() {
  const w = state.me.warnings || [];
  if (!w.length) return null;
  const one = w.length === 1;
  const text = one ? w[0].summary : `${w.length} things need attention`;
  const href = (one && w[0].link) || '#/settings/overview';
  return h('a', { class: 'top-tool glass health', href, title: text },
    h('span', { class: 'dot' }), h('span', { class: 'lbl health-lbl' }, text), h('span', { class: 'vh' }, text));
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
  const topbar = clear(parts.top);
  topbar.append(h('a', { class: 'brand', href: recovering ? '#/settings/account' : '#/library' }, h('span', { class: 'brand-mark', 'aria-hidden': 'true' }), 'Archive'));
  topbar.append(h('div', { class: 'top-end' },
    !recovering && healthPill(),
    !recovering && can('upload') && h('button', { type: 'button', class: 'top-tool glass', 'aria-label': 'Upload', onclick: openPicker }, icon('upload', 's'), h('span', { class: 'lbl' }, 'Upload')),
    h('button', { type: 'button', class: 'user-trigger glass', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'Account: ' + (u.name || ''), onclick: accountMenu }, initials(u))));

  // A recovery session may fix sign-in and nothing else.
  const tabs = recovering ? [['settings', 'Settings']] : [['library', 'Library'], ['activity', 'Activity']];
  if (!recovering && can('restore')) tabs.push(['trash', 'Trash']);
  if (!recovering) tabs.push(['settings', 'Settings']);
  const on = route === 'doc' ? 'library' : route;
  clear(nav).append(...tabs.map(([k, label]) => h('a', { href: '#/' + k, class: on === k && 'on', 'aria-current': on === k ? 'page' : null },
    icon(k), h('span', null, label),
    k === 'activity' && state.waiting > 0 && h('span', { class: 'n', 'aria-label': state.waiting + ' waiting' }, state.waiting))));
}

export function setActivityCount(n) {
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
}

export function routeChanged(r) {
  state.route = r;
  if (state.me && state.me.recovery && !['settings', 'login', 'setup', 'invite', 'recover'].includes(r.name)) location.hash = '#/settings/account';
  closeMenu();
  closeSheet();
  renderChrome();
  parts.page.focus({ preventScroll: true });
  scrollTo(0, 0);
}

function onKey(e) {
  if (e.key === 'Escape') {
    if (menu) closeMenu();
    else if (top) closeSheet();
  } else if (e.key === '/' && !e.ctrlKey && !e.metaKey && !e.altKey) {
    const t = e.target;
    if (t.closest && t.closest('input,textarea,select,[contenteditable="true"]')) return;
    e.preventDefault();
    dispatchEvent(new CustomEvent('archive:search'));
  }
}

// Builds the frame inside #app. Returns the element screens render into and the host for their floating bars.
export function mount(app) {
  applyTheme();

  parts.top = h('header', { class: 'top' });
  parts.nav = h('nav', { class: 'nav glass', 'aria-label': 'Main' });
  parts.page = h('main', { class: 'page', id: 'page', tabindex: '-1' });
  parts.barHost = h('div', { id: 'barhost' });
  parts.chrome = h('div', null, h('div', { class: 'fade-top' }), parts.top, parts.nav, h('div', { class: 'fade-bottom' }));
  parts.entry = h('div', { class: 'entry-screen', hidden: true },
    h('div', { class: 'top static' }, h('span', { class: 'brand' }, h('span', { class: 'brand-mark', 'aria-hidden': 'true' }), 'Archive')));
  parts.entryMain = h('main', { class: 'entry-col rise-in', tabindex: '-1' });
  parts.entry.append(parts.entryMain);
  app.append(parts.chrome, parts.page, parts.entry, parts.barHost);
  addEventListener('keydown', onKey);
  addEventListener('archive:upload', (e) => uploadFiles([...((e.detail && e.detail.files) || [])]));
  addEventListener('dragover', (e) => { if (state.route.name !== 'library' && hasFiles(e)) e.preventDefault(); });
  addEventListener('drop', (e) => {
    if (state.route.name === 'library' || !hasFiles(e)) return;
    e.preventDefault();
    uploadFiles([...e.dataTransfer.files]);
  });
  loadStyles('shell');
  return { page: parts.page, entryRoot: parts.entryMain, barHost: parts.barHost };
}

// Login and setup screens render into the centred column; the rest into the page.
export function rootFor(route) {
  return ['login', 'setup', 'invite', 'recover'].includes(route.name) ? parts.entryMain : parts.page;
}
