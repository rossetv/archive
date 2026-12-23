// The search box in the floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtN, S, T, M, filterCount, leaveBest } from './state.js';
import { load } from './data.js';
import { changed } from './filters.js';
import { openFilters } from './rail.js';
import { startSelecting } from './select.js';

export function searchBar() {
  const input = h('input', { id: 'q', type: 'search', autocomplete: 'off', maxlength: '200', value: S.q, oninput: onSearchInput, onkeydown: onEscape });
  T.input = input;
  T.clearQ = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: clearSearch }, icon('close', 's'));
  T.hint = h('span', { class: 'kbd-hint', 'aria-hidden': 'true' }, '/');
  T.filterN = h('span', { class: 'n' });
  T.filterBtn = h('button', { type: 'button', class: 'tool only-narrow', 'aria-haspopup': 'dialog', onclick: openFilters }, icon('filter', 's'), h('span', { class: 'lbl' }, 'Filters'), T.filterN);
  const edit = M.ctx.can('edit');
  T.barSep = h('span', { class: ['sep', !edit && 'only-narrow'] });
  T.selectBtn = edit && h('button', { type: 'button', class: 'tool', onclick: startSelecting }, icon('check', 's'), h('span', { class: 'lbl' }, 'Select'));
  return h('div', { class: 'bar glass in-list', role: 'search', onfocusout: leaveSearch, onpointerdown: holdFocus },
    h('label', { class: 'find' }, icon('search'), h('span', { class: 'vh' }, 'Search'), input),
    T.clearQ, T.hint, // With nobody to select for, only Filters follows the divider, and wide screens have none.
    T.barSep, T.filterBtn, T.selectBtn);
}

// Where only one bar fits, the search stands in for the selection's while it has the keyboard.
export function focusSearch() {
  if (T.empty) return nothingToSearch();
  if (!T.input?.isConnected) return;
  T.searchEl.classList.add('finding');
  // Someone already typing here keeps their place.
  if (document.activeElement === T.input) return;
  T.input.focus();
  // So that typing replaces the last search.
  T.input.select();
}

// An empty archive has no search box: the press is answered, and the keyboard is not left on nothing.
export function nothingToSearch() {
  M.ctx.toast('Nothing to search yet');
  if (document.activeElement === document.body) document.getElementById('page').focus({ preventScroll: true });
}

function leaveSearch(e) {
  // A sheet opened from the search gives the keyboard back to it.
  if (!e.currentTarget.contains(e.relatedTarget) && !e.relatedTarget?.closest('.overlay')) e.currentTarget.classList.remove('finding');
}

// Where the selection's bar is waiting, Escape empties the search, and once more goes back to it.
function onEscape(e) {
  const bar = e.key === 'Escape' && T.barHost.querySelector('.selection:not(.leaving)');
  if (!bar || getComputedStyle(bar).visibility !== 'hidden') return;
  // Not every browser empties a search box on Escape.
  e.preventDefault();
  if (e.target.value) return clearSearch();
  T.searchEl.classList.remove('finding');
  bar.querySelector('.sel-count').focus();
}

// Safari gives a pressed button no focus: the bar would go from under the press.
function holdFocus(e) {
  if (e.currentTarget.classList.contains('finding') && e.target !== T.input) e.preventDefault();
}

export function drawBarCount() {
  if (!T.input) return;
  // A narrow phone would cut the count off mid-word.
  T.input.placeholder = T.base == null || innerWidth < 700 ? 'Search' : `Search ${fmtN(T.base)} ${T.base === 1 ? 'document' : 'documents'}`;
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
    if (!S.q) leaveBest();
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
  leaveBest();
  if (T.input) { T.input.value = ''; T.input.focus(); }
  changed();
}
