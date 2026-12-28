// The panel over the search box: what was typed, read as filters and words, to pick one.
import { askingSignIn } from '../api.js';
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { amountText } from '../attributes.js';
import { WIDE, fmtN, fmtDate, put, S, T, M, attr, oneOf, leaveBest, dropSearch } from './state.js';
import { load, writeAddress } from './data.js';
import * as meaning from './meaning.js';
import { drawRail } from './rail.js';
import { filterParams } from './filters.js';
import { entry } from './list.js';
import { drawMain } from './main-view.js';
import { drawPreview, markShown } from './preview.js';
import { drawBar } from './bar.js';
import { moveTo } from './keys.js';
import { drawBarCount } from './search.js';

// The filters a reading can set.
const READ_KEYS = ['sender', 'type', 'person', 'collection', 'year'];
// The wait after the last key.
const REST = 120;

export function searchPanel() {
  // A press in the panel leaves the keyboard in the box.
  return h('div', { class: 'drop glass search-panel', id: 'search-panel', role: 'listbox', 'aria-label': 'What to show', hidden: true, onpointerdown: (e) => e.preventDefault() });
}

export const panelOpen = () => Boolean(T.panel && !T.panel.hidden);
// Whether what is in the box is still on its way to being read.
export const unread = () => Boolean(M.timers.read || T.aborter);

const choices = () => T.answer?.data.readings || [];
// Documents to pick straight away: as many as fit in five rows. A phone keeps the room for the list.
const room = () => (innerWidth < 700 ? 0 : Math.max(0, Math.min(3, 5 - choices().length)));
// Those of the first reading, and by meaning what came close. With none of those, the list of the reading lit in its
// place gives them.
function straight() {
  const [first, second] = choices();
  if (first?.kind !== 'meaning') return (T.answer?.data.documents || []).slice(0, room());
  const came = T.answer.close?.documents;
  if (came?.length) return came.slice(0, room());
  return fellTo(second) ? T.docs.slice(0, room()) : [];
}
const fellTo = (choice) => Boolean(T.answer?.fell) && !T.stale && S.q === choice?.words;
const litIndex = () => (T.doc >= 0 ? choices().length + T.doc : T.lit);

function abort() {
  clearTimeout(M.timers.read);
  delete M.timers.read;
  T.aborter?.abort();
  T.aborter = null;
}

export function typed(value) {
  abort();
  meaning.typed();
  T.shut = false;
  if (!value.trim()) return false;
  M.timers.read = setTimeout(read, REST);
  return true;
}

// The filters set by hand as they stood before this search, and what the last one made.
function begin() {
  const made = new Set(S.made.map(([k, v]) => `${k}:${v}`));
  const hand = Object.fromEntries(READ_KEYS.map((k) => [k, [...S.f[k] || []].filter((v) => !made.has(`${k}:${v}`))]));
  return { hand, noDate: S.noDate, made: S.made, left: S.left };
}

// The last search's filters stay only while its words are being added to.
function keeps(left, q) {
  const has = new Set(q.toLowerCase().split(/\s+/));
  return Boolean(left) && left.toLowerCase().split(/\s+/).every((w) => has.has(w));
}

export function read() {
  // Words typed go nowhere while their sign-in is asked for.
  const held = askingSignIn();
  if (held) {
    const lib = T.lib;
    held.then((ok) => { if (ok && T.lib === lib) read(); }, () => {});
    return null;
  }
  abort();
  const q = T.input.value.trim();
  if (!q) return null;
  T.read ||= begin();
  const session = T.read;
  const kept = keeps(session.left, q) ? session.made : [];
  const hand = Object.fromEntries(READ_KEYS.map((k) => [k, new Set([...session.hand[k], ...kept.filter(([key]) => key === k).map(([, v]) => v)])]));
  const params = filterParams();
  for (const k of READ_KEYS) {
    params.delete(k);
    for (const v of hand[k]) params.append(k, v);
  }
  if (session.noDate) params.set('date', 'none');
  params.set('q', q);
  // The documents it offers are then the first of the list's.
  if (S.sort) params.set('sort', S.sort);
  const aborter = (T.aborter = new AbortController());
  const lib = T.lib;
  T.reading = ask(params, aborter.signal).then((data) => {
    if (aborter.signal.aborted || T.lib !== lib) return;
    T.aborter = null;
    T.answer = { q, hand, byHand: session.hand, kept, noDate: session.noDate, data };
    T.lit = 0;
    T.doc = -1;
    S.ask = data.ask || '';
    apply(data.readings[0]);
    if (T.shut) shut();
    else draw();
  });
  return T.reading;
}

// Fetched here, not through api.get, so that a newer key stops the older request and its work on the server. Where
// it fails, what was typed is searched as it stands, and the list's own request says what is wrong.
async function ask(params, signal) {
  try {
    const res = await fetch(`/api/search/read?${params}`, { signal, credentials: 'same-origin', headers: { Accept: 'application/json', 'X-Requested-With': 'XMLHttpRequest' } });
    if (res.ok) return await res.json();
  } catch { /* as below */ }
  return { readings: [], documents: [], mended: [], whole: true };
}

// The filters a corrected word may have become, as [key, value]: those named by it, or any where none is. The
// correction is said only while the word or one of them is part of the search.
function became(word, filters) {
  const to = word.toLowerCase();
  const named = filters.filter((f) => f.name.toLowerCase().split(/\s+/).some((w) => w.length > 2 && (w.startsWith(to) || to.startsWith(w))));
  return (named.length ? named : filters).map((f) => [f.key, f.value]);
}

// The list, its filters and the chips show this reading; with none, what was typed. unheard: it stands in for a
// reading by meaning that got no answer.
function apply(choice, unheard = false) {
  const { q, hand, kept, noDate, data } = T.answer;
  // With words, asking again says so; filters alone leave nothing to ask.
  S.unheard = unheard && !choice.words;
  const before = filterParams().toString();
  const filters = choice?.filters || [];
  for (const k of READ_KEYS) {
    const own = filters.filter((f) => f.key === k).map((f) => f.value);
    S.f[k] = new Set(own.length ? own : hand[k]);
  }
  S.noDate = noDate && !filters.some((f) => f.key === 'year');
  const { byHand } = T.answer;
  S.near = choice?.kind === 'meaning';
  S.made = [
    ...kept.filter(([k, v]) => S.f[k].has(v)),
    ...filters.filter((f) => !byHand[f.key]?.includes(f.value)).map((f) => [f.key, f.value]),
  ];
  S.q = choice ? choice.words : q;
  const mended = choice && choice.kind !== 'meaning' ? data.mended : null;
  S.note = mended?.length ? { mended: mended.map((m) => ({ ...m, as: became(m.to, filters) })) } : choice?.kind === 'words' && !data.whole ? { only: S.q } : null;
  if (!S.q) leaveBest();
  drawBar();
  if (filterParams().toString() === before) {
    writeAddress();
    drawMain();
    drawRail();
    return;
  }
  T.current = null;
  scrollTo(0, 0);
  T.listing = load();
}

/* ---------- the panel ---------- */

function words(choice) {
  // The year stands last, but first on a phone: a choice cut short there would lose what tells it from the next.
  const yearFirst = innerWidth < 700 ? -1 : 1;
  const filters = [...choice.filters].sort((a, b) => yearFirst * ((a.key === 'year') - (b.key === 'year'))).map((f) => [
    h('span', { class: 'pair' }, h('span', { class: 'lead' }, `${nameOfFilter(f.key)} `), h('span', { class: 'chip small on' }, h('bdi', null, f.name))),
  ]);
  if (choice.kind === 'meaning') return [h('span', { class: 'lead' }, 'Close in meaning to '), h('b', null, `“${T.answer.q}”`)];
  if (!choice.words) return filters;
  return [choice.kind === 'words' && h('span', { class: 'lead' }, 'Pages that say '), h('b', null, `“${choice.words}”`), ' ', filters];
}

function nameOfFilter(key) {
  if (key === 'year') return 'Year';
  const a = key !== 'collection' && attr(key);
  if (!a) return 'Collection';
  const one = oneOf(a);
  return one.charAt(0).toUpperCase() + one.slice(1);
}

const count = (n) => `${fmtN(n)} ${n === 1 ? 'document' : 'documents'}`;
const ICONS = { words: 'search', filters: 'filter', meaning: 'sparkle' };

function option(i, cls, kids) {
  return h('button', {
    type: 'button', class: ['m-item', cls], id: `opt-${i}`, role: 'option', tabindex: '-1',
    // Moving, not entering: a panel that opens under a still pointer changes nothing.
    onpointermove: () => light(i), onclick: () => { light(i); take(); },
  }, kids);
}

// How many came close, once that is known.
function tally(choice) {
  if (choice.kind !== 'meaning') return choice.total ? count(choice.total) : '';
  const came = T.answer.close;
  // Not a live region: what came of it is said through the one there is.
  if (!came) return h('span', { class: 'spinner', role: 'img', 'aria-label': 'Looking' });
  if (came.state === 'silent') return 'No answer';
  return came.documents.length ? count(came.documents.length) : 'None';
}

// The places of documents still on their way, which are not to be picked.
const ghosts = () => (choices()[0]?.kind === 'meaning' && !T.answer.close ? Array.from({ length: room() }, () => h('div', { class: 'm-item doc ghost', 'aria-hidden': 'true' }, h('span', { class: 'thumb tiny' }), h('i'))) : []);

// The title marked, and the page picture, as the list draws them for these words.
function documentRow(d, i, sought) {
  const q = S.q;
  S.q = sought;
  const row = entry(d);
  S.q = q;
  const box = row.querySelector('.thumb');
  box.classList.add('tiny');
  return option(i, 'doc', [
    box,
    h('span', { class: 'what' }, ...row.querySelector('.ttl').childNodes),
    d.amount && h('span', { class: 'amount' }, amountText(d.amount)),
    h('span', { class: 'c' }, d.date ? fmtDate(d.date) : 'No date'),
  ]);
}

function draw() {
  const list = choices();
  const show = list.length > 0 && !T.shut;
  T.panel.hidden = !show;
  T.input.setAttribute('aria-expanded', String(show));
  if (!show) return T.input.removeAttribute('aria-activedescendant');
  const docs = straight();
  const waiting = ghosts();
  if (T.doc >= docs.length) T.doc = -1;
  put(T.panel,
    list.map((c, i) => option(i, null, [icon(ICONS[c.kind], 's'), h('span', { class: 'what' }, words(c)), h('span', { class: 'c' }, tally(c))])),
    (docs.length > 0 || waiting.length > 0) && h('div', { class: 'm-sep', role: 'presentation' }),
    // Nothing is marked in the title of what came close in meaning.
    docs.map((d, i) => documentRow(d, list.length + i, d.near ? '' : S.q)),
    waiting);
  place();
  markLit();
}

// What is close in meaning has come, to a panel still up.
export function closeIn() {
  if (panelOpen()) draw();
}

function markLit() {
  for (const el of T.panel.querySelectorAll('[role="option"]')) el.setAttribute('aria-selected', String(el.id === `opt-${litIndex()}`));
  T.input.setAttribute('aria-activedescendant', `opt-${litIndex()}`);
}

// As wide as the search box and over it.
export function place() {
  if (!panelOpen()) return;
  const box = T.searchEl.getBoundingClientRect();
  T.panel.style.left = `${box.left}px`;
  T.panel.style.width = `${box.width}px`;
}

export function light(i) {
  if (i === litIndex()) return;
  const doc = i >= choices().length ? i - choices().length : -1;
  // The documents are those of the first reading, or of the one lit in its place.
  const choice = doc >= 0 ? Number(fellTo(choices()[1])) : i;
  const other = choice !== T.lit;
  T.lit = choice;
  T.doc = doc;
  if (other) apply(choices()[choice]);
  T.current = doc >= 0 ? straight()[doc].id : null;
  markShown();
  if (innerWidth >= WIDE) drawPreview();
  markLit();
}

export function step(by) {
  const n = choices().length + straight().length;
  light((litIndex() + by + n) % n);
}

/* ---------- shutting and taking ---------- */

// Nothing came close: the next reading becomes the lit one, once for each search read. False where there is none.
export function fallBack() {
  const list = choices();
  const i = list.findIndex((c) => c.kind !== 'meaning');
  if (i < 0 || T.answer.fell || S.q !== list[0].words) return false;
  T.answer.fell = true;
  T.lit = i;
  T.doc = -1;
  apply(list[i], T.close?.state === 'silent');
  if (T.shut) {
    T.input.value = list[i].words;
    S.left = list[i].words;
    drawBarCount();
  } else {
    draw();
    // Its documents are known once its list is.
    T.listing?.then(closeIn);
  }
  return true;
}

// Shuts the panel on what is lit, which the list already shows: words that became filters leave the box.
export function shut() {
  if (!T.read && !unread()) return;
  T.shut = true;
  if (T.panel) T.panel.hidden = true;
  T.input?.setAttribute('aria-expanded', 'false');
  T.input?.removeAttribute('aria-activedescendant');
  // What is still on its way is applied when it comes, with the panel left shut.
  if (unread()) return;
  const choice = choices()[T.lit];
  if (choice && T.answer.q === T.input.value.trim()) {
    T.input.value = choice.words;
    S.left = choice.words;
  }
  T.read = null;
  drawBarCount();
}

// Enter, or a press on a row of the panel. A touch keyboard goes away; a mouse or trackpad's keyboard goes on to the
// first result, or the lit one.
export async function take() {
  const box = T.input;
  const lib = T.lib;
  const keys = matchMedia('(hover: hover) and (pointer: fine)').matches;
  meaning.hurry();
  if (M.timers.read) read();
  if (!keys) box.blur();
  const typedText = box.value;
  await T.reading;
  if (T.lib !== lib || (box.value !== typedText && !T.shut)) return;
  shut();
  await T.listing;
  if (!keys || T.lib !== lib || unread() || panelOpen()) return;
  const row = T.main.querySelector(`.entry[data-id="${T.current}"]`) || T.main.querySelector('.entry[data-id]');
  if (row) moveTo(row);
  // With nothing come yet, the keyboard goes to the first of it when it does.
  else T.follow = true;
}

// A filter or an order picked by hand: the panel's readings are of the list as it was, and words still unread are
// read again within the new one.
export function changedByHand() {
  const pending = unread();
  S.unheard = false;
  T.read = null;
  T.answer = null;
  if (T.panel) T.panel.hidden = true;
  T.input?.setAttribute('aria-expanded', 'false');
  T.input?.removeAttribute('aria-activedescendant');
  if (!pending) return;
  abort();
  T.shut = true;
  M.timers.read = setTimeout(read);
}

// The words and the filters this search made go; those set by hand stay.
export function end() {
  abort();
  meaning.stop();
  T.close = null;
  if (T.read) {
    for (const k of READ_KEYS) S.f[k] = new Set(T.read.hand[k]);
    S.noDate = T.read.noDate;
    S.made = [];
  }
  T.read = null;
  T.answer = null;
  if (T.panel) T.panel.hidden = true;
  T.input?.setAttribute('aria-expanded', 'false');
  T.input?.removeAttribute('aria-activedescendant');
  dropSearch();
}

// Pressing or scrolling anywhere else shuts the panel, and does what was meant.
export function outside(e) {
  const at = e.target;
  if (T.panel?.contains(at) || T.clearQ?.contains(at)) return;
  if (T.searchEl?.contains(at) && (e.type !== 'pointerdown' || at.closest('.find'))) return;
  shut();
}
