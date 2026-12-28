// What needs a person, and what happened lately: documents and changes.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { addStylesheet, showFirstPage } from './common.js';
import { health } from './activity/health.js';
import { held } from './activity/held.js';
import { choose, lately, PAGE } from './activity/lately.js';
import { letter } from './activity/letter.js';
import { needsLook } from './activity/needs.js';
import { arrive, goTo, keepPlace, nameOf, onPopstate, wayBack } from './activity/place.js';
import { A, hold, patch } from './activity/ui.js';

// How long until the next look: soon while something is being read, seldom when idle.
const BUSY_MS = 4000;
const IDLE_MS = 30000;
const SLOWEST_MS = 60000;

const reload = () => { if (A.st) load(); };
// Coming back fires both events; one look is enough.
function back() {
  if (!A.st) return;
  if (document.hidden) clearTimeout(A.st.timer);
  else if (!A.st.loading) load();
}

export async function render(root, params, ctx) {
  if (!ctx.can('view')) {
    root.append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('activity', 'xl'),
      h('h2', null, 'Activity isn’t available to you'), h('p', null, 'Your groups don’t let you view documents. Ask an admin if you need to.'))));
    return;
  }
  // The question before an undo that deletes is drawn as Settings draws it.
  addStylesheet('/css/settings/taxonomy.css');
  const place = params.mail ? null : arrive();
  const [show, count] = [place?.show ?? 'all', place?.count ?? PAGE];
  A.st = { root, ctx, data: null, timer: null, asked: 0, loading: false, stale: false, pause: 0, warned: warned(ctx.me()?.warnings), waiting: null, reach: new Set(),
    // The chip and how many entries are asked for, those of what is shown, and what a person has opened or closed.
    show, count, shown: { show, count }, plain: false, open: new Map(place?.open), keys: new Map(), mail: params.mail && { id: params.mail },
    // The place to go back to once the list is drawn, and the row last pressed.
    place, pressed: null };
  root.addEventListener('click', (e) => {
    if (!A.st) return;
    A.st.pressed = nameOf(e.target) ?? A.st.pressed;
    // Only the email's own page links to the list from within.
    if (toList(e)) wayBack();
  }, true);
  document.addEventListener('click', onActivityLink);
  addEventListener('popstate', onPopstate);
  addEventListener('pagehide', keepPlace);
  addEventListener('archive:uploaded', reload);
  addEventListener('focus', back);
  document.addEventListener('visibilitychange', back);
  await load();
}

// A plain press on a link to the list.
const toList = (e) => !(e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) && !!e.target.closest('a[href="#/activity"]');

// A link to Activity, followed while on it: the whole list again, from the top.
function onActivityLink(e) {
  if (!toList(e) || !A.st || A.st.mail) return;
  e.preventDefault();
  scrollTo(0, 0);
  choose('all');
}

export function destroy() {
  keepPlace();
  document.removeEventListener('click', onActivityLink);
  removeEventListener('popstate', onPopstate);
  removeEventListener('pagehide', keepPlace);
  removeEventListener('archive:uploaded', reload);
  removeEventListener('focus', back);
  document.removeEventListener('visibilitychange', back);
  if (A.st) clearTimeout(A.st.timer);
  A.st = null;
}

export async function load() {
  const mine = A.st;
  if (!mine) return;
  const asked = ++mine.asked;
  const outdated = () => A.st !== mine || asked !== mine.asked;
  clearTimeout(mine.timer);
  mine.loading = true;
  let data;
  const wanted = { show: mine.show, count: mine.count };
  // The same list read again keeps its end, however much has arrived above it. One far shorter than what is asked
  // for has room enough without.
  const had = mine.data?.lately.entries;
  // Coming back, the end is the one the list had when it was left.
  const from = had ? mine.shown.show === wanted.show && had.length > mine.shown.count - PAGE / 2 && had.at(-1)?.at : mine.place?.from;
  try {
    // The server's own defaults are not sent.
    const asks = new URLSearchParams(Object.entries(wanted).filter(([k, v]) => v !== (k === 'show' ? 'all' : PAGE)));
    if (from) asks.set('from', from);
    data = await mine.ctx.api.get(asks.size ? `/api/activity?${asks}` : '/api/activity');
  } catch (e) {
    if (outdated()) return;
    mine.loading = false;
    mine.stale = true;
    Object.assign(mine, mine.shown);
    if (mine.data) draw();
    else unreadable(e);
    mine.pause = Math.min(SLOWEST_MS, mine.pause ? mine.pause * 2 : wait(mine.data) * 2);
    later(mine.pause);
    return;
  }
  if (outdated()) return;
  Object.assign(mine, { data, shown: wanted, loading: false, stale: false, pause: 0 });
  draw();
  if (mine.place) {
    goTo(mine.root, mine.place);
    mine.place = null;
  }
  later(wait(data));
  if (A.st === mine) await tellShell(mine, data);
}

const wait = (data) => (data?.processing.length ? BUSY_MS : IDLE_MS);

function later(ms) {
  clearTimeout(A.st.timer);
  if (!document.hidden) A.st.timer = setTimeout(load, ms);
}

// /api/me and /api/activity name the parts differently, so the names are left out.
const warned = (warnings) => JSON.stringify((warnings || []).map((w) => [w.state, w.summary]));

// The pill and the badge belong to the frame, which redraws its navigation when told: only say what changed.
async function tellShell(mine, data) {
  // A file added here may have been filed with no count to show for it.
  dispatchEvent(new Event('archive:looked'));
  const seen = warned(data.warnings);
  if (seen !== mine.warned) {
    mine.warned = seen;
    await mine.ctx.refreshMe();
    mine.waiting = null;
    if (A.st !== mine) return;
  }
  // What is being read needs nobody, and only someone who may edit can settle what needs a look.
  const waiting = (mine.ctx.can('edit') ? data.needs_look_total : 0) + data.held.length
    + (mine.ctx.can('manage_settings') ? data.rules_need.length : 0);
  if (waiting === mine.waiting) return;
  mine.waiting = waiting;
  mine.ctx.setActivityCount(waiting);
}

function unreadable(e) {
  clear(A.st.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('warning', 'xl'),
    h('h2', null, 'Activity can’t be shown'), h('p', null, e.message),
    h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')))));
}

// True when it worked; the screen is then read again, if the person is still on it.
export async function act(promise, message) {
  const { ctx } = A.st;
  try {
    await promise;
    if (message) ctx.toast(message, { kind: 'ok' });
    await load();
    return true;
  } catch (e) {
    ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
    return false;
  }
}

// Names a section and its rows, so that a refresh can tell which is which.
function keyed(section, name, rows) {
  if (!section) return section;
  section.dataset.key = name;
  section.dataset.box = '';
  const list = section.querySelector(':scope > div');
  if (list && rows) {
    list.dataset.box = '';
    [...list.children].forEach((row, i) => { row.dataset.key = rows[i].id; });
  }
  return section;
}

// A row about to be built anew takes over the picture it had, which is then not asked for again.
function keepPictures(shown, fresh) {
  for (const row of fresh.querySelectorAll('.entry')) {
    const had = shown.querySelector(`.entry[data-key="${row.dataset.key}"]`);
    const picture = had && had.dataset.as !== row.dataset.as && had.querySelector('.thumb:has(img)');
    if (picture && !row.querySelector('.thumb.processing')) row.querySelector('.thumb').replaceWith(picture);
  }
}

function draw() {
  if (A.st.mail) { letter(); return; }
  const { ctx, data, root, stale, plain } = A.st;
  A.st.plain = false;
  // The change the keyboard is on, and what it is on there.
  const focused = document.activeElement?.closest('[data-change]')?.dataset.change;
  const on = document.activeElement?.dataset.act;
  const needs = keyed(needsLook(), 'needs');
  // Held mail is in no collection yet, so only someone who sees them all is shown it.
  const mail = ctx.isAdmin() && ctx.me().all_collections !== false && keyed(held(), 'held', data.held);
  const broken = health();
  const sections = [
    broken,
    needs,
    mail,
    // An old answer cannot say that nothing has come up since.
    !stale && !broken && !needs && !data.processing_total && !mail && h('div', { class: 'sect card pad quiet', 'data-key': 'quiet' },
      icon('check'), h('span', { class: 't2' }, 'Nothing needs you. New documents file themselves.')),
    lately(focused, draw),
  ];
  const column = h('div', { class: 'column wide', 'data-box': true },
    h('div', { class: 'page-head' },
      h('div', null, h('h1', { class: 'title-1' }, 'Activity'), h('p', { class: 'sub' }, 'What needs you, and what happened lately'))),
    stale && h('p', { class: 'fn t2 stale', role: 'status' }, 'Couldn’t refresh. This may be out of date.',
      h('button', { type: 'button', class: 'btn ghost small', onclick: load }, 'Try again')),
    sections);
  const shown = root.querySelector(':scope > [data-box]');
  if (shown) {
    const change = () => { keepPictures(shown, column); patch(shown, column); };
    if (plain) change();
    else hold(shown, change);
  } else clear(root).append(column);
  // A change that has moved, into a group or out of one, keeps the keyboard.
  if (focused && document.activeElement?.closest('[data-change]')?.dataset.change !== focused) {
    root.querySelector(`[data-change="${CSS.escape(focused)}"] [data-act="${on}"]`)?.focus({ preventScroll: true });
  }
  for (const { document: d } of data.lately.entries) {
    const picture = d && root.querySelector(`.entry[data-key="d-${d.id}"] .thumb`);
    if (picture && !picture.querySelector('img')) showFirstPage(picture, d, 240);
  }
}
