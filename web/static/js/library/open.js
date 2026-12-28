// What is open where it stands: its heading and its papers.
import { h } from '../dom.js';
import { T, M, S, fmtN, pageOf, put, opened, piled, putAway, narrow } from './state.js';
import { load } from './data.js';
import { spread } from './spread.js';
import { piles } from './piles.js';
import { found, line, under } from './find.js';

const nameOf = (facet, id) => T.all?.[facet]?.find((v) => v.value === String(id))?.name;

function heading() {
  const at = opened();
  if (!at) return '';
  const names = {
    all: 'All papers', week: 'In this week', year: `Everything from ${at.id}`, pile: 'A pile', chosen: 'Chosen papers',
    folder: M.ctx.me().collections?.find((c) => c.id === at.id)?.name ?? nameOf('collection', at.id),
    face: nameOf('person', at.id), sender: nameOf('sender', at.id), type: nameOf('type', at.id), tag: nameOf('tag', at.id), words: `“${at.id}”`,
  };
  return names[at.kind] ?? 'Chosen papers';
}

export const drawOpen = () => redrawOpen();

// keep: the ids of the papers that have not changed.
export function redrawOpen() {
  const el = T.openEl;
  // A reply can come after the session has ended, with the page still up.
  if (!el || !M.ctx.me()) return;
  const at = document.activeElement;
  const id = el.contains(at) ? at.dataset.id : null;
  put(el,
    h('div', { class: 'l-open-head' },
      h('h1', { class: 'title-1' }, heading()),
      T.loaded && h('span', { class: 'l-open-count' }, pageOf(T.matches, 'paper', 'papers')),
      h('button', { type: 'button', class: 'btn', 'data-nav': true, onclick: () => putAway() }, 'Put away')),
    S.q && [found(), line()],
    T.error && h('div', { role: 'alert', class: 'l-open-error' }, h('p', null, T.stale ? `${T.error} The list below is from before.` : T.error),
      T.retry && h('button', { type: 'button', class: 'btn', onclick: T.retry }, 'Try again')),
    piled() && T.piles && [
      T.piles.loose > T.piles.one_offs.length && h('button', { type: 'button', class: 'btn', 'data-nav': true, onclick: () => narrow('loose', 1) }, `All ${fmtN(T.piles.loose)}`),
      piles(), spread(T.piles.one_offs),
    ],
    !piled() && spread(T.docs),
    T.next && h('button', { type: 'button', class: 'btn', onclick: () => load({ more: true }) }, `Show ${fmtN(Math.min(60, T.matches - T.docs.length))} more`),
    S.q && under());
  if (id) el.querySelector(`.l-card[data-id="${id}"]`)?.focus({ preventScroll: true });
}
