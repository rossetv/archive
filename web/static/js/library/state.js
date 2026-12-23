// What the Library holds, shared by its modules.
import { clear } from '../dom.js';
import { ENTRY } from '../api.js';
import { getSort } from './context.js';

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
  q: '', sort: null, view: 'list', from: '', to: '', noDate: false, senderFind: '',
  f: Object.fromEntries(FACETS.map((k) => [k, new Set()])),
  moreSenders: false, moreTags: false,
  shown: false, // the order is the one the arrivals card's Show gave
};
export const T = {}; // what the current visit holds
export const M = { ctx: null, seq: 0, timers: {}, stops: [] }; // what changes under the screen's modules

// Best match is an order of one search: without one, the person's own comes back.
export function leaveBest() {
  if (S.sort === 'best') S.sort = getSort();
}

export function resetFilters() {
  leaveBest();
  S.shown = false;
  S.q = ''; S.from = ''; S.to = ''; S.noDate = false;
  for (const k of FACETS) S.f[k].clear();
}

// An entry gone back to has a state; one a link has just made has none yet.
addEventListener('popstate', () => { M.back = history.state !== null; });

// Signing out and a session that has ended lead to an entry page: whoever comes next starts clean.
addEventListener('hashchange', () => {
  // An address's own order lasts until the person goes to another section; a document is part of the visit.
  if (!/^#\/(library|doc|review)\b/.test(location.hash)) S.sort = getSort();
  if (!ENTRY.test(location.hash)) return;
  resetFilters();
  Object.assign(S, { sort: null, view: 'list', senderFind: '', moreSenders: false, moreTags: false });
  M.known = false;
});

export const filterCount = () => FACETS.reduce((n, k) => n + S.f[k].size, 0) + (S.from ? 1 : 0) + (S.to ? 1 : 0) + (S.noDate ? 1 : 0);
export const plain = () => !S.q && !filterCount();
export const effectiveSort = () => S.sort || (S.q ? 'best' : 'newest');

// A search or a filter that found nothing.
export const foundNothing = () => !T.matches && Boolean(S.q || filterCount());

export const selectionOn = () => T.selecting || T.picked.size > 0;
