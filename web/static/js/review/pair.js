// The two scans of a paper that is here twice: their words, the two of them side by side with what says what each
// answer does, and the table of what is known of each.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { pageSrc, pageWidth, sharpen } from '../common.js';
import { zoomOf } from '../activity/motion.js';
import { longDate } from './step.js';

const SIDES = ['new', 'old'];
const other = (side) => (side === 'new' ? 'old' : 'new');
const NAME = { new: 'New scan', old: 'Old scan' };
export const ANSWER = { new: 'Keep the new scan', old: 'Keep the old scan', both: 'Keep both' };
export const KEPT = { new: 'New scan kept', old: 'Old scan kept', both: 'Both scans kept' };

// What became of the scans, once answered. day: when the dropped one leaves the Trash, such as "29 January".
export const outcome = (answer, day) => (answer === 'both'
  ? 'Archive won’t ask about these two again'
  : `The ${other(answer)} one is in the Trash until ${day}`);

// Said where what somebody typed on the dropped scan could not go over to the kept one.
export const WENT = 'What was typed or chosen on it went with it.';

/* ---------- the question's words ---------- */

// What one scan has and the other has not.
const MARKS = { signed: ['signed', 'the signature'], stamped: ['stamped', 'the stamp'], written: ['written on', 'the handwriting'] };
const only = (look, side) => Object.keys(MARKS).filter((k) => look[side][k] && !look[other(side)][k]);
const joined = (words) => words.join(' and ');

export function reason({ look, twice }) {
  const side = look.suggest;
  if (!side) return `${twice ? 'You may have this paper twice.' : 'You may already have this paper.'} The AI isn’t available, so there is no suggestion.`;
  if (look.numbers === 'real') return 'The two look alike, but Archive can’t tell whether a number differs, so it suggests both.';
  if (look.other) return 'The two look alike, but they may not be the same paper, so Archive suggests both.';
  const have = twice ? 'You have this paper twice.' : 'You already have this paper.';
  if (side === 'both') return `${have} Each scan has something the other lacks, so Archive suggests both.`;
  const signed = only(look, side).includes('signed');
  if (signed && look.sharper === other(side)) return `${have} The ${other(side)} scan is sharper, but Archive suggests the ${side} one.`;
  const why = [look.sharper === side && 'sharper', look[side].colour === true && look[other(side)].colour === false && 'in colour', signed && 'signed'].filter(Boolean);
  const cut = look[other(side)].cut && !look[side].cut && `the ${other(side)} one cuts off ${look[other(side)].cut === 'edge' ? 'an edge' : 'the last line'}`;
  const said = why.length
    ? `it is ${joined(why)}${cut ? `, and ${cut}` : ''}`
    : cut || (look.better === side ? 'it is the better scan' : 'the two look about the same');
  return `${have} Archive suggests the ${side} scan: ${said}.`;
}

// { title, text } of what is lost by dropping one of the two, or null.
export function warning({ look }) {
  if (!look.suggest || look.other) return null;
  const has = { new: only(look, 'new'), old: only(look, 'old') };
  // The signed one is named first.
  const holders = SIDES.filter((s) => has[s].length).sort((a, b) => has[b].includes('signed') - has[a].includes('signed') || (a === 'old' ? -1 : 1));
  if (!holders.length) return null;
  const [first, second] = holders;
  const is = (side) => `Only the ${side} scan is ${joined(has[side].map((k) => MARKS[k][0]))}`;
  const lost = has[first].map((k) => MARKS[k][1]);
  return {
    title: is(first),
    text: second ? `${is(second)}.` : `The ${other(first)} one is blank there. Keep only that, and ${joined(lost)} ${lost.length > 1 ? 'go' : 'goes'} to the Trash.`,
  };
}

export const smallPrint = (days) => `Either way your title, collection, tags and notes stay. The scan you drop waits in the Trash for ${days === 1 ? 'a day' : `${days} days`}.`;

/* ---------- the table ---------- */

const yes = (v) => (v ? 'Yes' : 'No');
const CUT = { last_line: 'Last line cut off', edge: 'Edge cut off' };

// The rows that differ come first. Without the AI only what Archive measures itself is known.
export function versus(look) {
  const both = (of) => SIDES.map((s) => of(look[s]));
  const rows = [
    look.judged && ['Signed', both((s) => yes(s.signed))],
    ['Sharpness', both((s) => (s.dpi ? `${s.dpi} dpi` : null))],
    look.judged && ['Edges', both((s) => CUT[s.cut] ?? 'Whole page')],
    ['Colour', both((s) => (s.colour == null ? null : s.colour ? 'Colour' : 'Grey'))],
    look.new.pages + look.old.pages > 2 && ['Pages', both((s) => String(s.pages))],
  ].filter((r) => r && !r[1].includes(null));
  rows.sort((a, b) => (a[1][0] === a[1][1]) - (b[1][0] === b[1][1]));
  return h('div', { class: 'rv-versus' }, h('span'), SIDES.map((s) => h('span', { class: 'head' }, NAME[s])),
    rows.map(([name, [a, b]]) => [h('span', null, name), h('span', null, a), h('span', null, b)]));
}

/* ---------- when each came ---------- */

const two = (n) => String(n).padStart(2, '0');
const isoDay = (t) => `${t.getFullYear()}-${two(t.getMonth() + 1)}-${two(t.getDate())}`;

// The words for each side: long beside its page, phone on the switch, tag and short on the desk's papers.
function whens(question) {
  const out = {};
  const today = isoDay(new Date());
  // "Here since" today's date says little of two that both came today, so those read as they came in.
  const both = SIDES.every((side) => isoDay(new Date(question[side].added_at)) === today);
  for (const side of SIDES) {
    const { added_at: at, filed } = question[side];
    const t = new Date(at);
    const [d, month, year] = longDate(isoDay(t)).split(' ');
    const brief = `${d} ${month.slice(0, 3)} ${year}`;
    const name = side === 'new' ? 'New' : 'Old';
    if (filed && !both) {
      out[side] = { long: `Here since ${d} ${month} ${year}`, phone: `Here since ${brief}`, tag: `${name}, since ${brief}`, short: `${name}, ${month.slice(0, 3)} ${year}` };
      continue;
    }
    const yesterday = new Date();
    yesterday.setDate(yesterday.getDate() - 1);
    const thisYear = t.getFullYear() === new Date().getFullYear();
    // A filed old scan of today came before the new one.
    const day = isoDay(t) === today ? (filed && side === 'old' ? 'earlier today' : 'today') : isoDay(t) === isoDay(yesterday) ? 'yesterday' : '';
    const long = `Came in ${day || `${d} ${month}${thisYear ? '' : ` ${year}`}`}`;
    const short = `${name}, came in ${day || `${d} ${month.slice(0, 3)}${thisYear ? '' : ` ${year}`}`}`;
    // Under the button that sits on the desk's papers there is no room for "came in earlier today".
    out[side] = { long, phone: day ? long : `Came in ${thisYear ? `${d} ${month.slice(0, 3)}` : brief}`, tag: short, short: day === 'earlier today' ? `${name}, ${day}` : short };
  }
  if (out.new.long === out.old.long) {
    for (const side of SIDES) {
      const t = new Date(question[side].added_at);
      const at = `, ${two(t.getHours())}:${two(t.getMinutes())}`;
      for (const key of ['long', 'phone', 'tag']) out[side][key] += at;
    }
  }
  return out;
}

/* ---------- the two scans ---------- */

const STEPS = [1, 1.5, 2, 3, 4];
const phone = () => innerWidth < 900;
const percent = (n) => `${n * 100}%`;
const ARROWS = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };

// A button that goes off while it has the keyboard hands it to its partner, or the keyboard would be left nowhere.
function setOff(first, firstOff, second, secondOff) {
  const at = document.activeElement;
  first.disabled = firstOff;
  second.disabled = secondOff;
  if (at === first && firstOff) second.focus({ preventScroll: true });
  else if (at === second && secondOff) first.focus({ preventScroll: true });
}

// Both papers are always as close and at the same place, whichever is moved. el goes where a page goes, and which
// and over beside it; resize() after the window has changed, destroy() before the next.
export function pairView(question) {
  const { look, id } = question;
  const when = whens(question);
  const pages = Math.max(question.new.pages, question.old.pages);
  // One place, as a share of the page's width and height, serves both.
  const view = { k: 1, x: 0.5, y: 0.5, page: 0 };
  let on = look.suggest === 'old' ? 'old' : 'new';
  const best = (side) => look.suggest === side || look.suggest === 'both';

  const captions = {};
  const views = {};
  const figures = SIDES.map((side) => {
    const date = h('i');
    captions[side] = date;
    views[side] = h('div', { class: 'rv-view' });
    return h('figure', { class: ['rv-copy', side === on && 'on'], 'data-copy': side },
      h('figcaption', null, h('b', null, NAME[side]), h('span', { class: 'rv-when' }, date, h('i', null, 'Goes to the Trash')), best(side) && h('span', { class: 'rv-best' }, 'Suggested')),
      views[side]);
  });
  const el = h('div', { class: 'rv-pair' }, figures);

  const switches = SIDES.map((side) => h('button', { type: 'button', 'data-on': side, 'aria-pressed': String(side === on), onclick: () => show(side) }, NAME[side], h('small', null, when[side].phone)));
  const which = h('div', { class: 'seg rv-which', role: 'group', 'aria-label': 'Which scan is on show' }, switches);

  const step = (name, label, content, fn) => h('button', { type: 'button', class: 'icon-btn', 'aria-label': label, [name]: '', onclick: fn }, content);
  const pageLabel = h('span');
  const zoomLabel = h('span');
  const back = step('data-back', 'Previous page', icon('chevron-left', 's'), () => turn(-1));
  const fore = step('data-fore', 'Next page', icon('chevron-right', 's'), () => turn(1));
  const less = step('data-less', 'Smaller', h('span', { class: 'sign' }, '−'), () => zoom(-1));
  const more = step('data-more', 'Larger', h('span', { class: 'sign' }, '+'), () => zoom(1));
  const over = h('div', { class: 'rv-over' },
    pages > 1 && h('div', { class: 'rv-pageno rv-turn' }, back, pageLabel, fore),
    h('div', { class: 'rv-pageno rv-zoom' }, less, zoomLabel, more));

  const sheets = {};
  const ratioOf = (sheet) => {
    const img = sheet.querySelector('img');
    return img?.naturalWidth ? img.naturalHeight / img.naturalWidth : parseFloat(getComputedStyle(el).getPropertyValue('--paper-ratio'));
  };

  // The page of one scan, or what says that it has no such page.
  function leaf(side) {
    const n = view.page + 1;
    const scan = question[side];
    // data-big: the desk shows no page without it.
    if (n > scan.pages) return h('div', { class: 'rv-page rv-ends', 'data-big': '' }, h('p', null, `The ${side} scan ends at page ${scan.pages}`));
    const img = h('img', { alt: `${NAME[side]}, page ${n}`, draggable: 'false' });
    const marks = (look[side].marks ?? []).filter((m) => m.page === n).map(({ box }) => h('span', {
      class: 'rv-mark shown cur', 'aria-hidden': 'true', style: { left: percent(box.x), top: percent(box.y), width: percent(box.w), height: percent(box.h) },
    }));
    const sheet = h('div', { class: 'paper rv-page loading', 'data-big': '' }, img, marks);
    img.onload = () => {
      img.onload = null;
      sheet.classList.remove('loading');
      place();
    };
    img.onerror = () => {
      img.replaceWith(h('p', { class: 'rv-nopage' }, 'This page can’t be shown'));
      sheet.classList.add('failed');
    };
    sheet.dataset.src = scan.id;
    return sheet;
  }

  function turned() {
    for (const side of SIDES) {
      sheets[side] = leaf(side);
      views[side].replaceChildren(sheets[side]);
    }
    pageLabel.textContent = `Page ${view.page + 1} of ${pages}`;
    setOff(back, view.page === 0, fore, view.page === pages - 1);
  }

  function place() {
    const grown = el.closest('.dk-grown') !== null;
    const room = grown && phone() ? 16 : 0;
    // A pill stands under the page.
    const foot = room && [...over.children].some((pill) => pill.getClientRects().length) ? 68 : room;
    for (const side of SIDES) {
      const box = views[side];
      const sheet = sheets[side];
      const [W, H] = [box.clientWidth, box.clientHeight];
      if (!W || !H) continue;
      const ratio = ratioOf(sheet);
      const w = Math.min(W - 2 * room, (H - foot) / ratio) * view.k;
      const height = w * ratio;
      const at = (size, whole, f) => (whole <= size ? (size - whole) / 2 : Math.max(size - whole, Math.min(0, size / 2 - f * whole)));
      sheet.style.width = `${w}px`;
      const ends = sheet.matches('.rv-ends');
      if (ends) sheet.style.height = `${height}px`;
      sheet.style.transform = `translate(${at(W, w, view.x)}px, ${view.k === 1 && room ? 0 : at(H, height, view.y)}px)`;
      const img = sheet.querySelector('img');
      if (!img) continue;
      const wide = w * zoomOf(box);
      if (!img.getAttribute('src')) img.src = pageSrc(sheet.dataset.src, view.page + 1, pageWidth(wide));
      else sharpen(img, wide, place);
    }
    el.classList.toggle('closer', view.k > 1);
    // Closer than its room, a finger moves the page and turns to no other paper.
    el.closest('.rv-sheet')?.classList.toggle('close', view.k > 1);
    zoomLabel.textContent = view.k === 1 ? 'Whole page' : `${Math.round(view.k * 100)}%`;
    setOff(less, view.k === 1, more, view.k === STEPS.at(-1));
  }

  function zoom(by) {
    view.k = STEPS[Math.max(0, Math.min(STEPS.length - 1, STEPS.indexOf(view.k) + by))];
    place();
  }

  function turn(by) {
    view.page = Math.max(0, Math.min(pages - 1, view.page + by));
    turned();
    place();
  }

  function show(side) {
    on = side;
    for (const f of figures) f.classList.toggle('on', f.dataset.copy === side);
    for (const b of switches) b.setAttribute('aria-pressed', String(b.dataset.on === side));
  }

  function tags() {
    const grown = el.closest('.dk-grown') !== null;
    for (const side of SIDES) captions[side].textContent = grown ? when[side].long : when[side][innerWidth < 1180 ? 'short' : 'tag'];
    // The desk's papers are only looked at: nothing turns or zooms them there.
    for (const pill of over.children) pill.hidden = !grown;
    el.classList.remove('stacked');
    const heads = figures.map((f) => f.firstChild);
    for (const head of heads) head.style.minHeight = '';
    if (!grown || phone()) return;
    // Measured with their own words, not those an answer pointed at puts there, and on one line each, so that a
    // caption that now fits goes back to it.
    const { keep } = el.dataset;
    delete el.dataset.keep;
    if (el.classList.toggle('stacked', innerWidth < 1180 || heads.some((c) => c.scrollWidth > c.clientWidth))) {
      // A date on two lines must not set one page lower, nor move it when an answer's shorter words stand in for it.
      const tall = Math.max(...heads.map((c) => c.offsetHeight));
      for (const head of heads) head.style.minHeight = `${tall}px`;
    }
    if (keep) el.dataset.keep = keep;
  }

  // Moves both pages by dx and dy pixels of box's, from where from says the one place was. A press at an edge leaves
  // it outside what can be on show, so it is brought inside first.
  function move(box, from, dx, dy) {
    const r = box.firstElementChild.getBoundingClientRect();
    const b = box.getBoundingClientRect();
    const along = (f, by, size, whole) => {
      if (whole <= size) return 0.5;
      const inside = (v) => Math.max(size / 2 / whole, Math.min(1 - size / 2 / whole, v));
      return inside(inside(f) + by / whole);
    };
    view.x = along(from.x, dx, b.width, r.width);
    view.y = along(from.y, dy, b.height, r.height);
    place();
  }

  // A press on a page zooms in there or back out; a drag moves both.
  let drag = null;
  el.addEventListener('pointerdown', (e) => {
    const box = e.target.closest('.rv-view');
    if (e.button || !box || !el.closest('.dk-grown') || box.querySelector('.rv-ends')) return;
    drag = { box, x: e.clientX, y: e.clientY, from: { x: view.x, y: view.y }, moved: false };
    box.setPointerCapture(e.pointerId);
  });
  el.addEventListener('pointermove', (e) => {
    if (!drag) return;
    if (Math.hypot(e.clientX - drag.x, e.clientY - drag.y) > 4) drag.moved = true;
    if (!drag.moved || view.k === 1) return;
    move(drag.box, drag.from, drag.x - e.clientX, drag.y - e.clientY);
  });
  el.addEventListener('pointerup', (e) => {
    if (drag && !drag.moved) {
      const r = drag.box.firstElementChild.getBoundingClientRect();
      if (view.k > 1) Object.assign(view, { k: 1, x: 0.5, y: 0.5 });
      else Object.assign(view, { k: 3, x: (e.clientX - r.left) / r.width, y: (e.clientY - r.top) / r.height });
      place();
    }
    drag = null;
  });
  el.addEventListener('pointercancel', () => { drag = null; });

  const sizes = new ResizeObserver(() => requestAnimationFrame(() => { tags(); place(); }));
  for (const side of SIDES) sizes.observe(views[side]);
  turned();

  return {
    el, which, over,
    // An arrow key moves the pages where they are closer than whole; false where it does not, and is free to turn papers.
    pan(key) {
      const by = ARROWS[key];
      if (!by || view.k === 1) return false;
      const box = views[SIDES.find((side) => view.page < question[side].pages)];
      move(box, view, by[0] * box.clientWidth / 4, by[1] * box.clientHeight / 4);
      return true;
    },
    // Which paper an answer keeps, while it is pointed at; null for none.
    keep(answer) {
      if (answer) el.dataset.keep = answer;
      else delete el.dataset.keep;
    },
    // Back to both first pages, whole, as they lie on the desk.
    reset() {
      const paged = view.page > 0;
      Object.assign(view, { k: 1, x: 0.5, y: 0.5, page: 0 });
      if (paged) turned();
      tags();
      place();
    },
    resize() { tags(); place(); },
    destroy() { sizes.disconnect(); },
  };
}
