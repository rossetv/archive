// What is arriving, what needs a person, mail held for an admin, and what came in lately.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { health } from './activity/health.js';
import { held } from './activity/held.js';
import { needsLook } from './activity/needs.js';
import { arriving, recentRow } from './activity/rows.js';
import { A, upload } from './activity/ui.js';

const reload = () => { if (A.st) load(); };

export async function render(root, params, ctx) {
  A.st = { root, ctx, data: null, timer: null };
  addEventListener('archive:uploaded', reload);
  await load();
}

export function destroy() {
  removeEventListener('archive:uploaded', reload);
  if (A.st) clearTimeout(A.st.timer);
  A.st = null;
}

export async function load() {
  const mine = A.st;
  let data;
  try {
    data = await mine.ctx.api.get('/api/activity');
  } catch (e) {
    if (A.st !== mine) return;
    clear(mine.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('warning', 'xl'),
      h('h2', null, 'Activity can’t be shown'), h('p', null, e.message),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')))));
    return;
  }
  if (A.st !== mine) return;
  A.st.data = data;
  A.st.ctx.setActivityCount(data.processing_total + data.needs_look_total + data.held.length);
  draw();
  clearTimeout(A.st.timer);
  if (data.processing.length) A.st.timer = setTimeout(load, 4000);
}

function fail(e) {
  A.st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

export async function act(promise, message) {
  try {
    await promise;
    if (message) A.st.ctx.toast(message, { kind: 'ok' });
    await load();
  } catch (e) { fail(e); }
}

function draw() {
  const { ctx, data } = A.st;
  const sections = [
    health(),
    needsLook(),
    arriving(),
    ctx.isAdmin() && held(),
    h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Recently added'),
      data.recent.length ? h('div', null, data.recent.map(recentRow)) : h('p', { class: 't2' }, 'Nothing has been filed yet.')),
  ];
  clear(A.st.root).append(h('div', { class: 'column wide' },
    h('div', { class: 'page-head' },
      h('div', null, h('h1', { class: 'title-1' }, 'Activity'), h('p', { class: 'sub' }, 'What’s arriving, what needs you, and what came in lately')),
      ctx.can('upload') && h('button', { type: 'button', class: 'btn primary', onclick: upload }, icon('upload', 's'), 'Upload')),
    sections));
}
