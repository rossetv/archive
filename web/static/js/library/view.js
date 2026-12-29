// One paper, large: it grows from its place over the desk or over what is open, and goes back.
import { h, svg, clear } from '../dom.js';
import { icon } from '../icons.js';
import { face, folder } from '../art.js';
import { amountText, attributes, valueText } from '../attributes.js';
import { pageSrc, pageWidth, standIn } from '../common.js';
import { getList, setList } from './context.js';
import { MOTION, still, grow, shrink } from './fly.js';
import { T, M, S, MONTHS, title, pageOf, fmtN, open, layer } from './state.js';
import { docQuery } from './card.js';
import { closeDocs } from './meaning.js';
import { load, placed } from './data.js';
import { placeOf, redrawDesk } from './desk.js';
import { reveal } from './spread.js';
import { note, asking } from './note.js';

const EASE_BACK = MOTION.back.ease;
const spring = () => getComputedStyle(document.documentElement).getPropertyValue('--easing-spring').trim() || 'ease-out';
const rectOf = (x) => (x?.getBoundingClientRect ? x.getBoundingClientRect() : x ?? null);

// The address of a paper large that a document was opened from, kept with its history entry for the way back.
// Heard here, as the document's own code may still be loading.
addEventListener('hashchange', (e) => {
  const was = new URL(e.oldURL).hash;
  if (location.hash.startsWith('#/doc/') && /^#\/library\?(.*&)?paper=/.test(was)) history.replaceState({ ...history.state, large: was }, '');
});

// page: where it opens, when not on the page a search matched.
export function openPaper(id, { among = [], from, page } = {}) {
  // A message about a paper can outlast the Library.
  if (!T.lib) {
    location.hash = `#/library?paper=${Number(id)}`;
    return Promise.resolve(true);
  }
  T.among = among.map((d) => d.id);
  T.from = rectOf(from?.querySelector?.('.l-card-page') ?? from);
  // The picture pressed stands in until that page has come.
  T.at = page > 1 ? { id: Number(id), page, soft: from?.querySelector?.('img')?.src } : null;
  S.paper = Number(id);
  return M.commit();
}

export function closePaper() {
  if (!S.paper) return Promise.resolve(true);
  S.paper = null;
  return M.commit();
}

// The view on screen, or null. It lasts while there is a paper, and its parts are filled anew for each.
let up = null;

export function drawPaper() {
  const host = T.viewEl;
  if (!host) return;
  const id = S.paper;
  if (!id) return leave();
  // A view left over from an earlier visit to the Library stands in a host that has gone.
  if (up && up.host !== host) drop();
  const fresh = !up;
  if (fresh) build(host);
  show(id, up.way);
  up.way = 0;
  if (fresh) arrive();
}

/* ---------- the frame of the view ---------- */

function build(host) {
  clear(host);
  const opener = document.activeElement;
  const turn = (by, name, glyph) => h('button', { type: 'button', class: ['icon-btn', 'glass', 'l-view-turn', by < 0 ? 'l-view-prev' : 'l-view-next'], 'aria-label': name, 'data-nav': true, disabled: true, onclick: () => step(by) }, icon(glyph));
  const v = {
    host, opener, id: null, way: 0, gone: new Set(), left: false, doc: null, row: null, pile: null, paged: '', error: '',
    // By paper: the question first seen beside it, and the page of a later one.
    first: new Map(), turned: new Map(),
    count: h('span', { class: 'l-view-count', 'aria-live': 'polite' }),
    cross: h('button', { type: 'button', class: 'icon-btn l-view-cross', 'aria-label': 'Close', 'data-nav': true, onclick: () => closePaper() }, icon('close')),
    title: h('h2', { id: 'l-view-title' }),
    when: h('p', { class: 'l-view-when' }),
    fee: h('p', { class: 'l-view-fee' }),
    // The note's box comes and goes here, so this is never emptied.
    ask: h('div', { class: 'l-view-ask' }),
    facts: h('div', { class: 'l-view-facts' }),
    paper: h('div', { class: 'l-view-full' }),
    prev: turn(-1, 'Previous paper', 'chevron-left'),
    next: turn(1, 'Next paper', 'chevron-right'),
  };
  v.veil = h('div', { class: 'l-view-veil', onclick: () => closePaper() });
  v.side = h('div', { class: 'l-view-side' }, h('div', { class: 'l-view-top' }, v.count, v.cross), v.title, v.when, v.fee, v.ask, v.facts);
  v.box = h('div', { class: 'l-view-box', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'l-view-title' },
    v.veil, h('div', { class: 'l-view-mid' }, v.prev, v.paper, v.next, v.side));
  swipe(v.paper);
  host.append(v.box);
  up = v;
  // The page beneath stays where it was.
  document.documentElement.style.overflow = 'hidden';

  // Everything outside the view is out of reach, but for the messages.
  v.held = [];
  for (let el = T.lib; el && el !== document.body; el = el.parentElement) {
    for (const other of el.parentElement.children) {
      if (other === el || other.inert || other.matches('.toasts')) continue;
      other.inert = true;
      v.held.push(other);
    }
  }
  // The list may arrive, and the counts with it, after the paper is up.
  // Its row, with the page the words are on, may be in the list alone.
  v.watch = new MutationObserver((seen) => {
    if (up !== v) return;
    if (seen.some((m) => m.target === v.ask.firstElementChild)) follow(v);
    v.row = rowOf(v.id) ?? v.row;
    controls();
    fill();
  });
  for (const el of [T.deskEl, T.openEl]) v.watch.observe(el, { childList: true, subtree: true });
  v.keys = new AbortController();
  document.addEventListener('keydown', onKey, { signal: v.keys.signal });
  M.stops.push(drop);
  v.cross.focus({ preventScroll: true });
}

// Gives the page its reach back.
function release(v) {
  v.watch.disconnect();
  v.keys.abort();
  document.documentElement.style.overflow = '';
  for (const el of v.held) el.inert = false;
  homeNote(v);
}

// Takes the view down at once, as the Library is left.
function drop() {
  if (!up) return;
  const v = up;
  up = null;
  release(v);
  v.box.remove();
}

function arrive() {
  const v = up;
  const from = T.from;
  T.from = null;
  if (!from || still()) return;
  grow(v.paper, from);
  v.veil.animate([{ opacity: 0 }, { opacity: 1 }], { duration: MOTION.beside.ground, easing: 'ease' });
  for (const el of [v.side, v.prev, v.next]) el.animate([{ opacity: 0 }, { opacity: 0, offset: 0.3 }, { opacity: 1 }], { duration: MOTION.beside.words, easing: 'ease' });
}

// The element of a paper in the layer beneath.
const placeFor = (id) => (layer() === 'desk' ? placeOf({ paper: id }) ?? reveal(id) : reveal(id));

function leave() {
  if (!up) return;
  const v = up;
  up = null;
  release(v);
  // What the desk left alone while the paper was up, the note's box first of all, is drawn now.
  if (layer() === 'desk') redrawDesk();
  // A press that opened something else does not put the paper back where it was.
  const instant = v.left || still();
  const place = v.left ? null : placeFor(v.id);
  const back = place ?? (v.opener?.isConnected && v.opener !== document.body ? v.opener : null);
  if (!v.left) back?.focus({ preventScroll: true });
  const rect = rectOf(place?.querySelector('.l-card-page') ?? place);
  if (instant) return v.box.remove();
  v.box.classList.add('l-view-leaving');
  v.box.inert = true;
  v.title.removeAttribute('id');
  const out = { duration: MOTION.back.ms, easing: 'ease', fill: 'forwards' };
  for (const el of [v.side, v.prev, v.next]) el.animate([{ opacity: 0 }, { opacity: 0 }], out);
  v.veil.animate([{ opacity: 1 }, { opacity: 0 }], out);
  const seen = rect && rect.bottom > 60 && rect.top < innerHeight;
  const moved = seen ? shrink(v.paper, rect)
    : v.paper.animate([{ opacity: 1 }, { opacity: 0, transform: `translateY(${MOTION.sink.by}px)` }], { duration: MOTION.sink.ms, easing: EASE_BACK, fill: 'forwards' }).finished.catch(() => {});
  moved.then(() => v.box.remove());
}

/* ---------- which paper, and the list it is in ---------- */

// The row of a paper in whatever the Library holds, which has the words that matched in a search.
function rowOf(id) {
  const lists = [T.docs, closeDocs(), T.piles?.one_offs, T.desk?.newest, T.deskArrivals?.needs_look, T.deskArrivals?.processing, T.desk?.coming?.map((c) => c.document)];
  for (const list of lists) {
    const found = list?.find((d) => d.id === id);
    if (found) return found;
  }
  return null;
}

// The list the paper was opened from: {ids, total, live}, or null where it was opened from none. A live one is what
// is open, which grows as further pages are asked for.
function listOf(id) {
  const among = T.among;
  // What a card of what is open passes: its papers so far, and perhaps what is close in meaning after them.
  const open = layer() === 'open' && among.length > 0 && among[0] === T.docs[0]?.id;
  let list = null;
  if (among.includes(id) && !open) list = { ids: among, total: among.length, live: false };
  else if (layer() === 'open' && T.docs.some((d) => d.id === id)) {
    const close = T.next ? [] : closeDocs();
    const ids = [...new Set(T.docs.concat(close).map((d) => d.id))];
    list = { ids, total: placed() + close.length, live: true };
  } else if (among.includes(id)) list = { ids: among, total: among.length, live: false };
  else {
    const kept = getList();
    if (kept?.ids.includes(id)) list = { ids: kept.ids, total: kept.cursor ? kept.total : kept.ids.length, live: false, kept: true };
  }
  if (!list) return null;
  const gone = up ? list.ids.filter((x) => up.gone.has(x) && x !== id).length : 0;
  if (gone) list = { ...list, ids: list.ids.filter((x) => x === id || !up.gone.has(x)), total: list.total - gone };
  return list;
}

// The place in the list and the arrows, and the list kept for the document page to step through.
function controls() {
  const v = up;
  const list = listOf(v.id);
  const at = list ? list.ids.indexOf(v.id) : -1;
  v.count.textContent = list ? `${fmtN(at + 1)} of ${fmtN(Math.max(list.total, list.ids.length))}` : '';
  const turns = [v.prev, v.next];
  const on = turns.indexOf(document.activeElement);
  v.prev.disabled = !(list && at > 0);
  v.next.disabled = !(list && (at < list.ids.length - 1 || (list.live && T.next)));
  // An arrow that goes off under the keyboard would leave it nowhere in the dialog.
  if (turns[on]?.disabled) (turns[1 - on].disabled ? v.cross : turns[1 - on]).focus({ preventScroll: true });
  if (!list || list.kept) return;
  const next = { ids: list.ids, query: list.live ? T.query || '' : '', cursor: list.live ? T.next || '' : '', total: list.total };
  if (JSON.stringify(getList()) !== JSON.stringify(next)) setList(next);
}

async function step(by) {
  const v = up;
  if (!v || v.walking) return;
  let list = listOf(v.id);
  if (!list) return;
  let at = list.ids.indexOf(v.id) + by;
  if (at < 0) return;
  if (at >= list.ids.length) {
    if (!list.live || !T.next) return;
    v.walking = true;
    const ok = await load({ more: true });
    v.walking = false;
    if (!ok || up !== v) return;
    list = listOf(v.id);
    at = list.ids.indexOf(v.id) + by;
  }
  const id = list.ids[at];
  if (id === undefined) return;
  v.way = by;
  S.paper = id;
  M.commit();
}

function onKey(e) {
  if (e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey) return;
  if (document.querySelector('.menu, .overlay') || e.target.closest?.('input, textarea, select, [contenteditable="true"]')) return;
  const by = { ArrowLeft: -1, p: -1, ArrowRight: 1, n: 1 }[e.key];
  if (!by) return;
  e.preventDefault();
  step(by);
}

function swipe(el) {
  let from = null;
  el.addEventListener('touchstart', (e) => { from = e.touches.length === 1 ? e.touches[0] : null; }, { passive: true });
  el.addEventListener('touchend', (e) => {
    if (!from) return;
    const to = e.changedTouches[0];
    const [dx, dy] = [to.clientX - from.clientX, to.clientY - from.clientY];
    from = null;
    if (Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(dy) * 1.5) step(dx < 0 ? 1 : -1);
  }, { passive: true });
}

/* ---------- the paper and its words ---------- */

function show(id, way) {
  const v = up;
  const same = v.id === id;
  v.id = id;
  if (!same) Object.assign(v, { doc: null, row: rowOf(id), pile: null, error: '' });
  controls();
  fill();
  if (way && !still()) v.paper.animate([{ transform: `translateX(${way * MOTION.turn.by}px)`, opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: MOTION.turn.ms, easing: spring() });
  if (!same) ask(v, id, way);
}

// The paper on show is read again, as after its question is answered beside it.
export function answered() {
  if (up) ask(up, up.id, 0);
}

function ask(v, id, way) {
  M.ctx.api.get(`/api/documents/${id}`).then((d) => {
    if (up !== v || v.id !== id) return;
    if (d.in_trash && way) return passOver(v, id, way);
    v.doc = d;
    v.error = '';
    fill();
    if (d.in_trash || !d.sender || !d.type) return;
    M.ctx.api.get(`/api/piles?of=${id}`).then((r) => {
      if (up !== v || v.id !== id) return;
      v.pile = r.piles[0] ?? null;
      fill();
    }, () => {});
  }, (e) => {
    if (up !== v || v.id !== id) return;
    const gone = e.status === 404 || e.status === 403;
    if (gone && way) return passOver(v, id, way);
    v.error = gone ? 'gone' : e.message;
    fill();
  });
}

// One that has left since the list was made is stepped past.
function passOver(v, id, way) {
  v.gone.add(id);
  const list = listOf(id);
  const at = list ? list.ids.indexOf(id) + way : -1;
  if (list?.ids[at] === undefined) {
    v.error = 'gone';
    return fill();
  }
  v.way = way;
  S.paper = list.ids[at];
  M.commit();
}

// The words matched in a search are on this page.
const pageOfMatch = (row) => row?.match?.page || 1;

// The first question seen beside a paper leaves it on the page it was opened on; another turns it to its own.
function follow(v) {
  const asked = asking();
  if (asked?.paper.id !== v.id) return;
  if (!v.first.has(v.id)) v.first.set(v.id, asked.at);
  else if (v.turned.has(v.id) || asked.at !== v.first.get(v.id)) v.turned.set(v.id, asked.page);
}

function picture(v, d) {
  const at = T.at?.id === v.id ? T.at : null;
  const page = v.turned.get(v.id) || at?.page || pageOfMatch(v.row);
  const shown = d && d.status !== 'processing' && d.cause !== 'locked' && d.pages > 0;
  const key = `${v.id} ${d?.pages || 0} ${shown ? page : d?.cause || d?.status || ''}`;
  if (v.paged === key) return;
  v.paged = key;
  const sheet = h('div', { class: 'l-view-paper', 'aria-hidden': 'true' });
  const pages = d?.pages || 0;
  v.paper.replaceChildren(...[pages > 2 && h('span', { class: 'l-view-under l-view-under-2', 'aria-hidden': 'true' }),
    pages > 1 && h('span', { class: 'l-view-under', 'aria-hidden': 'true' }), sheet].filter(Boolean));
  if (d?.cause === 'locked') sheet.append(padlock());
  if (!shown) return;
  const soft = page === 1 ? standIn(v.id) : at?.page === page && at.soft && h('img', { class: 'page-soft', alt: '', src: at.soft });
  if (soft) sheet.append(soft);
  load1(sheet, pageSrc(v.id, page, pageWidth(sheet.clientWidth || v.paper.clientWidth || 548)));
}

// The page's picture, with a way to ask again where it did not come.
function load1(sheet, src) {
  const img = h('img', { alt: '', src });
  img.onload = () => {
    sheet.querySelector('.page-soft')?.remove();
    sheet.removeAttribute('aria-hidden');
  };
  img.onerror = () => {
    img.remove();
    sheet.removeAttribute('aria-hidden');
    const again = h('button', { type: 'button', class: 'btn small', 'data-nav': true, onclick: () => { failed.remove(); load1(sheet, src); } }, 'Try again');
    const failed = h('div', { class: 'l-view-unloaded', role: 'alert' }, h('p', null, 'This page didn’t load.'), again);
    sheet.append(failed);
  };
  sheet.append(img);
}

const padlock = () => svg('svg', { class: 'l-view-lock', viewBox: '0 0 24 24' }, svg('path', { d: 'M7 11V8a5 5 0 0 1 10 0v3M6 11h12v9H6zM12 14.5v2' }));

const longDate = (iso) => { const [y, m, day] = iso.split('-').map(Number); return `${day} ${MONTHS[m - 1]} ${y}`; };

function came(d) {
  const how = { email: 'by email', upload: 'as an upload', claude: 'through Claude' }[d.via?.how];
  if (!how || !d.added_at) return null;
  const at = new Date(d.added_at);
  const days = Math.round((new Date(new Date().toDateString()) - new Date(at.toDateString())) / 86400000);
  const day = days === 0 ? 'today' : days === 1 ? 'yesterday'
    : `${at.getDate()} ${MONTHS[at.getMonth()].slice(0, 3)}${at.getFullYear() === new Date().getFullYear() ? '' : ` ${at.getFullYear()}`}`;
  return h('p', { class: 'l-view-came' }, `Came ${how}, ${day}`);
}

const keyOf = (builtin) => attributes(M.ctx).find((a) => a.builtin === builtin)?.key;

// The date it is due, or the household's own shown on rows, while that is still to come: {key, name, date}, or null.
function coming(d) {
  let key = keyOf('due');
  let date = d.attributes?.find((a) => a.key === key)?.date;
  let name = 'Due';
  if (!date && d.own?.kind === 'date') {
    ({ key, date } = d.own);
    name = attributes(M.ctx).find((a) => a.key === key)?.name || name;
  }
  return date && date >= new Date().toLocaleDateString('sv') ? { key, name, date } : null;
}

function fee(d) {
  const amount = d.amount || d.attributes?.find((a) => a.key === keyOf('amount'))?.amount;
  const due = coming(d);
  return [amount && amountText(amount), due && h('small', { class: !amount && 'l-view-alone' }, `${due.name} ${longDate(due.date).replace(/ \d{4}$/, '')}`)].filter(Boolean);
}

// What else is held of it, but for what stands above.
function details(d) {
  const said = [keyOf('amount'), coming(d)?.key];
  const list = (d.attributes || []).filter((a) => !said.includes(a.key) && valueText(a));
  return list.length > 0 && h('dl', { class: 'l-view-details' }, list.map((a) => [
    h('dt', null, attributes(M.ctx).find((x) => x.key === a.key)?.name || a.key), h('dd', null, valueText(a))]));
}

// A row that brings out all such papers of the whole Library; the number beside it is how many that is.
function goes(key, pic, name, count, filters, label) {
  return h('button', { type: 'button', class: 'l-view-go', 'aria-label': label, 'data-nav': true, 'data-key': key, onclick: (e) => go(filters, e.currentTarget) },
    h('span', { class: 'l-view-pic' }, pic), h('span', { class: 'l-view-name' }, name), h('small', null, count > 1 ? pageOf(count, 'paper', 'papers') : ''), icon('chevron-right', 's'));
}

function go(filters, el) {
  up.left = true;
  const from = el.getBoundingClientRect();
  open(filters, from).then(() => {
    if (document.activeElement !== document.body) return;
    const head = T.openEl.querySelector('h1');
    head?.setAttribute('tabindex', '-1');
    head?.focus({ preventScroll: true });
  });
}

// How many papers of the whole Library have it; undefined while that is not known.
const total = (facet, id) => T.all?.[facet]?.find((x) => x.value === String(id))?.count;

function rows(v, d) {
  const out = [];
  if (d.sender) out.push(goes('sender', h('span', { class: 'l-view-mark', 'aria-hidden': 'true' }, [...d.sender.name][0].toUpperCase()), d.sender.name, total('sender', d.sender.id), { sender: d.sender.id }));
  for (const p of d.people || []) out.push(goes(`person-${p.id}`, face(p, 'm', { fly: false }), p.name, total('person', p.id), { person: p.id }));
  const c = d.collection;
  if (c?.id && M.ctx.me()?.collections?.length > 1) {
    const n = total('collection', c.id);
    out.push(goes('folder', folder({ id: c.id, documents: n }, 'small', { fly: false }), c.name, n, { collection: c.id }));
  }
  if (v.pile) {
    const { key, name, count, papers: [first] } = v.pile;
    out.push(goes('pile', h('span', { class: 'l-view-pile' }, first && h('img', { alt: '', src: `/api/documents/${first}/thumb?w=240`, loading: 'lazy' })), name, count, { pile: key },
      // The name alone would not say that it is a pile.
      `${name}, pile of ${fmtN(count)}`));
  }
  return out;
}

// Puts into the view what is known of the paper, keeping the focus where it was.
function fill() {
  const v = up;
  const d = v.doc ?? v.row;
  if (v.error && !v.doc) return failed(v, d);
  if (!d) {
    v.title.textContent = 'Loading';
    v.facts.replaceChildren();
    v.when.textContent = '';
    v.fee.replaceChildren();
    picture(v, null);
    return homeNote(v);
  }
  const can = (p) => M.ctx.can(p);
  const facts = () => [
    h('div', { class: 'l-view-goes' }, rows(v, d)),
    d.tags?.length > 0 && h('div', { class: 'l-view-tags' }, d.tags.map((t) => h('button', { type: 'button', class: 'chip small', 'data-nav': true, 'data-key': `tag-${t.id}`, onclick: (e) => go({ tag: t.id }, e.currentTarget) }, t.name))),
    details(d),
    h('div', { class: 'l-view-do' },
      can('download') && !d.in_trash && h('a', { class: 'btn primary large', href: `/api/documents/${v.id}/download`, download: '', 'data-nav': true, 'data-key': 'download' }, icon('download', 's'), 'Download'),
      h('a', { class: ['btn', 'large', !can('download') && 'primary'], href: `#/doc/${v.id}${docQuery(v.row || d)}`, 'data-nav': true, 'data-key': 'open' }, 'Open')),
    came(d),
  ].filter(Boolean);
  const when = d.status === 'processing' ? 'Being read'
    : d.in_trash ? 'In Trash'
      // Who may not answer is asked no question below, and is told here.
      : [d.date ? longDate(d.date) : 'No date', d.pages > 0 && pageOf(d.pages, 'page', 'pages'), d.type?.name, d.status === 'needs' && !can('edit') && 'Needs a look'].filter(Boolean).join(' · ');
  const money = fee(d);
  v.title.textContent = title(d);
  v.when.textContent = when;
  v.fee.replaceChildren(...money);
  picture(v, d);
  const wanted = facts();
  const same = wanted.length === v.facts.children.length && wanted.every((el, i) => el.isEqualNode(v.facts.children[i]));
  if (!same) {
    const at = v.facts.contains(document.activeElement) && document.activeElement.dataset.key;
    v.facts.replaceChildren(...wanted);
    if (at) v.facts.querySelector(`[data-key="${at}"]`)?.focus({ preventScroll: true });
  }
  // The question of one that needs a look stands here too.
  if (v.doc && v.doc.status === 'needs' && can('edit')) {
    const box = note(v.doc, { at: 'view' });
    v.ask.append(box);
    v.watch.observe(box, { childList: true });
    if (!v.first.has(v.id)) follow(v);
  } else homeNote(v);
}

function failed(v, d) {
  homeNote(v);
  const gone = v.error === 'gone';
  v.title.textContent = gone ? 'This paper isn’t here' : d ? title(d) : 'This paper didn’t load';
  v.when.textContent = gone ? 'It may have been moved to Trash, or deleted.' : v.error;
  v.fee.replaceChildren();
  v.facts.replaceChildren(...(gone ? [] : [h('div', { class: 'l-view-do' }, h('button', { type: 'button', class: 'btn large', 'data-nav': true, onclick: () => { v.error = ''; fill(); ask(v, v.id, 0); } }, 'Try again'))]));
  picture(v, gone ? null : d);
}

// The note is the Library's one box: what borrows it puts it back where it was.
function homeNote(v) {
  const box = v.ask.firstElementChild;
  if (!box) return;
  note(asking()?.paper ?? null, { at: 'desk' });
  T.deskEl?.querySelector('.l-desk-note')?.append(box);
}
