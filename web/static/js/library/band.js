// The band at the foot: the search field.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { T, S, fmtN, dropSearch, selectionOn, layerClasses } from './state.js';
import { typed } from './find.js';
import { changed } from './filters.js';
import { hurry } from './meaning.js';

export function band() {
  T.input = h('input', {
    type: 'search', id: 'q', role: 'combobox', 'aria-label': 'Search', 'aria-expanded': 'false', autocomplete: 'off', enterkeyhint: 'search', maxlength: 200,
    oninput: () => typed(T.input.value),
    onkeydown: (e) => { if (e.key === 'Enter' && !e.isComposing) hurry(); },
  });
  T.clearQ = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: () => clearSearch() }, icon('close', 's'));
  return h('div', { class: 'l-band', role: 'search' }, h('label', { class: 'l-band-find' }, icon('search'), h('span', { class: 'vh' }, 'Search'), T.input), T.clearQ);
}

export function drawBand() {
  if (!T.searchEl) return;
  // With no document to see there is nothing to search.
  T.searchEl.hidden = Boolean(T.noAccess || T.empty);
  // The words typed, but for the space still being typed after them.
  if (T.input.value.trim() !== S.q) T.input.value = S.q;
  T.input.placeholder = T.base == null || innerWidth < 700 ? 'Search' : `Search ${fmtN(T.base)} ${T.base === 1 ? 'paper' : 'papers'}`;
  T.clearQ.hidden = !T.input.value;
  document.getElementById('app').classList.toggle('choosing', selectionOn());
  layerClasses();
}

export function focusSearch() {
  T.input?.focus({ preventScroll: true });
}

export function clearSearch() {
  dropSearch();
  if (T.input) T.input.value = '';
  changed();
}
