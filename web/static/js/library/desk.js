// The desk, which #/library shows.
import { h } from '../dom.js';
import { T, fmtN, pageOf, put, open } from './state.js';
import { card } from './card.js';
import { note } from './note.js';
import { openPaper } from './view.js';

export function drawDesk() {
  const el = T.deskEl;
  if (!el) return;
  // The note's box is appended once, and only what stands beside it is redrawn.
  if (!el.firstChild) el.append(h('div', { class: 'l-desk-body' }), h('div', { class: 'l-desk-note' }, note(null, { at: 'desk' })));
  redrawDesk();
}

// what: 'desk', 'arrivals', 'facets' or 'piles', whose answer has come.
export function redrawDesk() {
  if (!T.deskEl) return;
  if (!T.deskEl.firstChild) return drawDesk();
  const body = T.deskEl.firstChild;
  const at = document.activeElement;
  const key = body.contains(at) ? at.dataset.key ?? at.dataset.id : null;
  const d = T.desk;
  const button = (name, key, fn, extra) => h('button', { type: 'button', class: ['btn', extra], 'data-nav': true, 'data-key': key, onclick: (e) => fn(e.currentTarget) }, name);
  const paper = (row, said) => card(row, { said });
  put(body,
    h('h1', { class: 'title-1' }, 'Library'),
    T.error && h('div', { class: ['l-desk-error', d && 'l-desk-stale'], role: 'alert' },
      h('p', null, T.noAccess ? 'No documents to show yet' : d ? `${T.error} The desk below is from before.` : 'The library didn’t load'),
      !d && h('p', null, T.error),
      T.retry && !T.noAccess && h('button', { type: 'button', class: 'btn', onclick: T.retry }, 'Try again')),
    d && d.total === 0 && h('p', null, 'Nothing has been filed yet.'),
    d && d.total > 0 && [
      button(`All ${fmtN(d.total)} ${d.total === 1 ? 'paper' : 'papers'}, newest first`, 'all', (from) => open({ sort: 'newest' }, from)),
      d.added_week > 0 && button(`${fmtN(d.added_week)} this week`, 'week', (from) => open({ added: '7d' }, from)),
      h('h2', { class: 'l-desk-lab' }, 'Folders'),
      h('div', { class: 'l-desk-row' }, d.folders.map((f) => button(`${f.name}, ${pageOf(f.count, 'paper', 'papers')}`, `folder-${f.id}`, (from) => open({ collection: f.id }, from)))),
      d.people.length > 0 && h('div', { class: 'l-desk-row' }, d.people.map((p) => button(p.name, `face-${p.id}`, (from) => open({ person: p.id }, from)))),
      d.coming.length > 0 && [h('h2', { class: 'l-desk-lab' }, 'Coming up'), h('div', { class: 'l-desk-row' }, d.coming.map((c) => button(`${c.title}, ${c.name}, ${c.date}`, `coming-${c.document.id}-${c.key}`, (from) => openPaper(c.document.id, { from }))))],
      h('h2', { class: 'l-desk-lab' }, 'Just in'),
      h('div', { class: 'l-desk-row' }, d.newest.map((row) => paper(row))),
    ]);
  if (key !== null) body.querySelector(`[data-key="${key}"], [data-id="${key}"]`)?.focus({ preventScroll: true });
}

// The tray's rows, which the document page steps through with the list.
export const trayRows = () => [];

// what: {folder}, {face}, 'all', 'tray' or {paper}: the element it is.
export function placeOf(what) {
  if (!T.deskEl) return null;
  if (what === 'all') return T.deskEl.querySelector('[data-key="all"]');
  if (what === 'tray') return T.deskEl.querySelector('.l-desk-row .l-card')?.parentElement ?? null;
  if (what.folder) return T.deskEl.querySelector(`[data-key="folder-${what.folder}"]`);
  if (what.face) return T.deskEl.querySelector(`[data-key="face-${what.face}"]`);
  return T.deskEl.querySelector(`.l-card[data-id="${what.paper}"]`);
}
