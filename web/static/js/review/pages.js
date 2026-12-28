// The pages of the document being reviewed: where the doubt is on them, how close they are shown, and how they move.
import { h } from '../dom.js';
import { fadeOver, pageSrc, pageWidth, sharpen, standIn } from '../common.js';

export const calm = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
const phone = () => innerWidth < 700;
// A low, wide window has the bar in a column beside the page, as review.css does.
export const beside = () => matchMedia('(orientation: landscape) and (height < 500px) and (width < 1100px)').matches;
const token = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();

// The closest a phone opens a page on a doubt.
const CLOSEST = 1.75;

// The first page read ahead: the picture itself goes on screen, at the width it has, and asks for nothing again.
let ahead;

export function fetchAhead(id) {
  const column = document.querySelector('.rv-sheet:not(.leaving) .rv-pages')?.clientWidth;
  if (!column) return;
  // Most open whole; one opened close on its doubt gets its sharper picture then.
  const image = new Image();
  image.src = pageSrc(id, 1, pageWidth(column));
  ahead = { id, image };
}

// How much closer than its column a page of this document is likely to be opened.
function closeness(doubts, column, room) {
  const at = boxes(doubts.slice(0, 1), doubtPage(doubts[0])).map((m) => [parseFloat(m.style.left), parseFloat(m.style.left) + parseFloat(m.style.width)]);
  if (!phone() || !at.length) return 1;
  const spread = (Math.max(...at.map((a) => a[1])) - Math.min(...at.map((a) => a[0]))) / 100;
  const k = Math.min(CLOSEST, (room - 40) / (spread * column));
  return k >= 1.15 ? k : 1;
}

// Gives a sheet on screen a sharper picture if it has outgrown the one it has.
function look(el) {
  const img = el.querySelector('img:not(.page-soft)');
  const r = el.getBoundingClientRect();
  if (img?.getAttribute('src') && r.bottom > 0 && r.top < innerHeight) sharpen(img, el.clientWidth);
}

// A window moved to a screen of another density keeps its size, which no observer of sizes sees.
addEventListener('resize', () => document.querySelectorAll('.rv-page, .rv-fan .paper').forEach(look));

// Asks for each sheet's picture once the sheet has a width, and for a sharper one if a sheet on screen outgrows it.
function sized(sheets, id, doubts) {
  // A sheet zoomed while off screen is looked at again as it comes into view.
  const seen = new IntersectionObserver((entries) => entries.forEach((e) => { if (e.isIntersecting) look(e.target); }));
  const observer = new ResizeObserver((entries) => entries.forEach(({ target: el }) => {
    const img = el.querySelector('img:not(.page-soft)');
    if (!img || !el.clientWidth) return;
    if (!img.getAttribute('src')) {
      const n = Number(el.dataset.page) || 1;
      const doc = Number(el.dataset.doc) || id;
      // Once the column has been widened, its own width is the one shown.
      const k = !doubts || el.parentNode.style.width ? 1 : closeness(doubts, el.clientWidth, el.closest('.rv-sheet').clientWidth);
      img.src = pageSrc(doc, n, pageWidth(el.clientWidth * k));
      return;
    }
    look(el);
  }));
  sheets.forEach((el) => {
    observer.observe(el);
    seen.observe(el);
    // A lazy picture may arrive only once its sheet has been looked at.
    el.querySelector('img:not(.page-soft)')?.addEventListener('load', () => look(el));
  });
}

const percent = (n) => `${n * 100}%`;

// One box for each candidate of any doubt that says where it stands.
function boxes(doubts, page) {
  return doubts.flatMap((q) => [q.guess, ...(q.people || []), ...(q.others || [])]
    .filter((c) => c?.box && c.page === page)
    .map((c) => h('span', {
      class: 'rv-mark', 'data-field': q.field, 'data-value': c.id ?? c.value,
      style: { left: percent(c.box.x), top: percent(c.box.y), width: percent(c.box.w), height: percent(c.box.h) },
    })));
}

// A page taking its real height, above what is on screen, leaves that where it is.
function keepingPlace(el, grow) {
  const sheet = el.closest('.rv-sheet');
  const middle = sheet && sheet.getBoundingClientRect().top + sheet.clientHeight / 2;
  const seen = sheet && [...sheet.querySelectorAll('.rv-page')].find((p) => p.getBoundingClientRect().bottom > middle);
  const was = seen?.getBoundingClientRect().top;
  grow();
  const by = seen ? seen.getBoundingClientRect().top - was : 0;
  if (by) sheet.scrollTop += by;
}

function figure(doc, n, doubts, eager) {
  // One that failed is asked for again.
  const early = n === 1 && ahead?.id === doc.id && !(ahead.image.complete && !ahead.image.naturalWidth) ? ahead.image : null;
  if (early) ahead = undefined;
  const image = early ?? h('img', { loading: eager ? null : 'lazy' });
  Object.assign(image, { alt: `Page ${n} of ${doc.pages}`, draggable: false });
  const here = early?.complete;
  const soft = n === 1 && !here ? standIn(doc.id) : null;
  // One box for the two, which multiplies as a whole, or the ink would print twice as one fades in.
  const el = h('figure', { class: ['paper rv-page', !here && 'loading'], 'data-page': n }, soft ? h('div', { class: 'rv-pic' }, soft, image) : image, boxes(doubts, n));
  image.onload = () => {
    keepingPlace(el, () => el.classList.remove('loading'));
    // A sharper source later is not a new page.
    image.onload = null;
    if (soft && !fadeOver(soft, image)) soft.remove();
  };
  image.onerror = () => { soft?.remove(); image.replaceWith(h('p', { class: 'rv-nopage' }, 'This page can’t be shown')); el.classList.add('failed'); };
  return el;
}

// The page the first doubt is about.
export function doubtPage(q) {
  return q.page || q.guess?.page || [...(q.people || []), ...(q.others || [])].find((c) => c.page)?.page || 1;
}

export function pagesOf(doc, doubts) {
  // Such as a locked PDF: there is no page to ask for.
  if (!doc.pages) return h('div', { class: 'rv-pages' }, h('figure', { class: 'paper rv-page failed', 'data-page': 1 }, h('p', { class: 'rv-nopage' }, 'This file has no pages to show')));
  const target = doubtPage(doubts[0]);
  const figures = Array.from({ length: Math.max(1, doc.pages) }, (_, i) => figure(doc, i + 1, doubts, i + 1 === target));
  sized(figures, doc.id, doubts);
  return h('div', { class: 'rv-pages' }, figures);
}

export function fan(rows) {
  const sheets = rows.slice(0, 3).map((d) => h('div', { class: 'paper', 'data-doc': d.id }, h('img', { alt: '' })));
  sized(sheets);
  return h('div', { class: 'rv-pages' }, h('div', { class: 'rv-fan', 'aria-hidden': 'true' }, sheets));
}

// Outlines the candidates of this doubt and fills the one meant; value undefined means none is.
export function mark(sheet, field, value) {
  // Several people are meant a line each.
  const meant = value?.split('\n');
  for (const m of sheet.querySelectorAll('.rv-mark')) {
    m.classList.toggle('shown', m.dataset.field === field);
    m.classList.toggle('cur', m.dataset.field === field && !!meant?.includes(m.dataset.value));
  }
}

// Scrolls to what is in doubt. On a phone a whole page is too small to read, so it also opens close on that
// part; point false shows the whole page, and a point of the screen goes close there.
export function frame(sheet, q, barHeight, { smooth, point } = {}) {
  const pages = sheet.querySelector('.rv-pages');
  if (!pages || pages.querySelector('.rv-fan')) return false;
  const was = smooth && pages.getBoundingClientRect();
  pages.removeAttribute('style');
  const top = parseFloat(getComputedStyle(sheet).paddingTop);
  const free = innerHeight - top - barHeight - (phone() ? 84 : 30);
  const base = pages.getBoundingClientRect();
  // A page still loading shows no mark, so none of its marks says where to look yet.
  const target = pages.querySelector(`[data-page="${doubtPage(q)}"]`);
  const marks = target?.matches('.loading') ? [] : [...pages.querySelectorAll('.rv-page:not(.loading) .rv-mark')].filter((m) => m.dataset.field === q.field);
  let box = null;
  if (point) box = { l: point.x - 1, r: point.x + 1, t: point.y - 1, b: point.y + 1 };
  else if (marks.length) {
    // Only the marks on one page: a box across pages would be too big to show close.
    const page = (marks.find((m) => m.parentNode === target) ?? marks[0]).parentNode;
    const rects = marks.filter((m) => m.parentNode === page).map((m) => m.getBoundingClientRect());
    box = { l: Math.min(...rects.map((r) => r.left)), r: Math.max(...rects.map((r) => r.right)), t: Math.min(...rects.map((r) => r.top)), b: Math.max(...rects.map((r) => r.bottom)) };
  }
  let k = 1;
  if (phone() && box && point !== false) k = Math.min(1.75, (sheet.clientWidth - 40) / (box.r - box.l), (free * 0.8) / (box.b - box.t));
  if (!(k >= 1.15)) k = 1;
  if (k > 1) {
    const centre = ((box.l + box.r) / 2 - base.left) * k;
    const width = base.width * k;
    const x = Math.max(sheet.clientWidth - 16 - width, Math.min(16, sheet.clientWidth / 2 - centre));
    pages.style.setProperty('width', width + 'px');
    pages.style.setProperty('margin-left', x + 'px');
  }
  if (point === false) sheet.scrollTop = 0;
  else if (box) {
    const middle = ((box.t + box.b) / 2 - base.top) * k + base.top + sheet.scrollTop;
    const fits = !phone() && box.b + sheet.scrollTop < innerHeight - barHeight - 60;
    sheet.scrollTop = fits ? 0 : Math.max(0, middle - top - free * 0.45);
  } else {
    sheet.scrollTop = target && doubtPage(q) > 1 ? target.offsetTop - 4 : 0;
  }
  if (smooth && !calm()) {
    const now = pages.getBoundingClientRect();
    if (Math.abs(now.width - was.width) > 1 || Math.abs(now.top - was.top) > 1) {
      pages.animate([{ transform: `translate(${was.left - now.left}px, ${was.top - now.top}px) scale(${was.width / now.width})` }, { transform: 'none' }],
        { duration: 250, easing: token('--easing-spring') });
    }
  }
  return k > 1;
}

// Where a sheet's clear part starts, under the buttons at the top.
const clearTop = (sheet) => sheet.getBoundingClientRect().top + parseFloat(getComputedStyle(sheet).paddingTop);

// The page at the top of the screen and how far down it that is, which a turned screen keeps.
export function placeOf(sheet) {
  const top = clearTop(sheet);
  const page = [...sheet.querySelectorAll('.rv-page')].find((p) => p.getBoundingClientRect().bottom > top);
  if (!page) return null;
  const r = page.getBoundingClientRect();
  return { page, down: (top - r.top) / r.height };
}

export function goTo(sheet, place) {
  if (!place || !sheet.contains(place.page)) return;
  const r = place.page.getBoundingClientRect();
  sheet.scrollTop += r.top + place.down * r.height - clearTop(sheet);
}

// Where each kind of move takes the old sheet to, and brings the new one from.
function moves(how) {
  const w = Math.min(innerWidth, 520);
  return {
    filed: ['translateY(-56px) scale(0.96)', `translateX(${w * 0.3}px)`],
    undo: [`translateX(${w * 0.3}px)`, 'translateY(-56px) scale(0.96)'],
    next: [`translateX(${-w}px)`, `translateX(${w * 0.5}px)`],
    back: [`translateX(${w}px)`, `translateX(${-w * 0.5}px)`],
  }[how];
}

export function swap(stage, content, how) {
  stage.querySelectorAll('.leaving').forEach((n) => n.remove());
  const old = stage.querySelector('.rv-sheet');
  const sheet = h('div', { class: 'rv-sheet' }, content);
  stage.append(sheet);
  if (!old) return sheet;
  if (!how || calm()) { old.remove(); return sheet; }
  const [out, from] = moves(how);
  old.classList.add('leaving');
  old.animate([{ transform: old.style.transform || 'none', opacity: 1 }, { transform: out, opacity: 0 }],
    { duration: 200, easing: token('--easing-out'), fill: 'forwards' }).onfinish = () => old.remove();
  sheet.animate([{ transform: from, opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: 250, easing: token('--easing-spring') });
  return sheet;
}

// On a page the browser has zoomed, one finger pans it.
const zoomed = () => (window.visualViewport?.scale ?? 1) >= 1.05;
const letPan = (stage) => stage?.classList.toggle('zoomed', zoomed());
globalThis.visualViewport?.addEventListener('resize', () => letPan(document.querySelector('.rv-stage')));

// A finger moving sideways turns to another document; a tap asks to see closer or the whole page.
export function gestures(stage, { active, canBack, next, back, tap }) {
  let g = null;
  // Already zoomed, when Review was come to from a page that was.
  letPan(stage);
  // A second finger anywhere makes it a pinch, not a swipe or a tap.
  const second = (e) => { if (e.pointerType === 'touch' && !e.isPrimary) end({ type: 'pointercancel' }); };
  stage.addEventListener('pointerdown', (e) => {
    if (e.pointerType === 'mouse' || !e.isPrimary || !active()) return;
    g = { x: e.clientX, y: e.clientY, t: e.timeStamp, dx: 0, on: false, el: stage.querySelector('.rv-sheet:not(.leaving)') };
    addEventListener('pointerdown', second, true);
  });
  stage.addEventListener('pointermove', (e) => {
    if (!g || !e.isPrimary) return;
    const dx = e.clientX - g.x, dy = e.clientY - g.y;
    if (!g.on && !zoomed() && Math.abs(dx) > 10 && Math.abs(dx) > Math.abs(dy) * 1.3) { g.on = true; stage.setPointerCapture(e.pointerId); }
    if (!g.on) return;
    g.dx = dx;
    g.el.style.transform = `translateX(${dx > 0 && !canBack() ? dx * 0.2 : dx}px)`;
  });
  const end = (e) => {
    if (!g) return;
    const { on, dx, el, t, x, y } = g;
    g = null;
    removeEventListener('pointerdown', second, true);
    if (on) {
      const fast = Math.abs(dx) / Math.max(1, e.timeStamp - t) > 0.45 && Math.abs(dx) > 24;
      const go = e.type === 'pointerup' && (Math.abs(dx) > 84 || fast);
      // next and back answer false when nothing moved, and the page goes back where it was.
      if (go && dx < 0 && next() !== false) return;
      if (go && dx > 0 && canBack() && back() !== false) return;
      const from = el.style.transform;
      el.style.transform = '';
      if (!calm()) el.animate([{ transform: from }, { transform: 'none' }], { duration: 240, easing: token('--easing-spring') });
    } else if (e.type === 'pointerup' && phone() && Math.hypot(e.clientX - x, e.clientY - y) < 8 && e.timeStamp - t < 350) {
      tap({ x: e.clientX, y: e.clientY });
    }
  };
  stage.addEventListener('pointerup', end);
  stage.addEventListener('pointercancel', end);
}
