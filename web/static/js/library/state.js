// What the Library holds, shared by its modules.
import { clear } from '../dom.js';
import { ENTRY } from '../api.js';
import { getSort } from './context.js';
import { attributes, byKey } from '../attributes.js';

export const PAGE = 60;
export const BULK_CAP = 500;
export const WIDE = 1400;
const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];
export const stepLabel = (d) => STEPS[d.step ?? 1];
export const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const MON3 = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
export const PAPER = ['#2f7d6b', '#5b4bb0', '#d0582f', '#2a6fb0', '#1f6b3f', '#394a5c', '#8a3550', '#7a5d2a', '#1d4a5f', '#b23a2e'];
export const FACETS = ['status', 'year', 'type', 'person', 'collection', 'sender', 'tag', 'added'];
export const SORTS = [['newest', 'Newest first'], ['oldest', 'Oldest first'], ['added', 'Recently added'], ['title', 'Title A–Z']];
export const SORT_LABEL = { best: 'Best match', newest: 'Newest', oldest: 'Oldest', added: 'Recently added', title: 'Title' };

export const fmtN = (n) => Number(n || 0).toLocaleString('en-GB');
export const fmtDate = (iso) => { const [y, m, d] = iso.split('-').map(Number); return `${d} ${MON3[m - 1]} ${y}`; };
export const pageOf = (n, one, many) => `${n} ${n === 1 ? one : many}`;
export const viaText = (v) => (!v ? '' : v.how === 'email' ? `Email from ${v.from}` : v.how === 'upload' ? `Uploaded by ${v.by}` : `Claude, for ${v.for}`);
// Like append, but takes lists and skips the empty slots of a conditional.
export function put(el, ...kids) {
  clear(el);
  el.append(...kids.flat(Infinity).filter((n) => n != null && n !== false));
  return el;
}
export const title = (d) => d.title || d.file;

// Kept between visits so coming back from a document finds the same search and filters.
export const S = {
  q: '', sort: null, view: 'list', from: '', to: '', noDate: false,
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
export const M = { ctx: null, seq: 0, timers: {}, stops: [] }; // what changes under the screen's modules

// Best match is an order of one search: without one, the person's own comes back.
export function leaveBest() {
  if (S.sort === 'best') S.sort = getSort();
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
}

export function clearPicks() {
  S.from = ''; S.to = ''; S.noDate = false;
  for (const set of Object.values(S.f)) set.clear();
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

// An entry gone back to has a state; one a link has just made has none yet.
addEventListener('popstate', () => { M.back = history.state !== null; });

// Signing out and a session that has ended lead to an entry page: whoever comes next starts clean.
addEventListener('hashchange', () => {
  // An address's own order lasts until the person goes to another section; a document is part of the visit.
  if (!/^#\/(library|doc|review)\b/.test(location.hash)) S.sort = getSort();
  if (!ENTRY.test(location.hash)) return;
  resetFilters();
  Object.assign(S, { sort: null, view: 'list', finds: {}, more: new Set(), fold: new Map() });
  M.known = false;
});

export const filterCount = () => Object.values(S.f).reduce((n, set) => n + set.size, 0)
  + Object.values(S.r).reduce((n, r) => n + Boolean(r.from) + Boolean(r.to), 0)
  + (S.from ? 1 : 0) + (S.to ? 1 : 0) + (S.noDate ? 1 : 0);
export const plain = () => !S.q && !filterCount();
export const effectiveSort = () => S.sort || (S.q ? 'best' : 'newest');

// A search or a filter that found nothing.
export const foundNothing = () => !T.matches && Boolean(S.q || filterCount());

export const selectionOn = () => T.selecting || T.picked.size > 0;
