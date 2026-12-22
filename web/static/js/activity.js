// What is arriving, what needs a person, mail held for an admin, and what came in lately.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { health } from './activity/health.js';
import { held } from './activity/held.js';
import { needsLook } from './activity/needs.js';
import { arriving, recentRow } from './activity/rows.js';
import { A, patch } from './activity/ui.js';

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
  A.st = { root, ctx, data: null, timer: null, asked: 0, loading: false, stale: false, pause: 0, warned: warned(ctx.me()?.warnings), waiting: null };
  addEventListener('archive:uploaded', reload);
  addEventListener('focus', back);
  document.addEventListener('visibilitychange', back);
  await load();
}

export function destroy() {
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
  let data, arrivals;
  try {
    [data, arrivals] = await Promise.all([
      mine.ctx.api.get('/api/activity'),
      // Only for its badge count, so its failure is nothing to report.
      mine.ctx.api.get('/api/arrivals').catch(() => null),
    ]);
  } catch (e) {
    if (outdated()) return;
    mine.loading = false;
    mine.stale = true;
    if (mine.data) draw();
    else unreadable(e);
    mine.pause = Math.min(SLOWEST_MS, mine.pause ? mine.pause * 2 : wait(mine.data) * 2);
    later(mine.pause);
    return;
  }
  if (outdated()) return;
  Object.assign(mine, { data, loading: false, stale: false, pause: 0 });
  draw();
  later(wait(data));
  await tellShell(mine, data, arrivals);
}

const wait = (data) => (data?.processing.length ? BUSY_MS : IDLE_MS);

function later(ms) {
  clearTimeout(A.st.timer);
  if (!document.hidden) A.st.timer = setTimeout(load, ms);
}

// /api/me and /api/activity name the parts differently, so the names are left out.
const warned = (warnings) => JSON.stringify((warnings || []).map((w) => [w.state, w.summary]));

// The pill and the badge belong to the frame, which redraws its navigation when told: only say what changed.
async function tellShell(mine, data, arrivals) {
  const seen = warned(data.warnings);
  if (seen !== mine.warned) {
    mine.warned = seen;
    await mine.ctx.refreshMe();
    mine.waiting = null;
    if (A.st !== mine) return;
  }
  const waiting = arrivals?.activity_count ?? data.processing_total + data.needs_look_total + data.held.length;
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

function draw() {
  const { ctx, data, root, stale } = A.st;
  const needs = keyed(needsLook(), 'needs');
  const coming = keyed(arriving(), 'arriving', data.processing);
  const sections = [
    health(),
    data.processing.length ? [coming, needs] : [needs, coming],
    // Held mail is in no collection yet, so only someone who sees them all is shown it.
    ctx.isAdmin() && ctx.me().all_collections !== false && keyed(held(), 'held', data.held),
    keyed(h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Recently added'),
      data.recent.length ? h('div', null, data.recent.map(recentRow)) : h('p', { class: 't2' }, 'Nothing has been filed yet.')), 'recent', data.recent),
  ];
  const column = h('div', { class: 'column wide', 'data-box': true },
    h('div', { class: 'page-head' },
      h('div', null, h('h1', { class: 'title-1' }, 'Activity'), h('p', { class: 'sub' }, 'What’s arriving, what needs you, and what came in lately'))),
    stale && h('p', { class: 'fn t2 stale', role: 'status' }, 'Couldn’t refresh. This may be out of date.',
      h('button', { type: 'button', class: 'btn ghost small', onclick: load }, 'Try again')),
    sections);
  const shown = root.querySelector(':scope > [data-box]');
  if (shown) patch(shown, column);
  else clear(root).append(column);
}
