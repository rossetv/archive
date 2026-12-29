// A paper grown: a dialog of the page's own, which the address opens and closes.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, pageSrc, pageWidth, showFirstPage, thumb } from '../common.js';
import { navigate } from '../router.js';
import { menuOpen } from '../menu.js';
import { st, days, asked, may } from './state.js';
import { stepBack, turnTo, where } from './place.js';
import { putBack, remove, onItsWay } from './actions.js';
import { question, goes } from './ask.js';
import { folderCard } from './folders.js';
import { folders, folderOf } from './filed.js';
import { placeOf, inSight } from './tray.js';
import { growFrom, shrinkTo, zoomOf } from './motion.js';

const SWEEP = 70;
const phone = () => matchMedia('(width < 700px)').matches;
const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

// The dialog on show: its parts, the paper in it and the papers it turns through.
let view = null;
// A paper answered for from here, whose closing is on its way.
let leaving = null;

// The order of the tray, Claude's last, or of the day the paper was opened from. Fixed on opening, so that a paper
// whose answer changes keeps its number.
function through(id) {
  const day = where().day;
  const inOrder = () => [...days().flatMap((d) => d.papers), ...asked()];
  const list = day === 'claude' ? asked() : day ? days().find((d) => d.day === day)?.papers || [] : inOrder();
  const ids = (list.some((d) => d.id === id) ? list : inOrder()).map((d) => d.id);
  return ids.includes(id) ? ids : [id];
}

const present = () => view.ids.filter((id) => st.rows.some((d) => d.id === id));

function turn(by) {
  if (!view) return;
  const ids = present();
  const to = ids[ids.indexOf(view.id) + by];
  if (to === undefined) return;
  view.way = by;
  turnTo(to);
}

// Tab goes round inside the dialog, as in a sheet; with Option too, which is how Safari reaches every button.
function wrap(e) {
  const stops = [...view.layer.querySelectorAll('button, a[href], [tabindex="0"]')]
    .filter((el) => !el.disabled && el.tabIndex >= 0 && el.checkVisibility({ visibilityProperty: true }));
  const [first, last] = [stops[0], stops.at(-1)];
  const at = document.activeElement;
  if (e.shiftKey ? at !== first && at !== view.layer : at !== last) return;
  e.preventDefault();
  (e.shiftKey ? last : first)?.focus();
}

// Heard before the page's own keys, which close a sheet or a menu: while one is open over the paper, its Escape is its.
function keys(e) {
  // A held Enter that opened the paper must not press what has the focus now.
  if (e.key === 'Enter' && e.repeat) return e.preventDefault();
  // A sheet or a menu over it has its own keys.
  if (e.defaultPrevented || document.querySelector('.overlay') || menuOpen()) return;
  if (e.key === 'Tab' && !(e.ctrlKey || e.metaKey)) return wrap(e);
  // With a modifier a key is the browser's: Alt or Cmd with Left goes Back.
  if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  if (e.key === 'Escape') stepBack();
  else if (e.key === 'ArrowLeft') turn(-1);
  else if (e.key === 'ArrowRight') turn(1);
  else return;
  e.preventDefault();
}

function arrow(by, name, label) {
  return h('button', {
    type: 'button', class: `icon-btn glass td-arrow td-${name}`, 'aria-label': label, 'data-key': `view-${name}`,
    // Focused by hand, since not every browser focuses a clicked button: pressing again then steps on.
    onclick: (e) => { e.currentTarget.focus({ preventScroll: true }); turn(by); },
  }, icon(`chevron-${name === 'prev' ? 'left' : 'right'}`));
}

// The first page over the small picture the tray already holds.
function fullPaper(d, way) {
  const box = h('div', { class: ['td-full', way && 'td-turned'], style: way ? { '--td-way': way } : null },
    showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 240));
  const page = h('img', { class: 'td-pageimg', alt: `First page of ${d.title}`, decoding: 'async' });
  page.onload = () => {
    box.style.aspectRatio = `${page.naturalWidth} / ${page.naturalHeight}`;
    page.classList.add('td-in');
  };
  page.onerror = () => page.remove();
  box.append(page);
  // Asked for once it stands, as wide as it is shown.
  queueMicrotask(() => { page.src = pageSrc(d.id, 1, pageWidth(box.clientWidth * zoomOf(box))); });
  return box;
}

// The folder comes after the rest: its count and first pages are read from the server.
function fillFolder(d) {
  const { home } = view;
  const c = d.collection;
  if (home.dataset.of !== String(c?.id ?? c?.name ?? '')) {
    home.dataset.of = String(c?.id ?? c?.name ?? '');
    clear(home);
  }
  if (!c) return;
  const read = c.id == null ? folderOf(st.ctx, c) : folders(st.ctx, [c.id]).then((all) => all.find((f) => f.id === c.id) || folderOf(st.ctx, c));
  read.then((f) => {
    if (view?.home === home && home.dataset.of === String(c.id ?? c.name) && f) home.replaceChildren(folderCard(f));
  });
}

function words(d, ids) {
  const busy = onItsWay(d.id) ? 'true' : null;
  const asks = d.by_claude && !d.agreed_at;
  const back = may('restore') && !asks;
  const known = [d.sender?.name, d.type?.name, d.date && fmtDate(d.date)].filter(Boolean).join(' · ');
  return [
    h('div', { class: 'td-top' },
      h('span', null, ids.length > 1 ? `${ids.indexOf(d.id) + 1} of ${ids.length}` : ''),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', 'data-key': 'view-close', onclick: stepBack }, icon('close'))),
    h('h2', { title: d.title }, d.title),
    h('p', { class: 'td-known' }, known || 'No sender, type or date'),
    asks ? h('div', { class: 'td-answer' }, question([d], { size: 'large', by: true }))
      : d.goes_at && h('div', { class: 'td-view-goes' }, goes(d)),
    view.home,
    h('div', { class: 'td-do' },
      back && h('button', {
        type: 'button', class: 'btn primary large', 'aria-busy': busy, 'aria-disabled': busy, 'data-key': 'view-put', 'data-role': 'first',
        onclick: () => putBack([d.id]),
      }, busy && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Put it back'),
      may('view') && h('button', {
        type: 'button', class: ['btn large', !back && !asks && 'primary'], 'data-key': 'view-open', onclick: () => navigate(`#/doc/${d.id}`),
      }, 'Open')),
    may('empty') && h('div', { class: 'td-rare' },
      h('button', { type: 'button', class: 'btn ghost td-quiet', 'data-key': 'view-delete', onclick: () => remove(d.id) }, 'Delete for good…')),
  ];
}

function build() {
  const layer = h('div', { class: 'td-view', role: 'dialog', 'aria-modal': 'true', tabindex: '-1' });
  const prev = arrow(-1, 'prev', 'Previous paper');
  const next = arrow(1, 'next', 'Next paper');
  const full = h('div');
  const side = h('div', { class: 'td-side' });
  const mid = h('div', { class: 'td-mid' }, prev, full, next, side);
  const said = h('p', { class: 'vh', role: 'status' });
  layer.append(mid, said);
  // A press on the ground, but not the second of the double press that opened it.
  layer.addEventListener('click', (e) => { if ((e.target === layer || e.target === mid) && e.detail < 2 && !phone()) stepBack(); });
  let from = null;
  layer.addEventListener('touchstart', (e) => { from = e.touches.length === 1 ? e.touches[0] : null; }, { passive: true });
  layer.addEventListener('touchend', (e) => {
    if (!from || !phone()) return;
    const x = e.changedTouches[0].clientX - from.clientX;
    const y = e.changedTouches[0].clientY - from.clientY;
    if (Math.abs(x) > SWEEP && Math.abs(x) > Math.abs(y)) turn(x < 0 ? 1 : -1);
  }, { passive: true });
  return { layer, prev, next, full, side, said, home: h('div', { class: 'td-home' }), id: null, ids: [], way: 0, answering: false };
}

export function showPaper(id, { from, still: atOnce = false } = {}) {
  const d = st?.rows.find((r) => r.id === id);
  if (!d || id === leaving) return;
  const opening = !view;
  if (opening) {
    view = build();
    view.ids = through(id);
    document.body.append(view.layer);
    document.getElementById('app').inert = true;
    addEventListener('keydown', keys, true);
  }
  const asks = d.by_claude && !d.agreed_at;
  const turned = view.id !== id;
  // "Yes, let go" closes the view, and the paper steps into the tray.
  if (!turned && view.answering && !asks) return letGo(id);
  view.answering = asks && onItsWay(id) ? true : !turned && view.answering && asks;
  if (!view.ids.includes(id)) view.ids = through(id);
  const ids = present();
  const { layer, side } = view;
  const at = document.activeElement;
  const key = layer.contains(at) && at.dataset.key;
  view.id = id;
  layer.setAttribute('aria-label', d.title);
  layer.classList.toggle('td-view-asks', Boolean(asks));
  if (turned) {
    const full = fullPaper(d, opening ? 0 : view.way);
    view.full.replaceWith(full);
    view.full = full;
    view.way = 0;
    if (!opening) view.said.textContent = `${ids.indexOf(id) + 1} of ${ids.length}, ${d.title}`;
    layer.scrollTop = 0;
  }
  fillFolder(d);
  side.replaceChildren(...words(d, ids).filter(Boolean));
  view.prev.setAttribute('aria-disabled', String(ids.indexOf(id) <= 0));
  view.next.setAttribute('aria-disabled', String(ids.indexOf(id) >= ids.length - 1));
  const first = () => layer.querySelector('[data-role="first"], .td-answer [data-answer="No, put back"], [data-key="view-open"]') || layer;
  // Turning leaves the focus on what had it, so that a second press never answers for the next paper unawares.
  if (opening) first().focus({ preventScroll: true });
  else if (key) (layer.querySelector(`[data-key="${CSS.escape(key)}"]`)
    // Where "Ask again" was, the question: a second Enter there does nothing.
    || (key === 'large-again' && layer.querySelector('.td-note')) || first()).focus({ preventScroll: true });
  else if (turned) first().focus({ preventScroll: true });
  if (opening && !atOnce) {
    layer.classList.add('td-opening');
    growFrom(view.full, pictureOf(from));
  }
}

const pictureOf = (el) => el?.querySelector('.thumb') || el;

// The place a paper goes back to, unless it is hidden.
function placeShown(id) {
  const el = placeOf(id);
  // Swept to first, or the paper would shrink towards where its place is, beyond the screen's edge.
  if (el?.closest('.td-sweeps .td-tray') && !inSight(el)) el.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'instant' });
  return el?.checkVisibility({ visibilityProperty: true }) && pictureOf(el).getBoundingClientRect().width ? pictureOf(el) : null;
}

const fade = (el, duration) => (still() ? Promise.resolve()
  : el.animate([{ opacity: 1 }, { opacity: 0 }], { duration, fill: 'forwards' }).finished.then(() => {}, () => {}));

// how: 'at once', 'fade' or else back to its place.
function close(how) {
  if (!view) return;
  const { layer, full, id } = view;
  view = null;
  removeEventListener('keydown', keys, true);
  document.getElementById('app').inert = false;
  if (how === 'at once') layer.remove();
  else {
    layer.inert = true;
    layer.removeAttribute('role');
    const to = how !== 'fade' && placeShown(id);
    if (to) {
      layer.classList.add('td-closing');
      // Still sliding in from a turn, it would be measured aside of where it stands.
      full.classList.remove('td-turned');
      shrinkTo(full, to).then(() => layer.remove());
    } else fade(layer, how === 'fade' ? 220 : 260).then(() => layer.remove());
  }
  placeOf(id)?.querySelector('[data-role="name"]')?.focus({ preventScroll: true });
}

async function letGo(id) {
  leaving = id;
  close('fade');
  await stepBack();
  placeOf(id)?.querySelector('[data-role="name"]')?.focus({ preventScroll: true });
}

export function hidePaper({ still: atOnce = false } = {}) {
  leaving = null;
  close(atOnce ? 'at once' : null);
}
