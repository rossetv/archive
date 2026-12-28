// A day laid out, or Claude's papers: the papers of the address, in the tray's place.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate } from '../common.js';
import { st, kept, may, asked, days, toggle } from './state.js';
import { where, stepBack, grow } from './place.js';
import { onItsWay } from './actions.js';
import { paper, toggleAll } from './paper.js';
import { question } from './ask.js';
import * as words from './words.js';

// The day on show, kept from one drawing to the next so that a paper keeps its place, focus and picture.
let view = null;
// The visit whose tray has been on screen: a day laid out from there fades in, one opened by its address does not.
let trayOf = null;
let going = null;

// What a pointer opened takes the focus without the keyboard's ring.
let pointed = false;
addEventListener('pointerdown', () => { pointed = true; }, true);
addEventListener('keydown', () => { pointed = false; }, true);

const away = () => { going ||= stepBack().finally(() => { going = null; }); };

function heading(day, papers) {
  if (day === 'claude') return 'Can these go?';
  if (papers.some((d) => d.agreed_at)) return `Goes on ${words.longDay(day)}`;
  const moved = words.dayOf(papers[0].moved_at);
  return `Thrown away ${moved === words.dayOf(new Date().toISOString()) ? 'today' : words.longDay(moved)}`;
}

const button = (props, name, label) => h('button', { type: 'button', ...props, 'aria-label': label }, icon(name, 's'), h('span', null, label));

function build(day) {
  const title = h('h1', { class: 'title-1' });
  const count = h('span', { class: 'td-count' });
  const all = may('restore') && button({ class: 'btn ghost td-all', 'data-key': 'day-all' }, 'check', 'Select all');
  if (all) all.onclick = () => toggleAll(view.ids);
  const grid = h('div', { class: 'td-grid' });
  const note = h('div', { class: 'td-daynote' });
  const root = h('div', { class: ['td-laid', trayOf === st && 'td-fresh'], 'data-day': day },
    h('div', { class: 'td-dayhead' }, title, count, all, button({ class: 'btn td-away', 'data-key': 'day-away', onclick: away }, 'close', 'Put away')),
    note, grid);
  grid.addEventListener('focusin', (e) => {
    const p = e.target.closest('.td-p');
    if (p) rove(p);
  });
  grid.addEventListener('keydown', keys);
  return { st, day, root, title, count, grid, note, cells: new Map(), ids: [], fresh: trayOf === st };
}

// One Tab stop for all the papers: the current paper, its tick and its Put back.
function rove(on) {
  const papers = [...view.grid.querySelectorAll('.td-p')];
  if (on) view.current = on.dataset.id;
  const stop = papers.find((p) => p.dataset.id === view.current) || papers[0];
  for (const p of papers) p.querySelectorAll('button').forEach((b) => { b.tabIndex = p === stop ? 0 : -1; });
}

function keys(e) {
  const p = e.target.closest('.td-p');
  if (!p || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
  if (e.key === 'x' && may('restore')) toggle(Number(p.dataset.id));
  else if (step) {
    const papers = [...view.grid.querySelectorAll('.td-p')];
    papers[(papers.indexOf(p) + step + papers.length) % papers.length].querySelector('.td-face').focus();
  } else return;
  e.preventDefault();
}

function cell(d) {
  let c = view.cells.get(d.id);
  if (!c) {
    const sheet = h('div');
    const name = h('button', { type: 'button', tabindex: '-1', title: d.title }, d.title);
    name.onclick = () => (kept.picking && may('restore') ? toggle(d.id) : grow(d.id, c.sheet.querySelector('.td-face')));
    name.onpointerenter = () => c.sheet.classList.add('td-hot');
    name.onpointerleave = () => c.sheet.classList.remove('td-hot');
    // A date that moves to a second line moves whole.
    const known = [d.sender?.name, d.date && fmtDate(d.date).replaceAll(' ', '\u00a0')].filter(Boolean).join(' · ') || 'No date';
    view.cells.set(d.id, c = { sheet, el: h('div', { class: 'td-cell' }, sheet, h('div', { class: 'td-cap' }, name, h('i', null, known))) });
  }
  const hot = c.sheet.classList.contains('td-hot');
  paper(d, { el: c.sheet, width: 160 });
  c.sheet.classList.toggle('td-hot', hot);
  // Its flight home must not be cut off at the edge of a cell that is only drawn when near.
  if (onItsWay(d.id)) c.el.classList.add('td-flies');
  return c.el;
}

// Moves only what is out of place, since moving an element takes the focus off it.
function fill(papers) {
  const wanted = papers.map(cell);
  const keep = new Set(wanted);
  [...view.grid.children].filter((el) => !keep.has(el)).forEach((el) => el.remove());
  wanted.forEach((el, i) => { if (view.grid.children[i] !== el) view.grid.insertBefore(el, view.grid.children[i] ?? null); });
}

// Put away: the focus goes back to what was pressed, unless somebody has taken it elsewhere meanwhile.
function back({ day, ids, st: mine }) {
  queueMicrotask(() => {
    const at = document.activeElement;
    // A step back leaves the focus on the page itself.
    if (st !== mine || where().day || (at !== document.body && at.id !== 'page' && !at.closest('.td-tray, .td-ask, .td-laid'))) return;
    const of = (id) => document.querySelector(`.td-page .td-p[data-id="${id}"] .td-face`);
    const target = day === 'claude'
      ? document.querySelector('.td-ask .td-whiches li > button.td-which') || document.querySelector('.td-ask .td-face')
      : document.querySelector(`.td-tray .td-p[data-pile="${day}"]:not([aria-hidden]) .td-face`) || ids.map(of).find(Boolean);
    target?.focus({ preventScroll: true });
  });
}

export function drawDay() {
  const { day, paper: grown } = where();
  if (view && (view.st !== st || view.day !== day)) {
    if (!day && view.st === st) back(view);
    view = null;
  }
  if (!day) {
    trayOf = st;
    return null;
  }
  const found = day === 'claude' ? { papers: asked(), left: null } : days().find((d) => d.day === day);
  // A search may leave nothing of it, and the tray stands in its place.
  if (!found?.papers.length) return null;
  const { papers, left } = found;
  const opened = !view;
  if (opened) view = build(day);
  view.ids = papers.map((d) => d.id);
  view.title.textContent = heading(day, papers);
  view.count.textContent = left === null ? words.papers(papers.length) : words.pileName(papers.length, left);
  view.root.classList.toggle('td-many', papers.length > 60);
  view.note.replaceChildren(...(day === 'claude' ? [question(papers, { by: true })] : []));
  fill(papers);
  rove(view.grid.contains(document.activeElement) && document.activeElement.closest('.td-p'));
  if (opened) {
    const mine = view;
    queueMicrotask(() => {
      if (view !== mine || where().paper) return;
      if (mine.fresh) scrollTo(0, 0);
      mine.grid.querySelector('.td-face')?.focus({ preventScroll: true, ...(pointed && { focusVisible: false }) });
    });
  }
  return view.root;
}

// Ahead of the listeners that close a menu or a sheet, which would otherwise be gone by the time this looks for one.
// A key in the search, and a picking, have their own turn first.
addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || e.defaultPrevented || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return;
  if (!view?.root.isConnected || where().paper || document.querySelector('.overlay, .menu')) return;
  if (e.target.type === 'search' || (kept.picking && may('restore'))) return;
  e.preventDefault();
  away();
}, true);
