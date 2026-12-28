// The Library: a desk, the folder or search opened where it stands, and one paper large over either.
import { h, clear } from './dom.js';
import { parse } from './router.js';
import { ownScroll } from './steps.js';
import { loadStyles, searchAsked } from './shell.js';
import { put, T, M, resetFilters, S, plain, layer, layerClasses, putAway } from './library/state.js';
import { apply, load, restore, openView, goTo, addressQuery, keepPlace, keepAnswer, nearEnd, onVisibility, onPopstate, move } from './library/data.js';
import { drawDesk } from './library/desk.js';
import { drawOpen, redrawOpen } from './library/open.js';
import { resized, scrolled } from './library/spread.js';
import { band, drawBand, focusSearch } from './library/band.js';
import { onKey } from './library/keys.js';
import { leaving } from './library/note.js';
import { drawPicked, longPress } from './library/pick.js';
import { outside } from './library/find.js';
import { sync, stop } from './library/meaning.js';
import { listen, dropEvents } from './library/drop.js';

export { move };

// The sheets of css/library, one for each part.
const PARTS = ['frame', 'desk', 'note', 'open', 'card', 'band', 'find', 'view', 'pick', 'more', 'add'];

// keep: the ids of the documents that have not changed, when the same list is drawn again.
export function drawAll(keep) {
  if (!T.lib) return;
  T.empty = T.loaded && !T.error && T.base === 0 && plain() && !(T.arrivals && (T.arrivals.processing_total || T.arrivals.needs_look_total));
  layerClasses();
  // Before anything is drawn from it: what was answered this visit stands at once.
  sync();
  if (layer() === 'desk') drawDesk();
  else if (keep) redrawOpen(keep);
  else drawOpen();
  drawBand();
  drawPicked();
}

export async function render(root, params, c) {
  // Linked in the page already: asked for again only if that failed.
  ['library', 'lib-filters', 'lib-select', 'search', 'arrivals', 'art', ...PARTS.map((part) => `library/${part}`)].forEach((name) => loadStyles(name));
  M.ctx = c;
  Object.assign(T, {
    root, docs: [], matches: 0, next: '', facets: null, arrivals: null, base: null, error: '', loaded: false, empty: false,
    marks: [], picked: new Set(), selecting: false, current: null, barHost: c.barHost, input: null,
    // What is close in meaning to the search, and whether Enter waits for the first of that.
    close: null, follow: false, aborter: null, listing: null,
    query: null, seen: '', busy: false, news: 0, covered: 0, stale: false, left: false, retry: null, unwritten: false, since: Date.now(), told: '', unchecked: false, all: null,
    // What is drawn: its layer, address and large paper, and the addresses the history moves between.
    layer: null, shown: null, paper: null, address: null, want: '', expect: null, moved: null, from: null, among: [],
    y: 0, deskY: 0, focus: null,
    // What the desk was last told, and the piles of what is open.
    desk: null, deskArrivals: null, deskPiles: null, piles: null, seenNewest: new Set(),
  });
  const place = openView();
  if (place) T.current = place.current;
  T.deskEl = h('div', { class: 'l-desk' });
  T.openEl = h('section', { class: 'l-open', 'aria-label': 'Documents', hidden: true });
  T.viewEl = h('div', { class: 'l-view' });
  T.lib = h('div', { class: 'l-frame' }, T.deskEl, T.openEl, T.viewEl);
  T.searchEl = band();
  // Lasts as long as the screen does: a screen reader hears only what changes in an element already there.
  T.said = h('p', { class: 'vh', role: 'status' });
  put(root, T.lib);
  put(T.barHost, T.searchEl, T.said);

  listen(document, 'pointerdown', outside, true);
  listen(window, 'wheel', outside, { passive: true });
  listen(window, 'touchmove', outside, { passive: true });
  listen(window, 'archive:search', (e) => { e.preventDefault(); focusSearch(); });
  listen(window, 'resize', () => { drawBand(); resized(); });
  listen(window, 'scroll', () => { T.y = scrollY; scrolled(); nearEnd(); }, { passive: true });
  listen(document, 'focusin', (e) => { if (e.target.id !== 'page') T.focus = e.target; });
  listen(document, 'focusout', (e) => { if (!e.relatedTarget) T.focus = null; });
  listen(document, 'keydown', onKey);
  listen(window, 'pagehide', keepPlace);
  listen(document, 'visibilitychange', onVisibility);
  listen(window, 'popstate', onPopstate);
  listen(document, 'click', onLibraryLink);
  dropEvents();
  longPress(root);
  ownScroll(true);
  T.address = location.hash;
  T.want = addressQuery();
  const lib = T.lib;
  // Not waited for: the router would hold up its spinner over what is already there.
  if (restore()) {
    if (place) goTo(place);
    load({ count: place?.count, marks: T.marks, quiet: true });
  } else {
    apply({ count: place?.count, marks: place?.marks }).then((ok) => { if (ok && place && T.lib === lib) goTo(place); });
  }
  if (searchAsked()) focusSearch();
}

// A link to the Library, followed while on it: from anything open it goes back to the desk, and on the desk there is
// nowhere to go but the top.
function onLibraryLink(e) {
  if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || !e.target.closest('a[href="#/library"]')) return;
  e.preventDefault();
  if (layer() === 'desk' && !S.paper) scrollTo(0, 0);
  else putAway();
}

// Asked only on the way out of the Library, not as something opens over the desk.
export function canLeave() {
  return (parse().name === 'library' && location.hash !== T.address) || leaving();
}

// Opens the Library on documents that need a look, dropping any search or filter left from an earlier visit.
export function showNeedsLook() {
  resetFilters();
  S.f.status.add('needs');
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
  ownScroll(false);
  if (T.barHost) clear(T.barHost);
  document.getElementById('app').classList.remove('choosing');
  document.body.classList.remove('l-at-desk', 'l-at-open', 'l-at-view', 'l-picking');
  T.lib = T.deskEl = T.openEl = T.viewEl = T.barHost = T.input = T.searchEl = null;
  T.aborter = null;
  T.onFilters = null;
}
