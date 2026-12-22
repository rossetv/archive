// The Library: filter rail, arrivals, the list by month, a preview pane, search, selection and upload.
import { h, clear } from './dom.js';
import { loadStyles } from './shell.js';
import { FACETS, put, S, T, M, plain } from './library/state.js';
import { load } from './library/data.js';
import { drawRail } from './library/rail.js';
import { emptyArchive, drawMain } from './library/main-view.js';
import { drawPreview } from './library/preview.js';
import { searchBar, drawBarCount } from './library/search.js';
import { drawBar, placeBar } from './library/bar.js';
import { longPress } from './library/select.js';
import { listen, dropEvents } from './library/drop.js';
import { onKey } from './library/keys.js';

export function drawAll() {
  if (!T.lib) return;
  T.empty = T.loaded && !T.error && T.base === 0 && plain() && !(T.arrivals && (T.arrivals.processing_total || T.arrivals.needs_look_total));
  if (T.empty) {
    put(T.root, emptyArchive());
    return drawBar();
  }
  if (!T.lib.isConnected) put(T.root, T.lib);
  drawRail();
  drawMain();
  drawPreview();
  drawBar();
}

export async function render(root, params, c) {
  M.ctx = c;
  const mine = ++M.seq;
  await Promise.all(['library', 'lib-filters', 'lib-select', 'arrivals'].map(loadStyles));
  if (mine !== M.seq) return;
  Object.assign(T, {
    root, docs: [], matches: 0, next: '', facets: null, arrivals: null, base: null, error: '', loaded: false, empty: false,
    picked: new Set(), selecting: false, current: null, barHost: c.barHost, input: null,
  });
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
  dropEvents();
  longPress(root);
  await load();
}

// Opens the Library on documents that need a look, dropping any search or filter left from an earlier visit.
export function showNeedsLook() {
  S.q = ''; S.from = ''; S.to = ''; S.noDate = false;
  for (const k of FACETS) S.f[k].clear();
  S.f.status.add('needs');
}

export function destroy() {
  M.seq++;
  Object.values(M.timers).forEach(clearTimeout);
  M.timers = {};
  M.stops.forEach((f) => f());
  M.stops = [];
  if (T.barHost) clear(T.barHost);
  T.lib = T.main = T.rail = T.preview = T.barHost = T.input = null;
  T.onFilters = null;
}
