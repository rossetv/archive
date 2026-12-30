// What the Library holds, shared by its modules.
import { clear } from '../dom.js';
import { ENTRY } from '../api.js';
import { getSort, setSort } from './context.js';
import { attributes, byKey } from '../attributes.js';
import { WAITS } from '../common.js';

export const PAGE = 60;
export const BULK_CAP = 500;
export const WIDE = 1400;
const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];
export const stepLabel = (d) => (d.waits ? WAITS : d.queued ? 'Waiting its turn' : STEPS[d.step ?? 1]);
export const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const MON3 = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
export const PAPER = ['#2f7d6b', '#5b4bb0', '#d0582f', '#2a6fb0', '#1f6b3f', '#394a5c', '#8a3550', '#7a5d2a', '#1d4a5f', '#b23a2e'];
export const FACETS = ['status', 'year', 'type', 'person', 'collection', 'sender', 'tag', 'added'];
export const SORTS = [['newest', 'Newest first'], ['oldest', 'Oldest first'], ['added', 'Recently added'], ['title', 'Title A–Z']];
export const SORT_LABEL = { best: 'Best match', newest: 'Newest', oldest: 'Oldest', added: 'Recently added', title: 'Title' };

export const fmtN = (n) => Number(n || 0).toLocaleString('en-GB');
export const fmtDate = (iso) => { const [y, m, d] = iso.split('-').map(Number); return `${d} ${MON3[m - 1]} ${y}`; };
export const pageOf = (n, one, many) => `${n} ${n === 1 ? one : many}`;
// Like append, but takes lists and skips the empty slots of a conditional.
export function put(el, ...kids) {
  clear(el);
  el.append(...kids.flat(Infinity).filter((n) => n != null && n !== false));
  return el;
}
export const title = (d) => d.title || d.file;

// The order given to what is open, by a link or the menu, and the pile it was given in: a pile pressed there, or one
// taken off, has its own.
let given = { sort: null, pile: '' };
const pileOpen = () => [...S.pile].join('\n');
// Without one, a pile lies newest first; all else, and a search in a pile too, has the order last picked.
const usual = () => (S.pile.size && !S.q ? 'newest' : getSort());

// What the address says, kept between visits so that coming back from a document finds it again.
export const S = {
  // view: '' for pictures, 'lines' or 'piles'. paper: the id of the paper shown large.
  q: '', view: '', from: '', to: '', noDate: false, paper: null,
  // The order, or null where none was picked. Set to null, it is the usual one again.
  get sort() { return (given.pile === pileOpen() && given.sort) || usual(); },
  set sort(sort) { given = { sort: sort === usual() ? null : sort, pile: pileOpen() }; },
  // The piles asked for, and whether the one-offs alone are.
  pile: new Set(), loose: false,
  // All papers, brought out by their order alone; and the filters in the order of the address, so that what was
  // opened stays first.
  all: false, order: [],
  // The values picked, by facet or by the key of an attribute, and the dates and amounts asked for, by key.
  f: Object.fromEntries(FACETS.map((k) => [k, new Set()])),
  r: {},
  // Of the last search: the filters it made, as [key, value], the words left in the box once taken, the text to ask
  // by meaning, what to say of the words shown, whether the search is by meaning, and whether it is down to filters
  // because meaning gave no answer.
  made: [], left: '', ask: '', note: null, near: false, unheard: false,
  // Where the person typed in a find box, opened a list in full, or folded a group by hand.
  finds: {}, more: new Set(), fold: new Map(),
  shown: false, // the order is the one the arrivals card's Show gave
};
export const T = {}; // what the current visit holds
// What changes under the screen's modules. commit: set by data.js, which writes the address and draws from it.
export const M = { ctx: null, seq: 0, timers: {}, stops: [], commit: () => Promise.resolve(false) };

// Best match is an order of one search: without one, the usual order comes back.
export function leaveBest() {
  if (S.sort === 'best') S.sort = null;
}

// The words go, and the filters they made.
export function dropSearch() {
  for (const [k, v] of S.made) S.f[k]?.delete(v);
  Object.assign(S, { q: '', made: [], left: '', ask: '', note: null, near: false, unheard: false });
  leaveBest();
}

export function resetFilters() {
  S.shown = false;
  dropSearch();
  clearPicks();
  S.all = false;
  S.order = [];
}

export function clearPicks() {
  S.from = ''; S.to = ''; S.noDate = false;
  for (const set of Object.values(S.f)) set.clear();
  S.pile.clear();
  S.loose = false;
  S.r = {};
  S.made = [];
}

/* ---------- attributes ---------- */

// The four that have facets of their own, whose keys are the facets' names.
export const CORE = ['sender', 'type', 'person', 'tag'];
export const attr = (key) => byKey(M.ctx, key);
// The other attributes that can be filtered by: free text has no filter.
export const ownFilters = () => attributes(M.ctx).filter((a) => !CORE.includes(a.builtin) && a.kind !== 'text');
export const isRange = (a) => a.kind === 'date' || a.kind === 'amount';
export const valuesOf = (k) => (S.f[k] ||= new Set());

export function setRange(key, end, v) {
  const r = { from: '', to: '', ...S.r[key], [end]: v };
  if (r.from || r.to) S.r[key] = r;
  else delete S.r[key];
}

const over = (a, b) => (/^\d{4}-/.test(a) ? a > b : Number(a) > Number(b));
const BACKWARDS = {
  date: 'The From date is after the To date. Change one of them to see results.',
  amount: 'The From amount is more than the To amount. Change one of them to see results.',
};
export const isBackwards = (message) => Object.values(BACKWARDS).includes(message);
// What is wrong with a range that ends before it starts, or '' for none.
export function backwards(from, to) {
  if (!from || !to || !over(from, to)) return '';
  return /^\d{4}-/.test(from) ? BACKWARDS.date : BACKWARDS.amount;
}
export const anyBackwards = () => [S, ...Object.values(S.r)].map((r) => backwards(r.from, r.to)).find(Boolean) || '';

// Amounts are read by the rules of the server's money.Parse, so that both take the same text for the same figure.
const GROUPED = {
  whole: /^\d{1,12}$/,
  ' ': /^[1-9]\d{0,2}( \d{3}){1,3}$/,
  "'": /^[1-9]\d{0,2}('\d{3}){1,3}$/,
  ',': /^[1-9]\d{0,2}(,\d{3}){1,3}$/,
  '.': /^[1-9]\d{0,2}(\.\d{3}){1,3}$/,
};
// A round amount's dash in place of its decimals, as in "120.-".
const DASHED = /[.,][-–—]$/;
const openMinus = (s) => !DASHED.test(s) && /[-−]$/.test(s);
const CUTS = [/^(?<money>[£€$¥]|[a-z]{3})(?<rest>.*)$/i, /^(?<rest>.*?)(?<money>[£€$¥]|[a-z]{3})$/i];
// Currencies with three decimals, where "1,234" may well not be a thousand.
const THREE_DECIMALS = ['BHD', 'IQD', 'JOD', 'KWD', 'LYD', 'OMR', 'TND', 'YDD'];

// The digits and the decimals of a number with its separators, or null. three: its currency has three decimals.
function separated(s, three) {
  let number = s;
  let decimals = '';
  let groups = ['whole', ' ', "'", ',', '.'];
  const closed = DASHED.test(s) ? s.at(-2) : '';
  const at = Math.max(s.lastIndexOf(','), s.lastIndexOf('.'));
  if (closed) {
    number = s.slice(0, -2);
    groups = ['whole', ' ', "'", closed === ',' ? '.' : ','];
  } else if (at >= 0) {
    const mark = s[at];
    const other = mark === ',' ? '.' : ',';
    const [head, tail] = [s.slice(0, at), s.slice(at + 1)];
    // Money has two decimals, so three digits after the only mark are thousands.
    const thousands = tail.length === 3 && !head.includes(' ') && (GROUPED[','].test(s) || GROUPED['.'].test(s));
    if (s.includes(',') && s.includes('.')) [number, decimals, groups] = [head, tail, [other]];
    else if (thousands && three && s.split(mark).length === 2) {
      if (mark === ',') return null;
      [number, decimals] = [head, tail];
    } else if (s.split(mark).length === 2 && !thousands) [number, decimals, groups] = [head, tail, ['whole', ' ', "'"]];
    if (number !== s && !/^\d{1,3}$/.test(decimals)) return null;
  }
  const digits = number.replace(/[ ',.]/g, '');
  return groups.some((g) => GROUPED[g].test(number)) && digits.length <= 12 ? { digits, decimals } : null;
}

// An amount as typed, as the plain figure the address carries; null where it cannot be read.
// currency: the household's, for a figure that names none.
export function readAmount(text, currency = '') {
  let named = '';
  let s = text.replace(/[\u00a0\u202f\u2009]/g, ' ').replace(/\u2019/g, "'").trim();
  let negative = '';
  let closingMinus = false;
  for (;;) {
    s = s.trim();
    let cut = !negative && (/^[-−](.*)$/.exec(s) || /^\((.*)\)$/.exec(s));
    if (!cut && !negative && openMinus(s) && !/[-–—−]\s*[-−]$/.test(s)) {
      cut = /^(.*).$/.exec(s);
      closingMinus = true;
    }
    if (cut) {
      negative = '-';
      s = cut[1];
      continue;
    }
    // A sign or code right after a minus stays on: "50-€" is more likely a round 50 than a credit.
    cut = CUTS[0].exec(s) || [CUTS[1].exec(s)].find((m) => m && !openMinus(m.groups.rest.trim()));
    if (!cut) break;
    named = cut.groups.money.toUpperCase();
    s = cut.groups.rest;
  }
  const read = separated(s, THREE_DECIMALS.includes(named || currency));
  // "50-" may be a flat 50 whose sign somebody took off.
  if (!read || (closingMinus && !read.decimals)) return null;
  return negative + read.digits + (read.decimals && `.${read.decimals}`);
}

// Drops what names an attribute that is off or deleted.
export function pruneFilters() {
  const own = ownFilters();
  for (const [k, set] of Object.entries(S.f)) {
    const known = CORE.includes(k) ? attr(k) : FACETS.includes(k) || own.some((a) => a.key === k && !isRange(a));
    if (!known) set.clear();
  }
  for (const k of Object.keys(S.r)) if (!own.some((a) => a.key === k && isRange(a))) delete S.r[k];
}

// A household's name for an attribute, as it stands within a sentence.
export const lower = (name) => (/^\p{Lu}{2}/u.test(name) ? name : name.charAt(0).toLowerCase() + name.slice(1));
export const plural = (word) => (/s$|^people$/i.test(word) ? word : `${word}s`);
export const some = (word) => (plural(word) === word ? word : `${/^[aeiou]/i.test(word) ? 'an' : 'a'} ${word}`);
// One of its values: what the two that are named for many call one of theirs.
export const oneOf = (a) => (a.builtin === 'person' && a.name === 'People' ? 'person' : a.builtin === 'tag' && a.name === 'Tags' ? 'tag' : lower(a.name));
// The ready-made names, which are nouns. Any other may take no article: "From".
export const takesArticle = (a) => ['sender', 'type', 'person', 'tag', 'account'].includes(a.builtin) && oneOf(a) === a.builtin;
// What a find box asks for.
export const findWords = (a) => (takesArticle(a) ? `Find ${some(oneOf(a))}` : `Find in ${a.name}`);

// The address carries the plain figure already read, whose dot is the decimal mark.
export const addressAmount = (text) => (/^-?\d{1,12}(\.\d{1,3})?$/.test(text) ? text : readAmount(text));

// Signing out and a session that has ended lead to an entry page: whoever comes next starts clean.
addEventListener('hashchange', () => {
  // An address's own order lasts until the person goes to another section; a document is part of the visit.
  if (!/^#\/(library|doc|review)\b/.test(location.hash)) S.sort = null;
  if (!ENTRY.test(location.hash)) return;
  resetFilters();
  asLines = false;
  Object.assign(S, { sort: null, view: '', paper: null, finds: {}, more: new Set(), fold: new Map() });
});

export const filterCount = () => Object.values(S.f).reduce((n, set) => n + set.size, 0)
  + Object.values(S.r).reduce((n, r) => n + Boolean(r.from) + Boolean(r.to), 0)
  + (S.from ? 1 : 0) + (S.to ? 1 : 0) + (S.noDate ? 1 : 0) + S.pile.size + (S.loose ? 1 : 0);
export const plain = () => !S.q && !filterCount();
export const effectiveSort = () => S.sort || (S.q ? 'best' : 'newest');

// A search or a filter that found nothing.
export const foundNothing = () => !T.matches && Boolean(S.q || filterCount());

export const selectionOn = () => T.selecting || T.picked.size > 0;

/* ---------- what is chosen, and what is open ---------- */

export function filterParams() {
  const p = new URLSearchParams();
  if (S.q) p.set('q', S.q);
  const own = ownFilters();
  for (const k of [...FACETS, ...own.filter((a) => !isRange(a)).map((a) => a.key)]) for (const v of S.f[k] || []) p.append(k, v);
  for (const { key } of own.filter(isRange)) {
    for (const end of ['from', 'to']) if (S.r[key]?.[end]) p.set(`${key}.${end}`, S.r[key][end]);
  }
  if (S.from) p.set('from', S.from);
  if (S.to) p.set('to', S.to);
  if (S.noDate) p.set('date', 'none');
  for (const key of S.pile) p.append('pile', key);
  if (S.loose) p.set('loose', '1');
  return p;
}

// Keys with one value, which stay where they are when their value changes.
const SINGLE = ['q', 'from', 'to', 'date', 'loose'];

// The filters as [key, value], in the order of the address: what was opened first, then what narrows it.
export function ordered() {
  const left = [...filterParams()];
  const out = [];
  for (const [k, v] of S.order) {
    const i = left.findIndex(([a, b]) => a === k && (b === v || SINGLE.includes(k)));
    if (i >= 0) out.push(...left.splice(i, 1));
  }
  return out.concat(left);
}

export const isOpen = () => S.all || ordered().length > 0;
export const layer = () => (isOpen() ? 'open' : 'desk');

const KINDS = { q: 'words', collection: 'folder', person: 'face', added: 'week', pile: 'pile', sender: 'sender', type: 'type', tag: 'tag', year: 'year' };
const NUMBERED = ['folder', 'face', 'sender', 'type', 'tag'];

// What is open, {kind, id, key}, or null on the desk.
export function opened() {
  if (S.all) return { kind: 'all', id: null, key: null };
  const pairs = ordered();
  const first = pairs.find(([k]) => k !== 'loose');
  if (!first) return pairs.length ? { kind: 'all', id: null, key: null } : null;
  const [key, value] = first;
  const kind = KINDS[key] || 'chosen';
  return { kind, id: NUMBERED.includes(kind) ? Number(value) : value, key };
}

// Whether what is open lies in piles: one folder or face, with nothing beside it but years or No date.
export function piled() {
  const at = opened();
  if (S.view !== 'piles' || (at?.kind !== 'folder' && at?.kind !== 'face')) return false;
  return ordered().every(([k, v]) => (k === at.key && v === String(at.id)) || k === 'year' || k === 'date');
}

function add(key, value) {
  const end = /^(.*)\.(from|to)$/.exec(key);
  if (key === 'q') S.q = value;
  else if (key === 'pile') S.pile.add(value);
  else if (key === 'loose') S.loose = true;
  else if (key === 'date') S.noDate = true;
  else if (key === 'from' || key === 'to') S[key] = value;
  else if (end) setRange(end[1], end[2], value);
  else valuesOf(key).add(value);
}

function remove(key, value) {
  const end = /^(.*)\.(from|to)$/.exec(key);
  S.made = S.made.filter(([k, v]) => k !== key || (value !== undefined && v !== value));
  if (key === 'q') Object.assign(S, { q: '', left: '', ask: '', note: null, near: false, unheard: false });
  else if (key === 'loose') S.loose = false;
  else if (key === 'date') S.noDate = false;
  else if (key === 'from' || key === 'to') S[key] = '';
  else if (end) setRange(end[1], end[2], '');
  else if (value === undefined) (key === 'pile' ? S.pile : valuesOf(key)).clear();
  else (key === 'pile' ? S.pile : valuesOf(key)).delete(value);
  if (!S.q) leaveBest();
}

// The body says which layer is up, for the rules that no single part owns; what lies beneath cannot be reached.
export function layerClasses() {
  const paper = Boolean(S.paper);
  const open = layer() === 'open';
  const list = document.body.classList;
  list.toggle('l-at-desk', !open);
  list.toggle('l-at-open', open);
  list.toggle('l-at-view', paper);
  list.toggle('l-picking', selectionOn());
  if (T.deskEl) T.deskEl.inert = open || paper;
  if (T.openEl) {
    T.openEl.inert = paper;
    T.openEl.hidden = !open;
  }
  // The large view is modal: nothing of the band is reached from it.
  if (T.searchEl) T.searchEl.inert = paper;
}

const rectOf = (from) => (from?.getBoundingClientRect ? from.getBoundingClientRect() : from ?? null);

// As lines was chosen. Kept apart from S.view, where a folder's or a face's piles take its place.
let asLines = false;

// Takes the place of what is open, or opens over the desk: a folder, a face, a pile, a sender and the like.
// filters: {key: value or values}, and `sort` or `view` where the caller says one; {} is all papers.
// from: the element or rectangle the press came from.
export function open(filters = {}, from) {
  const { sort, view, ...chosen } = filters;
  const pairs = Object.entries(chosen).flatMap(([k, v]) => [v].flat().map((x) => [k, String(x)]));
  // An address may have said it.
  if (S.view === 'lines') asLines = true;
  resetFilters();
  Object.assign(T, { from: rectOf(from), current: null });
  S.paper = null;
  S.order = pairs;
  for (const [k, v] of pairs) add(k, v);
  S.all = !pairs.length;
  S.sort = sort ?? null;
  S.view = view ?? (asLines ? 'lines' : '');
  // A folder or a face pressed lies in piles, whatever order was picked for another list.
  if (!sort && view === undefined && pairs.length === 1 && ['collection', 'person'].includes(pairs[0][0])) S.view = 'piles';
  return M.commit();
}

// Adds to what is chosen. A year or No date takes the place of the one before. 'sort' and 'view' set the order and
// the view: a picked order holds for the visit, for all papers, lists and searches.
export function narrow(key, value) {
  value = String(value);
  if (key === 'sort') {
    // Best match is for its search alone, and is not remembered.
    if (value === 'best') S.sort = getSort() ? 'best' : null;
    else { S.sort = value; setSort(value); }
    if (S.view === 'piles') S.view = asLines ? 'lines' : '';
  } else if (key === 'view') {
    S.view = value;
    if (value !== 'piles') asLines = value === 'lines';
  } else {
    if (key === 'year' || key === 'date') { valuesOf('year').clear(); S.noDate = false; }
    if (key === 'pile') {
      S.pile.clear();
      // Pressed from further down, its heading would be left above the window.
      scrollTo(0, 0);
    }
    const at = S.order.find(([k]) => k === key);
    // In the place of the one it replaces, so that what was opened stays first.
    if (at && (key === 'year' || key === 'pile')) at[1] = value;
    S.made = S.made.filter(([k, v]) => k !== key || v !== value);
    add(key, value);
  }
  T.current = null;
  return M.commit();
}

// Takes one choice off; with none left, all papers are open. Without a value, the whole of that key.
export function takeOff(key, value) {
  remove(key, value === undefined ? undefined : String(value));
  T.current = null;
  return M.commit();
}

// Back to the desk.
export function putAway() {
  resetFilters();
  Object.assign(S, { all: false, paper: null, order: [], sort: null });
  T.from = null;
  return M.commit({ desk: true });
}
