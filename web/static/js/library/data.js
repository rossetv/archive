// Fetching what is shown and keeping it up to date, and the address and place that bring it back.
import { navigate, parse, replace } from '../router.js';
import { uncovered, under } from '../steps.js';
import { touched } from '../api.js';
import { clear } from '../dom.js';
import { drawAll } from '../library.js';
import { PAGE, SORTS, FACETS, CORE, S, T, M, filterCount, resetFilters, selectionOn, ownFilters, isRange, valuesOf, setRange, addressAmount, pruneFilters, anyBackwards, isBackwards, filterParams, ordered, isOpen, layer, piled, layerClasses } from './state.js';
import { patchRow } from './card.js';
import { trayRows, redrawDesk, questionLeft } from './desk.js';
import { learnNames } from './more.js';
import { drawBand } from './band.js';
import { drawPaper } from './view.js';
import { setList, getPlace, setPlace, setSaid, getSaid, setAnswer, getAnswer, setDesk, getDesk } from './context.js';
import { matchTicked, awaitingIds, heal, end as endPicking } from './pick.js';
import { closeDocs, changedList, forgetAnswers, sync } from './meaning.js';
import { reveal } from './spread.js';

const NO_ACCESS = 'You haven’t been given access to any documents yet. Ask an admin to add you to a group.';
// The most documents the server gives in one request.
const MOST = 200;
// How near the end of the page the next ones are asked for.
const NEAR_END = 700;

/* ---------- the address ---------- */

// The query of what is chosen. What was opened is written first; all papers are opened by their order alone.
export function addressQuery(paper = S.paper) {
  const p = new URLSearchParams();
  if (S.all) p.set('sort', S.sort || (S.q ? 'best' : 'newest'));
  if (isOpen()) {
    for (const [k, v] of ordered()) p.append(k, v);
    // Which of the filters the last search made, so that after a reload they still go with the next one.
    for (const [k, v] of S.made) if (S.f[k].has(v)) p.append('made', `${k}.${v}`);
    if (!S.all && S.sort) p.set('sort', S.sort);
    if (S.view) p.set('view', S.view);
    if (S.near && S.q) p.set('close', '1');
  }
  if (paper) p.set('paper', paper);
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
  const head = [...p.keys()].find((k) => !['paper', 'made', 'close'].includes(k));
  S.all = head === 'sort' || head === 'view';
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
  for (const key of p.getAll('pile')) S.pile.add(key);
  S.loose = p.get('loose') === '1';
  S.order = [...p].filter(([k]) => !['sort', 'view', 'made', 'close', 'paper'].includes(k)).map(([k, v]) => [k, k === 'q' ? v.trim() : v]);
  // 'grid' was the old name of pictures.
  S.view = ['lines', 'piles'].includes(p.get('view')) ? p.get('view') : '';
  const best = S.q && p.get('sort') === 'best';
  S.sort = best || SORTS.some(([k]) => k === p.get('sort')) ? p.get('sort') : null;
  S.near = Boolean(S.q) && p.get('close') === '1';
  S.paper = /^[1-9]\d{0,14}$/.test(p.get('paper')) ? Number(p.get('paper')) : null;
  // Words that came with a link have never been read for what to ask by meaning; '' would say there is nothing.
  const ours = asked?.q === S.q;
  if (ours) Object.assign(S, { note: asked.note, left: asked.left || '' });
  if (S.q) S.ask = ours ? asked.ask : null;
  if (same) Object.assign(S, { left, ask, note, unheard });
}

const withoutPaper = (query) => {
  const p = new URLSearchParams(query);
  p.delete('paper');
  return p.toString();
};

// Whether an address asks for anything to be open, whatever comes of it: a filter of an attribute that is off is not
// even read.
const names = (query) => [...new URLSearchParams(query)].some(([k, v]) => v && !['paper', 'made', 'close', 'sort', 'view'].includes(k));

// Drops what names an attribute that is off, so that it goes from the address too. With nothing else chosen, all
// papers stay open rather than the desk, whose address would still name it.
function prune(had = isOpen()) {
  pruneFilters();
  if (had && !isOpen()) S.all = true;
}

// Reads the address into S. Returns the place to go back to, if it is of what is now open.
export function openView() {
  const at = location.hash.indexOf('?');
  const query = at >= 0 ? location.hash.slice(at + 1) : '';
  const place = getPlace();
  const asked = history.state?.asked;
  // The words left in the box may have been taken after the entry was last written: the place, kept as the page
  // goes, has them.
  const left = asked && place?.query === withoutPaper(query) && place.asked?.q === asked.q && place.asked.left;
  // What an entry was given may be lost in a reload: what was said of the words is noted beside it.
  const said = asked ? null : getSaid();
  const lost = said?.query === withoutPaper(query) ? { q: said.q, ask: null, left: '', note: said.note } : asked;
  readAddress(query, left ? { ...asked, left } : lost);
  // What an earlier visit or an old link picked may be of an attribute that has since gone.
  prune(names(query));
  return place && place.query === addressQuery(null) ? place : null;
}

const hashOf = (query) => (query ? '#/library?' + query : '#/library');
// {query: without the large paper, paper}
function split(hash) {
  const p = new URLSearchParams(hash.split('?')[1] || '');
  const paper = p.get('paper');
  p.delete('paper');
  return { query: p.toString(), paper };
}
const withPaper = ({ query, paper }) => hashOf([query, paper && `paper=${paper}`].filter(Boolean).join('&'));
// The layer beneath an address: what is open beneath a large paper, the desk beneath what is open.
const below = (hash) => {
  const { query, paper } = split(hash);
  return paper ? hashOf(query) : query ? '#/library' : null;
};

// The router's move, from a step of ours or of the browser's. A new step that stands on the layer beneath it says so,
// so that closing it can step back.
export function move(params, fresh) {
  if (!T.lib) return;
  const hash = location.hash;
  const was = T.address;
  const { y, focus } = T;
  if (fresh && was && below(hash) === withPaper(split(was))) history.replaceState({ ...history.state, under: true }, '');
  // A step of ours: S is already that, and may be ahead of the address.
  const ours = T.expect === hash;
  T.expect = null;
  if (!ours) {
    const query = hash.split('?')[1] || '';
    readAddress(query);
    prune(names(query));
    // Or the next change would take the choices just left as taken off, and open all papers.
    T.want = addressQuery();
    // Back has no press to move from.
    T.from = null;
  }
  const from = split(was || '');
  const to = split(hash);
  T.address = hash;
  apply();
  // The router has just put the page at its top: what was in sight stays.
  if (from.query === to.query) scrollTo(0, y);
  else if (!to.query) scrollTo(0, T.deskY);
  // And has taken the focus, which someone typing keeps, and so does the large paper.
  if (focus?.isConnected && (T.barHost.contains(focus) || T.viewEl.contains(focus))) focus.focus({ preventScroll: true });
  T.moved?.();
}

// Every change of the address goes through here, one at a time, each decided once the one before has landed.
let tail = Promise.resolve();
const queue = (step) => (tail = tail.then(step).catch((e) => console.error(e)));

const overlayOpen = () => Boolean(document.querySelector('.overlay:not(.leaving), .menu-layer:not(.leaving)'));
const mine = () => Boolean(T.lib) && parse().name === 'library';

// Replaces the address, keeping the entry's place in history.
function put(hash, asked) {
  if (location.hash !== hash || JSON.stringify(history.state?.asked ?? null) !== JSON.stringify(asked)) replace(hash, { asked, person: M.ctx.me()?.user.id });
  T.address = location.hash;
}

async function push(hash, asked) {
  T.expect = hash;
  const moved = new Promise((resolve) => { T.moved = resolve; setTimeout(resolve, 1000); });
  navigate(hash);
  await moved;
  T.moved = null;
  if (!mine()) return;
  if (location.hash === hash) put(hash, asked);
  // Gone elsewhere before the router heard of the step: the address is read as it now is.
  else if (T.expect) {
    T.expect = null;
    move({}, false);
  }
}

async function stepBack() {
  await under();
  // Tells the router which address is now on show, or a step forward again would look like no change.
  replace(location.hash);
  T.address = location.hash;
}

async function write(target, asked) {
  if (!mine()) return;
  // The top entry is the copy an open sheet or menu made: writing there would be undone by closing it.
  T.unwritten = overlayOpen();
  if (T.unwritten) return;
  if (history.state?.overlay) await uncovered();
  const hash = hashOf(target);
  const to = split(hash);
  let at = split(location.hash);
  if (at.paper && !to.paper) {
    if (history.state?.under) await stepBack();
    else put(hashOf(at.query), asked);
    at = split(location.hash);
  }
  if (!mine()) return;
  if (!at.paper && to.paper) return push(hash, asked);
  if (at.query !== to.query) {
    if (!at.query && to.query) return push(hash, asked);
    if (at.query && !to.query && history.state?.under) await stepBack();
  }
  put(hash, asked);
}

// Writes the address of what S holds, without drawing anything.
export function writeAddress() {
  if (!mine()) return Promise.resolve();
  const target = addressQuery();
  const asked = asking();
  setSaid(S.note && { query: addressQuery(null), q: S.q, note: S.note });
  T.want = target;
  return queue(() => write(target, asked));
}

// Whether what was open held choices of the person's own, rather than the words and what a search made of them.
function hadChoices(query) {
  const p = new URLSearchParams(query);
  const made = p.getAll('made');
  return [...p].some(([k, v]) => !['q', 'sort', 'view', 'made', 'close', 'paper'].includes(k) && !made.includes(`${k}.${v}`));
}

// Writes the address of what S holds and draws it. Resolves once what it asks for is on screen.
export function commit({ desk = false } = {}) {
  if (!T.lib) return Promise.resolve(false);
  // The last choice taken off leaves all papers; only a search's words cleared go back to the desk.
  if (!desk && !S.all && !ordered().length && hadChoices(T.want)) S.all = true;
  writeAddress();
  // The same opened once more, as from the message of an upload, is opened anew.
  if (layer() === 'open' && behind() && T.paper === S.paper) T.shown = null;
  return apply();
}
M.commit = commit;

// Brings what is drawn in step with S.
export function apply(opts) {
  if (!T.lib) return Promise.resolve(false);
  const at = layer();
  const was = T.layer;
  T.layer = at;
  const key = addressQuery(null);
  let loaded = Promise.resolve(true);
  // The desk's place, noted before it goes. T.y and not scrollY: on a step Forward the router has scrolled to the
  // top by now.
  if (was === 'desk' && at === 'open') T.deskY = T.y;
  layerClasses();
  if (key !== T.shown) {
    T.shown = key;
    // Put away: a list that lacks what has come is not drawn again when it is next opened.
    if (behind() && at === 'desk') T.query = null;
    if (at !== was) {
      // What another search showed is not drawn as this one's.
      if (at === 'open' && T.query !== apiQuery()) Object.assign(T, { docs: [], matches: 0, next: '', piles: null, loaded: false, query: null, error: '' });
      drawAll();
    }
    loaded = load(opts);
    // Here and not in move(), which the router does not call for a step back of our own.
    if (was === 'open' && at === 'desk') scrollTo(0, T.deskY);
  }
  if (T.paper !== S.paper) {
    T.paper = S.paper;
    drawPaper();
  }
  drawBand();
  return loaded;
}

/* ---------- the place ---------- */

export function keepPlace() {
  if (!T.lib || !T.loaded || T.left) return;
  // With a further page, what is close in meaning is out of the list a document steps through: one of them, being
  // opened, steps through the close ones alone.
  const at = parse();
  const opened = at.name === 'doc' && Number(at.params.id);
  const near = closeDocs();
  if (T.next && near.some((d) => d.id === opened)) setList({ ids: near.map((d) => d.id), query: T.query, cursor: '', total: near.length });
  const count = T.docs.length + Math.max(0, behind());
  // A reload cuts off the requests under way before the page goes: the failure it leaves does not take the place of
  // what is kept of the same list.
  if (T.error && !count && getPlace()?.query === addressQuery(null)) return;
  // The first card in view, and how far down the window it stands.
  const host = layer() === 'open' ? T.openEl : T.deskEl;
  const read = [...host.querySelectorAll('.l-card')].find((r) => r.getBoundingClientRect().bottom > 0);
  setPlace({
    query: addressQuery(null), asked: asking(), count, y: scrollY, current: T.current,
    row: read?.dataset.id, top: read?.getBoundingClientRect().top,
    marks: T.marks.filter(([n]) => n < count),
  });
}

// Puts a paper where it stood in the window. Cards out of sight stand at an estimated height, and those coming into
// view take their own on the next frames.
function settle(id, top) {
  const lib = T.lib;
  const hold = (frames) => {
    const read = T.lib === lib && reveal(id);
    if (!read) return;
    const off = read.getBoundingClientRect().top - top;
    // Whole pixels, as WebKit rounds a scroll down and the shortfalls would add up over redraws.
    if (Math.abs(off) >= 1) scrollBy(0, Math.round(off));
    if (frames) requestAnimationFrame(() => hold(frames - 1));
  };
  hold(3);
}

// Puts the paper that was being read back where it stood: the height scrolled to may not hold the same one.
export function goTo(place) {
  scrollTo(0, place.y);
  if (place.row) settle(Number(place.row), place.top);
}

// The paper the keyboard is on, else the first in sight, of those a redraw leaves as they were: one that moved or was
// refiled would take the page with it.
function beingRead(same) {
  if (layer() !== 'open' || scrollY <= 0) return null;
  const seen = [...T.openEl.querySelectorAll('.l-card[data-id]')].filter((el) => {
    const box = el.getBoundingClientRect();
    return same.has(Number(el.dataset.id)) && box.bottom > 0 && box.top < innerHeight;
  });
  const el = seen.find((c) => c.contains(document.activeElement)) || seen[0];
  return el && { id: Number(el.dataset.id), top: el.getBoundingClientRect().top };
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

const KEPT = ['docs', 'matches', 'laid', 'next', 'marks', 'facets', 'arrivals', 'base', 'all', 'query', 'piles'];

export function apiQuery() {
  if (piled()) return `piles?${filterParams()}`;
  const params = filterParams();
  if (S.sort) params.set('sort', S.sort);
  params.set('limit', String(PAGE));
  return params.toString();
}

export function keepAnswer() {
  const whole = T.lib && T.loaded && !T.error;
  if (layer() === 'open') setAnswer(T.query, whole && Object.fromEntries(KEPT.map((k) => [k, T[k]])));
  if (T.desk && !T.error) setDesk({ desk: T.desk, arrivals: T.deskArrivals, piles: T.deskPiles, held: questionLeft(), facets: T.all, base: T.base });
}

// Draws what was kept for what is now asked for, and says whether there was any. It has still to be checked.
export function restore() {
  const desk = layer() === 'desk';
  const kept = desk ? getDesk() : getAnswer(apiQuery());
  if (!kept) return false;
  if (desk) Object.assign(T, { desk: kept.desk, deskArrivals: kept.arrivals, deskAsked: null, deskPiles: kept.piles, deskHeld: kept.held, all: kept.facets, facets: kept.facets, base: kept.base });
  else Object.assign(T, kept);
  Object.assign(T, { loaded: true, unchecked: true, layer: layer(), shown: addressQuery(null) });
  drawAll();
  apply();
  return true;
}

// A kept answer that could not be confirmed is not left up, nor kept for later.
function dropKept() {
  setAnswer('', null);
  setDesk(null);
  Object.assign(T, { unchecked: false, loaded: false, docs: [], matches: 0, next: '', marks: [], facets: null, arrivals: null, base: null, all: null, piles: null, desk: null, deskArrivals: null, deskAsked: null, deskPiles: null, deskHeld: null });
  clear(T.openEl);
  drawAll();
}

/* ---------- fetching ---------- */

// What a document steps through from: what close in meaning follows the words only where no page of them is left.
export function listed() {
  if (piled()) {
    const ids = (T.piles?.one_offs || []).map((d) => d.id);
    return setList({ ids, query: '', cursor: '', total: ids.length });
  }
  const close = T.next ? [] : closeDocs();
  setList({ ids: joined(trayRows(), T.docs.concat(close)).map((d) => d.id), query: T.query, cursor: T.next || '', total: placed() + close.length });
}

// A page can start on a document the one before ended with, when the list changed between them.
function joined(have, more) {
  const seen = new Set(have.map((d) => d.id));
  return have.concat(more.filter((d) => !seen.has(d.id)));
}

// marks: [rows before it, cursor] pairs kept from an earlier load of this list, which let its pages be asked for
// side by side. The answer carries its own.
// grown: what is known to be the total, where as many more are wanted as there are new ones.
async function fetchDocs(get, params, count, marks = [], grown = Infinity) {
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
  count += Math.max(0, out.total - grown);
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

// How many papers the list on screen has: those that came since it was laid out are only counted in T.matches.
export const placed = () => (T.next ? Math.max(T.laid, T.docs.length + 1) : T.docs.length);

// How many have come since then, or left where that is less than none.
export const behind = () => T.matches - (T.piles ? T.laid : placed());

// The totals of the whole Library are asked for again with the next answer: something was changed or filed.
export const recount = () => { T.covered = -1; };

// Whether the years have a row above the papers.
const years = (f) => (f?.year?.length || 0) + (f?.no_date > 0 ? 1 : 0) > 1 || S.f.year.size > 0 || S.noDate;

const nameOf = (x) => x.id ?? x.key;

const has = (list, x) => list.some((y) => nameOf(y) === nameOf(x));

// What is on screen, brought up to date by an answer that came by itself: every card stays where it lies, and what is
// new waits until the list is opened, ordered or narrowed anew. gone: whether one the answer lacks has left for
// certain. mine: whether a new one is there by the person's own doing, which takes its place at once. more: whether
// further pages follow.
export function stay(have, fresh, gone, mine, more = false) {
  const now = new Map(fresh.map((x) => [nameOf(x), x]));
  const out = have.map((x) => now.get(nameOf(x)) ?? (gone(x) ? null : x)).filter(Boolean);
  fresh.forEach((x, i) => {
    if (!mine(x) || has(out, x)) return;
    const before = fresh.slice(0, i).findLast((y) => has(out, y));
    // One of a page still to come.
    if (more && before !== fresh[i - 1] && !fresh.slice(i).some((y) => has(out, y))) return;
    out.splice(before ? out.findIndex((y) => nameOf(y) === nameOf(before)) + 1 : 0, 0, x);
  });
  return out;
}

export const isMine = (d) => touched.has(d.id);

function stayDocs(dr) {
  const had = T.docs.length;
  const at = new Map(T.docs.map((d, i) => [d.id, i]));
  // Where the answer ends before the list does, those after the last one it shares may only have been pushed past its end.
  const end = dr.next_cursor ? at.get(dr.documents.findLast((d) => at.has(d.id))?.id) ?? -1 : Infinity;
  T.docs = stay(T.docs, dr.documents, (d) => at.get(d.id) < end || isMine(d), isMine, Boolean(T.next));
  if (T.next) T.laid += T.docs.length - had;
}

// The same for a folder in piles. A pile names a few of its papers only: one missing from the one-offs may be in a
// pile that has come or changed since the folder was opened, and those of a missing pile among the one-offs.
function stayPiles(have, fresh) {
  const was = new Map(have.piles.map((p) => [p.key, JSON.stringify(p)]));
  const mine = (p) => p.papers.some((id) => touched.has(id));
  const made = new Set(fresh.piles.filter((p) => !was.has(p.key) && mine(p)).flatMap((p) => p.papers));
  const moved = have.moved || fresh.piles.some((p) => was.get(p.key) !== JSON.stringify(p));
  const sure = !moved && fresh.loose <= fresh.one_offs.length;
  const oneOffs = stay(have.one_offs, fresh.one_offs, (d) => sure || isMine(d) || made.has(d.id), isMine);
  const piles = stay(have.piles, fresh.piles, () => sure && fresh.one_offs.every((d) => has(have.one_offs, d)), mine);
  // One-offs with no heading of their own get none: it would push what is there down.
  const bare = have.loose <= have.one_offs.length && !(have.piles.length && have.one_offs.length);
  return { ...fresh, moved, piles, one_offs: oneOffs, loose: bare ? oneOffs.length : fresh.loose };
}

const rows = () => T.docs.concat(T.arrivals ? T.arrivals.processing.concat(T.arrivals.needs_look) : [], T.piles?.one_offs || []);
const snapshot = () => new Map(rows().map((d) => [d.id, JSON.stringify(d)]));
const unchanged = (before) => new Set(rows().filter((d) => before.get(d.id) === JSON.stringify(d)).map((d) => d.id));

function dim(on) {
  T.busy = on;
  T.openEl.toggleAttribute('aria-busy', on);
  // Held back, so that a quick answer shows nothing.
  T.openEl.style.transition = on ? 'opacity var(--duration-quick) var(--easing-out) var(--delay-reveal)' : '';
  T.openEl.style.opacity = on ? '.5' : '';
}

// The cards on screen answer an earlier search: what counts them is hidden.
function setStale(on) {
  T.stale = on;
  T.openEl.toggleAttribute('data-stale', on);
}

// Whoever is refused may no longer see any of what was answered before: on the desk, in the list or kept for later.
function forgetRefused() {
  setAnswer('', null);
  setDesk(null);
  Object.assign(T, { docs: [], next: '', facets: null, arrivals: null, base: null, all: null, piles: null, desk: null, deskArrivals: null, deskAsked: null, deskPiles: null });
}

// count: how many documents to bring back. quiet: a background refresh, which leaves the screen alone if it fails.
// hold: what is on screen stays as it lies, as in a quiet one: it is news that brings the answer.
// Resolves true once the answer is on screen.
export async function load({ more = false, count = 0, marks, quiet = false, hold = quiet } = {}) {
  // Signed out behind a gateway, the page stays up with nobody to ask for.
  if (!T.lib || !M.ctx.me()) return false;
  if (layer() === 'desk') return loadDesk({ quiet });
  if (more && piled()) return false;
  // "Show more" asks for no ids: while they are awaited, or a kept list is unchecked, that comes first.
  if (more && (awaitingIds() || T.unchecked)) {
    if (!await load({ hold: true, count: T.docs.length + PAGE })) return false;
    if (!T.next) return true;
  }
  const mine = ++M.seq;
  // What a whole list asked for now will have seen of the news.
  const covers = T.news;
  clearTimeout(M.timers.poll);
  writeAddress();
  const query = apiQuery();
  const piles = piled();
  const params = new URLSearchParams(query);
  const due = T.covered < 0;
  // The same list again is redrawn around what is already there.
  const same = !more && query === T.query;
  const still = same && hold && T.loaded && (T.docs.length > 0 || closeDocs().length > 0 || Boolean(T.piles?.piles.length || T.piles?.one_offs.length));
  // A kept list being checked has had what is close asked for as it was drawn.
  if (!more && !(quiet && T.unchecked)) changedList(hold);
  if (T.query && query !== T.query) forgetAnswers();
  // "Show more" keeps the cards too: one built anew would stand at an estimate until it came into view again.
  const before = (same || more) && snapshot();
  const answer = () => JSON.stringify([T.docs, T.matches, T.next, T.facets, T.arrivals, T.base, T.all, T.matched, T.error, T.piles]);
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
      const isPlain = !S.q && !filterCount();
      const [dr, fr, ar, base, pr] = await Promise.all([
        // Rows that are ticked stay loaded.
        piles ? null : fetchDocs(get, params, Math.max(PAGE, count, same || T.picked.size ? T.docs.length + Math.max(0, behind()) : 0), marks, still ? T.matches : Infinity),
        get('/api/facets?' + filterParams()),
        isPlain ? get('/api/arrivals') : null,
        !isPlain && (T.base == null || T.unchecked || covers > T.covered) ? get('/api/facets') : null,
        piles ? get('/api/piles?' + filterParams()) : null,
      ]);
      if (mine !== M.seq) return false;
      if (leftOut(fr)) {
        await M.ctx.refreshMe();
        if (mine !== M.seq) return false;
        const had = filterCount();
        prune();
        // The server passed over what has gone: the list is asked for again without it.
        if (filterCount() < had) return load({ count, marks, quiet, hold });
      }
      const matched = dr && await matchTicked(dr.documents);
      if (mine !== M.seq) return false;
      T.matched = matched;
      const known = still && (dr ? !T.docs.length || dr.documents.some((d) => has(T.docs, d))
        : pr.piles.some((p) => has(T.piles.piles, p)) || pr.one_offs.some((d) => has(T.piles.one_offs, d)));
      if (known) {
        if (dr) stayDocs(dr);
        else T.piles = stayPiles(T.piles, pr);
        // The row of years above the papers neither comes nor goes.
        if (years(T.facets) !== years(fr)) Object.assign(fr, { year: T.facets?.year, no_date: T.facets?.no_date });
      } else {
        T.docs = dr?.documents || [];
        T.piles = pr;
        T.laid = dr ? dr.total : fr.total;
        // The next page follows what is on screen, so these change only with it.
        T.next = dr?.next_cursor || '';
        T.marks = dr?.marks || [];
      }
      // While only what is close in meaning is up, a paper with the words that has come since is not spoken of.
      T.matches = dr ? T.docs.length && dr.total : fr.total;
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
      // Totals that fell due while this was on its way are still to be asked for.
      if (due || T.covered >= 0) T.covered = covers;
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
    const fault = more || (!S.q && !filterCount()) ? 'Something went wrong.' : 'The search didn’t go through.';
    T.error = T.noAccess ? NO_ACCESS : e.status === 500 ? fault : e.message;
    if (T.noAccess) {
      forgetRefused();
      if (selectionOn()) endPicking();
    }
    // After a failed "Show more" the cards still answer what was asked.
    setStale(!more && T.docs.length > 0);
    T.retry = isBackwards(e.message) ? null : () => load({ more });
  }
  dim(false);
  T.loaded = true;
  // A redraw drops a selection and the like, so a background fetch that brought nothing new draws nothing.
  if (quiet && answer() === was) {
    // What is close in meaning may have changed though the list has not.
    sync();
    heal();
    schedule();
    catchUp();
    return true;
  }
  const keep = before && !T.error ? unchanged(before) : null;
  // More papers come below what is read, and a scroll then would stop a finger's momentum.
  const read = keep && !more && beingRead(keep);
  drawAll(keep);
  if (read) settle(read.id, read.top);
  schedule();
  catchUp();
  return !T.error;
}

// The next ones come as the end of the list comes near.
export function nearEnd() {
  if (layer() !== 'open' || !T.next || T.busy || T.error || T.unchecked || T.paper) return;
  if (scrollY + innerHeight > document.documentElement.scrollHeight - NEAR_END) load({ more: true });
}

/* ---------- the desk ---------- */

// The browser's day, as the server's clock may be in another zone.
const today = () => new Date().toLocaleDateString('sv');
const seeNewest = (docs) => { for (const d of docs || []) T.seenNewest.add(d.id); };

// Each part of the desk is drawn when its own answer is there.
async function loadDesk({ quiet = false } = {}) {
  const mine = ++M.seq;
  const covers = T.news;
  clearTimeout(M.timers.poll);
  dim(false);
  const get = (path) => M.ctx.api.get(path, T.unchecked ? { ask: false } : undefined);
  const part = async (path, keep) => {
    const v = await get(path);
    if (mine === M.seq && T.lib) {
      keep(v);
      redrawDesk();
    }
    return v;
  };
  const desk = part(`/api/desk?today=${today()}`, (v) => { T.desk = v; T.loaded = true; T.error = ''; T.empty = v.total === 0; seeNewest(v.newest); });
  // With three folders or fewer the largest piles stand beside them.
  const few = (M.ctx.me().collections?.length ?? Infinity) <= 3 || desk.then((d) => d.folders.filter((f) => f.count).length <= 3, () => false);
  // When the arrivals on show were asked for, so that nobody takes an older answer for news.
  const asked = performance.now();
  try {
    await Promise.all([
      desk,
      part('/api/arrivals', (v) => { T.deskArrivals = v; T.deskAsked = asked; seeNewest(v.newest); M.ctx.setActivityCount(v.activity_count); }),
      part('/api/facets', (v) => { if (v.total !== T.base) T.query = null; T.all = T.facets = v; T.base = v.total; learnNames(v); }),
      Promise.resolve(few).then((yes) => (yes ? part('/api/piles', (v) => { T.deskPiles = v; }) : (T.deskPiles = null))),
    ]);
    if (mine !== M.seq || !T.lib) return false;
    T.unchecked = false;
    T.noAccess = false;
    T.error = '';
    T.covered = covers;
  } catch (e) {
    if (mine !== M.seq || !T.lib) return false;
    if (T.unchecked) {
      dropKept();
      if (e.status === 401) return loadDesk();
      quiet = false;
    }
    if (quiet && e.status !== 403) {
      if (e.status === 401) T.loaded = false;
      schedule();
      return false;
    }
    T.noAccess = e.status === 403;
    T.error = T.noAccess ? NO_ACCESS : e.status === 500 ? 'Something went wrong.' : e.message;
    if (T.noAccess) {
      forgetRefused();
      // Or the same list, opened again, would be taken as still on screen.
      T.query = null;
    }
    T.retry = () => load();
  }
  T.loaded = true;
  redrawDesk();
  drawBand();
  schedule();
  catchUp();
  return !T.error;
}

/* ---------- while documents are arriving ---------- */

// News stays pending until a whole answer asked for after it has come. Only an answer asks again: after a failure it
// waits for the next one, which a fetch of its own would wipe the words of.
function catchUp() {
  if (!T.error && T.news > T.covered) load({ quiet: true });
}

// News of documents added. A load under way is not cut short, which would lose the press that asked for it.
export function added(opts) {
  T.news++;
  if (!T.busy) load({ hold: true, ...opts });
}

const arriving = (a) => JSON.stringify([a.processing_total, a.needs_look_total, a.processing.map((d) => d.id), a.needs_look.map((d) => d.id)]);

// The desk and the list of all papers have the arrivals to say so; a search or filter only its own cards.
const reading = () => {
  if (layer() === 'desk') return T.deskArrivals?.processing_total > 0;
  return T.arrivals ? T.arrivals.processing_total > 0 : !T.stale && T.docs.some((d) => d.status === 'processing');
};

// The desk asks on its own, as a paper may arrive by email or be filed while nothing is being read.
function schedule() {
  clearTimeout(M.timers.poll);
  if (!T.lib || document.hidden || (layer() === 'open' && !reading())) return;
  M.timers.poll = setTimeout(refresh, reading() && Date.now() - T.since < 60_000 ? 5000 : 30_000);
}

// Whether the list has to be fetched again. A search or filter has no arrivals of its own to compare with: it looks
// at what was there last time, and for a card of its own that is no longer being read.
function outdated(a) {
  if (T.arrivals) return arriving(a) !== arriving(T.arrivals);
  const moved = T.seen && arriving(a) !== T.seen;
  T.seen = arriving(a);
  return moved || T.docs.some((d) => d.status === 'processing' && !a.processing.some((p) => p.id === d.id));
}

// Whether the arrivals tell of something the desk has not shown: a paper being read or gone from there, or a new one.
function newOnDesk(a) {
  const had = T.deskArrivals;
  if (!had) return false;
  const now = new Set(a.processing.map((d) => d.id));
  const was = new Set(had.processing.map((d) => d.id));
  return [...now].some((id) => !was.has(id)) || [...was].some((id) => !now.has(id)) || (a.newest || []).some((d) => !T.seenNewest.has(d.id));
}

async function refresh() {
  if (T.busy) return;
  // The arrivals alone cannot confirm a kept answer, nor bring a part of the desk that never came.
  if (T.unchecked || (layer() === 'desk' && (!T.desk || !T.all || T.error))) return load({ quiet: true });
  const mine = M.seq;
  let a;
  const asked = performance.now();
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
  M.ctx.setActivityCount(a.activity_count);
  if (layer() === 'desk') return refreshDesk(a, asked, mine);
  if (outdated(a)) {
    recount();
    return load({ quiet: true });
  }
  const before = snapshot();
  const fresh = new Map(a.processing.concat(a.needs_look).map((d) => [d.id, d]));
  if (T.arrivals) T.arrivals = a;
  // Only a search's own cards say where its words were found.
  T.docs = T.docs.map((d) => (fresh.has(d.id) ? { ...fresh.get(d.id), match: d.match } : d));
  const same = unchanged(before);
  for (const d of rows()) if (!same.has(d.id)) patchRow(d);
  heal();
  schedule();
}

async function refreshDesk(a, asked, mine) {
  const had = T.deskArrivals;
  const hadAsked = T.deskAsked;
  const news = newOnDesk(a);
  const started = a.processing.some((d) => !had?.processing.some((p) => p.id === d.id));
  T.deskArrivals = a;
  T.deskAsked = asked;
  redrawDesk();
  if (started) T.since = Date.now();
  if (news) {
    try {
      const [desk, facets] = await Promise.all([M.ctx.api.get(`/api/desk?today=${today()}`), M.ctx.api.get('/api/facets')]);
      // With three folders or fewer the largest piles stand beside them.
      const piles = desk.folders.filter((f) => f.count).length <= 3 ? await M.ctx.api.get('/api/piles') : null;
      if (mine !== M.seq || !T.lib) return;
      Object.assign(T, { desk, deskPiles: piles, all: facets, facets, base: facets.total, empty: desk.total === 0 });
      learnNames(facets);
      seeNewest(desk.newest);
      seeNewest(a.newest);
      // What was open before the news is asked for afresh when it is opened again.
      T.query = null;
      redrawDesk();
      drawBand();
    } catch {
      // What is up stands, and the news is still news next time.
      if (mine === M.seq) Object.assign(T, { deskArrivals: had, deskAsked: hadAsked });
    }
  }
  schedule();
}

// An upload has been seen filed. A fetch already under way brings it without another.
export function filed() {
  T.since = Date.now();
  recount();
  if (!T.busy) return load({ quiet: true });
}

export function onVisibility() {
  clearTimeout(M.timers.poll);
  if (document.hidden) return;
  T.since = Date.now();
  if (layer() === 'desk' || T.arrivals || reading()) refresh();
}
