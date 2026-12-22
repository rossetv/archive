// The Library: filter rail, arrivals, the list by month, a preview pane, search, selection and upload.
import { h, clear } from './dom.js';
import { put, T, M, plain, resetFilters, S } from './library/state.js';
import { load, openView, writeAddress, keepPlace, onVisibility } from './library/data.js';
import { drawRail } from './library/rail.js';
import { emptyArchive, drawMain, redrawMain } from './library/main-view.js';
import { drawPreview } from './library/preview.js';
import { searchBar, drawBarCount } from './library/search.js';
import { drawBar, placeBar } from './library/bar.js';
import { longPress } from './library/select.js';
import { listen, dropEvents } from './library/drop.js';
import { onKey } from './library/keys.js';

// keep: the ids of the documents that have not changed, when the same list is drawn again.
export function drawAll(keep) {
  if (!T.lib) return;
  T.empty = T.loaded && !T.error && T.base === 0 && plain() && !(T.arrivals && (T.arrivals.processing_total || T.arrivals.needs_look_total));
  if (T.empty) {
    put(T.root, emptyArchive());
    return drawBar();
  }
  if (!T.lib.isConnected) put(T.root, T.lib);
  if (!keep || !T.rail.contains(document.activeElement)) drawRail();
  if (keep) redrawMain(keep);
  else drawMain();
  // Drawing the preview again would blink its picture.
  if (!keep?.has(T.current ?? T.docs.find((d) => d.status === 'ready')?.id)) drawPreview();
  drawBar();
}

export async function render(root, params, c) {
  M.ctx = c;
  Object.assign(T, {
    root, docs: [], matches: 0, next: '', facets: null, arrivals: null, base: null, error: '', loaded: false, empty: false,
    picked: new Set(), selecting: false, current: null, barHost: c.barHost, input: null,
    query: null, busy: false, stale: false, retry: null, unwritten: false, since: Date.now(), hash: location.hash,
  });
  const place = openView();
  if (place) T.current = place.current;
  T.rail = h('aside', { class: 'rail', 'aria-label': 'Filters' });
  T.main = h('main', { id: 'results', 'aria-label': 'Documents' });
  T.preview = h('aside', { class: 'preview', 'aria-label': 'Preview' });
  T.lib = h('div', { class: 'lib' }, T.rail, T.main, T.preview);
  T.searchEl = searchBar();
  put(root, T.lib);
  put(T.barHost, T.searchEl);
  drawBarCount();

  listen(window, 'archive:search', () => { if (T.input && T.input.isConnected) T.input.focus(); });
  listen(window, 'resize', placeBar);
  listen(document, 'keydown', onKey);
  listen(window, 'pagehide', keepPlace);
  listen(document, 'visibilitychange', onVisibility);
  // What could not be written while a sheet was open. Later, so that the router has heard of the change first.
  listen(window, 'popstate', () => { if (T.unwritten) setTimeout(writeAddress); });
  // The router does not redraw for the address the page was opened on, so the current choice goes back in it.
  listen(window, 'hashchange', () => { if (location.hash === T.hash) setTimeout(writeAddress); });
  dropEvents();
  longPress(root);
  const lib = T.lib;
  if (await load({ count: place?.count }) && place && T.lib === lib) scrollTo(0, place.y);
}

// Opens the Library on documents that need a look, dropping any search or filter left from an earlier visit.
export function showNeedsLook() {
  resetFilters();
  S.f.status.add('needs');
  M.known = true;
}

export function destroy() {
  keepPlace();
  M.seq++;
  Object.values(M.timers).forEach(clearTimeout);
  M.timers = {};
  M.stops.forEach((f) => f());
  M.stops = [];
  if (T.barHost) clear(T.barHost);
  T.lib = T.main = T.rail = T.preview = T.barHost = T.input = null;
  T.onFilters = null;
}
