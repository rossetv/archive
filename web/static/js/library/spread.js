// The papers laid out. They are drawn a block at a time, and a block far out of sight is emptied: it keeps its height,
// and is filled again before it comes near. With thousands of papers in the page WebKit cannot keep up.
import { h } from '../dom.js';
import { S, T, M, MONTHS, opened } from './state.js';
import { card, forget, patched } from './card.js';
import { MOTION, still, zoomOf } from './fly.js';

const SIZE = 60;
// How many windows above and below the one in sight stay filled.
const WINDOWS = 3;

// What is laid out: {host, items, draw, lead, cols, width, blocks: [{el, from, to, filled}]}.
const laid = new Set();
const blockOf = new WeakMap();
// What a block stood at, and whether it was filled, so that the same papers drawn again take the same room.
const stood = new Map();
const columns = new Map();
let watcher;
let margin;
let anchor;
let timer;

const phone = () => matchMedia('(width < 700px)').matches;

// The columns of a spread as card.css lays them; a list drawn before says its own.
function spreadColumns() {
  if (S.view === 'lines') return 1;
  if (phone()) return 2;
  return matchMedia('(width < 1000px)').matches ? 4 : matchMedia('(width < 1288px)').matches ? 5 : 7;
}

// Where each block starts. A block ends at the end of a row, so that none leaves a gap; the large first paper takes
// three cells more than it has turns.
function starts(count, cols, lead) {
  const out = [0];
  let size = SIZE;
  const extra = lead && cols > 2 ? 3 : 0;
  while ((size + extra) % cols) size++;
  for (let at = size; at < count; at += Math.ceil(SIZE / cols) * cols) out.push(at);
  return out;
}

const keyOf = (rec, b) => `${rec.host.className}|${innerWidth}|${S.q}|${rec.items.slice(b.from, b.to).map((x) => x.id ?? x.key)}`;

function fill(rec, b) {
  if (b.filled) return;
  b.el.style.height = '';
  for (let i = b.from; i < b.to; i++) b.el.append(rec.draw(rec.items[i], i, rec.items));
  b.filled = true;
  remember(rec, b, null);
}

function remember(rec, b, height) {
  if (stood.size > 500) stood.delete(stood.keys().next().value);
  stood.set(keyOf(rec, b), height);
}

// Never one holding the keyboard or an open menu.
const held = (el) => el.contains(document.activeElement) || el.querySelector('[aria-expanded="true"]');

function empty(rec, b, height) {
  forget(b.el);
  b.el.replaceChildren();
  b.el.style.height = `${height}px`;
  b.filled = false;
  remember(rec, b, height);
}

// As its own style would say it, which a zoom does not change.
const heightOf = (b, zoom = zoomOf(b.el)) => b.el.getBoundingClientRect().height / zoom;

// The first block with papers in sight.
function inSight() {
  for (const rec of laid) {
    for (const { el, filled } of rec.blocks) {
      const { top, bottom } = el.getBoundingClientRect();
      if (filled && bottom > 0 && top < innerHeight) return { el, top };
    }
  }
  return null;
}

function seen(entries) {
  const coming = [];
  const going = [];
  for (const { target, isIntersecting } of entries) {
    const at = blockOf.get(target);
    if (!at || !target.isConnected) continue;
    if (isIntersecting && !at.b.filled) coming.push(at);
    else if (!isIntersecting && at.b.filled && !held(target)) going.push(at);
  }
  // All are measured before any is changed. One that is not on show has no height to keep.
  const zoom = zoomOf(going[0]?.b.el);
  const tall = going.map(({ b }) => heightOf(b, zoom));
  const was = coming.length ? inSight() : null;
  going.forEach(({ rec, b }, i) => { if (tall[i]) empty(rec, b, tall[i]); });
  for (const { rec, b } of coming) fill(rec, b);
  // One that stood at an estimate moves what is below it, and not every browser holds the view.
  const off = was ? was.el.getBoundingClientRect().top - was.top : 0;
  if (Math.abs(off) >= 1) scrollBy(0, off);
}

function watch(el) {
  if (!watcher) {
    margin = innerHeight;
    watcher = new IntersectionObserver(seen, { rootMargin: `${margin * WINDOWS}px 0px` });
  }
  watcher.observe(el);
}

function drop(rec) {
  for (const b of rec.blocks) {
    forget(b.el);
    watcher?.unobserve(b.el);
  }
}

function block(rec, from, to) {
  const b = { el: h('div', { class: 'l-card-block' }), from, to, filled: false };
  blockOf.set(b.el, { rec, b });
  return b;
}

function cut(rec) {
  const from = starts(rec.items.length, rec.cols, rec.lead);
  return from.map((at, i) => block(rec, at, from[i + 1] ?? rec.items.length));
}

// A list is measured as it first stands, and whenever its width changes.
let sizes;
function measured(entries) {
  for (const { target } of entries) {
    const rec = [...laid].find((r) => r.host === target);
    const width = target.getBoundingClientRect().width;
    if (!rec || !width || !rec.blocks.length) continue;
    const tracks = getComputedStyle(rec.blocks[0].el).gridTemplateColumns;
    const cols = tracks === 'none' ? 1 : tracks.split(' ').length;
    const was = rec.width;
    rec.width = width;
    columns.set(target.className, cols);
    if (cols !== rec.cols) relay(rec, cols);
    else if (was && Math.abs(width - was) >= 1) stretch(rec);
  }
}

// The paper that was being read, back where it was.
function hold(rec, was) {
  if (!was || !(scrollY > 0)) return;
  const now = rec.host.querySelector(`.l-card[data-id="${was.id}"]`);
  if (now) scrollBy(0, now.getBoundingClientRect().top - was.top);
}

// The same rows at a new width: the cards on show follow by themselves, and an emptied block is given the height its
// papers have in a filled one, rather than the first, whose large paper takes more room.
function stretch(rec) {
  const full = rec.blocks.find((b, i) => b.filled && i > 0) ?? rec.blocks[0];
  if (full.filled) {
    const each = heightOf(full) / (full.to - full.from);
    for (const b of rec.blocks) if (!b.filled) b.el.style.height = `${each * (b.to - b.from)}px`;
  }
  hold(rec, anchor);
}

// Cuts the blocks anew, and holds the paper that was being read where it was.
function relay(rec, cols) {
  const was = anchor;
  const focus = rec.host.contains(document.activeElement) ? document.activeElement : null;
  for (const b of rec.blocks) fill(rec, b);
  const drawn = rec.blocks.flatMap((b) => [...b.el.children]);
  for (const b of rec.blocks) watcher?.unobserve(b.el);
  rec.cols = cols;
  rec.blocks = cut(rec);
  for (const b of rec.blocks) {
    b.el.append(...drawn.slice(b.from, b.to));
    b.filled = true;
  }
  rec.host.replaceChildren(...rec.blocks.map((b) => b.el));
  focus?.focus({ preventScroll: true });
  hold(rec, was);
  for (const b of rec.blocks) watch(b.el);
}

function prune() {
  for (const rec of laid) {
    if (rec.host.isConnected || rec.fresh) continue;
    drop(rec);
    sizes?.unobserve(rec.host);
    laid.delete(rec);
  }
}

// Draws the items into host, which is a grid, a block at a time.
function lay(host, items, draw, { lead = false, cols = 1 } = {}) {
  prune();
  patched.add(changed);
  host.classList.add('l-card-blocks');
  const rec = { host, items: items.slice(), draw, lead, cols: columns.get(host.className) ?? cols, width: 0, fresh: true };
  // A host is put in the page after this returns.
  queueMicrotask(() => { rec.fresh = false; });
  rec.blocks = cut(rec);
  for (const b of rec.blocks) {
    const height = stood.get(keyOf(rec, b));
    if (height) b.el.style.height = `${height}px`;
    else fill(rec, b);
    host.append(b.el);
  }
  // With the keyboard on a paper, those beside it are there to go to.
  host.addEventListener('focusin', (e) => {
    const i = rec.blocks.findIndex((b) => b.el.contains(e.target));
    for (const b of [rec.blocks[i - 1], rec.blocks[i + 1]]) if (b && i >= 0) fill(rec, b);
  });
  // One kept for the keyboard alone is looked at again once it has moved on.
  host.addEventListener('focusout', () => setTimeout(() => {
    for (const b of rec.blocks) {
      if (!b.filled || !watcher) continue;
      watcher.unobserve(b.el);
      watcher.observe(b.el);
    }
  }));
  laid.add(rec);
  (sizes ??= new ResizeObserver(measured)).observe(host);
  for (const b of rec.blocks) watch(b.el);
  note();
}

export const blocks = (host, items, draw) => lay(host, items, draw);

const month = (d) => (d.date ? `${MONTHS[+d.date.slice(5, 7) - 1]} ${d.date.slice(0, 4)}` : 'No date');

// Whether what is open is read by month: all papers, a year or this week, in a date's order.
function byMonth(total) {
  const narrowed = ['sender', 'type', 'tag'].some((k) => S.f[k].size) || S.pile.size > 0 || S.loose;
  return !S.q && !narrowed && total > 12 && (!S.sort || S.sort === 'newest' || S.sort === 'oldest') && ['all', 'year', 'week'].includes(opened()?.kind);
}

// options: as card() takes them.
export function spread(docs, options) {
  const lines = S.view === 'lines';
  // A list keeps the look it was opened with, however many papers join it while it is read.
  const total = docs === T.docs ? T.laid ?? T.matches : docs.length;
  // What is close in meaning is all alike.
  const plain = lines || Boolean(docs[0]?.match?.quote);
  const months = !plain && byMonth(total);
  const few = !plain && !months && !phone() && total <= 3;
  const lead = !plain && !months && !few && !phone();
  const host = h('div', { class: ['l-card-spread', few && 'l-card-few', months && 'l-card-months', lines && 'l-card-lines'] });
  // A paper that has not changed keeps its card, and with it its picture.
  const old = new Map();
  const before = new Set();
  const shown = [...laid].filter((rec) => rec.host.isConnected && rec.host.classList.contains('l-card-spread'));
  // The kept cards leave the list on show before the new one takes its place: it keeps its height meanwhile, or a
  // phone, which lays the page out to answer for its width, would be scrolled back by what had gone.
  const tall = shown.map((rec) => rec.host.offsetHeight);
  shown.forEach((rec, i) => { rec.host.style.minHeight = `${tall[i]}px`; });
  for (const rec of shown) {
    for (const d of rec.items) before.add(d.id);
    for (const el of rec.host.querySelectorAll('.l-card')) old.set(Number(el.dataset.id), el);
  }
  const among = docs === T.docs ? undefined : docs;
  // A line leaves out the folder that is open.
  const open = lines && opened()?.key;
  const come = [];
  let drawing = true;
  lay(host, docs, (d, i, all) => {
    const large = few || (lead && i === 0);
    const drawn = JSON.stringify([d, large, options?.said, lines, open, S.q, T.picked.has(d.id), M.ctx.can('edit')]);
    let el = old.get(d.id);
    if (el?.drawnAs !== drawn || el.querySelector('[data-lost]')) {
      el = card(d, { ...options, lead: large, among });
      el.drawnAs = drawn;
      // While words are being typed, only what was not there a moment ago fades in.
      if (drawing && S.q && before.size && !before.has(d.id)) come.push(el);
    } else el.among = among;
    if (!months) return el;
    const first = i === 0 || month(all[i - 1]) !== month(d);
    return h('div', { class: 'l-card-cell' }, h(first ? 'h2' : 'span', { class: 'l-card-mon', 'aria-hidden': first ? null : 'true' }, first ? month(d) : null), el);
  }, { lead, cols: spreadColumns() });
  drawing = false;
  old.clear();
  if (!still()) for (const el of come) el.animate?.([{ opacity: 0 }, { opacity: 1 }], { duration: MOTION.found.ms, easing: MOTION.found.ease });
  return host;
}

// A paper changed while out of the page is drawn as it now is.
function changed(d) {
  for (const rec of laid) {
    const i = rec.items.findIndex((x) => x.id === d.id);
    if (i >= 0) rec.items[i] = d;
  }
}

// The element of a paper, which may have left the page.
export function reveal(id) {
  const root = T.openEl && !T.openEl.hidden ? T.openEl : T.deskEl;
  for (const rec of laid) {
    if (!root?.contains(rec.host)) continue;
    const i = rec.items.findIndex((x) => x.id === id);
    const b = i >= 0 && rec.blocks.find((x) => i >= x.from && i < x.to);
    if (b) fill(rec, b);
  }
  return root?.querySelector(`.l-card[data-id="${id}"]`) ?? null;
}

// The first paper in sight and where it stands, noted once the scrolling has settled: by the time a window's new
// width is known, the old places are gone.
function note() {
  clearTimeout(timer);
  timer = setTimeout(() => {
    let first = null;
    for (const rec of laid) {
      const { width } = rec.host.getBoundingClientRect();
      if (!width) continue;
      // Already at a new width that is still to be answered: what is in sight now is not what was being read.
      if (rec.width && Math.abs(width - rec.width) >= 1) return;
      if (first) continue;
      const b = rec.blocks.find((x) => x.filled && x.el.getBoundingClientRect().bottom > 0);
      const el = b && [...b.el.querySelectorAll('.l-card')].find((c) => c.getBoundingClientRect().bottom > 0);
      if (!el) continue;
      const { top } = el.getBoundingClientRect();
      if (top < innerHeight) first = { id: el.dataset.id, top };
    }
    anchor = first;
  }, 100);
}

export const scrolled = note;

export function resized() {
  if (!watcher || innerHeight === margin) return;
  watcher.disconnect();
  watcher = null;
  for (const rec of laid) for (const b of rec.blocks) watch(b.el);
}
