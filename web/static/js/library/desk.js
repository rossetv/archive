// The desk, which #/library shows: what has come in, what is coming up, the folders and the faces.
import { h, svg } from '../dom.js';
import { icon } from '../icons.js';
import { amountText } from '../attributes.js';
import { shortName } from '../names.js';
import { showFirstPage, pageSrc, pageWidth } from '../common.js';
import { openMenu, can } from '../shell.js';
import { openPicker } from '../upload.js';
import { session } from '../api.js';
import { tray, leaf, bigFolder, face, others } from '../art.js';
import { T, M, S, fmtN, fmtDate, title, pageOf, layer, open } from './state.js';
import { openPaper } from './view.js';
import { note, asking, awaited, feed, put, takeOff } from './note.js';
import { slot, arriving } from './adding.js';
import { zoomOf } from './fly.js';

const PLACES = 5;
const phone = () => innerWidth < 700;
// The narrower window stacks everything in one column.
const stacked = () => innerWidth < 1000;
const width = () => document.documentElement.clientWidth;
// A phone's viewport can change under a page without its width inside the scrollbar doing so.
const sizes = () => `${innerWidth} ${width()} ${zoomOf(T.deskEl)}`;

// What this visit to the desk has laid out. Elements are kept, so that an answer redraws only what changed.
let ui = null;

// What is set afresh as the person comes to the desk. order: the ids or keys as first drawn.
const visit = () => ({ places: null, asked: false, all: false, order: { folders: lastOrder('folders'), people: lastOrder('people'), piles: [] } });

function build() {
  const q = () => h('div', { class: 'l-desk-group' });
  const groups = { ask: q(), in: q() };
  const noteWrap = h('div', { class: 'l-desk-note' });
  const main = tray([], { front: [groups.ask, noteWrap, groups.in] });
  main.classList.add('l-desk-tray');
  const low = tray([], { size: 'low', front: [q()] });
  low.classList.add('l-desk-low-tray');
  const el = (name, tag = 'div') => h(tag, { class: `l-desk-${name}` });
  return {
    root: T.deskEl, groups, noteWrap, main, low, lowGroup: low.lastElementChild,
    head: el('head', 'header'), top: el('top'), left: el('left', 'section'), soon: el('soon', 'section'), bottom: el('bottom'),
    kept: new Map(), needs: '', late: false, patience: 0, ...visit(),
  };
}

export function drawDesk() {
  if (!T.deskEl) return;
  // Called as the person comes to the desk: the places in the tray are set afresh.
  if (ui?.root === T.deskEl) Object.assign(ui, visit());
  else ui = null;
  redrawDesk();
}

// Draws all that is up with what has been answered so far.
export function redrawDesk() {
  // An answer can come after the session has ended, with the page still up.
  if (!T.deskEl || !M.ctx.me()) return;
  if (!ui || ui.root !== T.deskEl) {
    ui = build();
    const body = h('div', { class: 'l-desk-body' }, ui.head, ui.top, ui.bottom);
    ui.top.append(ui.left, ui.soon);
    T.deskEl.replaceChildren(body);
  }
  ui.sizes = sizes();
  const at = document.activeElement;
  const key = T.deskEl.contains(at) ? at.closest('[data-key]')?.dataset.key : null;
  render();
  if (key && !T.deskEl.contains(document.activeElement)) T.deskEl.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus({ preventScroll: true });
}

addEventListener('resize', () => { if (ui?.root === T.deskEl && T.deskEl && sizes() !== ui.sizes) redrawDesk(); });

// Puts exactly these nodes under host. What goes does so first, so that what stays is not moved, and is left alone by
// whoever is typing in it.
function fill(host, ...nodes) {
  const want = nodes.flat(Infinity).filter(Boolean);
  for (const node of [...host.childNodes]) if (!want.includes(node)) takeOff(node);
  want.forEach((node, i) => { if (host.childNodes[i] !== node) host.insertBefore(node, host.childNodes[i] ?? null); });
}

// The element made last time for key, if what it shows has not changed.
function kept(key, shows, make) {
  const sig = JSON.stringify(shows);
  const have = ui.kept.get(key);
  if (have?.sig === sig) return have.el;
  const el = make();
  ui.kept.set(key, { sig, el });
  return el;
}

/* ---------- pieces ---------- */

// The width to ask for, for a box this many CSS pixels wide on this screen: a first page is kept ready at 240 and 480.
function fileFor(drawn) {
  const css = drawn * zoomOf(T.deskEl);
  const need = css * Math.max(1, devicePixelRatio);
  return need <= 240 ? 240 : need <= 480 ? 480 : pageWidth(css);
}

function picture(id, file, page = 1) {
  const box = h('span', { class: 'l-desk-picture' });
  if (page === 1 && file <= 480) showFirstPage(box, { id }, file);
  // Only a first page is kept at 240.
  else box.append(h('img', { alt: '', decoding: 'async', loading: 'lazy', src: pageSrc(id, page, Math.max(480, file)), onerror: (e) => e.currentTarget.remove() }));
  return box;
}

function sheet(doc, file, page) {
  const el = h('span', { class: ['l-desk-page', doc.cause === 'locked' && 'l-desk-locked'], 'aria-hidden': 'true' });
  if (doc.cause === 'locked') {
    el.append(svg('svg', { class: 'l-desk-lock', viewBox: '0 0 24 24' }, svg('path', { d: 'M7 11V8a5 5 0 0 1 10 0v3M6 11h12v9H6zM12 14.5v2' })));
  } else if (doc.status !== 'processing') el.append(picture(doc.id, file, page));
  return el;
}

// What a press on a paper does, keeping the browser's own ways of opening it in a new tab.
function press(id, among, from, page) {
  return (e) => {
    if (e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    openPaper(id, { among, page, from: from?.(e.currentTarget) ?? e.currentTarget });
  };
}

function came(iso) {
  const day = (d) => Date.UTC(d.getFullYear(), d.getMonth(), d.getDate());
  const then = new Date(iso);
  const days = Math.round((day(new Date()) - day(then)) / 864e5);
  if (days <= 0) return 'Today';
  if (days === 1) return 'Yesterday';
  const words = fmtDate(then.toLocaleDateString('sv'));
  return then.getFullYear() === new Date().getFullYear() ? words.slice(0, -5) : words;
}

const today = () => new Date().toLocaleDateString('sv');

const inDays = (date) => {
  const n = Math.round((Date.parse(date) - Date.parse(today())) / 864e5);
  return n <= 0 ? 'today' : n === 1 ? 'tomorrow' : `in ${fmtN(n)} days`;
};

const lab = (text, ...more) => h('h2', { class: 'l-desk-lab' }, text, ...more);
const button = (name, key, attrs, ...kids) => h('button', { type: 'button', class: name, 'data-key': key, 'data-nav': true, ...attrs }, ...kids);

/* ---------- folders and faces ---------- */

// The ids as the desk last answered them: what stands while it is asked again must not move when it does.
const ORDER = 'archive-order';

function keepOrder({ folders, people }) {
  const ids = (list) => list.map((x) => x.id);
  session.set(ORDER, JSON.stringify({ person: M.ctx.me().user.id, folders: ids(folders), people: ids(people) }));
}

function lastOrder(kind) {
  const kept = JSON.parse(session.get(ORDER) || 'null');
  return kept?.person === M.ctx.me().user.id ? kept[kind] : [];
}

// Those not in the order go last.
function inOrder(order, list) {
  const at = new Map(order.map((id, i) => [id, i]));
  const of = (x) => at.get(x.id ?? x.key) ?? order.length;
  return [...list].sort((a, b) => of(a) - of(b));
}

export const asLast = (kind, list) => inOrder(lastOrder(kind), list);

// In the order they were first drawn in this visit, which an answer does not change.
function asDrawn(kind, list) {
  const drawn = inOrder(ui.order[kind], list);
  ui.order[kind] = drawn.map((x) => x.id ?? x.key);
  return drawn;
}

function folderButton(f, i, known) {
  const spread = stacked();
  const size = i === 0 ? 'main' : spread ? 'spread' : '';
  const count = !known ? ' ' : f.count ? pageOf(f.count, 'paper', 'papers') : 'Empty';
  const papers = known ? f.papers : [];
  // A spread folder's pages take 42% of it: the first folder is as wide as the column, the others half or a third.
  const column = Math.min(640, width() - 32);
  const file = fileFor(!spread ? (i ? 115 : 175) : .42 * (i ? column / (phone() ? 2 : 3) : column));
  return kept(`folder-${f.id}`, [f.name, count, papers, size, spread, file], () => button(`l-desk-folder${i ? '' : ' l-desk-main'}`, `folder-${f.id}`, {
    'aria-label': known ? `${f.name}, ${f.count ? count : 'empty'}` : f.name,
    onclick: (e) => open({ collection: f.id }, e.currentTarget),
  }, bigFolder(f, { count, size, pages: papers.map((id) => picture(id, file)) })));
}

function moreFolders(all, rest) {
  return kept('more-folders', [all.map((f) => [f.id, f.name, f.count]), rest], () => button('l-desk-folder', 'more-folders', {
    'aria-label': `All folders, ${rest} more`, 'aria-haspopup': 'menu',
    onclick: (e) => {
      const anchor = e.currentTarget;
      openMenu(anchor, all.map((f) => ({ label: f.name, count: f.count, fn: () => open({ collection: f.id }, anchor) })));
    },
  }, bigFolder({ id: 0, name: '' }, { label: `+${rest}`, count: 'All folders', size: stacked() ? 'spread' : '', grey: true, stacked: true })));
}

function folderRow(folders, known) {
  const more = folders.length > 5 ? folders.length - 4 : 0;
  return [folders.slice(0, more ? 4 : 5).map((f, i) => folderButton(f, i, known)), more ? moreFolders(folders, more) : null];
}

// Whoever is signed in first, then as the server counts them. The band at the foot tells who that is the same way.
function ordered(people) {
  const mine = String(M.ctx.me().user.name || '').toLowerCase();
  const me = (p) => mine === p.name.toLowerCase() || mine.startsWith(`${p.name.toLowerCase()} `);
  return [...people].sort((a, b) => me(b) - me(a));
}

const faceSize = (n) => (n <= 3 ? 'l-desk-big' : 'l-desk-mid');

function faceRow(people) {
  const all = ordered(people);
  const shown = all.length > 4 ? all.slice(0, 3) : all;
  const rest = all.length - shown.length;
  const size = faceSize(all.length);
  const names = all.map((p) => p.name);
  const made = shown.map((p) => {
    const said = shortName(p.name, names);
    return kept(`face-${p.id}`, [p.name, said, size], () => button(`l-desk-face ${size}`, `face-${p.id}`, {
      'aria-label': p.name, onclick: (e) => open({ person: p.id }, e.currentTarget.firstChild),
    }, face(p, 'xl', { fly: false }), h('span', null, said)));
  });
  if (!rest) return made;
  return [...made, kept('more-faces', [all.map((p) => p.id), rest], () => button(`l-desk-face ${size}`, 'more-faces', {
    'aria-label': `${rest} more people`, 'aria-haspopup': 'menu',
    onclick: (e) => {
      const anchor = e.currentTarget;
      openMenu(anchor, all.slice(3).map((p) => ({ label: p.name, fn: () => open({ person: p.id }, anchor) })));
    },
  }, others(rest), h('span', null, 'More')))];
}

// With few folders the largest piles stand beside them.
function piles(folders) {
  const room = [4, 3, 2][folders - 1];
  if (!room || stacked()) return [];
  return asDrawn('piles', (T.deskPiles?.piles || []).filter((p) => p.count > 1).sort((a, b) => b.count - a.count)).slice(0, room).map((p) => kept(`pile-${p.key}`, [p.name, p.count, p.papers], () => button('l-desk-pile', `pile-${p.key}`, {
    'aria-label': `${p.name}, pile of ${fmtN(p.count)}`, onclick: (e) => open({ pile: p.key }, e.currentTarget.firstChild),
  },
  h('span', { class: 'l-desk-heap', 'aria-hidden': 'true' },
    [2, 1, 0].map((i) => p.papers[i] && h('span', { class: `l-desk-heap-${i + 1}` }, picture(p.papers[i], fileFor(112)))),
    h('span', { class: 'l-desk-clip' })),
  h('span', { class: 'l-desk-cap' }, h('b', null, p.name), h('i', null, pageOf(p.count, 'paper', 'papers'))))));
}

/* ---------- coming up ---------- */

function comingRow(c, i, among) {
  const { document: doc } = c;
  const turn = [-2, 1.5, -1][i % 3];
  return kept(`coming-${doc.id}-${c.key}`, [c.date, c.title, c.name, doc.amount, turn, inDays(c.date), among.map((d) => d.id)], () => h('a', {
    class: 'l-desk-coming', href: `#/doc/${doc.id}`, 'data-key': `coming-${doc.id}-${c.key}`, 'data-id': doc.id, 'data-nav': true,
    'aria-label': [c.title, doc.amount && amountText(doc.amount), `${c.name} ${inDays(c.date)}`].filter(Boolean).join(', '),
    onclick: press(doc.id, among, (el) => el.firstChild),
  }, leaf(c.date, { turn }),
  h('span', { class: 'l-desk-said' }, h('b', null, c.title),
    h('i', null, doc.amount && [amountText(doc.amount), h('br')], `${c.name} ${inDays(c.date)}`))));
}

// all: how many dates lie ahead, of which only the first are sent.
function comingPart(coming, all) {
  const total = coming.length;
  const among = coming.map((c) => c.document);
  const rows = phone() || ui.all ? coming : coming.slice(0, 3);
  const toggle = !phone() && total > 3 && button('l-desk-link', 'all-coming', {
    'aria-expanded': String(ui.all), onclick: () => { ui.all = !ui.all; redrawDesk(); },
  }, ui.all ? 'Fewer' : all > total ? `Next ${fmtN(total)} of ${fmtN(all)}` : `All ${fmtN(total)}`);
  const list = kept('coming-list', [], () => {
    const el = h('div', { class: 'l-desk-soon-list' });
    // The dates fade out at the foot, or on a phone at the side, while more of them follow.
    const fade = () => {
      el.classList.toggle('l-desk-more-below', el.scrollHeight - el.clientHeight - el.scrollTop > 2);
      el.classList.toggle('l-desk-more-aside', el.scrollWidth - el.clientWidth - el.scrollLeft > 2);
    };
    el.addEventListener('scroll', fade, { passive: true });
    new ResizeObserver(fade).observe(el);
    new MutationObserver(fade).observe(el, { childList: true });
    return el;
  });
  list.classList.toggle('l-desk-all', ui.all);
  fill(list, rows.map((c, i) => comingRow(c, i, among)));
  return [lab('Coming up', toggle), list];
}

/* ---------- the tray ---------- */

function paperSlot(row, x, among, fresh, roomy, width) {
  const said = fresh && T.desk.folders.length > 1 ? `In ${row.collection.name}` : came(row.added_at);
  const i = Math.round(x);
  const file = fileFor(roomy ? 218 : phone() ? 116 : 152);
  const el = kept(`in-${row.id}`, [title(row), said, roomy, phone(), file], () => h('a', {
    class: ['l-card', 'l-desk-paper', roomy && 'l-desk-roomy'], href: `#/doc/${row.id}`, 'data-id': row.id, 'data-key': `in-${row.id}`, 'data-nav': true,
  },
  h('span', { class: 'l-desk-stand' }, sheet(row, file)),
  h('span', { class: 'l-desk-cap' }, h('b', null, title(row)), h('i', null, said))));
  el.onclick = press(row.id, among, (a) => a.firstChild.firstChild);
  el.style.setProperty('left', `${i}px`);
  el.style.setProperty('width', width ? `${width}px` : '');
  return el;
}

// The question the desk was left with, until this visit has read what is asked. In one column it stands above most of
// the desk, which would move as it came.
const held = () => (stacked() && awaited() ? T.deskHeld : null);

// How long the tray keeps a place for a question that is still being read.
const PATIENCE = 1500;

// Whether a question may still come, for a moment at most: drawn before it, the papers just in would move as it came.
function expecting() {
  const reading = can('edit') && !ui.late && !ui.asked && !asking() && !T.error && (!T.deskArrivals || awaited());
  if (reading && !ui.patience) {
    const mine = ui;
    ui.patience = setTimeout(() => {
      const still = ui === mine && M.ctx.me() && expecting();
      mine.late = true;
      if (still) redrawDesk();
    }, PATIENCE);
  }
  return reading;
}

// What is asked, or was as the desk was left: its papers, and how tall the note's place is.
export function questionLeft() {
  const front = asking() ?? held()?.front;
  return front && ui?.root === T.deskEl ? { front, height: getComputedStyle(ui.noteWrap).height } : null;
}

function askGroup(front) {
  const doc = front.paper;
  const behind = front.behind || [];
  const among = [doc, ...behind];
  const said = [doc.sender?.name, T.desk.folders.length > 1 && doc.collection?.name].filter(Boolean).join(' · ');
  const file = fileFor(stacked() ? 206 : 250);
  const hold = kept(`ask-${doc.id}`, [title(doc), doc.cause, behind.slice(0, 2).map((d) => d.id), file, front.page], () => h('div', { class: 'l-desk-hold' },
    behind.slice(0, 2).map((d, i) => h('span', { class: `l-desk-back l-desk-back-${i + 1}` }, sheet(d, 240))),
    h('a', { class: 'l-card l-desk-asked', href: `#/doc/${doc.id}`, 'data-id': doc.id, 'data-key': `ask-${doc.id}`, 'data-nav': true, 'aria-label': `Look at ${title(doc)}` },
      sheet(doc, file, front.page))));
  hold.lastChild.onclick = press(doc.id, among, (a) => a.firstChild, front.page);
  const cap = kept(`ask-cap-${doc.id}`, [title(doc), said], () => h('span', { class: 'l-desk-cap l-desk-ask-cap' }, h('b', null, title(doc)), h('i', null, said)));
  return [hold, cap];
}

// The paper tray's places, set as the person comes to the desk; an arrival takes the first.
function places() {
  const newest = T.desk.newest;
  const had = ui.places;
  const seen = had && newest.length > 0 && had.every((p) => newest.some((n) => n.id === p.id) || (newest.length === PLACES && p.added_at <= newest[PLACES - 1].added_at));
  if (!had || !seen || T.unchecked) ui.places = newest.slice(0, PLACES);
  else {
    ui.places = had.map((p) => newest.find((n) => n.id === p.id) || p);
    const first = newest[0];
    if (first && !had.some((p) => p.id === first.id) && had.every((p) => p.added_at <= first.added_at)) ui.places[0] = { ...first, fresh: true };
    else if (had[0]?.fresh && ui.places[0]) ui.places[0].fresh = true;
  }
  return ui.places;
}

// How many places the tray has, and where the i-th stands.
function room(mode, dates) {
  const w = stacked() ? Math.min(640, width() - (phone() ? 32 : 48)) : width() - 48;
  const full = !stacked() && width() >= 1288 ? Math.min(1240, w) - (dates ? 320 : 0) : w;
  const fit = (first, step, paper) => Math.max(1, Math.min(PLACES, Math.floor((full - first - paper) / step) + 1));
  // A phone has three, closer together where it is too narrow for them side by side.
  if (phone()) {
    const step = Math.min(114, (full - 130) / 2);
    return { n: 3, x: (i) => 14 + i * step, w: Math.min(108, step - 6) };
  }
  if (stacked()) return { n: fit(14, 114, 116), x: (i) => 14 + i * 114 };
  if (mode !== 'none') return { n: fit(464, 146, 152), x: (i) => 464 + i * 146 };
  const step = !dates && full >= 1240 ? 236 : 214;
  return { n: fit(32, step, 218), x: (i) => 32 + i * step };
}

function justIn(mode, dates) {
  const rows = places();
  const busy = slot();
  const coming = new Set(busy ? arriving() : []);
  const { n, x, w } = room(mode, dates);
  const roomy = !phone() && !stacked() && mode === 'none';
  const shown = rows.slice(0, n);
  const made = shown.map((row, i) => (coming.has(row.id) || (busy && i === 0) ? null : paperSlot(row, x(i), shown, row.fresh, roomy, w)));
  if (busy) {
    busy.classList.toggle('l-add-roomy', roomy);
    busy.style.setProperty('left', `${x(0)}px`);
    made[0] = busy;
  }
  return made;
}

function weekButton() {
  const n = T.desk.added_week;
  return n > 0 && button('l-desk-link', 'week', { onclick: (e) => open({ added: '7d' }, e.currentTarget) }, `${fmtN(n)} this week`);
}

function trayParts(dates) {
  const front = can('edit') ? asking() ?? held()?.front : null;
  if (front) ui.asked = true;
  const expected = !front && expecting();
  const mode = front || expected ? 'ask' : ui.asked ? 'done' : 'none';
  const hard = front && !['doubt', 'no_date', 'no_sender'].includes(front.paper.cause);
  const heading = mode === 'ask' ? (hard ? 'Needs a hand' : 'A quick question') : mode === 'done' ? 'Nothing to answer' : null;

  // Moving the box from under a large paper, or out of the layer that has it, is not the desk's to do.
  if (layer() === 'desk' && !S.paper) {
    const box = note(front?.paper ?? null, { at: 'desk', settled: mode === 'done' });
    put(ui.noteWrap);
    // The note has come, or none does: its place is as tall as what is in it.
    if (!front || !box.hidden) {
      ui.noteWrap.style.minHeight = '';
      T.deskHeld = null;
    }
  }
  if (T.deskHeld && stacked()) ui.noteWrap.style.minHeight = T.deskHeld.height;
  ui.noteWrap.classList.toggle('l-desk-done', mode === 'done');
  ui.noteWrap.hidden = mode === 'none';

  const ask = front ? askGroup(front) : expected ? kept('ask-ghost', [], () => h('span', { class: 'l-desk-ghost l-desk-ghost-asked' })) : [];
  const slots = justIn(mode, dates);
  const week = weekButton();
  // The one paper that just came may be the one asked about, and then there is none to head.
  const came = slots.some(Boolean);
  if (!stacked()) {
    fill(ui.groups.ask, ask);
    fill(ui.groups.in, slots);
    fill(ui.lowGroup);
    ui.main.classList.remove('l-desk-empty-tray');
    const labs = kept('labs', [heading, T.desk.added_week, came], () => h('div', { class: ['l-desk-labs', !heading && 'l-desk-one'] }, heading && lab(heading), came && lab('Just in', week)));
    return [labs, ui.main];
  }
  fill(ui.groups.ask, ask);
  fill(ui.groups.in);
  fill(ui.lowGroup, slots);
  const askLab = heading && kept('ask-lab', [heading], () => lab(heading));
  const inLab = came && kept('in-lab', [T.desk.added_week], () => lab('Just in', week));
  return [askLab, mode !== 'none' && ui.main, inLab, came && ui.low];
}

/* ---------- the states ---------- */

function headParts(total) {
  const all = total > 0 && kept('all', [total], () => button('btn l-desk-newest', 'all', { onclick: (e) => open({ sort: 'newest' }, e.currentTarget) },
    `All ${fmtN(total)} ${total === 1 ? 'paper' : 'papers'}, newest first`, icon('chevron-right', 's')));
  const stale = T.error && T.desk && kept('stale', [T.error], () => h('div', { class: 'l-desk-stale', role: 'alert' }, icon('warning', 's'),
    h('p', null, `${T.error} The desk below is from before.`), h('button', { type: 'button', class: 'btn small', onclick: () => T.retry?.() }, 'Try again')));
  return [kept('h1', [], () => h('h1', null, 'Library')), stale, all];
}

// A tray with words on it and nothing in it: what failed, what is closed, or nothing filed.
function saying(say) {
  const el = tray([], { say });
  el.classList.add('l-desk-tray');
  return el;
}

function waysIn() {
  const upload = can('upload');
  const way = (tag, attrs, name, heading, text, link) => h(tag, { class: 'l-desk-way', ...attrs }, icon(name),
    h('span', null, h('b', null, heading), h('i', null, text), link && h('em', null, link)));
  const email = can('manage_settings')
    ? way('a', { href: '#/settings/email', 'aria-label': 'Set up the email inbox' }, 'mail', 'Forward email', 'Send attachments to Archive’s own address, from an address listed under Who can send things in.', 'Set up the email inbox')
    : way('div', {}, 'mail', 'Forward email', 'Ask an admin which address to send attachments to.');
  return [lab('Other ways in'), h('div', { class: 'l-desk-ways' },
    upload && way('button', { type: 'button', onclick: openPicker, 'data-nav': true }, 'camera', 'Photograph paper', 'On a phone, Add opens the camera.'),
    email,
    way('a', { href: '#/settings/claude' }, 'plug', 'Ask Claude', 'Connect it, and it can file papers for you.', 'Connect Claude'))];
}

function emptyParts() {
  if (!can('upload')) return { left: [lab('Your archive is empty'), saying({ text: 'Nothing has been filed yet.' })], soon: [] };
  const touch = matchMedia('(pointer: coarse)').matches || phone();
  const el = kept('first', [touch], () => {
    const first = saying({ text: 'Archive reads each one, gives it a title and a date, and files it. Nobody has to sort anything by hand.' });
    first.classList.add('l-desk-first-tray');
    first.querySelector('.art-lip').before(button('l-desk-first', 'first', { onclick: openPicker }, icon('upload', 'l'),
      h('b', null, touch ? 'Add your first paper' : 'Drop PDFs or photos here'),
      h('i', null, touch ? 'A PDF, or a photo of a letter or receipt' : 'or choose files, or paste one')));
    return first;
  });
  return { left: [lab('Your archive is empty'), el], soon: waysIn() };
}

function noAccess() {
  // Somebody who may add files but not view them is in a group already, and is told what became of theirs. A
  // refusal to somebody who may view is not about that.
  const [heading, text] = !can('upload') || can('view') ? ['No documents to show yet', T.error]
    : T.news ? ['Your upload arrived', 'Your groups don’t let you view documents, so it isn’t listed here.']
      : ['You can add files here', 'Your groups don’t let you view documents, so none are listed here.'];
  return saying({ title: heading, text });
}

// What is not here yet: places for it, or nothing where it did not come.
function waiting() {
  if (T.error) {
    const failed = saying(null);
    failed.append(h('div', { class: 'l-desk-failed', role: 'alert' }, h('h2', null, 'The Library didn’t load'), h('p', null, T.error),
      h('button', { type: 'button', class: 'btn primary', onclick: () => T.retry?.() }, 'Try again')));
    return { left: [h('div', { class: 'l-desk-lab' }), failed], soon: [] };
  }
  const ghost = (name) => h('span', { class: `l-desk-ghost ${name}` });
  const el = saying(null);
  el.querySelector('.art-lip').before(ghost('l-desk-ghost-ask'), ...[0, 1, 2].map((i) => ghost(`l-desk-ghost-in l-desk-ghost-${i + 1}`)));
  return {
    left: [lab('Just in'), el],
    soon: [lab('Coming up'), h('div', { class: 'l-desk-soon-list' }, [0, 1, 2].map(() => h('div', { class: 'l-desk-coming' }, ghost('l-desk-ghost-leaf'))))],
  };
}

function render() {
  const d = T.desk;
  const nothing = d && d.total === 0 && !asking() && !slot() && !(T.deskArrivals?.processing_total || T.deskArrivals?.needs_look_total);
  let parts;
  let folders = [];
  let people = [];
  let known = false;
  if (T.noAccess) parts = { left: [noAccess()], soon: [] };
  else if (!d) {
    parts = waiting();
    folders = asLast('folders', M.ctx.me().collections || []);
    people = asLast('people', (T.facets?.person || []).map((p) => ({ id: Number(p.value), name: p.name })));
  } else {
    known = true;
    folders = asDrawn('folders', d.folders);
    people = asDrawn('people', d.people);
    keepOrder(d);
    // The desk may stand open past midnight.
    const coming = nothing ? [] : d.coming.filter((c) => c.date >= today());
    const soon = coming.length ? comingPart(coming, d.coming_total - (d.coming.length - coming.length)) : [];
    // Until the arrivals are there, nobody knows whether anything is asked.
    const left = nothing ? null : !T.deskArrivals && !slot() && expecting() ? waiting().left : trayParts(soon.length > 0);
    parts = nothing ? emptyParts() : { left, soon };
  }
  const failed = !d && Boolean(T.error);
  T.deskEl.classList.toggle('l-desk-wide', !parts.soon.length);
  fill(ui.head, headParts(d?.total || 0));
  fill(ui.left, parts.left);
  fill(ui.soon, parts.soon);
  ui.soon.hidden = !parts.soon.length;
  const row = kept('folders', [], () => h('div', { class: 'l-desk-folders' }));
  const faces = kept('faces', [], () => h('div', { class: 'l-desk-faces' }));
  fill(row, folderRow(folders, known), piles(known ? folders.length : 0));
  fill(faces, faceRow(people));
  faces.classList.toggle('l-desk-pair', people.length === 2);
  fill(ui.bottom, row, faces);
  ui.bottom.classList.toggle('l-desk-off', failed);
  ui.bottom.inert = failed;

  const needs = JSON.stringify([T.deskArrivals?.needs_look_total, T.deskArrivals?.needs_look.map((p) => [p.id, p.cause])]);
  // A list kept from before is not one to ask about: what it holds is fed once it has been read.
  if (T.deskAsked != null && needs !== ui.needs) {
    ui.needs = needs;
    if (can('edit') && T.deskArrivals) feed(T.deskHeld?.front.paper.id);
  }
}

// The tray's rows, which the document page steps through where the desk is what was left.
export const trayRows = () => (layer() === 'desk' ? ui?.places || [] : []);

// what: {folder}, {face}, 'all', 'tray' or {paper}: the element it is.
export function placeOf(what) {
  const el = T.deskEl;
  if (!el) return null;
  const by = (key) => el.querySelector(`[data-key="${key}"]`);
  if (what === 'all') return by('all');
  if (what === 'tray') return slot()?.isConnected ? slot() : el.querySelector('.l-desk-paper') ?? el.querySelector('.l-desk-tray');
  if (what.folder) return by(`folder-${what.folder}`) ?? by('more-folders');
  if (what.face) return by(`face-${what.face}`) ?? by('more-faces');
  return el.querySelector(`[data-id="${what.paper}"]`);
}
