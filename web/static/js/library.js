// The Library: filter rail, arrivals, the list by month, a preview pane, search, selection and upload.
import { h, svg, clear, mark } from './dom.js';
import { icon } from './icons.js';
import { uploadFiles } from './shell.js';
import { dropFiles } from './upload.js';

const PAGE = 60;
const BULK_CAP = 500;
const WIDE = 1400;
const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];
const stepLabel = (d) => STEPS[d.step ?? 1];
const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const MON3 = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
const PAPER = ['#2f7d6b', '#5b4bb0', '#d0582f', '#2a6fb0', '#1f6b3f', '#394a5c', '#8a3550', '#7a5d2a', '#1d4a5f', '#b23a2e'];
const FACETS = ['status', 'year', 'type', 'person', 'collection', 'sender', 'tag'];
const SORTS = [['newest', 'Newest first'], ['oldest', 'Oldest first'], ['added', 'Recently added'], ['title', 'Title A–Z']];
const SORT_LABEL = { best: 'Best match', newest: 'Newest', oldest: 'Oldest', added: 'Recently added', title: 'Title' };

const fmtN = (n) => Number(n || 0).toLocaleString('en-GB');
const fmtDate = (iso) => { const [y, m, d] = iso.split('-').map(Number); return `${d} ${MON3[m - 1]} ${y}`; };
const pageOf = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const docsOf = (n) => `${fmtN(n)} ${n === 1 ? 'document' : 'documents'}`;
const viaText = (v) => (!v ? '' : v.how === 'email' ? `Email from ${v.from}` : v.how === 'upload' ? `Uploaded by ${v.by}` : `Claude, for ${v.for}`);
// Like append, but takes lists and skips the empty slots of a conditional.
function put(el, ...kids) {
  clear(el);
  el.append(...kids.flat(Infinity).filter((n) => n != null && n !== false));
  return el;
}
const title = (d) => d.title || d.file;

// Kept between visits so coming back from a document finds the same search and filters.
const S = {
  q: '', sort: null, view: 'list', from: '', to: '', noDate: false, senderFind: '',
  f: Object.fromEntries(FACETS.map((k) => [k, new Set()])),
  moreSenders: false, moreTags: false,
};
const T = {}; // what the current visit holds

let ctx = null;
let cssLoaded = false;
let seq = 0;
let timers = {};
let stops = [];

const filterCount = () => FACETS.reduce((n, k) => n + S.f[k].size, 0) + (S.from ? 1 : 0) + (S.to ? 1 : 0) + (S.noDate ? 1 : 0);
const plain = () => !S.q && !filterCount();
const effectiveSort = () => S.sort || (S.q ? 'best' : 'newest');

/* ---------- requests ---------- */

function filterParams() {
  const p = new URLSearchParams();
  if (S.q) p.set('q', S.q);
  for (const k of FACETS) for (const v of S.f[k]) p.append(k, v);
  if (S.from) p.set('from', S.from);
  if (S.to) p.set('to', S.to);
  if (S.noDate) p.set('date', 'none');
  return p;
}

const NO_ACCESS = 'You haven’t been given access to any documents yet. Ask an admin to add you to a group.';

async function load({ more = false } = {}) {
  const mine = ++seq;
  clearTimeout(timers.poll);
  const docsQ = filterParams();
  docsQ.set('limit', String(PAGE));
  if (S.sort) docsQ.set('sort', S.sort);
  if (more) docsQ.set('cursor', T.next);
  const get = (path) => ctx.api.get(path);
  try {
    if (more) {
      const dr = await get('/api/documents?' + docsQ);
      if (mine !== seq) return;
      T.docs = T.docs.concat(dr.documents);
      T.next = dr.next_cursor;
    } else {
      const isPlain = plain();
      const [dr, fr, ar, base] = await Promise.all([
        get('/api/documents?' + docsQ),
        get('/api/facets?' + filterParams()),
        isPlain ? get('/api/arrivals') : null,
        !isPlain && T.base == null ? get('/api/facets') : null,
      ]);
      if (mine !== seq) return;
      T.docs = dr.documents;
      T.matches = dr.total;
      T.next = dr.next_cursor;
      T.facets = fr;
      T.arrivals = ar;
      if (ar) ctx.setActivityCount(ar.activity_count);
      if (isPlain) T.base = fr.total;
      else if (base) T.base = base.total;
    }
    T.error = '';
  } catch (e) {
    if (mine !== seq) return;
    T.error = e.status === 403 ? NO_ACCESS : e.message;
    T.noAccess = e.status === 403;
  }
  T.loaded = true;
  drawAll();
  if (T.arrivals && T.arrivals.processing.length) timers.poll = setTimeout(() => load(), 5000);
}

/* ---------- small builders ---------- */

function thumb(d, cls = '') {
  const kind = d.status === 'processing' ? 'processing'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(d.type && d.type.name) ? 't-bill'
        : ['ID', 'Certificate'].includes(d.type && d.type.name) ? 't-cert' : '';
  const colour = PAPER[(d.sender ? d.sender.id : d.id) % PAPER.length];
  return h('span', { class: ['thumb', kind, cls], style: `--tc:${colour}`, 'aria-hidden': 'true' });
}

function checkBox(on, label, fn) {
  return h('button', {
    type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(on), 'aria-label': label,
    onclick: (e) => { e.stopPropagation(); fn(); },
  }, svg('svg', { class: 'i s', viewBox: '0 0 24 24' }, svg('path', { d: 'M5.5 12.5l4.2 4.2L18.5 7.5' })));
}

function steps(n) {
  return h('span', { class: 'steps', 'aria-label': `Step ${n + 1} of 4: ${STEPS[n]}` },
    STEPS.map((_, i) => h('i', { class: i < n ? 'done' : i === n ? 'now' : null })));
}

function entry(d) {
  const picked = T.picked.has(d.id);
  const canEdit = ctx.can('edit');
  const m = d.match;
  const bits = d.status === 'processing'
    ? [h('span', null, viaText(d.via))]
    : [
      d.sender && h('span', null, d.sender.name),
      d.person && d.person.name !== 'Household' && h('span', null, d.person.name),
      ctx.me().collections.length > 1 && d.collection.name !== 'Household' && h('span', null, d.collection.name),
    ].filter(Boolean).flatMap((x, i) => (i ? [h('span', { class: 'sep' }, '·'), x] : [x]));
  const side = d.status === 'processing'
    ? h('span', { class: 'state' }, h('span', { class: 'dot busy' }), h('span', { class: 'st-l' }, stepLabel(d)))
    : d.status === 'needs'
      ? h('span', { class: 'state bad', title: d.reason || 'Needs a look' }, icon('warning', 's'), h('span', { class: 'st-l' }, 'Needs a look'))
      : [h('span', { class: 'date' }, d.date ? fmtDate(d.date) : h('span', { class: 't3' }, 'No date')), h('span', { class: 'kind' }, d.type ? d.type.name : '')];
  const el = h('div', {
    class: ['entry', T.current === d.id && 'current', picked && 'picked'], role: 'link', tabindex: '0',
    'data-id': String(d.id), 'aria-label': title(d),
    onclick: (e) => rowClick(d, e),
    onkeydown: (e) => { if (e.key === 'Enter' && e.target === el && !selectionOn()) { e.preventDefault(); open(d); } },
  },
  h('span', { class: 'thumbwrap' }, thumb(d), canEdit && checkBox(picked, 'Select ' + title(d), () => pick(d.id))),
  h('span', { class: 'text' },
    h('span', { class: ['ttl', !d.title && 'untitled'] }, title(d)),
    h('span', { class: 'meta' }, bits),
    m && h('p', { class: 'match' }, h('b', null, m.page ? `text, page ${m.page}` : 'details'), mark(m.text, m.ranges))),
  h('span', { class: 'side' }, side));
  return el;
}

const selectionOn = () => T.selecting || T.picked.size > 0;

// Opening a search result carries the search words, so the document opens with the match marked.
function docQuery(d) {
  const p = new URLSearchParams();
  if (d.match && d.match.page > 1) p.set('page', String(d.match.page));
  if (S.q) p.set('q', S.q);
  const text = p.toString();
  return text ? '?' + text : '';
}

function open(d) {
  ctx.navigate(`#/doc/${d.id}${docQuery(d)}`);
}

function rowClick(d, e) {
  if (selectionOn()) return pick(d.id);
  if (innerWidth >= WIDE && e.detail !== 2 && !e.metaKey) { T.current = d.id; drawMain(); drawPreview(); return; }
  open(d);
}

/* ---------- the rail ---------- */

function facetItem(k, v, dot) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['facet-item', on && 'on'], 'aria-pressed': String(on), onclick: () => toggle(k, v.value) },
    dot && h('span', { class: 'dot ' + dot }), h('span', { class: 'lbl' }, v.name), h('span', { class: 'c' }, fmtN(v.count)));
}

function facetHead(label, k) {
  return h('h3', null, label, S.f[k].size > 0 && h('button', { type: 'button', onclick: () => clearFacet(k) }, 'Clear'));
}

function list(k) {
  const f = T.facets;
  return f ? f[k] || [] : [];
}

// Ready is every other document, so only the two states that ask for attention are offered; needs a look first.
function pendingStatus() {
  return list('status').filter((v) => v.value !== 'ready' && (v.count || S.f.status.has(v.value)))
    .sort((a, b) => (a.value === 'needs' ? -1 : 0) - (b.value === 'needs' ? -1 : 0));
}

function simpleFacet(label, k, values) {
  if (!values.length) return null;
  return h('section', { class: 'facet' }, facetHead(label, k), values.map((v) => facetItem(k, v)));
}

function drawSenders() {
  if (!T.sendersBox) return;
  const all = list('sender');
  const find = S.senderFind.toLowerCase();
  let shown = find ? all.filter((v) => v.name.toLowerCase().includes(find)) : all;
  const total = shown.length;
  if (!S.moreSenders && !find) shown = shown.slice(0, 7);
  put(T.sendersBox, 
    shown.map((v) => facetItem('sender', v)),
    !find && total > 7 && h('button', { type: 'button', class: 'more', onclick: () => { S.moreSenders = !S.moreSenders; drawSenders(); } },
      S.moreSenders ? 'Fewer' : `All ${total} senders`));
}

function dateRange() {
  const input = (key, label) => h('label', { class: 'range-f' }, h('span', { class: 'fn t3' }, label),
    h('input', { class: 'field', type: 'date', value: S[key], 'aria-label': label + ' date', onchange: (e) => { S[key] = e.target.value; changed(); } }));
  return h('div', { class: 'range' }, input('from', 'From'), input('to', 'To'));
}

function drawRail() {
  const rail = T.rail;
  if (!T.facets) return clear(rail);
  const years = list('year');
  const status = pendingStatus();
  const tags = list('tag');
  const tagShown = S.moreTags ? tags : tags.slice(0, 12);
  const collections = list('collection');
  T.sendersBox = h('div');
  const find = h('div', { class: 'find' }, h('input', {
    class: 'field', type: 'search', placeholder: 'Find a sender', value: S.senderFind, 'aria-label': 'Find a sender',
    oninput: (e) => { S.senderFind = e.target.value; drawSenders(); },
  }));
  put(rail, 
    status.length > 0 && h('section', { class: 'facet' }, facetHead('Status', 'status'),
      status.map((v) => facetItem('status', v, v.value === 'needs' ? 'warn' : 'busy'))),
    h('section', { class: 'facet' }, facetHead('Year', 'year'),
      h('div', { class: 'years' }, years.map((y) => {
        const on = S.f.year.has(y.value);
        return h('button', { type: 'button', class: on && 'on', 'aria-pressed': String(on), title: pageOf(y.count, 'document', 'documents'), onclick: () => toggle('year', y.value) }, y.name);
      }), (T.facets.no_date > 0 || S.noDate) && h('button', {
        type: 'button', class: S.noDate && 'on', 'aria-pressed': String(S.noDate), title: pageOf(T.facets.no_date, 'document', 'documents'),
        onclick: () => { S.noDate = !S.noDate; changed(); },
      }, 'No date')),
      dateRange()),
    simpleFacet('Type', 'type', list('type')),
    simpleFacet('Person', 'person', list('person')),
    collections.length > 1 && simpleFacet('Collection', 'collection', collections),
    list('sender').length > 0 && h('section', { class: 'facet' }, facetHead('Sender', 'sender'), find, T.sendersBox),
    tags.length > 0 && h('section', { class: 'facet' }, facetHead('Tags', 'tag'),
      h('div', { class: 'facet-chips' }, tagShown.map((v) => chipFor('tag', v))),
      tags.length > 12 && h('button', { type: 'button', class: 'more', onclick: () => { S.moreTags = !S.moreTags; drawRail(); } }, S.moreTags ? 'Fewer' : `All ${tags.length} tags`)));
  drawSenders();
}

function chipFor(k, v) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), onclick: () => toggle(k, v.value) },
    v.name, h('span', { class: 'count' }, fmtN(v.count)));
}

// Shown when the facet list doesn't carry the status, e.g. before it loads.
const STATUS_NAMES = { processing: 'Processing', needs: 'Needs a look', ready: 'Ready' };

function nameOf(k, value) {
  const v = list(k).find((x) => x.value === value);
  return v ? v.name : (k === 'status' && STATUS_NAMES[value]) || value;
}

function activeChips() {
  const chips = [];
  const chip = (text, remove) => chips.push(h('span', { class: 'chip on has-x' }, text,
    h('button', { type: 'button', class: 'x', 'aria-label': 'Remove ' + text, onclick: remove }, icon('close', 's'))));
  for (const k of FACETS) for (const v of S.f[k]) chip(nameOf(k, v), () => toggle(k, v));
  if (S.from) chip('From ' + fmtDate(S.from), () => { S.from = ''; changed(); });
  if (S.to) chip('To ' + fmtDate(S.to), () => { S.to = ''; changed(); });
  if (S.noDate) chip('No date', () => { S.noDate = false; changed(); });
  if (!chips.length) return null;
  return h('div', { class: 'active-chips' }, chips, h('button', { type: 'button', class: 'btn ghost small', onclick: clearAll }, 'Clear all'));
}

/* ---------- filters ---------- */

function toggle(k, v) {
  const s = S.f[k];
  if (s.has(v)) s.delete(v); else s.add(v);
  changed();
}
function clearFacet(k) { S.f[k].clear(); changed(); }
function clearAll() { for (const k of FACETS) S.f[k].clear(); S.from = ''; S.to = ''; S.noDate = false; changed(); }

function changed() {
  T.current = null;
  drawBar();
  load().then(() => { if (T.onFilters) T.onFilters(); });
}

// Phones get the filters in a sheet; each choice reloads the list behind it.
function openFilters() {
  const body = h('div', { class: 'panel-body' });
  const foot = h('div', { class: 'panel-foot' });
  const group = (label, k, values, nameFn) => values.length > 0 && h('div', null,
    h('span', { class: 'label sheet-label' }, label, S.f[k].size > 0 && h('button', { type: 'button', class: 'fn', onclick: () => clearFacet(k) }, 'Clear')),
    h('div', { class: 'row-flex' }, values.map((v) => chipFor(k, nameFn ? { ...v, name: nameFn(v) } : v))));
  const fill = () => {
    const status = pendingStatus();
    put(body, 
      group('Status', 'status', status),
      group('Year', 'year', list('year')),
      group('Type', 'type', list('type')),
      group('Person', 'person', list('person')),
      list('collection').length > 1 && group('Collection', 'collection', list('collection')),
      group('Sender', 'sender', list('sender').slice(0, 16)),
      group('Tags', 'tag', list('tag').slice(0, 24)));
    put(foot, 
      filterCount() > 0 && h('button', { type: 'button', class: 'btn ghost', onclick: clearAll }, 'Clear all'),
      h('button', { type: 'button', class: 'btn primary', onclick: () => s.close() }, `Show ${docsOf(T.matches)}`));
  };
  const s = ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, 'Filters')), body, foot), { label: 'Filters', wide: true, onClose: () => { T.onFilters = null; } });
  T.onFilters = fill;
  fill();
}

/* ---------- the list ---------- */

function emptyArchive() {
  const input = h('input', { type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
    onchange: () => { const files = [...input.files]; input.value = ''; if (files.length) uploadFiles(files); } });
  return h('div', { class: 'column wide' },
    h('div', { class: 'empty', style: 'max-width:560px' }, icon('library', 'xl'), h('h2', null, 'Your archive is empty'),
      h('p', null, 'Add your first documents. Archive reads each one, gives it a title, date, sender, type and tags, and files it. Nobody has to sort anything by hand.')),
    ctx.can('upload') && h('div', { class: 'dropzone', role: 'button', tabindex: '0', onclick: () => input.click(),
      onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); input.click(); } } },
    icon('upload', 'l'), h('strong', { class: 'dz-title' }, 'Drop PDFs or photos here'), h('span', { class: 'fn' }, 'or choose files'), input),
    h('div', { class: 'welcome' },
      h('div', { class: 'card pad' }, icon('camera'), h('strong', null, 'Photograph paper'), h('p', { class: 'cl t2' }, 'On a phone, Upload opens the camera. Letters, receipts and certificates all work.')),
      h('div', { class: 'card pad' }, icon('mail'), h('strong', null, 'Forward email'), h('p', { class: 'cl t2' }, 'Send attachments to the inbox address from a sender on the allow-list.')),
      h('div', { class: 'card pad' }, icon('plug'), h('strong', null, 'Ask Claude'), h('p', { class: 'cl t2' }, 'Connect Claude and it can find, read and file documents for you.'),
        h('a', { href: '#/settings/claude', class: 'cl' }, 'Connector address'))));
}

function noMatch() {
  const filtered = filterCount() > 0;
  return h('div', { class: 'empty' }, icon('search', 'xl'),
    h('h2', null, S.q ? `Nothing matches “${S.q}”` : 'No documents match'),
    h('p', null, filtered ? 'Some filters are on. Take one off, or clear them all.' : 'Check the spelling, or try a sender’s name or a single word from the document.'),
    h('div', { class: 'actions' },
      filtered && h('button', { type: 'button', class: 'btn', onclick: clearAll }, 'Clear filters'),
      S.q && h('button', { type: 'button', class: 'btn ghost', onclick: clearSearch }, 'Clear search')));
}

function arrivalsCard() {
  const a = T.arrivals;
  if (!a || (!a.processing_total && !a.needs_look_total)) return null;
  const all = a.needs_look.concat(a.processing);
  const rows = all.slice(0, 4);
  T.carded = new Set(rows.map((d) => d.id));
  const rest = a.processing_total + a.needs_look_total - rows.length;
  return h('section', { class: 'card arrivals', 'aria-label': 'Arriving and needing a look' },
    h('div', { class: 'arrivals-head' }, h('span', { class: 'dot busy' }),
      h('span', null, `${a.processing_total} arriving · ${a.needs_look_total} need a look`),
      h('a', { href: '#/activity', class: 'row-flex', style: 'gap:2px;flex-wrap:nowrap' }, 'Activity', icon('chevron-right', 's'))),
    rows.map((d) => entry(d)),
    rest > 0 && h('button', { type: 'button', class: 'btn ghost small arrivals-more', onclick: showPending }, `Show ${rest} more`));
}

// Every document that is not ready yet, in the list below.
function showPending() {
  S.f.status.add('needs');
  S.f.status.add('processing');
  changed();
}

function groups(shown) {
  const sort = effectiveSort();
  if (S.q || sort === 'title' || sort === 'added') {
    const label = S.q ? 'Best matches' : sort === 'title' ? 'By title' : 'Recently added';
    return h('div', { class: 'group' }, h('div', { class: 'group-h' }, label, h('span', { class: 't3' }, fmtN(T.matches))), shown.map((d) => entry(d)));
  }
  const out = [];
  for (const d of shown) {
    const k = d.date ? d.date.slice(0, 7) : 'none';
    let g = out[out.length - 1];
    if (!g || g.k !== k) out.push((g = { k, items: [] }));
    g.items.push(d);
  }
  return out.map((g, i) => h('section', { class: 'group' },
    h('h2', { class: 'group-h' }, g.k === 'none' ? 'No date' : `${MONTHS[+g.k.slice(5) - 1]} ${g.k.slice(0, 4)}`,
      // The last month may continue on the next page, so its count would mislead.
      !(T.next && i === out.length - 1) && h('span', { class: 't3' }, g.items.length)),
    g.items.map((d) => entry(d))));
}

function drawMain() {
  const main = T.main;
  if (!main || !T.loaded) return;
  if (T.error && !T.docs.length) {
    if (T.noAccess) return put(main, h('div', { class: 'empty' }, icon('shield', 'xl'), h('h2', null, 'No documents to show yet'), h('p', null, T.error)));
    return put(main, h('div', { class: 'empty' }, icon('warning', 'xl'), h('h2', null, 'The library didn’t load'), h('p', null, T.error),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: () => load() }, 'Try again'))));
  }
  const arrivals = plain() ? arrivalsCard() : null;
  const shown = arrivals ? T.docs.filter((d) => !T.carded.has(d.id)) : T.docs;
  const types = list('type');
  const kinds = h('div', { class: 'kinds only-narrow', role: 'group', 'aria-label': 'Type' },
    h('button', { type: 'button', class: ['chip', !S.f.type.size && 'on'], onclick: () => clearFacet('type') }, 'All types'),
    types.map((v) => chipFor('type', v)));
  const sort = effectiveSort();
  const scope = ctx.me().all_collections === false ? ` · ${ctx.me().collections.map((c) => c.name).join(', ')} only` : '';
  const sub = T.base == null ? '' : (S.q || filterCount()) ? `${fmtN(T.matches)} of ${docsOf(T.base)}` : docsOf(T.base);
  const more = T.next && h('div', { class: 'more-row' }, h('span', null, `Showing ${fmtN(T.docs.length)} of ${fmtN(T.matches)}`),
    h('button', { type: 'button', class: 'btn', onclick: () => load({ more: true }) }, `Show ${Math.min(PAGE, T.matches - T.docs.length)} more`));
  const listing = !T.docs.length && !arrivals ? noMatch()
    : [arrivals, S.view === 'grid' ? h('div', { class: 'cards' }, shown.map((d) => entry(d))) : T.docs.length > 0 && groups(shown), more];
  const head = h('div', { class: 'page-head' },
    h('div', null, h('h1', { class: 'title-1' }, 'Library'), h('p', { class: 'sub', 'aria-live': 'polite' }, sub + scope)),
    h('div', { class: 'lib-tools' },
      h('button', { type: 'button', class: 'btn ghost small', 'aria-haspopup': 'menu', onclick: sortMenu }, icon('sort', 's'), SORT_LABEL[sort]),
      h('div', { class: 'seg icons', role: 'group', 'aria-label': 'View' },
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'list'), 'aria-label': 'List', onclick: () => { S.view = 'list'; drawMain(); } }, icon('list-lines', 's')),
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'grid'), 'aria-label': 'Grid', onclick: () => { S.view = 'grid'; drawMain(); } }, icon('grid', 's')))));
  T.lib.classList.toggle('selecting', selectionOn());
  put(main, head, kinds, activeChips(), listing);
  placeBar();
  drawBarCount();
}

function sortMenu(e) {
  const items = SORTS.map(([k, l]) => ({ label: l, checked: effectiveSort() === k, fn: () => { S.sort = k; changed(); } }));
  if (S.q) items.unshift({ label: 'Best match', checked: effectiveSort() === 'best', fn: () => { S.sort = null; changed(); } });
  ctx.menu(e.currentTarget, items);
}

/* ---------- the preview ---------- */

function previewDoc() {
  const known = T.docs.concat(T.arrivals ? T.arrivals.needs_look.concat(T.arrivals.processing) : []);
  return known.find((d) => d.id === T.current) || T.docs.find((d) => d.status === 'ready');
}

function drawPreview() {
  const box = T.preview;
  if (!box) return;
  const d = previewDoc();
  if (!d) return clear(box);
  const page = d.match && d.match.page ? d.match.page : 1;
  const sub = [d.sender && d.sender.name, d.date && fmtDate(d.date), d.type && d.type.name].filter(Boolean).join(' · ');
  const shot = h('img', { src: `/api/documents/${d.id}/pages/${page}`, alt: 'Page ' + page + ' of ' + title(d), loading: 'lazy',
    onerror: () => shot.classList.add('gone') });
  put(box, h('div', { class: 'reader', style: 'gap:var(--space-16)' },
    d.status === 'processing' ? h('div', { class: 'thumb processing big' }) : h('div', { class: 'paper shot' }, shot),
    h('div', null, h('h2', { class: 'title-2', style: 'font-size:var(--font-size-title-3)' }, title(d)), h('p', { class: 'sub' }, sub)),
    d.tags.length > 0 && h('div', { class: 'row-flex' }, d.tags.map((t) => h('span', { class: 'badge' }, t.name))),
    h('div', { class: 'row-flex' },
      h('a', { class: 'btn primary', href: `#/doc/${d.id}` + docQuery(d) }, 'Open'),
      ctx.can('download') && h('a', { class: 'btn', href: `/api/documents/${d.id}/download`, download: '' }, icon('download', 's'), 'Download'),
      h('span', { class: 'spacer' }), h('span', { class: 'fn t3' }, pageOf(d.pages, 'page', 'pages'))),
    h('p', { class: 'fn t3' }, h('kbd', null, '↑'), ' ', h('kbd', null, '↓'), ' to move · ', h('kbd', null, 'Enter'), ' to open · ', h('kbd', null, 'x'), ' to select')));
}

/* ---------- the floating bar ---------- */

function searchBar() {
  const input = h('input', { id: 'q', type: 'search', autocomplete: 'off', value: S.q, oninput: onSearchInput });
  T.input = input;
  T.clearQ = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: clearSearch }, icon('close', 's'));
  T.hint = h('span', { class: 'kbd-hint', 'aria-hidden': 'true' }, '/');
  T.filterN = h('span', { class: 'n' });
  T.filterBtn = h('button', { type: 'button', class: 'tool only-narrow', 'aria-haspopup': 'dialog', onclick: openFilters }, icon('filter', 's'), h('span', { class: 'lbl' }, 'Filters'), T.filterN);
  return h('div', { class: 'bar glass in-list', role: 'search' },
    h('label', { class: 'find' }, icon('search'), h('span', { class: 'vh' }, 'Search'), input),
    T.clearQ, T.hint, h('span', { class: 'sep' }), T.filterBtn,
    ctx.can('edit') && h('button', { type: 'button', class: 'tool', onclick: startSelecting }, icon('check', 's'), h('span', { class: 'lbl' }, 'Select')));
}

function selectionBar() {
  const n = T.picked.size;
  const tool = (cls, ic, label, fn, haspopup) => h('button', { type: 'button', class: ['tool', cls], disabled: !n, 'aria-haspopup': haspopup ? 'menu' : null, onclick: fn }, icon(ic, 's'), h('span', { class: 'lbl' }, label));
  return h('div', { class: 'bar glass fit in-list', role: 'toolbar', 'aria-label': 'Selection' },
    h('button', { type: 'button', class: 'tool', 'aria-haspopup': 'menu', onclick: selectMenu }, h('span', { class: 'tabular' }, `${n} selected`), icon('chevron-down', 's')),
    h('span', { class: 'sep' }),
    tool('', 'tag', 'Tag', tagMenu, true), tool('', 'edit', 'Set', setMenu, true), tool('', 'refresh', 'Re-run', rerunMenu, true),
    ctx.can('trash') && tool('bad', 'trash', 'Trash', trashSelected),
    h('span', { class: 'sep' }),
    h('button', { type: 'button', class: 'tool', 'aria-label': 'End selection', onclick: endSelecting }, icon('close', 's')));
}

function drawBar() {
  if (!T.barHost) return;
  if (T.empty) return clear(T.barHost);
  if (selectionOn()) {
    put(T.barHost, selectionBar());
  } else if (!T.barHost.contains(T.searchEl)) {
    put(T.barHost, T.searchEl);
  }
  drawBarCount();
  placeBar();
}

function drawBarCount() {
  if (!T.input) return;
  T.input.placeholder = `Search ${docsOf(T.base)}`;
  T.clearQ.hidden = !S.q;
  T.hint.hidden = !!S.q;
  const n = filterCount();
  T.filterN.hidden = !n;
  T.filterN.textContent = String(n);
}

// A floating bar stays inside the list column on wide screens.
function placeBar() {
  const bar = T.barHost && T.barHost.querySelector('.bar');
  if (!bar) return;
  bar.classList.remove('tight');
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  if (T.main && innerWidth >= 700) {
    const r = T.main.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
  }
}

/* ---------- search ---------- */

function onSearchInput(e) {
  clearTimeout(timers.search);
  const v = e.target.value;
  timers.search = setTimeout(() => {
    S.q = v.trim();
    if (!S.q && S.sort === 'best') S.sort = null;
    T.current = null;
    drawBarCount();
    load();
  }, 250);
  T.clearQ.hidden = !v;
  T.hint.hidden = !!v;
}

function clearSearch() {
  clearTimeout(timers.search);
  S.q = '';
  if (S.sort === 'best') S.sort = null;
  if (T.input) { T.input.value = ''; T.input.focus(); }
  changed();
}

/* ---------- selection and bulk ---------- */

function startSelecting() {
  T.selecting = true;
  drawBar();
  drawMain();
  ctx.toast(matchMedia('(pointer: coarse)').matches ? 'Tap documents to select them' : 'Click documents to select them, or press x on one');
}

function pick(id) {
  if (T.picked.has(id)) T.picked.delete(id);
  else if (T.picked.size < BULK_CAP) T.picked.add(id);
  else ctx.toast(`Up to ${BULK_CAP} documents at a time`);
  if (!T.picked.size) T.selecting = false;
  drawBar();
  drawMain();
}

function endSelecting() {
  T.picked.clear();
  T.selecting = false;
  drawBar();
  drawMain();
  T.input && T.input.focus();
}

function selectMenu(e) {
  const n = Math.min(T.docs.length, BULK_CAP);
  ctx.menu(e.currentTarget, [
    { label: `Select all ${fmtN(n)} shown`, icon: 'check', fn: () => { T.docs.slice(0, BULK_CAP).forEach((d) => T.picked.add(d.id)); drawBar(); drawMain(); } },
    { label: 'Clear selection', icon: 'close', fn: endSelecting },
  ]);
}

// undo: whether the toast offers Undo (a re-run cannot be taken back; a trash only by someone who may restore).
async function bulk(body, message, undo = true) {
  const ids = [...T.picked];
  try {
    const r = await ctx.api.post('/api/bulk', { ids, ...body });
    ctx.toast(message(r.count), {
      undo: undo && r.undoable !== false ? async () => {
        try {
          await ctx.api.post(`/api/bulk/${r.batch}/undo`);
          ctx.toast('Undone', { kind: 'ok' });
          load();
          ctx.refreshMe();
        } catch (e) { ctx.toast(e.message, { kind: 'bad' }); }
      } : undefined,
    });
    T.picked.clear();
    T.selecting = false;
    drawBar();
    load();
    ctx.refreshMe();
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
  }
}

const docs = (n) => pageOf(n, 'document', 'documents');

function tagMenu(e) {
  const tags = list('tag').slice(0, 14);
  const add = (id, name) => bulk({ op: 'add_tag', value: { id } }, (n) => `Tag “${name}” added to ${docs(n)}`);
  const remove = (id, name) => bulk({ op: 'remove_tag', value: { id } }, (n) => `Tag “${name}” removed from ${docs(n)}`);
  ctx.menu(e.currentTarget, [
    { title: `Add a tag to ${T.picked.size}` },
    ...tags.map((t) => ({ label: t.name, icon: 'tag', fn: () => add(Number(t.value), t.name) })),
    { label: 'Find a tag…', icon: 'search', fn: () => tagFinder(`Add a tag to ${docs(T.picked.size)}`, add) },
    { label: 'New tag…', icon: 'plus', fn: () => nameSheet('Add a new tag', 'Tag name', (name) => bulk({ op: 'add_tag', value: { name } }, (n) => `Tag “${name}” added to ${docs(n)}`)) },
    { sep: true },
    { label: 'Remove a tag…', icon: 'close', fn: () => tagFinder(`Remove a tag from ${docs(T.picked.size)}`, remove) },
  ]);
}

// A search box over every tag, not only the ones the current view shows.
function tagFinder(heading, pickTag) {
  const input = h('input', { class: 'field', type: 'search', autocomplete: 'off', placeholder: 'Find a tag', 'aria-label': 'Find a tag' });
  const results = h('div', { class: 'tag-results' });
  let s;
  let timer;
  let latest = 0;
  const fill = async () => {
    const mine = ++latest;
    let values = [];
    try {
      values = (await ctx.api.get('/api/values/tag?q=' + encodeURIComponent(input.value.trim()))).values || [];
    } catch (err) {
      return put(results, h('p', { class: 't2' }, err.message));
    }
    if (mine !== latest) return;
    put(results, values.length ? values.map((v) => h('button', { type: 'button', class: 'tag-hit', onclick: () => { s.close(); pickTag(v.id, v.name); } },
      icon('tag', 's'), h('span', null, v.name), v.count != null && h('span', { class: 'c' }, fmtN(v.count)))) : h('p', { class: 't2' }, 'No tag matches.'));
  };
  input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(fill, 150); });
  s = ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, heading)),
    h('div', { class: 'panel-body' }, input, results),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'))), { label: heading });
  fill();
}

function setMenu(e) {
  const kinds = [['type', 'Type', 'set_type'], ['sender', 'Sender', 'set_sender'], ['person', 'Person', 'set_person']];
  const items = kinds.map(([k, label, op]) => ({ label: label + '…', fn: () => setSheet(label, op, list(k).map((v) => [v.value, v.name]), true) }));
  const cols = ctx.me().collections || [];
  if (cols.length > 1) items.push({ label: 'Collection…', fn: () => setSheet('Collection', 'set_collection', cols.map((c) => [String(c.id), c.name]), false) });
  ctx.menu(e.currentTarget, items);
}

function sheetShell(heading, fields, goLabel, go) {
  let s;
  const btn = h('button', { type: 'button', class: 'btn primary', onclick: () => { const ok = go(); if (ok !== false) s.close(); } }, goLabel);
  s = ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, heading)), h('div', { class: 'panel-body' }, fields),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'), btn)), { label: heading });
  return s;
}

function setSheet(label, op, options, allowNew) {
  const select = h('select', { class: 'field', 'aria-label': label }, options.map(([v, name]) => h('option', { value: v }, name)));
  const fresh = allowNew && h('input', { class: 'field', type: 'text', placeholder: `Or a new ${label.toLowerCase()}`, 'aria-label': `New ${label.toLowerCase()}` });
  sheetShell(`Set ${label.toLowerCase()} for ${docs(T.picked.size)}`, [select, fresh], `Set ${label.toLowerCase()}`, () => {
    const name = fresh && fresh.value.trim();
    const value = name ? { name } : select.value ? { id: Number(select.value) } : null;
    if (!value) return false;
    bulk({ op, value }, (n) => `${label} set for ${docs(n)}`);
  });
}

function nameSheet(heading, label, fn) {
  const input = h('input', { class: 'field', type: 'text', 'aria-label': label, placeholder: label });
  sheetShell(heading, [input], 'Add', () => { const v = input.value.trim(); if (!v) return false; fn(v); });
}

function rerunMenu(e) {
  const run = (what, text) => () => bulk({ op: 'rerun', what }, (n) => `${docs(n)} queued ${text}`, false);
  ctx.menu(e.currentTarget, [
    { label: 'Classify again', icon: 'sparkle', fn: run('classify', 'to classify again') },
    { label: 'Re-read text', icon: 'paragraph', fn: run('text', 'to re-read') },
  ]);
}

function trashSelected() {
  bulk({ op: 'trash' }, (n) => `${docs(n)} moved to Trash`, ctx.can('restore'));
}

/* ---------- upload ---------- */

function listen(target, type, fn, opts) {
  target.addEventListener(type, fn, opts);
  stops.push(() => target.removeEventListener(type, fn, opts));
}

function hasFiles(e) {
  return e.dataTransfer && [...e.dataTransfer.types].includes('Files');
}

function dropEvents() {
  let depth = 0;
  let veil = null;
  const hide = () => { depth = 0; if (veil) veil.remove(); veil = null; };
  listen(window, 'dragenter', (e) => {
    if (!ctx.can('upload') || !hasFiles(e)) return;
    e.preventDefault();
    if (depth++ === 0) {
      veil = h('div', { class: 'drop-veil' }, h('div', { class: 'card glass solid' }, icon('upload', 'xl'),
        h('h2', { class: 'title-2', style: 'margin-top:12px' }, 'Drop to add to Archive'), h('p', { class: 't2' }, 'Each file is read and filed on its own.')));
      document.body.appendChild(veil);
    }
  });
  listen(window, 'dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  listen(window, 'dragleave', (e) => { if (hasFiles(e) && --depth <= 0) hide(); });
  listen(window, 'drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    hide();
    dropFiles(e.dataTransfer);
  });
  stops.push(hide);
  listen(window, 'archive:uploaded', () => load());
}

/* ---------- keyboard, long press, search shortcut ---------- */

function onKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  const t = e.target;
  const typing = t.closest && t.closest('input,textarea,select,[contenteditable="true"]');
  if (document.querySelector('.menu,.overlay')) return;
  const rows = [...T.main.querySelectorAll('.entry')];
  if (typing) {
    if (t.id === 'q' && e.key === 'ArrowDown' && rows[0]) { e.preventDefault(); moveTo(rows[0]); }
    return;
  }
  const at = rows.findIndex((r) => r === document.activeElement || Number(r.dataset.id) === T.current);
  if (['ArrowDown', 'j', 'ArrowUp', 'k'].includes(e.key)) {
    e.preventDefault();
    const step = e.key === 'ArrowDown' || e.key === 'j' ? 1 : -1;
    const next = rows[Math.max(0, Math.min(rows.length - 1, at + step))];
    if (next) moveTo(next);
  } else if (e.key === 'x' && at >= 0 && ctx.can('edit')) {
    const id = Number(rows[at].dataset.id);
    pick(id);
    T.main.querySelector(`.entry[data-id="${id}"]`)?.focus();
  }
}

function moveTo(row) {
  T.current = Number(row.dataset.id);
  T.main.querySelectorAll('.entry').forEach((r) => r.classList.toggle('current', r === row));
  row.focus();
  row.scrollIntoView({ block: 'nearest' });
  if (innerWidth >= WIDE) drawPreview();
}

function longPress(root) {
  let timer;
  let fired = false;
  listen(root, 'pointerdown', (e) => {
    const r = e.target.closest('.entry');
    if (!r || e.pointerType !== 'touch' || !ctx.can('edit')) return;
    fired = false;
    timer = setTimeout(() => {
      fired = true;
      T.selecting = true;
      T.picked.add(Number(r.dataset.id));
      drawBar();
      drawMain();
      navigator.vibrate && navigator.vibrate(10);
    }, 480);
  });
  const cancel = () => clearTimeout(timer);
  listen(root, 'pointerup', cancel);
  listen(root, 'pointercancel', cancel);
  listen(root, 'click', (e) => { if (fired) { fired = false; e.stopPropagation(); e.preventDefault(); } }, true);
}

/* ---------- screen ---------- */

function drawAll() {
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
  ctx = c;
  if (!cssLoaded) {
    cssLoaded = true;
    document.head.appendChild(h('link', { rel: 'stylesheet', href: '/css/library.css' }));
  }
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
  seq++;
  Object.values(timers).forEach(clearTimeout);
  timers = {};
  stops.forEach((f) => f());
  stops = [];
  if (T.barHost) clear(T.barHost);
  T.lib = T.main = T.rail = T.preview = T.barHost = T.input = null;
  T.onFilters = null;
}
