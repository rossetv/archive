// The floating bar: search, or the selection tools.
import { clear } from '../dom.js';
import { put, T, selectionOn } from './state.js';
import { drawBarCount } from './search.js';
import { selectionBar } from './select.js';

export function drawBar() {
  if (!T.barHost) return;
  if (T.empty) return clear(T.barHost);
  if (selectionOn()) {
    put(T.barHost, selectionBar());
  } else if (!T.barHost.contains(T.searchEl)) {
    put(T.barHost, T.searchEl);
  }
  drawBarCount();
  placeBar();
}

// A floating bar stays inside the list column on wide screens.
export function placeBar() {
  const bar = T.barHost && T.barHost.querySelector('.bar');
  if (!bar) return;
  bar.classList.remove('tight');
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  if (T.main && innerWidth >= 700) {
    const r = T.main.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
  }
}
