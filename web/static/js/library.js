// The Library: filter rail, arrivals, the list by month, a preview pane, search, selection and upload.
import { h, clear } from './dom.js';
import { loadStyles, searchAsked } from './shell.js';
import { put, T, M, plain, resetFilters, S } from './library/state.js';
import { load, openView, goTo, writeAddress, keepPlace, keepAnswer, restore, onVisibility, onPopstate } from './library/data.js';
import { drawRail } from './library/rail.js';
import { emptyArchive, drawMain, redrawMain } from './library/main-view.js';
import { drawPreview, loadShot, markShown, shownByDefault } from './library/preview.js';
import { tilePictures, markStuck } from './library/list.js';
import { searchBar, drawBarCount, focusSearch } from './library/search.js';
import { releaseCard } from './library/arrivals.js';
import { drawBar, placeBar } from './library/bar.js';
import { longPress } from './library/select.js';
import { listen, dropEvents } from './library/drop.js';
import { setPlace, getSort } from './library/context.js';
import { onKey } from './library/keys.js';
import { searchPanel, outside } from './library/panel.js';
import { sync, stop } from './library/meaning.js';

// keep: the ids of the documents that have not changed, when the same list is drawn again.
export function drawAll(keep) {
  if (!T.lib) return;
  T.empty = T.loaded && !T.error && T.base === 0 && plain() && !(T.arrivals && (T.arrivals.processing_total || T.arrivals.needs_look_total));
  if (T.empty) {
    put(T.root, emptyArchive());
    return drawBar();
  }
  if (!T.lib.isConnected) put(T.root, T.lib);
  // Before anything is drawn from it: what was answered this visit stands at once.
  sync();
  drawRail();
  if (keep) redrawMain(keep);
  else drawMain();
  // Drawing the preview again would blink its picture.
  if (!keep?.has(T.current ?? shownByDefault()?.id)) drawPreview();
  drawBar();
}

export async function render(root, params, c) {
  // Linked in the page already: asked for again only if that failed.
  ['library', 'lib-filters', 'lib-select', 'search', 'arrivals'].forEach((name) => loadStyles(name));
  M.ctx = c;
  Object.assign(T, {
    root, docs: [], matches: 0, next: '', facets: null, arrivals: null, base: null, error: '', loaded: false, empty: false,
    marks: [], picked: new Set(), selecting: false, current: null, barHost: c.barHost, input: null,
    // The search panel: the search being typed, its last answer, what is lit and what is on its way.
    read: null, answer: null, lit: 0, doc: -1, aborter: null, reading: null, listing: null, shut: false,
    // What is close in meaning to it, and whether Enter waits for the first of that.
    close: null, follow: false,
    query: null, seen: '', busy: false, news: 0, covered: 0, stale: false, left: false, sortButton: null, retry: null, unwritten: false, since: Date.now(), told: '', all: null, unchecked: false, card: null, late: false,
  });
  const place = openView();
  if (place) T.current = place.current;
  T.rail = h('aside', { class: 'rail', 'aria-label': 'Filters' });
  T.main = h('section', { id: 'results', 'aria-label': 'Documents' });
  T.preview = h('aside', { class: 'preview', 'aria-label': 'Preview' });
  T.lib = h('div', { class: 'lib' }, T.rail, T.main, T.preview);
  T.searchEl = searchBar();
  // Lasts as long as the screen does: a screen reader hears only what changes in an element already there.
  T.said = h('p', { class: 'vh', role: 'status' });
  put(root, T.lib);
  T.panel = searchPanel();
  put(T.barHost, T.searchEl, T.panel, T.said);
  drawBarCount();

  listen(document, 'pointerdown', outside, true);
  listen(window, 'wheel', outside, { passive: true });
  listen(window, 'touchmove', outside, { passive: true });
  listen(window, 'archive:search', (e) => { e.preventDefault(); focusSearch(); });
  if (searchAsked()) focusSearch();
  listen(window, 'resize', placeBar);
  // A phone turned or a window widened may need sharper pictures.
  listen(window, 'resize', () => { tilePictures(); loadShot(); markShown(); drawBarCount(); releaseCard(); });
  listen(window, 'scroll', markStuck, { passive: true });
  listen(document, 'keydown', onKey);
  listen(window, 'pagehide', keepPlace);
  listen(document, 'visibilitychange', onVisibility);
  listen(window, 'popstate', onPopstate);
  listen(document, 'click', onLibraryLink);
  dropEvents();
  longPress(root);
  const lib = T.lib;
  // Not waited for: the router would hold up its spinner over a list that is already there.
  if (restore()) {
    if (place) goTo(place);
    load({ count: place?.count, marks: T.marks, quiet: true });
    return;
  }
  if (await load({ count: place?.count, marks: place?.marks }) && place && T.lib === lib) goTo(place);
}

// A link to the Library, followed while on it: a search or filters come off, as one step in history; with
// none there is nowhere to go but the top.
function onLibraryLink(e) {
  if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || !e.target.closest('a[href="#/library"]')) return;
  if (plain() && S.sort === getSort()) {
    e.preventDefault();
    scrollTo(0, 0);
    return;
  }
  // Before the link is followed: the router then draws the whole list, with no earlier place to go back to.
  resetFilters();
  S.sort = getSort();
  setPlace(null);
  T.loaded = false;
}

// Opens the Library on documents that need a look, dropping any search or filter left from an earlier visit.
export function showNeedsLook() {
  resetFilters();
  S.f.status.add('needs');
  M.known = true;
}

export function destroy() {
  keepPlace();
  keepAnswer();
  M.seq++;
  T.aborter?.abort();
  stop();
  Object.values(M.timers).forEach(clearTimeout);
  M.timers = {};
  M.stops.forEach((f) => f());
  M.stops = [];
  if (T.barHost) clear(T.barHost);
  document.getElementById('app').classList.remove('choosing');
  document.documentElement.style.removeProperty('--bar-shift');
  T.lib = T.main = T.rail = T.preview = T.barHost = T.input = T.panel = null;
  T.read = T.answer = T.aborter = null;
  T.onFilters = null;
}
