// Search: what was typed, read as filters and words, and what is said of it where the finds are.
import { askingSignIn } from '../api.js';
import { h } from '../dom.js';
import { drawAll } from '../library.js';
import { fmtN, S, T, M, attr, clearPicks, ordered, opened, leaveBest, dropSearch, open } from './state.js';
import { commit, writeAddress, addressQuery } from './data.js';
import { changed, clearAll, filterParams } from './filters.js';
import * as meaning from './meaning.js';
import { card, inQuotes } from './card.js';
import { blocks } from './spread.js';
import { redrawOpen } from './open.js';
import { chips } from './more.js';
import { clearSearch } from './band.js';
import { moveToFirst } from './keys.js';
import { still } from './fly.js';

// The filters a reading can set.
const READ_KEYS = ['sender', 'type', 'person', 'collection', 'year'];
// The wait after the last key.
const REST = 120;
const NO_ANSWER = 'Search by meaning isn’t answering just now.';
const LOOKING = 'Looking for what comes close in meaning…';
const NOTHING_CLOSE = 'Nothing else comes close in meaning.';

// Whether what is in the box is still on its way to being read.
export const unread = () => Boolean(M.timers.read || T.aborter);

// What the words are looked for in. A search read in one place is not carried on in another.
function scope() {
  const p = filterParams();
  p.delete('q');
  return `${S.all}|${p}`;
}

const sessionOn = () => T.read?.lib === T.lib && T.read.at === scope();
// Whether the box holds what somebody is searching for, which is then not to be written over.
export const holds = () => unread() || sessionOn();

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
  if (!value.trim()) {
    close();
    T.current = null;
    return changed();
  }
  // Set from the first key on: the box is the typist's while there is a search to read.
  if (!sessionOn()) T.read = begin();
  M.timers.read = setTimeout(read, REST);
}

// The filters set by hand as they stood before this search, and what the last one made.
function begin() {
  const made = new Set(S.made.map(([k, v]) => `${k}:${v}`));
  const hand = Object.fromEntries(READ_KEYS.map((k) => [k, [...S.f[k] || []].filter((v) => !made.has(`${k}:${v}`))]));
  return { hand, noDate: S.noDate, made: S.made, left: S.left, lib: T.lib, at: scope() };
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
  if (!sessionOn()) T.read = begin();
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
  if (S.sort) params.set('sort', S.sort);
  const aborter = (T.aborter = new AbortController());
  const lib = T.lib;
  const at = scope();
  T.reading = ask(params, aborter.signal).then((data) => {
    if (aborter.signal.aborted || T.lib !== lib) return;
    T.aborter = null;
    // Put away, or gone elsewhere, while the words were being read.
    if (scope() !== at) return;
    T.answer = { q, hand, byHand: session.hand, kept, noDate: session.noDate, data, lib };
    T.lit = 0;
    S.ask = data.ask || '';
    apply(data.readings[0]);
    if (T.shut) shut();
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
  S.note = mended?.length ? { mended: mended.map((m) => ({ ...m, as: became(m.to, filters) })) }
    : choice && !data.whole ? { missing: data.missing, only: choice.kind === 'meaning' ? null : { q: S.q, made: S.made } } : null;
  if (!S.q) leaveBest();
  if (T.read) T.read.at = scope();
  if (filterParams().toString() === before) {
    writeAddress();
    // What is asked for has not changed, so nothing is loaded: only what is said of it is drawn again.
    T.shown = addressQuery(null);
    drawAll();
    say();
    return;
  }
  T.current = null;
  const had = new Set([...T.openEl.hidden ? [] : T.openEl.querySelectorAll('.l-card[data-id]')].map((c) => c.dataset.id));
  scrollTo(0, 0);
  const lib = T.lib;
  T.listing = commit().then((ok) => {
    if (!ok || T.lib !== lib) return;
    fade(had);
    say();
  });
}

// Of new results, only the papers that were not there a moment ago fade in.
function fade(had) {
  if (!had.size || still()) return;
  for (const el of T.openEl.querySelectorAll('.l-card[data-id]')) {
    if (!had.has(el.dataset.id)) el.animate([{ opacity: 0 }, { opacity: 1 }], 200);
  }
}

/* ---------- shutting and taking ---------- */

// Nothing came close: the next reading is shown, once for each search read. False where there is none.
export function fallBack() {
  const list = T.answer?.data.readings || [];
  const i = list.findIndex((c) => c.kind !== 'meaning');
  // Not under words still being read, whose answer would then be taken for another place's.
  if (i < 0 || unread() || T.answer.fell || S.q !== list[0].words) return false;
  T.answer.fell = true;
  T.lit = i;
  apply(list[i], T.close?.state === 'silent');
  if (T.shut) {
    T.input.value = list[i].words;
    S.left = list[i].words;
  }
  return true;
}

// Takes what the list already shows: words that became filters leave the box.
export function shut() {
  if (!T.read && !unread()) return;
  T.shut = true;
  // What is still on its way is applied when it comes.
  if (unread()) return;
  const choice = T.answer?.data.readings[T.lit];
  if (choice && T.answer.q === T.input.value.trim()) {
    T.input.value = choice.words;
    S.left = choice.words;
  }
  T.read = null;
}

// Enter. A touch keyboard goes away; a mouse or trackpad's keyboard goes on to the first result.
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
  if (!keys || T.lib !== lib || unread()) return;
  const first = T.openEl.querySelector('.l-card[data-id]');
  if (first) moveToFirst(first);
  // With nothing come yet, the keyboard goes to the first of it when it does.
  else T.follow = true;
}

// A filter or an order picked by hand: what was read is of the list as it was, and words still unread are read again
// within the new one.
export function changedByHand() {
  const pending = unread();
  S.unheard = false;
  T.read = pending ? begin() : null;
  T.answer = null;
  if (!pending) return;
  abort();
  T.shut = true;
  M.timers.read = setTimeout(read);
}

// The words and the filters this search made go; those set by hand stay.
export function close() {
  abort();
  meaning.stop();
  T.close = null;
  if (sessionOn()) {
    for (const k of READ_KEYS) S.f[k] = new Set(T.read.hand[k]);
    S.noDate = T.read.noDate;
    S.made = [];
  }
  T.read = null;
  T.answer = null;
  dropSearch();
}

// Pressing or scrolling anywhere else takes what is shown, and does what was meant.
export function outside(e) {
  const at = e.target;
  // A press on another reading of the words is still part of the search.
  if (T.clearQ?.contains(at) || at.closest?.('[data-reading]')) return;
  if (T.searchEl?.contains(at) && (e.type !== 'pointerdown' || at.closest('.l-band-find'))) return;
  shut();
}

/* ---------- what is said ---------- */

const searching = () => Boolean(S.q || S.made.length);
const papers = (n) => `${fmtN(n)} ${n === 1 ? 'paper' : 'papers'}`;

// Words that neither the pages nor the meaning found. Not said before an answer has come.
const nothing = () => Boolean(S.q) && T.loaded && !T.busy && !T.stale && !T.error && !T.matches && !T.docs.length && !meaning.alone();

// The reading that is shown, or null once something has been changed by hand.
function reading() {
  if (!T.answer || T.answer.lib !== T.lib) return null;
  const c = T.answer.data.readings[T.lit];
  return c && c.words === S.q && c.filters.every((f) => S.f[f.key]?.has(f.value)) ? c : null;
}

function nameOf(key, value) {
  if (key === 'year') return value;
  if (key === 'date') return 'No date';
  const read = T.answer?.lib === T.lib && T.answer.data.readings.flatMap((c) => c.filters).find((f) => f.key === key && f.value === value);
  const name = read?.name
    ?? (key === 'collection' ? M.ctx.me().collections?.find((c) => String(c.id) === value)?.name : null)
    ?? [T.all, T.facets].map((f) => f?.[key]?.find((v) => v.value === value)?.name).find(Boolean);
  return name && key === 'person' ? `${name}’s papers` : name;
}

// What is open where the words became filters: their names in the order of the address, but a year last, as it is said.
const understood = () => ordered().sort(([a], [b]) => (a === 'year' || a === 'date') - (b === 'year' || b === 'date'))
  .map(([k, v]) => nameOf(k, v)).filter(Boolean).join(', ') || 'Chosen papers';

// The filters chosen by hand, beside which the words look.
const placed = () => ordered().filter(([k, v]) => k !== 'q' && !S.made.some(([a, b]) => a === k && b === v));

export function found() {
  if (!searching()) return null;
  const none = nothing();
  let title = S.q ? inQuotes(S.q) : understood();
  if (none) {
    const [one, more] = placed();
    const inside = !more && (one?.[0] === 'collection' || one?.[0] === 'person') && nameOf(...one);
    title = `Nothing${inside ? ` in ${inside}` : ''} says ${inQuotes(S.q)}`;
  }
  // No number is given for what only comes close in meaning.
  const counted = T.loaded && !none && !meaning.alone() && (!S.q || T.matches > 0);
  // With no paper on show there is nothing to order or pick, and the head's buttons for it go.
  const bare = T.loaded && !T.error && !T.matches && !T.docs.length && !meaning.closeDocs().length;
  if (bare && document.activeElement?.matches('.l-open-order, .l-pick-select')) {
    queueMicrotask(() => T.openEl.querySelector('.l-find-head h1')?.focus({ preventScroll: true }));
  }
  return h('div', { class: ['l-find', 'l-find-head', bare && 'l-find-bare'] },
    h('h1', { class: 'title-1', tabindex: '-1', 'data-key': 'heading' }, title),
    counted && h('span', { class: 'l-find-count' }, S.q ? `found in ${papers(T.matches)}` : papers(T.matches)));
}

const joined = (parts, word) => parts.flatMap((part, i) => (i ? [i === parts.length - 1 ? ` ${word} ` : ', ', part] : [part]));

// Said of the words that no page has together, naming up to three that none has at all.
function lacking(missing) {
  if (!missing?.length || missing.length > 3) return 'No page has all of these words.';
  return `No page ${placed().length ? 'here ' : ''}says ${joined(missing.map(inQuotes), 'or').join('')}.`;
}

// What was done to the words: one put right, some looked for where no page has them all, or all of them heard by
// meaning.
function note() {
  const n = S.note;
  const near = S.near && meaning.alone();
  const words = S.q.toLowerCase();
  const stands = ([k, v]) => S.made.some(([key, value]) => key === k && value === v);
  const mended = n?.mended?.filter((m) => words.includes(m.to.toLowerCase()) || m.as.some(stands)) || [];
  // Said until what was made of the words is changed by hand.
  const only = n?.only && n.only.q === S.q && n.only.made.every(stands);
  if (!(only || mended.length || (near && !near.waiting))) return null;
  let said;
  if (only) said = [`${lacking(n.missing)} Showing `, h('strong', null, S.q ? inQuotes(S.q) : understood()), '.'];
  else if (mended.length) {
    const from = mended.map((m) => `“${m.from}”`);
    said = ['No page says ', ...joined(from, 'or'), '. Showing ', ...joined(mended.map((m) => h('strong', null, `“${m.to}”`)), 'and'), '.'];
  } else {
    const quoted = near.documents.some((d) => d.match?.quote) ? ', with the passage that does' : '';
    said = `${n?.missing?.length || /\s/.test(S.q) ? lacking(n?.missing) : `No page says ${inQuotes(S.q)}.`} These come close in meaning${quoted}.`;
  }
  return h('p', { class: 'l-find-note' }, said);
}

const PHRASE = {
  sender: (n) => `from ${n}`, person: (n) => `for ${n}`, collection: (n) => `in ${n}`, year: (n) => `from ${n}`, type: (n) => `the kind ${n}`,
};

// What pressing another reading would show, or null where it is what is shown.
function offer(c) {
  if (c.kind === 'meaning') return `Or what comes close in meaning to ${inQuotes(T.answer.q)}`;
  const more = c.filters.filter((f) => !S.f[f.key]?.has(f.value)).map((f) => PHRASE[f.key](f.name)).join(', ');
  const lead = !S.q && S.made.length ? 'Or' : 'Only';
  // Words that stay as they are go without saying.
  if (more) return c.words && c.words !== S.q ? `Or papers that say ${inQuotes(c.words)}, ${more}` : `${lead} ${more}`;
  return c.words && (c.words !== S.q || c.filters.length < S.made.length) ? `Or papers that say ${inQuotes(c.words)}` : null;
}

const link = (label, onclick, reading) => h('button', { type: 'button', class: 'l-find-link', 'data-nav': true, 'data-reading': reading, onclick }, label);

function choose(i) {
  T.lit = i;
  apply(T.answer.data.readings[i]);
  shut();
  // Words that became filters have left the box; where they stayed, it shows what is now searched for.
  if (T.input.value) T.input.value = S.q;
  T.openEl.querySelector('.l-find-head h1')?.focus({ preventScroll: true });
}

function others() {
  if (!reading()) return [];
  const { readings } = T.answer.data;
  return readings.map((c, i) => {
    if (i === T.lit || (c.kind === 'meaning' && T.answer.fell)) return null;
    const label = offer(c);
    return label && link(label, () => choose(i), i);
  });
}

// How many papers anywhere answer the search, asked only where something else narrows it. Null until it is known.
// Where the words all became filters, the search is those.
function elsewhere() {
  const search = new URLSearchParams(S.q ? { q: S.q } : S.made).toString();
  if (T.else?.search !== search || T.else.lib !== T.lib || T.else.base !== T.base) {
    const asked = (T.else = { search, lib: T.lib, base: T.base, total: null });
    M.ctx.api.get(`/api/documents?${search}&limit=1`, { ask: false }).then((r) => {
      if (T.else !== asked || T.lib !== asked.lib) return;
      asked.total = r.total;
      drawFound();
    }, () => {});
  }
  return T.else.total;
}

// The filters chosen by hand go, and those the words became stay: with no words left, they are the search.
function everywhereRead() {
  const made = S.made;
  clearPicks();
  for (const [k, v] of made) S.f[k].add(v);
  S.made = made;
  changed();
}

export function line() {
  if (!searching()) return null;
  let kids = null;
  if (!nothing()) {
    // Those chosen by hand stand first: only what follows was understood from the words.
    const hand = new Set(placed().map(([k, v]) => `off:${k}:${v}`));
    const all = chips();
    const picked = all.filter((c) => hand.has(c.querySelector('[data-key]')?.dataset.key));
    const rest = all.filter((c) => !picked.includes(c));
    const far = hand.size && T.loaded && !T.stale && (!S.q || T.matches) ? elsewhere() : 0;
    kids = [
      note(),
      picked,
      !S.q && rest.length > 0 && h('span', null, 'Understood as'),
      rest,
      others(),
      far > T.matches && link(`Look everywhere, ${papers(far)}`, S.q ? clearAll : everywhereRead),
    ];
  }
  return h('div', { class: 'l-find l-find-line' }, kids);
}

// A type to start from takes the place of the search.
function startFrom(value) {
  close();
  T.input.value = '';
  return open({ type: value });
}

// What is said where no page has it: what became of asking by meaning, or without that, what to try.
function noneSaid() {
  if (T.close?.state === 'silent') return 'No page says it, and search by meaning isn’t answering just now.';
  // Nothing is said of a sender where that attribute is off.
  const tip = attr('sender') ? 'Try fewer words, or the name of who sent it.' : 'Try fewer words.';
  return `No page says it${T.close?.state === 'ok' ? ' or means it' : ''}. ${tip}`;
}

function none() {
  const clear = h('button', { type: 'button', class: 'btn', 'data-nav': true, onclick: () => clearSearch() }, 'Clear search');
  const narrowed = placed().length;
  const far = narrowed ? elsewhere() : 0;
  if (far === null) return clear;
  if (far) {
    return [
      h('p', null, `${papers(far)} elsewhere ${far === 1 ? 'does' : 'do'}.`),
      h('button', { type: 'button', class: 'btn primary', 'data-nav': true, onclick: () => clearAll() }, 'Look everywhere'),
      clear,
    ];
  }
  const types = !narrowed && attr('type') ? (T.all?.type || []).filter((v) => v.count) : [];
  return [
    h('p', null, noneSaid()),
    types.length > 0 && h('div', { class: 'l-find-starts', role: 'group', 'aria-label': 'Kinds of paper' },
      types.map((v) => h('button', { type: 'button', class: 'chip', 'data-nav': true, onclick: () => startFrom(v.value) }, v.name))),
    clear,
  ];
}

const quiet = (text) => h('p', { class: 'l-find-quiet' }, text);

// Below the finds, so that nothing above moves when it comes.
function close_() {
  const found = meaning.closeDocs();
  if (!found.length) {
    const state = T.close?.state;
    if (meaning.alone()?.waiting || (T.docs.length && (state === 'due' || state === 'wait'))) return quiet(LOOKING);
    if (!T.docs.length) return null;
    return state === 'silent' ? quiet(NO_ANSWER) : state === 'ok' ? quiet(NOTHING_CLOSE) : null;
  }
  const host = h('div', { class: 'l-card-spread' });
  blocks(host, found, (d) => card(d, { said: d.match?.quote ? `“${d.match.text}”` : undefined }));
  return [h('h2', { class: 'l-find-lab' }, 'Close in meaning', h('span', null, fmtN(found.length))), host];
}

export function under() {
  if (!S.q && !S.unheard) return null;
  let kids;
  if (nothing()) kids = h('div', { class: 'l-find-none' }, none());
  else kids = T.docs.length && S.unheard ? quiet(NO_ANSWER) : close_();
  return h('div', { class: 'l-find l-find-under' }, kids);
}

// What has come since the finds were drawn is put where it stands, and nothing else is drawn again.
export function drawFound() {
  const el = T.openEl;
  if (!el || !M.ctx.me()) return;
  if (!el.querySelector('.l-find-under')) return redrawOpen(new Set(T.docs.map((d) => d.id)));
  for (const [box, make] of [['.l-find-head', found], ['.l-find-line', line], ['.l-find-under', under]]) {
    const old = el.querySelector(box);
    const fresh = old && make();
    if (!fresh) continue;
    const at = old.contains(document.activeElement) ? document.activeElement : null;
    old.className = fresh.className;
    old.replaceChildren(...fresh.childNodes);
    if (at?.dataset.id) old.querySelector(`.l-card[data-id="${at.dataset.id}"]`)?.focus({ preventScroll: true });
    else if (at?.tagName === 'H1') old.querySelector('h1')?.focus({ preventScroll: true });
  }
}

// What the search came to, for those who hear it rather than see it.
export function say() {
  if (!T.said || !searching() || T.stale || T.error || meaning.alone()?.waiting) return;
  const close = meaning.alone()?.documents.length;
  const n = close || T.matches;
  const text = n ? `${papers(n)} found` : `Nothing says ${inQuotes(S.q)}`;
  if (T.said.textContent !== text) T.said.textContent = text;
}
