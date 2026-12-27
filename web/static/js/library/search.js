// The search box in the floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtN, S, T, M, filterCount } from './state.js';
import { changed } from './filters.js';
import { typed, shut, end, step, panelOpen } from './panel.js';
import { openFilters } from './rail.js';
import { startSelecting } from './select.js';

export function searchBar() {
  const input = h('input', { id: 'q', type: 'search', autocomplete: 'off', maxlength: '200', value: S.q, oninput: onSearchInput, onkeydown: onSearchKey,
    role: 'combobox', 'aria-autocomplete': 'list', 'aria-controls': 'search-panel', 'aria-expanded': 'false' });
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
  if (e.currentTarget.contains(e.relatedTarget)) return;
  shut();
  // A sheet opened from the search gives the keyboard back to it.
  if (!e.relatedTarget?.closest('.overlay')) e.currentTarget.classList.remove('finding');
}

// Enter is the list's to answer (keys.js).
function onSearchKey(e) {
  if (e.isComposing) return;
  if (e.key === 'Tab') return shut();
  if (panelOpen() && (e.key === 'ArrowDown' || e.key === 'ArrowUp')) {
    e.preventDefault();
    return step(e.key === 'ArrowDown' ? 1 : -1);
  }
  if (e.key === 'Escape') onEscape(e);
}

// Escape shuts the panel, then empties the search. Where the selection's bar is waiting, once more goes back to it.
function onEscape(e) {
  // Not every browser empties a search box on Escape, and none while the panel is up.
  if (panelOpen()) {
    e.preventDefault();
    return shut();
  }
  if (e.target.value || S.q || S.made.length) {
    e.preventDefault();
    return clearSearch();
  }
  const bar = T.barHost.querySelector('.selection:not(.leaving)');
  if (!bar || getComputedStyle(bar).visibility !== 'hidden') return;
  e.preventDefault();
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
  T.clearQ.hidden = !T.input.value;
  T.hint.hidden = !!T.input.value;
  const n = filterCount();
  T.filterN.hidden = !n;
  T.filterN.textContent = String(n);
}

function onSearchInput(e) {
  const v = e.target.value;
  if (!typed(v)) return clearSearch();
  T.clearQ.hidden = false;
  T.hint.hidden = true;
}

export function clearSearch() {
  end();
  if (T.input) { T.input.value = ''; T.input.focus(); }
  changed();
}
