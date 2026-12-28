// Fetching the documents, keeping them up to date, and the address and place that bring this view back.
import { parse, replace } from '../router.js';
import { clear } from '../dom.js';
import { drawAll } from '../library.js';
import { PAGE, SORTS, FACETS, CORE, S, T, M, plain, filterCount, resetFilters, selectionOn, ownFilters, isRange, valuesOf, setRange, addressAmount, pruneFilters, anyBackwards, isBackwards } from './state.js';
import { filterParams } from './filters.js';
import { patchRow } from './list.js';
import { cardRows } from './arrivals.js';
import { learnNames } from './rail.js';
import { drawBarCount } from './search.js';
import { setList, getPlace, setPlace, setAnswer, getAnswer, getSort } from './context.js';
import { matchTicked, awaitingIds, endSelecting } from './select.js';
import { closeDocs, changedList, forgetAnswers, sync } from './meaning.js';

const NO_ACCESS = 'You haven’t been given access to any documents yet. Ask an admin to add you to a group.';
// The most documents the server gives in one request.
const MOST = 200;

/* ---------- the address and the place ---------- */

function addressQuery() {
  const p = filterParams();
  // Which of the filters the last search made, so that after a reload they still go with the next one.
  for (const [k, v] of S.made) if (S.f[k].has(v)) p.append('made', `${k}.${v}`);
  if (S.sort) p.set('sort', S.sort);
  if (S.view === 'grid') p.set('view', 'grid');
  if (S.near && S.q) p.set('close', '1');
  return p.toString();
}

// The text to ask by meaning and what was said of the words stay with the history entry and the place kept: the address
// holds only the words left in the box, and the text worked out from those again could differ and be sent a second time.
const asking = () => ((S.q && S.ask !== null) || S.note ? { q: S.q, ask: S.ask, left: S.left, note: S.note } : null);

function readAddress(text, asked = history.state?.asked) {
  const p = new URLSearchParams(text);
  const day = (key) => (/^\d{4}-\d{2}-\d{2}$/.test(p.get(key)) ? p.get(key) : '');
  // Read again, as on the way back from a document, the order Show gave is still its.
  const shown = S.shown && p.get('sort') === 'added';
  // So is what the search made, on the way back to the same list.
  const { left, ask, note, unheard } = S;
  const same = text === addressQuery();
  resetFilters();
  S.shown = shown;
  S.q = (p.get('q') || '').trim();
  const own = ownFilters();
  for (const k of [...FACETS, ...own.filter((a) => !isRange(a)).map((a) => a.key)]) for (const v of p.getAll(k)) valuesOf(k).add(v);
  for (const a of own.filter(isRange)) {
    for (const end of ['from', 'to']) {
      const name = `${a.key}.${end}`;
      const v = a.kind === 'date' ? day(name) : addressAmount(p.get(name) || '');
      if (v) setRange(a.key, end, v);
    }
  }
  S.from = day('from');
  S.to = day('to');
  S.made = p.getAll('made').map((m) => m.split('.')).filter(([k, v]) => FACETS.includes(k) && S.f[k].has(v));
  S.noDate = p.get('date') === 'none';
  // An address with no order of its own means the person's.
  const best = S.q && p.get('sort') === 'best';
  S.sort = best || SORTS.some(([k]) => k === p.get('sort')) ? p.get('sort') : getSort();
  S.view = p.get('view') === 'grid' ? 'grid' : 'list';
  S.near = Boolean(S.q) && p.get('close') === '1';
  // Words that came with a link have never been read for what to ask by meaning; '' would say there is nothing.
  const ours = asked?.q === S.q;
  if (ours) Object.assign(S, { note: asked.note, left: asked.left || '' });
  if (S.q) S.ask = ours ? asked.ask : null;
  if (same) Object.assign(S, { left, ask, note, unheard });
}

// An address with a query wins; the bare one brings back what was last chosen. Returns the place to go back to.
export function openView() {
  const place = getPlace();
  const at = location.hash.indexOf('?');
  if (at >= 0) {
    const query = location.hash.slice(at + 1);
    const asked = history.state?.asked;
    // The words left in the box may have been taken after the entry was last written: the place, kept as the page
    // goes, has them.
    const left = asked && place?.query === query && place.asked?.q === asked.q && place.asked.left;
    readAddress(query, left ? { ...asked, left } : asked);
  }
  else {
    if (!M.known && place) readAddress(place.query, place.asked);
    // A bare link just followed keeps the visit's order. The first look, and a bare entry gone back to, show the
    // person's own: the place kept may be of an order that was only another address's.
    if (!M.known || M.back) S.sort = getSort();
  }
  // What an earlier visit or an old link picked may be of an attribute that has since gone.
  pruneFilters();
  M.back = false;
  M.known = true;
  return place && place.query === addressQuery() ? place : null;
}

export function writeAddress() {
  if (!T.lib || parse().name !== 'library') return;
  // The top entry is the copy an open sheet or menu made: writing there would be undone by closing it.
  T.unwritten = !!history.state?.overlay;
  if (T.unwritten) return;
  const q = addressQuery();
  const hash = q ? '#/library?' + q : '#/library';
  const asked = asking();
  if (location.hash !== hash || JSON.stringify(history.state?.asked ?? null) !== JSON.stringify(asked)) replace(hash, { asked, person: M.ctx.me()?.user.id });
}

export function keepPlace() {
  if (!T.lib || !T.loaded || T.left) return;
  // With a further page, what is close in meaning is out of the list a document steps through: one of them, being
  // opened, steps through the close ones alone.
  const at = parse();
  const opened = at.name === 'doc' && Number(at.params.id);
  const near = closeDocs();
  if (T.next && near.some((d) => d.id === opened)) setList({ ids: near.map((d) => d.id), query: T.query, cursor: '', total: near.length });
  const count = T.docs.length;
  // A reload cuts off the requests under way before the page goes: the failure it leaves does not take the place of
  // what is kept of the same list.
  if (T.error && !count && getPlace()?.query === addressQuery()) return;
  // The first row in view, and how far down the window it stands.
  const read = [...T.main.querySelectorAll('.entry')].find((r) => r.getBoundingClientRect().bottom > 0);
  setPlace({
    query: addressQuery(), asked: asking(), count, y: scrollY, current: T.current,
    row: read?.dataset.id, top: read?.getBoundingClientRect().top,
    marks: T.marks.filter(([n]) => n < count),
  });
}

// Puts the row that was being read back where it stood. Rows out of sight stand at an estimated height, so the
// height scrolled to may not hold the same row, and the rows coming into view take their own on the next frames.
export function goTo(place) {
  scrollTo(0, place.y);
  const lib = T.lib;
  const settle = (frames) => {
    const read = T.lib === lib && T.main.querySelector(`.entry[data-id="${place.row}"]`);
    if (!read) return;
    const off = read.getBoundingClientRect().top - place.top;
    if (Math.abs(off) >= 1) scrollBy(0, off);
    if (frames) requestAnimationFrame(() => settle(frames - 1));
  };
  settle(3);
}

// Back and Forward move the old page's scroll before it is taken down, so the place is kept here, ahead of that.
export function onPopstate() {
  if (parse().name !== 'library') {
    keepPlace();
    T.left = true;
  // What could not be written while a sheet was open. Later, so that the router has heard of the change first.
  } else if (T.unwritten) setTimeout(writeAddress);
}

/* ---------- the kept answer ---------- */

const KEPT = ['docs', 'matches', 'next', 'marks', 'facets', 'arrivals', 'base', 'all', 'query'];

export function apiQuery() {
  const params = filterParams();
  if (S.sort) params.set('sort', S.sort);
  params.set('limit', String(PAGE));
  return params.toString();
}

export function keepAnswer() {
  const whole = T.lib && T.loaded && !T.error;
  setAnswer(T.query, whole && Object.fromEntries(KEPT.map((k) => [k, T[k]])));
}

// Draws what was kept for the list now asked for, and says whether there was any. It has still to be checked.
export function restore() {
  const kept = getAnswer(apiQuery());
  if (!kept) return false;
  Object.assign(T, kept, { loaded: true, unchecked: true });
  drawAll();
  return true;
}

// A kept list that could not be confirmed is not left up, nor kept for later.
function dropKept() {
  setAnswer('', null);
  Object.assign(T, { unchecked: false, loaded: false, docs: [], matches: 0, next: '', marks: [], facets: null, arrivals: null, base: null, all: null, card: null, late: false });
  for (const el of [T.rail, T.main, T.preview]) clear(el);
  drawBarCount();
}

/* ---------- fetching ---------- */

// What a document steps through from: what close in meaning follows the words only where no page of them is left.
export function listed() {
  const close = T.next ? [] : closeDocs();
  setList({ ids: joined(cardRows(), T.docs.concat(close)).map((d) => d.id), query: T.query, cursor: T.next || '', total: T.matches + close.length });
}

// A page can start on a document the one before ended with, when the list changed between them.
function joined(have, more) {
  const seen = new Set(have.map((d) => d.id));
  return have.concat(more.filter((d) => !seen.has(d.id)));
}

// marks: [rows before it, cursor] pairs kept from an earlier load of this list, which let its pages be asked for
// side by side. The answer carries its own.
async function fetchDocs(get, params, count, marks = []) {
  const ask = (cursor, limit) => {
    const q = new URLSearchParams(params);
    q.set('limit', String(Math.min(limit, MOST)));
    if (cursor) q.set('cursor', cursor);
    return get('/api/documents?' + q);
  };
  const starts = [[0, '']];
  for (let at = 0; count - at > MOST;) {
    const next = marks.findLast(([n]) => n > at && n <= at + MOST);
    if (!next) break;
    starts.push(next);
    at = next[0];
  }
  const pages = await Promise.all(starts.map(([at, cursor], i) => ask(cursor, (starts[i + 1]?.[0] ?? count) - at)));
  const out = pages[0];
  out.marks = [];
  const note = () => out.next_cursor && out.marks.push([out.documents.length, out.next_cursor]);
  const add = (next) => {
    out.documents = joined(out.documents, next.documents);
    out.next_cursor = next.next_cursor;
    note();
  };
  note();
  // A page fits only where the one before it ends where it did last time: the list may have changed since.
  for (let i = 1; i < pages.length && out.next_cursor === starts[i][1]; i++) add(pages[i]);
  while (out.next_cursor && out.documents.length < count) add(await ask(out.next_cursor, count - out.documents.length));
  return out;
}

// Whether the choices lack one that is picked, as when its attribute has been turned off since this page heard of
// it. A list that matches nothing lacks them too.
function leftOut(facets) {
  const lacks = (key) => !facets.attributes?.some((a) => a.key === key);
  return Object.keys(S.r).some(lacks) || Object.entries(S.f).some(([k, set]) => set.size > 0
    && (CORE.includes(k) ? !facets[k]?.length : !FACETS.includes(k) && lacks(k)));
}

const rows = () => T.docs.concat(T.arrivals ? T.arrivals.processing.concat(T.arrivals.needs_look) : []);
const snapshot = () => new Map(rows().map((d) => [d.id, JSON.stringify(d)]));
const unchanged = (before) => new Set(rows().filter((d) => before.get(d.id) === JSON.stringify(d)).map((d) => d.id));

function dim(on) {
  T.busy = on;
  T.main.toggleAttribute('aria-busy', on);
  // Held back, so that a quick answer shows nothing.
  T.main.style.transition = on ? 'opacity var(--duration-quick) var(--easing-out) var(--delay-reveal)' : '';
  T.main.style.opacity = on ? '.55' : '';
}

// The rows on screen answer an earlier search: what counts them is hidden (library.css).
function setStale(on) {
  T.stale = on;
  T.main.toggleAttribute('data-stale', on);
}

// count: how many documents to bring back. quiet: a background refresh, which leaves the screen alone if it fails.
// Resolves true once the answer is on screen.
export async function load({ more = false, count = 0, marks, quiet = false } = {}) {
  if (!T.lib) return false;
  // "Show more" asks for no ids, and adds to what is there: while ids are awaited, or a kept list is unchecked,
  // it brings the whole list.
  if (more && (awaitingIds() || T.unchecked)) {
    more = false;
    count = T.docs.length + PAGE;
  }
  const mine = ++M.seq;
  // What a whole list asked for now will have seen of the news.
  const covers = T.news;
  clearTimeout(M.timers.poll);
  writeAddress();
  const query = apiQuery();
  const params = new URLSearchParams(query);
  // The same list again is redrawn around what is already there.
  const same = !more && query === T.query;
  // A kept list being checked has had what is close asked for as it was drawn.
  if (same && !(quiet && T.unchecked)) changedList();
  if (T.query && query !== T.query) forgetAnswers();
  // "Show more" keeps the rows too: one built anew would stand at an estimate until it came into view again.
  const before = (same || more) && snapshot();
  const answer = () => JSON.stringify([T.docs, T.matches, T.next, T.facets, T.arrivals, T.base, T.matched, T.error]);
  const was = quiet && answer();
  if (!quiet) T.seen = '';
  if (!quiet) dim(true);
  if (!quiet && !more) setStale(!same && T.docs.length > 0);
  try {
    const wrong = anyBackwards();
    if (wrong) throw new Error(wrong);
    if (more) {
      const dr = await M.ctx.api.get(`/api/documents?${query}&cursor=${encodeURIComponent(T.next)}`);
      if (mine !== M.seq) return false;
      T.docs = joined(T.docs, dr.documents);
      T.next = dr.next_cursor;
      if (T.next) T.marks.push([T.docs.length, T.next]);
    } else {
      // While a kept list is up, a refusal has to take it away before anyone is asked to sign in.
      const get = (path) => M.ctx.api.get(path, T.unchecked ? { ask: false } : undefined);
      const isPlain = plain();
      const [dr, fr, ar, base] = await Promise.all([
        // Rows that are ticked stay loaded.
        fetchDocs(get, params, Math.max(PAGE, count, same || T.picked.size ? T.docs.length : 0), marks),
        get('/api/facets?' + filterParams()),
        isPlain ? get('/api/arrivals') : null,
        !isPlain && (T.base == null || T.unchecked) ? get('/api/facets') : null,
      ]);
      if (mine !== M.seq) return false;
      if (leftOut(fr)) {
        await M.ctx.refreshMe();
        if (mine !== M.seq) return false;
        const had = filterCount();
        pruneFilters();
        // The server passed over what has gone: the list is asked for again without it.
        if (filterCount() < had) return load({ count, marks, quiet });
      }
      const matched = await matchTicked(dr.documents);
      if (mine !== M.seq) return false;
      T.matched = matched;
      T.docs = dr.documents;
      T.matches = dr.total;
      T.next = dr.next_cursor;
      T.marks = dr.marks;
      T.facets = fr;
      T.arrivals = ar;
      if (ar) M.ctx.setActivityCount(ar.activity_count);
      T.query = query;
      // Every choice this person has, as last answered: what a list that finds nothing shows.
      if (isPlain || base) T.all = base || fr;
      if (base) learnNames(base);
      learnNames(fr);
      if (isPlain) T.base = fr.total;
      else if (base) T.base = base.total;
      T.covered = covers;
    }
    T.error = '';
    T.noAccess = false;
    T.unchecked = false;
    setStale(false);
    listed();
  } catch (e) {
    if (mine !== M.seq) return false;
    if (T.unchecked) {
      dropKept();
      // Asked again, now over an empty list, the server's refusal brings the question of signing in.
      if (e.status === 401) return load({ count, marks });
      quiet = false;
    }
    if (quiet && e.status !== 403) {
      // What is on screen is not to be kept by someone signed out.
      if (e.status === 401) T.loaded = false;
      schedule();
      return false;
    }
    if (awaitingIds()) T.matched = null;
    T.noAccess = e.status === 403;
    // A fault of the server's own says nothing a reader can use.
    const fault = more || plain() ? 'Something went wrong.' : 'The search didn’t go through.';
    T.error = T.noAccess ? NO_ACCESS : e.status === 500 ? fault : e.message;
    if (T.noAccess) {
      Object.assign(T, { docs: [], facets: null, arrivals: null, base: null, all: null, next: '' });
      if (selectionOn()) endSelecting();
    }
    // After a failed "Show more" the rows still answer what was asked.
    setStale(!more && T.docs.length > 0);
    T.retry = isBackwards(e.message) ? null : () => load({ more });
  }
  dim(false);
  T.loaded = true;
  // A redraw drops a selection and the like, so a background fetch that brought nothing new draws nothing.
  if (quiet && answer() === was) {
    // What is close in meaning may have changed though the list has not.
    sync();
    schedule();
    catchUp();
    return true;
  }
  drawAll(before && !T.error ? unchanged(before) : null);
  schedule();
  catchUp();
  return !T.error;
}

// News stays pending until a whole list asked for after it has come. Only an answer asks again: after a failure it
// waits for the next one, which a fetch of its own would wipe the words of.
function catchUp() {
  if (!T.error && T.news > T.covered) load({ quiet: true });
}

// News of documents added. A load under way is not cut short, which would lose the press that asked for it.
export function added(opts) {
  T.news++;
  if (!T.busy) load(opts);
}

/* ---------- while documents are arriving ---------- */

const arriving = (a) => JSON.stringify([a.processing_total, a.needs_look_total, a.processing.map((d) => d.id), a.needs_look.map((d) => d.id)]);

// The plain list has the arrivals to say so; a search or filter only its own rows.
const reading = () => (T.arrivals ? T.arrivals.processing_total > 0 : !T.stale && T.docs.some((d) => d.status === 'processing'));

function schedule() {
  clearTimeout(M.timers.poll);
  if (!T.lib || document.hidden || !reading()) return;
  M.timers.poll = setTimeout(refresh, Date.now() - T.since < 60_000 ? 5000 : 30_000);
}

// Whether the list has to be fetched again. A search or filter has no arrivals of its own to compare with: it looks
// at what was there last time, and for a row of its own that is no longer being read.
function outdated(a) {
  if (T.arrivals) return arriving(a) !== arriving(T.arrivals);
  const moved = T.seen && arriving(a) !== T.seen;
  T.seen = arriving(a);
  return moved || T.docs.some((d) => d.status === 'processing' && !a.processing.some((p) => p.id === d.id));
}

async function refresh() {
  if (T.busy) return;
  // The arrivals alone cannot confirm a kept list.
  if (T.unchecked) return load({ quiet: true });
  const mine = M.seq;
  let a;
  try {
    a = await M.ctx.api.get('/api/arrivals');
  } catch (e) {
    // The list's own request says what is refused, and takes it off the screen.
    if (e.status === 403) return load({ quiet: true });
    if (e.status === 401) T.loaded = false;
    return schedule();
  }
  if (mine !== M.seq || !T.lib) return;
  T.loaded = true;
  if (outdated(a)) return load({ quiet: true });
  const before = snapshot();
  const fresh = new Map(a.processing.concat(a.needs_look).map((d) => [d.id, d]));
  if (T.arrivals) T.arrivals = a;
  M.ctx.setActivityCount(a.activity_count);
  // Only a search's own rows say where its words were found.
  T.docs = T.docs.map((d) => (fresh.has(d.id) ? { ...fresh.get(d.id), match: d.match } : d));
  const same = unchanged(before);
  for (const d of rows()) if (!same.has(d.id)) patchRow(d);
  schedule();
}

// An upload has been seen filed. A fetch already under way brings it without another.
export function filed() {
  T.since = Date.now();
  if (!T.busy) return load({ quiet: true });
}

export function onVisibility() {
  clearTimeout(M.timers.poll);
  if (document.hidden) return;
  T.since = Date.now();
  if (T.arrivals || reading()) refresh();
}
