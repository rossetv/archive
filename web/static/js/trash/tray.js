// The long tray: each paper at the day it goes, the most days left on the left, and what stands in it while there
// are none to show.
import { h, clear } from '../dom.js';
import { st, kept, may, load, redraw, days, unlisted, searching, goingDay } from './state.js';
import { layOut } from './place.js';
import { paper, toggleAll } from './paper.js';
import { focusSearch } from './foot.js';
import { tray, leaf } from './things.js';
import * as words from './words.js';

const DAYS = 30;
// A paper is as tall as it is wide times this.
const RATIO = 297 / 210;
const SECTIONS = [
  { name: 'A month left', short: 'A month', from: 30, to: 22 },
  { name: '3 weeks', short: '3 weeks', from: 21, to: 15 },
  { name: '2 weeks', short: '2 weeks', from: 14, to: 8 },
  { name: 'Last week', short: 'Last week', from: 7, to: 0 },
];
const TILT = [-1.4, 1.1, -0.8, 1.3, -1.1, 0.7, -0.9, 1.2];
const TURN = [-1.6, 1.2, -1];
// Stands in for the papers while there are none to measure: the cards keep the places they are drawn at.
const SAMPLE = new Map([[30, 3], [24, 1], [22, 1], [16, 1], [10, 1], [5, 1], [2, 1]]);
const GHOSTS = [[24, 200], [262, 186], [500, 170], [738, 140], [976, 112]];
const GHOSTS_PHONE = [[18, 112], [142, 108], [266, 104]];

const phone = () => matchMedia('(width < 700px)').matches;
// An engine may make up a mouse's pointing on a screen that has none.
const points = (e) => e.pointerType !== 'touch' && matchMedia('(hover: hover)').matches;
const widthAt = (n, size) => (90 + 124 * (n / DAYS)) * size;

// Under this a day has no room for a title, only for a count.
const TITLE = 66;
// Under this it has none for a whole Put back, which a finger always sees.
const BUTTON = 88;

// Where the days stand in `room` pixels, given how many papers each holds: beside one another while there is room,
// closed up into piles when there is not, and each day the same room when there are too many days even for that.
// sweeps: the tray is as long as its papers need.
export function measure(counts, room, size, sweeps, close = false) {
  const wideOf = (n) => widthAt(n, size);
  const sunk = 34 * size;
  const cardTop = (s) => wideOf(s.from) * RATIO - sunk + 12;
  const list = [...counts.keys()];
  const total = [...counts.values()].reduce((a, c) => a + c, 0);
  // The last paper before the next card stands clear of that card's tab, which would hide it.
  const hides = (n) => {
    const i = SECTIONS.findIndex((s) => n <= s.from && n >= s.to);
    const next = SECTIONS[i + 1];
    return next && !list.some((o) => o < n && o >= SECTIONS[i].to) && wideOf(n) * RATIO > cardTop(next) + sunk;
  };
  const lastSlot = (n) => (hides(n) ? wideOf(n) + 6 : close ? 102 : Math.max(118, wideOf(n) * 0.78));
  const tabs = [112, 86, 86, 94];
  const sumUp = (f, g) => SECTIONS.reduce((a, s, i) => {
    const mine = list.filter((n) => n <= s.from && n >= s.to);
    return a + Math.max(tabs[i], mine.reduce((sum, n) => sum + f(n), 0) + g * (s.from - s.to + 1 - mine.length));
  }, 0);

  // Over 24 papers, a day of a swept tray is a pile too. Larger papers than a phone's show more of themselves.
  if (sweeps) {
    const piles = total > 24;
    const each = piles ? 5 : 112;
    const last = (n) => (size < 1 ? 118 : Math.max(118, wideOf(n) * 0.78));
    const wide = (n) => last(n) + (piles ? 5 * (Math.min(counts.get(n), 5) - 1) - 2 : 112 * (counts.get(n) - 1));
    return { most: piles ? 5 : Infinity, k: 1, g: Math.max(0, Math.min(4, (room - sumUp(wide, 0)) / 26)), tabs, stepOf: () => each, wide };
  }

  const base = sumUp(lastSlot, 0);
  const more = total - counts.size;
  let step = more ? (room - base) / more : 0;
  let most = Infinity;
  if (step < 98 && more && !close) {
    const tight = measure(counts, room, size, false, true);
    if (tight.most === Infinity) return tight;
  }
  if (more && step < 98) {
    most = 5;
    const less = list.reduce((a, n) => a + Math.min(counts.get(n), most) - 1, 0);
    step = Math.max(9, Math.min(46, (room - base) / less));
  }
  const stepOf = (n) => Math.min(step, wideOf(n) + 12);
  const wide = (n) => lastSlot(n) + (Math.min(counts.get(n), most) - 1) * stepOf(n);
  if (sumUp(wide, 0) > room) {
    const each = (room - wideOf(Math.min(...list)) - 4 * 5 - 6) / Math.max(1, list.length - 1);
    return { most: 5, k: 0.5, g: 0, tabs, stepOf: () => Math.min(5, each * 0.5), wide: () => each };
  }
  let lo = 0;
  let hi = room;
  let g = 0;
  for (let i = 0; i < 40; i++) {
    g = (lo + hi) / 2;
    if (sumUp(wide, g) > room) hi = g;
    else lo = g;
  }
  return { most, k: 1, g: lo, tabs, stepOf, wide };
}

/* ---------- the parts, built once a visit ---------- */

let view = null;
// The paper the one Tab stop of the papers is on.
let current = null;

function build() {
  const behind = h('div', { class: 'td-behind', 'aria-hidden': 'true' });
  const cards = SECTIONS.map((s, i) => h('div', { class: ['td-card', i === 3 && 'soon'] }));
  const tabs = SECTIONS.map((s, i) => h('b', { class: ['td-tab', i === 3 && 'soon'] }, s.name));
  behind.append(...cards, ...tabs);
  const rest = h('div', { class: 'td-rest', 'aria-hidden': 'true' }, h('i'), h('i'), h('i'));
  const restCap = h('p', { class: 'td-restcap' });
  const tip = h('div', { class: 'td-tip', 'aria-hidden': 'true' });
  const papers = h('div', { class: 'td-papers' }, rest);
  const front = h('div', { class: 'td-onfront' }, restCap, tip);
  const tr = tray(papers, { size: 'long', behind, front });
  tr.classList.add('td-tray');
  tr.setAttribute('role', 'group');
  tr.setAttribute('aria-label', 'Papers by the day they go');
  const starts = [0, 0, 0, 0];
  const run = h('div', { class: 'td-run' }, tr);
  const weeks = h('div', { class: 'td-weeks', role: 'group', 'aria-label': 'Days left' }, SECTIONS.map((s, i) => h('button', {
    type: 'button', class: i === 3 && 'soon', 'aria-pressed': 'false',
    onclick: () => run.scrollTo({ left: starts[i], behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' }),
  }, s.short)));
  const searched = h('p', { class: 'td-searched hint' });
  const el = h('div', { class: 'td-desk' }, weeks, run, searched);
  const mine = { st, el, tray: tr, run, weeks, starts, cards, tabs, rest, restCap, tip, papers, front, searched, shown: new Map(), days: new Map(), say: null, ghosts: [], settled: false, sweeps: false, width: 0 };

  run.addEventListener('scroll', () => lightWeek(mine), { passive: true });
  tr.addEventListener('pointerover', (e) => point(mine, e.target.closest('.td-p'), points(e)));
  tr.addEventListener('pointerout', (e) => {
    const p = e.target.closest('.td-p');
    if (p && !p.contains(e.relatedTarget)) point(mine, p, false);
  });
  tr.addEventListener('focusin', (e) => e.target.matches(':focus-visible') && point(mine, e.target.closest('.td-p'), true));
  tr.addEventListener('focusout', (e) => {
    const p = e.target.closest('.td-p');
    if (p && !p.contains(e.relatedTarget)) point(mine, p, false);
  });
  mine.observer = new ResizeObserver(([entry]) => {
    // Not while a laid-out day has its place: drawing the tray then would take its pictures back.
    if (el.isConnected && view === mine && st && st === mine.st && Math.abs(entry.contentRect.width - mine.width) > 0.5) layout();
  });
  mine.observer.observe(el);
  return mine;
}

export const placeOf = (id) => document.querySelector(`.td-p[data-id="${Number(id)}"]`);

// Whether a paper of the tray is in the part of it that is swept to, all of it or, with `partly`, any of it.
export function inSight(el, partly) {
  if (!view?.papers.contains(el)) return false;
  const run = view.run.getBoundingClientRect();
  const { left, right } = el.getBoundingClientRect();
  return partly ? right > run.left && left < run.right : left >= run.left && right <= run.right;
}

// Where the focus can go instead of `el` without moving a swept tray: the last paper in sight, if `el` is not.
export const unmoved = (el) => (view?.sweeps && view.papers.contains(el) && !inSight(el)
  ? stops().filter((p) => inSight(p)).pop() : el);

/* ---------- pointing ---------- */

// Turns a title amber as its paper is pointed at, and, where the days are too close for titles, names it.
function point(v, p, on) {
  if (!p) return;
  const id = Number(p.dataset.id);
  v.front.querySelectorAll(`[data-for="${id}"]`).forEach((b) => b.classList.toggle('td-hot', on));
  const d = on ? v.st.rows.find((r) => r.id === id) : null;
  const day = d && [...v.days.values()].find((el) => el.dataset.day === goingDay(d.goes_at));
  const crowded = day?.classList.contains('count');
  v.tip.classList.toggle('shown', Boolean(crowded));
  if (!crowded) return;
  const n = p.dataset.pile ? days().find((x) => x.day === p.dataset.pile)?.papers.length : 1;
  const left = words.daysTo(d.goes_at);
  clear(v.tip).append(n > 1 ? words.papers(n) : d.title, h('span', null,
    `${d.by_claude ? words.under(d) : `Thrown away ${words.shortDay(d.moved_at)}`}, ${words.daysLeft(left)}`));
}

/* ---------- where everything stands ---------- */

// The listed days, by the days left; two that end up with the same number share a place.
function byLeft() {
  const by = new Map();
  for (const { day, left, papers } of days()) {
    const n = Math.min(DAYS, left);
    if (by.has(n)) by.get(n).papers.push(...papers);
    else by.set(n, { day, papers: [...papers] });
  }
  return by;
}

const byName = (d) => (d.by_claude ? 'Claude' : d.moved_by_id ? d.moved_by : 'A removed user');
const movedOn = (d) => (words.dayOf(d.moved_at) === words.dayOf(new Date().toISOString()) ? 'today' : words.shortDay(d.moved_at));

function pileLine(list) {
  const lines = new Set(list.map((d) => words.under(d)));
  if (lines.size === 1) return words.under(list[0]);
  return list.some((d) => d.agreed_at) ? 'for different reasons' : movedOn(list[0]);
}

// Where a file's name may break: after an underscore and before its ending, which is no decimal.
const wraps = (name) => name.split(/(?<=_)|(?=\.[A-Za-z]\w*$)/).flatMap((part, i) => (i ? [h('wbr'), part] : [part]));

const title = (d, small) => h('button', {
  type: 'button', tabindex: '-1', 'data-for': d.id, title: d.title,
  onclick: (e) => (may('restore') && (kept.picking || e.metaKey || e.ctrlKey) ? toggleAll([d.id]) : placeOf(d.id)?.querySelector('.td-face').click()),
  onpointerenter: (e) => points(e) && placeOf(d.id)?.classList.add('td-hot'),
  onpointerleave: () => placeOf(d.id)?.classList.remove('td-hot'),
}, small ?? wraps(d.title));

const appear = (el) => {
  if (!matchMedia('(prefers-reduced-motion: reduce)').matches) el.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 300, easing: 'ease-out' });
};

// The leaf of a day, its days left and, under them, the titles. Given another place, they come up there while the
// papers slide: sliding too, a title that breaks its lines anew would lie over the next. to: the room there is for
// the titles, which days closed up far run out of at the right end.
function drawDay(v, n, { day, papers }, x, step, vis, wide, withLeaf, comesUp, to) {
  let el = v.days.get(n);
  if (!el) v.days.set(n, el = h('div', { class: 'td-day' }));
  const dense = wide < TITLE;
  const slim = !dense && wide < 100;
  el.className = ['td-day', n <= 7 && 'soon', dense && 'count', slim && 'slim'].filter(Boolean).join(' ');
  el.dataset.day = day;
  const now = { x: String(Math.round(x)), widths: `${Math.round(wide)} ${vis > 1 && Math.round(step)}` };
  const moved = el.dataset.x !== now.x;
  const reset = el.dataset.widths !== now.widths;
  Object.assign(el.dataset, now);
  el.style.left = `${x}px`;
  const each = vis === papers.length && (vis === 1 ? !dense : step >= 98);
  const last = Math.min(wide, to) - (vis - 1) * step;
  const more = papers.length > 1;
  const leafEl = withLeaf && h('span', { class: 'td-leaf', 'aria-hidden': 'true', onclick: more ? () => layOut(day) : null },
    leaf(day, { tone: n <= 7 ? 'soon' : 'quiet', size: 'small', turn: TURN[n % 3] }));
  const when = h('div', { class: 'td-when' }, leafEl, !dense && !slim && h('span', null, n > 1 && wide < 114 ? `${n} days` : words.inDays(n)));
  let caps;
  if (dense) caps = more ? String(papers.length) : '';
  else if (each) {
    caps = papers.map((d, i) => h('div', { class: 'td-cap', style: { width: `${i < vis - 1 ? step : last}px` } },
      title(d), h('i', null, slim ? byName(d) : words.under(d))));
  } else {
    caps = h('div', { class: 'td-cap', style: { width: `${Math.min(wide, to)}px` } },
      h('button', { type: 'button', tabindex: '-1', onclick: () => layOut(day) }, words.papers(papers.length)),
      !slim && h('i', null, pileLine(papers)));
  }
  const under = h('div', { class: 'td-caps', 'aria-hidden': 'true' }, caps);
  clear(el).append(when, under);
  if (v.settled && comesUp && (moved || reset)) appear(moved ? el : under);
  return el;
}

// Keeps `wanted` as the parent's children after `keep`, in order, moving no more than it must.
function order(parent, keep, wanted) {
  const focused = document.activeElement;
  let at = keep;
  for (const el of wanted) {
    if (at ? at.nextSibling !== el : parent.firstChild !== el) parent.insertBefore(el, at ? at.nextSibling : parent.firstChild);
    at = el;
  }
  if (focused?.isConnected && focused !== document.activeElement && parent.contains(focused)) focused.focus({ preventScroll: true });
}

// A paper that a search hides, or that has left, fades where it stands and is no paper any more.
function fade(el) {
  el.classList.replace('td-p', 'td-gone');
  delete el.dataset.id;
  el.inert = true;
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) el.remove();
  else el.animate([{ opacity: 0 }], { duration: 300, easing: 'ease-out', fill: 'forwards' }).finished.then(() => el.remove(), () => el.remove());
}

function drawSay(v) {
  const phase = st.phase;
  const signature = [phase, st.error, kept.query, kept.folder, unlisted()].join('|');
  if (v.say?.dataset.signature === signature) return;
  v.say?.remove();
  v.say = null;
  let parts;
  if (phase === 'loading') parts = [h('p', { class: 'vh', role: 'status' }, 'Loading the Trash…')];
  else if (phase === 'failed') {
    parts = [h('h2', null, 'The Trash can’t be shown'), h('p', null, st.error),
      h('button', { type: 'button', class: 'btn small', 'data-key': 'retry', onclick: () => { st.phase = 'loading'; redraw(); load(); } }, 'Try again')];
  } else if (phase === 'empty') {
    parts = [h('h2', null, 'Nothing in the Trash'), h('p', null, 'What you throw away waits here for 30 days, in case you want it back.')];
  } else if (phase === 'nothing') {
    const q = kept.query.trim();
    parts = [h('h2', null, q ? words.nothingFor(q) : 'Nothing here from that folder'),
      unlisted() > 0 && h('p', { class: 'td-searched' }, words.onlyNewest(st.rows.length)),
      h('button', { type: 'button', class: 'btn small', 'data-key': 'all-shown', onclick: () => { kept.query = ''; kept.folder = null; redraw(); focusSearch(); } }, 'Show everything')];
  } else return;
  v.say = h('div', {
    class: ['art-say', 'td-none', phase === 'failed' && 'td-broke'],
    role: phase === 'failed' ? 'alert' : phase === 'nothing' ? 'status' : null,
  }, parts);
  v.say.dataset.signature = signature;
  v.front.append(v.say);
}

function lightWeek(v) {
  if (!v.sweeps) return;
  const { run, starts, weeks } = v;
  const end = run.scrollLeft >= run.scrollWidth - run.clientWidth - 4;
  const at = end && run.scrollLeft ? 3 : Math.max(0, starts.filter((x) => x <= run.scrollLeft + 40).length - 1);
  [...weeks.children].forEach((b, i) => b.setAttribute('aria-pressed', String(i === at)));
}

function layout() {
  const v = view;
  const small = phone();
  const size = small ? 0.74 : 1;
  const lip = small ? 226 : 300;
  const sunk = 34 * size;
  const pad = small ? 16 : 24;
  // The desk is what is measured: a swept tray is as long as its papers.
  const resized = v.width !== v.el.clientWidth;
  v.width = v.el.clientWidth;
  const room = v.width || Math.min(1240, innerWidth - 2 * pad);
  const loaded = st.phase !== 'loading' && st.phase !== 'failed';
  const by = loaded ? byLeft() : new Map();
  const counts = loaded ? new Map([...by].map(([n, { papers }]) => [n, papers.length])) : SAMPLE;
  const missing = loaded && !searching() ? unlisted() : 0;
  const restAt = Math.max(0, Math.min(DAYS, ...by.keys()) - 4);
  const restWidth = missing ? widthAt(restAt, size) : 0;
  const inner = room - 2 * pad - (missing ? restWidth + 8 : 0);
  let sweeps = small;
  let m = measure(counts, inner, size, sweeps);
  // A narrow window whose days have no room for a title sweeps too, and any under a finger whose days have none for
  // their Put back. While the list is read again it stays as it is.
  const least = matchMedia('(hover: none)').matches ? BUTTON : matchMedia('(width < 1060px)').matches ? TITLE : 0;
  if (!small && least && (st.phase === 'loading' ? v.sweeps : m.k < 1 && m.wide() < least)) {
    sweeps = true;
    m = measure(counts, inner, size, sweeps);
  }
  const turned = v.settled && sweeps !== v.sweeps;
  const onWeeks = v.weeks.contains(document.activeElement);
  v.sweeps = sweeps;
  v.el.classList.toggle('td-sweeps', sweeps);
  // Another form of the tray comes in at once: papers sliding from one to the other would come from nowhere.
  if (turned) {
    v.settled = false;
    v.el.classList.remove('td-settled');
    appear(v.run);
  }

  let x = pad;
  let z = 10;
  let leafEnd = -99;
  let tilt = 0;
  let width = room;
  const wanted = [];
  const drawn = new Set();
  const usedDays = new Set();
  const dayEls = [];
  SECTIONS.forEach((s, si) => {
    const start = x;
    const top = (widthAt(s.from, size) * RATIO - sunk + 12) * (counts.size ? 1 : 0.8);
    for (let n = s.from; n >= s.to; n--) {
      const papers = counts.get(n);
      if (!papers) {
        x += m.g;
        continue;
      }
      const wide = m.wide(n);
      const day = by.get(n);
      if (day) {
        const w = widthAt(n, size);
        const step = m.stepOf(n);
        const vis = Math.min(papers, m.most);
        const piled = vis > 1 && step < 98;
        const ids = piled ? day.papers.map((d) => d.id) : null;
        day.papers.slice(0, vis).forEach((d, j) => {
          const pile = piled ? { ids, left: n, day: day.day, top: j === vis - 1 } : null;
          const had = v.shown.get(d.id);
          const el = paper(d, { el: had, width: w, pile });
          v.shown.set(d.id, el);
          drawn.add(d.id);
          wanted.push(el);
          Object.assign(el.style, { left: `${x + j * step}px`, top: `${lip + sunk - w * RATIO}px`, width: `${w}px`, zIndex: String(z + j) });
          el.style.setProperty('--td-r', `${TILT[(tilt + j) % 8] * (step < 98 && vis > 1 ? 0.5 : 1)}deg`);
          el.style.setProperty('--td-pale', ((1 - n / DAYS) * 0.42).toFixed(2));
          if (!had && v.settled) appear(el);
        });
        z += vis;
        tilt += vis;
        const withLeaf = x - leafEnd > 8;
        dayEls.push(drawDay(v, n, day, x, step, vis, wide, withLeaf, !resized, sweeps ? Infinity : room - x));
        usedDays.add(n);
        if (withLeaf) leafEnd = x + 44;
      }
      x += wide;
    }
    // What the list leaves out lies at the right end.
    if (si === 3 && missing) {
      Object.assign(v.rest.style, { left: `${x}px`, top: `${lip + sunk - restWidth * RATIO}px`, width: `${restWidth}px`, zIndex: String(z + 4) });
      v.restCap.style.left = `${x}px`;
      x += restWidth + 8;
    }
    if (m.k === 1) x = Math.max(x, start + m.tabs[si]);
    if (si === 3 && sweeps) width = Math.max(room, x + pad);
    v.starts[si] = start - pad;
    const right = si === 3 ? width - pad : x;
    Object.assign(v.cards[si].style, { left: `${start - 6}px`, width: `${Math.max(0, right - start) + 2}px`, height: `${top + 20}px`, zIndex: String(1 + si) });
    Object.assign(v.tabs[si].style, { left: `${start - 6}px`, top: `${lip - top - 27}px`, zIndex: String(m.k < 1 ? 400 : 1 + si) });
  });

  // Days closed up this far leave the last tabs short of room: they keep inside the desk, in order.
  if (!sweeps && m.k < 1) {
    let edge = room;
    for (const tab of [...v.tabs].reverse()) {
      if (parseFloat(tab.style.left) + tab.offsetWidth <= edge) break;
      edge -= tab.offsetWidth;
      tab.style.left = `${edge}px`;
    }
  }

  for (const [id, el] of v.shown) {
    if (drawn.has(id)) continue;
    v.shown.delete(id);
    fade(el);
  }
  for (const [n, el] of v.days) {
    if (usedDays.has(n)) continue;
    el.remove();
    v.days.delete(n);
  }
  order(v.papers, v.rest, wanted);
  dayEls.forEach((el) => el.isConnected || v.front.append(el));
  v.rest.hidden = v.restCap.hidden = !missing;
  if (missing) {
    const [n, note] = words.more(missing);
    clear(v.restCap).append(h('b', null, n), h('span', null, note));
  }
  v.tip.classList.remove('shown');

  v.ghosts.forEach((g) => g.remove());
  v.ghosts = st.phase !== 'loading' ? [] : (small ? GHOSTS_PHONE : GHOSTS).flatMap(([left, w]) => ['td-ghost', 'td-ghost-line'].map((c) => {
    const g = h('div', { class: c, 'aria-hidden': 'true' });
    g.style.setProperty('--td-x', `${left}px`);
    g.style.setProperty('--td-w', `${w}px`);
    return g;
  }));
  v.front.append(...v.ghosts);
  drawSay(v);
  // Where nothing is found, the words on the tray say it.
  v.searched.hidden = !(st.phase === 'ready' && kept.query.trim() && unlisted() > 0);
  v.searched.textContent = v.searched.hidden ? '' : words.onlyNewest(st.rows.length);

  // Where there is something to say on the front, the tray keeps to the screen, so that the words are on it.
  const swept = sweeps && (st.phase === 'ready' || st.phase === 'loading');
  v.tray.style.width = swept && width > room ? `${width}px` : '';
  v.el.classList.toggle('td-still', sweeps && !swept);
  v.el.classList.toggle('td-broken', st.phase === 'failed');
  v.el.classList.toggle('td-waiting', st.phase === 'loading');
  lightWeek(v);
  // What moves does so only once it stood somewhere.
  if (!v.settled && v.el.isConnected && loaded) requestAnimationFrame(() => requestAnimationFrame(() => { v.settled = true; v.el.classList.add('td-settled'); }));
  queueMicrotask(() => {
    rove();
    if (view !== v) return;
    const at = document.activeElement;
    // The paper with the focus may have gone under a pile: the pile is its top.
    const under = v.papers.contains(at) && at.closest('.td-p[aria-hidden]');
    if (under) v.papers.querySelector(`.td-p[data-pile="${under.dataset.pile}"]:not([aria-hidden]) .td-face`)?.focus({ preventScroll: true });
    // The week buttons go with the sweeping.
    else if (onWeeks && !sweeps) stops()[0]?.querySelector('.td-face').focus({ preventScroll: true });
    else if (turned && sweeps && v.papers.contains(at)) at.closest('.td-p')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  });
}

export function drawTray() {
  if (!view || view.st !== st) {
    view?.observer.disconnect();
    view = build();
  }
  layout();
  return view.el;
}

/* ---------- the keyboard ---------- */

// The papers in reading order, Claude's last. Those under the top of a pile are passed over.
const PAPERS = '.td-page :is(.td-tray, .td-ask) .td-p';
const stops = () => [...document.querySelectorAll(PAPERS)].filter((p) => !p.hasAttribute('aria-hidden'));

// One Tab stop for all the papers: the current paper, its tick and its Put back.
function rove() {
  const list = stops();
  const at = document.activeElement?.closest?.(PAPERS);
  const on = (list.includes(at) && at) || list.find((p) => p.dataset.id === current) || list[0];
  for (const p of document.querySelectorAll(PAPERS)) p.querySelectorAll('button').forEach((b) => { b.tabIndex = p === on ? 0 : -1; });
}

// A paper under a finger or a pointer stays there: one that moved as it took the focus would miss the press.
let pressed = null;
document.addEventListener('mousedown', (e) => {
  pressed = e.target.closest?.(PAPERS);
  setTimeout(() => { pressed = null; });
}, true);

document.addEventListener('focusin', (e) => {
  let p = e.target.closest?.(PAPERS);
  if (!p) return;
  // Under the top of a pile: the pile is its top.
  if (p.hasAttribute('aria-hidden')) {
    p = document.querySelector(`.td-tray .td-p[data-pile="${p.dataset.pile}"]:not([aria-hidden])`);
    return void p?.querySelector('.td-face').focus({ preventScroll: true });
  }
  current = p.dataset.id;
  rove();
  const under = pressed && (p === pressed || (p.dataset.pile && p.dataset.pile === pressed.dataset.pile));
  if (view?.sweeps && !under) p.scrollIntoView({ block: 'nearest', inline: 'nearest' });
});

document.addEventListener('keydown', (e) => {
  const p = e.target.closest?.(PAPERS);
  if (!p || e.ctrlKey || e.metaKey || e.altKey) return;
  const step = { ArrowRight: 1, ArrowLeft: -1 }[e.key];
  if (e.key === 'x' && may('restore')) {
    const pile = p.dataset.pile && days().find((d) => d.day === p.dataset.pile);
    toggleAll(pile ? pile.papers.map((d) => d.id) : [Number(p.dataset.id)]);
  } else if (step) {
    const list = stops();
    list[(list.indexOf(p) + step + list.length) % list.length]?.querySelector('.td-face').focus();
  } else return;
  e.preventDefault();
});
