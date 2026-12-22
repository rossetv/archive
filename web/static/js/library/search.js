// The search box in the floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtN, S, T, M, filterCount } from './state.js';
import { load } from './data.js';
import { changed } from './filters.js';
import { openFilters } from './rail.js';
import { startSelecting } from './select.js';

export function searchBar() {
  const input = h('input', { id: 'q', type: 'search', autocomplete: 'off', maxlength: '200', value: S.q, oninput: onSearchInput });
  T.input = input;
  T.clearQ = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: clearSearch }, icon('close', 's'));
  T.hint = h('span', { class: 'kbd-hint', 'aria-hidden': 'true' }, '/');
  T.filterN = h('span', { class: 'n' });
  T.filterBtn = h('button', { type: 'button', class: 'tool only-narrow', 'aria-haspopup': 'dialog', onclick: openFilters }, icon('filter', 's'), h('span', { class: 'lbl' }, 'Filters'), T.filterN);
  return h('div', { class: 'bar glass in-list', role: 'search' },
    h('label', { class: 'find' }, icon('search'), h('span', { class: 'vh' }, 'Search'), input),
    T.clearQ, T.hint, h('span', { class: 'sep' }), T.filterBtn,
    M.ctx.can('edit') && h('button', { type: 'button', class: 'tool', onclick: startSelecting }, icon('check', 's'), h('span', { class: 'lbl' }, 'Select')));
}

export function drawBarCount() {
  if (!T.input) return;
  T.input.placeholder = `Search ${fmtN(T.base)} documents`;
  T.clearQ.hidden = !S.q;
  T.hint.hidden = !!S.q;
  const n = filterCount();
  T.filterN.hidden = !n;
  T.filterN.textContent = String(n);
}

function onSearchInput(e) {
  clearTimeout(M.timers.search);
  const v = e.target.value;
  M.timers.search = setTimeout(() => {
    S.q = v.trim();
    if (!S.q && S.sort === 'best') S.sort = null;
    T.current = null;
    drawBarCount();
    load();
  }, 250);
  T.clearQ.hidden = !v;
  T.hint.hidden = !!v;
}

export function clearSearch() {
  clearTimeout(M.timers.search);
  S.q = '';
  if (S.sort === 'best') S.sort = null;
  if (T.input) { T.input.value = ''; T.input.focus(); }
  changed();
}
