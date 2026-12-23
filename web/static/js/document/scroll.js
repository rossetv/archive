// One scroll through every page of a document: where the reader is, and keeping them there. Whatever arrives, fails
// or changes size, what is being read stays where it is on the screen. What fills the pages is a provider's business.
import { h } from '../dom.js';
import { pageColumn } from './column.js';

// How far down the room between the bars the reading line is.
const LINE = 0.35;
// How much of a page shows before it counts as being read.
const REAL = 80;
const ASK_MS = 90;
const STEADY_MS = 250;
const STILL_MS = 120;
// Only should a scrollend never come.
const LOST_MS = 1000;
const GO_MS = 260;
// No browser lays out more than some 16 million px on a dense screen.
const TALLEST = 8e6;
const EASE = 'cubic-bezier(0.2, 0.9, 0.3, 1)';
const SCROLL_KEYS = new Set(['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' ']);

const calm = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
const clamp = (v, low, high) => Math.min(high, Math.max(low, v));

// scroller: the element that scrolls, or null for the window. inset(): what the bars cover of it, {top, bottom}.
// fit(): the width of a page at its normal size. room(): the width there is.
export function pageScroll({ doc, scroller = null, inset, fit, room }) {
  const column = pageColumn(doc);
  const { slots } = column;
  const port = scroller ?? document.scrollingElement;
  const target = scroller ?? window;
  const events = new AbortController();
  // Laid out for paper, only one page is there: where things are then says nothing of the reader.
  const paper = matchMedia('print');
  const ears = { move: new Set(), still: new Set(), tap: new Set() };
  const dressers = [];
  const filled = new Set();
  // Pages drawn but not yet at their own height, each with what stood there before.
  const covered = new Map();
  let provider = null;
  let unlisten = null;
  let zoom = 1;
  // Room kept below the pages for a reader at the end of them, as a page there turns out shorter.
  let tail = 0;
  let now = 1;
  let seen = { first: 1, last: 1, from: 0, to: 0 };

  // Where the reader was sent, until they move: that page is the one being read, whatever fills the window.
  let aim = null;
  // The number of that page, which outlasts what on it they were sent to.
  let named = null;
  // Where the reader stands, noted before anything changes, and kept as it was so that no rounding adds up.
  let kept = null;
  // The scroll as last seen or set here. Any other is the reader's doing, or the browser's for them.
  let known = port.scrollTop;
  // How often the reader has moved the scroll.
  let turns = 0;
  let run = null;
  let moving = false;
  let fingers = 0;
  let pending = false;
  let paused = false;
  let over = false;
  let frame = 0;
  let resting = 0;
  let asking = 0;
  let settling = 0;
  let sample = { t: 0, y: 0 };
  let high = innerHeight;
  let across = innerWidth;
  // Under a pinch WebKit has innerWidth shrink, which is no other window.
  const pinched = () => (window.visualViewport?.scale ?? 1) >= 1.01;
  const widthChanged = () => !pinched() && innerWidth !== across;
  // Since when a scroll has been taken for a turning window's.
  let turning = 0;
  let pressed = null;

  const tell = (type, ...args) => ears[type].forEach((fn) => fn(...args));

  /* ---------- where things are, in window coordinates ---------- */

  // The part of the window between the bars.
  function view() {
    const bars = inset();
    const edge = scroller ? scroller.getBoundingClientRect().top : 0;
    const top = edge + bars.top;
    const bottom = edge + (scroller ? scroller.clientHeight : innerHeight) - bars.bottom;
    return { top, bottom, line: top + (bottom - top) * LINE };
  }
  const origin = () => column.el.getBoundingClientRect().top;
  const sizes = () => ({ fit: fit(), room: room(), z: zoom, high });

  // The part of a page its picture is drawn in: shown whole and centred, so not all of a box of another shape.
  function pictured(s) {
    const ratio = provider?.picture?.(s.n);
    if (!ratio) return null;
    const height = Math.min(s.h, s.w * ratio);
    return { top: (s.h - height) / 2, h: height };
  }
  const whole = (s) => ({ top: 0, h: s.h });

  // The page nearest to a point of the window, how far across and down it that is, and what is left over beyond its edge.
  // onPicture: how far down the page's picture instead, so that it can be kept as the page takes the picture's shape.
  function point(x, y, onPicture = false) {
    const from = origin();
    const away = (s) => Math.max(from + s.top - y, y - from - s.top - s.h, 0);
    const s = slots.reduce((best, one) => (away(one) < away(best) ? one : best));
    const picture = onPicture && pictured(s);
    const box = picture || whole(s);
    const top = from + s.top + box.top;
    const fy = box.h ? clamp((y - top) / box.h, 0, 1) : 0;
    const { left, width } = s.leaf.getBoundingClientRect();
    const fx = width ? clamp((x - left) / width, 0, 1) : 0;
    return { n: s.n, fx, fy, pic: Boolean(picture), beside: x - left - fx * width, over: y - top - fy * box.h, x, y };
  }

  // How far the window has to scroll for a place to be where it belongs.
  function gap(place) {
    if (place.home) return -port.scrollTop;
    const y = place.foot ? view().bottom : place.y ?? view().top;
    const s = slots[place.n - 1];
    const top = origin() + s.top;
    // An element, or what finds it, for one that is replaced by another as it is drawn.
    const el = typeof place.el === 'function' ? place.el() : place.el;
    if (el?.isConnected) {
      const r = el.getBoundingClientRect();
      const at = r.top + (place.fy ?? 0) * r.height;
      // Noted as a way down the page, for when what is drawn anew takes el with it.
      place.down = s.h ? (at - top) / s.h : 0;
      return at - y;
    }
    const box = (place.pic && pictured(s)) || whole(s);
    return top + box.top + (place.down ?? place.fy ?? 0) * box.h + (place.over ?? 0) - y;
  }

  /* ---------- the one writer of the scroll ---------- */

  function shift(top, left = 0) {
    if (Math.abs(top) >= 0.5 || Math.abs(left) >= 0.5) target.scrollBy({ top: Math.round(top), left: Math.round(left), behavior: 'instant' });
    known = port.scrollTop;
  }

  /* ---------- keeping the place ---------- */

  const onLine = () => point(innerWidth / 2, view().line, true);
  // Whether a page shows something of its own, and not only the place it will have.
  const drawn = (s) => filled.has(s) && s.leaf.dataset.state === 'ok';
  // Drawn at the height it will keep, with a real part of it between the bars.
  function readable(s, v = view(), from = origin()) {
    const top = from + s.top;
    return drawn(s) && Math.min(top + s.h, v.bottom) - Math.max(top, v.top) >= Math.min(s.h, REAL) && sized(s);
  }
  // The place to keep: on the reading line if that page can be read; else on the nearest that can be, above first so
  // that the top of the one still to come stays; with none, on the line still if that page shows something, though not
  // yet at its height; or else the page named keeps its top.
  function reading() {
    const on = onLine();
    const v = view();
    const from = origin();
    const can = (s) => readable(s, v, from);
    const own = slots[on.n - 1];
    if (can(own)) return on;
    const other = slots.slice(0, on.n - 1).findLast(can) ?? slots.slice(on.n).find(can);
    if (!other && drawn(own) && !covered.has(own)) return on;
    if (!other) return { ...on, n: now, fy: 0, over: on.y - from - slots[now - 1].top, pic: false };
    const top = from + other.top;
    return { ...point(on.x, clamp(v.line, top, top + other.h), true), spare: true };
  }
  // Which page holds a noted place changes only once all is still. One noted across a change of what fills the pages is
  // where the reader was: another holds it while its own page is still to come, and it is remembered for a change back.
  function renote() {
    // Nor for a window not yet laid out for, where no page is at its height.
    if (!kept || pending || moving || fingers || widthChanged() || Math.abs(gap(kept)) > 1) return;
    if (kept.firm && drawn(slots[kept.n - 1])) return;
    const better = reading();
    if (better.n === kept.n || (kept.firm && !readable(slots[better.n - 1]))) return;
    kept = { ...better, origin: kept.firm ? kept : kept.origin };
  }
  function place() {
    if (run) return reading();
    // At the very top, what appears there is there to be seen.
    return aim ?? kept ?? (port.scrollTop <= 1 ? null : kept = reading());
  }

  function lay(stays) {
    const s = sizes();
    const waits = column.lay((n) => provider.box(n, s), Math.round(s.fit * zoom), stays);
    for (const one of covered.keys()) if (sized(one)) uncover(one);
    return waits;
  }
  const sized = (s) => provider.box(s.n, sizes()).h === s.h;
  // Shown before it has its height, it would be seen to move as it takes it. A picture is kept in place by itself.
  function cover(s, stood) {
    if (!drawn(s) || pictured(s) || sized(s)) return;
    covered.set(s, stood);
    s.leaf.classList.add('covered');
    s.face.append(...stood);
  }
  function uncover(s) {
    covered.get(s)?.forEach((el) => el.remove());
    covered.delete(s);
    s.leaf.classList.remove('covered');
  }

  const lowest = () => port.scrollHeight - (scroller ? port.clientHeight : innerHeight);
  function setTail(px) {
    if (px === tail) return;
    tail = px;
    column.el.style.paddingBottom = px ? `${px}px` : '';
  }
  // Keeps a scroll in reach that the pages have become too short for.
  function reach(top) {
    const short = Math.ceil(top - lowest());
    if (short > 0) setTail(tail + short);
  }

  const atFoot = () => port.scrollTop + (scroller ? port.clientHeight : innerHeight) >= port.scrollHeight - 2;
  // Whether an end of the scroll is in the way of going by px.
  const stopped = (by) => (by > 0 ? atFoot() : port.scrollTop <= 1);

  // Runs what may change sizes, and has the reader see the same thing at the same height in the same frame.
  // at: a point() to keep instead of the reading line, sideways too.
  // arrived: a page came to be of another height, and the reader asked for nothing.
  function hold(change, at, arrived = false) {
    // Off the screen there is no place to keep, and no width to lay out in.
    if (over || paper.matches || !column.el.isConnected) return change?.();
    notice();
    // Moved by a change nobody told of: putting that right now would be one more jump. A window of another width is
    // told of, if only a moment later.
    // Not so where there was no room to scroll to it: the place is kept for when there is.
    const off = kept ? gap(kept) : 0;
    if (!widthChanged() && Math.abs(off) > 1 && !stopped(off)) kept = null;
    const was = at ?? place();
    // Where they were sent may be further down than the scroll goes.
    const beyond = arrived && was ? Math.max(0, gap(was)) : 0;
    const result = change?.();
    pending = false;
    lay();
    column.el.style.width = scroll.wide ? `${column.width}px` : '';
    if (was) {
      let left = 0;
      if (at?.fx !== undefined) {
        const r = slots[at.n - 1].leaf.getBoundingClientRect();
        left = r.left + at.fx * r.width + at.beside - at.x;
      }
      if (arrived) reach(port.scrollTop + gap(was) - beyond);
      shift(gap(was), left);
      if (was !== aim && !run) kept = was;
    }
    return result;
  }

  // The shape of a page has turned out different. What is above the reading line waits for the reader to stand still,
  // since correcting the scroll stops a flick.
  function reshape() {
    notice();
    if (!moving && !fingers && !run) {
      hold(null, undefined, true);
      return;
    }
    const line = view().line - origin();
    // What is above the page that holds the place would move it, so that waits too.
    const was = run ? null : place();
    const held = was ? slots[was.n - 1].top : 0;
    const from = Math.min(port.scrollTop, lowest());
    pending = lay((s) => run || s.top <= line || s.top < held) || pending;
    if (from > lowest()) {
      reach(from);
      shift(from - port.scrollTop);
    }
  }

  /* ---------- the reader's own movement ---------- */

  // Told by where the scroll is, not only by its event, which comes a frame later: a page arriving in between would
  // take the reader back.
  function notice() {
    if (run || paper.matches || Math.abs(port.scrollTop - known) <= 1.5) return;
    known = port.scrollTop;
    // As a window turns, a browser may move the scroll by a little of its own.
    // A width that no resize ever tells of is not waited on for good.
    if (widthChanged()) {
      turning ||= performance.now();
      if (performance.now() - turning < 1000) return;
    }
    turns++;
    aim = kept = named = null;
    stir();
  }
  function stir() {
    // A slow scroll is told by where it was a frame or more ago: a movement only just begun has no such place.
    if (!moving) sample = { t: performance.now(), y: -Infinity };
    moving = true;
    rest('onscrollend' in window ? LOST_MS : STILL_MS);
  }
  function rest(ms) {
    clearTimeout(resting);
    resting = setTimeout(rested, ms);
  }
  function rested() {
    if (settle()) tell('still');
  }
  // Returns whether the reader has come to a stop.
  function settle() {
    if (over || fingers || run || !(moving || pending)) return false;
    clearTimeout(resting);
    moving = false;
    if (pending) hold(null, undefined, true);
    if (tail && origin() + column.height >= view().bottom && port.scrollTop <= lowest() - tail) setTail(0);
    look();
    return true;
  }

  function stopRun() {
    const { done } = run ?? {};
    run = null;
    done?.(false);
  }
  // The reader takes over from a page on its way.
  function takeOver() {
    if (!run) return;
    stopRun();
    turns++;
    aim = named = null;
    stir();
  }

  function onScroll() {
    if (run) return;
    // Due already, an ask would run before this scroll is looked at, for pages flying past.
    clearTimeout(asking);
    cancelAnimationFrame(settling);
    notice();
    frame ||= requestAnimationFrame(() => {
      frame = 0;
      look();
    });
  }

  function onTouch(e) {
    fingers = e.touches.length;
    // Heard on what was touched: once that has left the page with its picture, nothing reaches the window.
    for (const type of ['touchend', 'touchcancel']) e.target.addEventListener(type, lifted, { signal: events.signal });
  }
  function lifted(e) {
    fingers = e.touches.length;
    if (!fingers) rest(STILL_MS);
  }

  // Back from the layout for paper, which had the browser move the window.
  function printed() {
    if (paper.matches || over || !column.el.isConnected) return;
    const was = aim ?? kept;
    if (was) shift(gap(was));
    else known = port.scrollTop;
    hold();
    look();
  }

  /* ---------- going to a page ---------- */

  // To the top of page n, or fy of the way down it, or to el, at y in the window or else below the top bar;
  // foot, with that at the foot of the window; home, to the very start; spot, back to what place once told;
  // passing, with more to come, so that no stop is told of.
  // Resolves once there: true, or false if the reader or another go took over.
  function go(n, { jump = false, fy, el, y, foot, home = false, spot, passing = false } = {}) {
    if (over) return Promise.resolve(false);
    stopRun();
    const to = { n: clamp(n, 1, slots.length), fy, el, y, foot };
    // Gone back to, a spot is no page sent to: the counter goes by what is in view.
    if (spot) Object.assign(to, { fy: spot.fy, over: spot.over, pic: spot.pic, y: spot.y < view().bottom ? spot.y : view().line, back: true });
    // What stands above the first page is shown with it, where there is room for both.
    to.home = home || (to.n === 1 && !to.fy && !el && !foot && to.y === undefined && origin() + port.scrollTop + slots[0].top < innerHeight / 2);
    aim = to;
    kept = named = null;
    if (jump || calm()) {
      shift(gap(to));
      arrive(passing);
      return Promise.resolve(true);
    }
    // A far page is reached at once, all but the last of the way.
    const far = gap(to);
    if (Math.abs(far) > innerHeight * 1.6) shift(far - Math.sign(far) * innerHeight * 0.6);
    return new Promise((done) => {
      const own = run = { done, from: gap(to), start: performance.now() };
      const step = (t) => {
        if (run !== own || over) return;
        const k = clamp((t - own.start) / GO_MS, 0, 1);
        shift(gap(to) - own.from * (1 - k) ** 3);
        if (k < 1) {
          look();
          requestAnimationFrame(step);
        } else {
          run = null;
          arrive();
          done(true);
        }
      };
      requestAnimationFrame(step);
      look();
    });
  }
  function arrive(passing = false) {
    moving = true;
    // Under a finger it waits like everything else.
    if (fingers) look();
    else if (passing) settle();
    else rested();
  }

  /* ---------- what is in view ---------- */

  // The part of each page in view, with the column's top at from.
  function* shown(from, v) {
    for (const s of slots) {
      const top = from + s.top;
      yield { s, top, part: Math.min(top + s.h, v.bottom) - Math.max(top, v.top) };
    }
  }

  // A phone's window grows as its bars slide away, which the root element's height does not tell.
  const atEnd = () => port.scrollTop > 1 && atFoot();

  function look() {
    if (over || paper.matches || !provider) return;
    notice();
    const v = view();
    const from = origin();
    let most = null;
    let first = null;
    let last = null;
    for (const one of shown(from, v)) {
      const { s, top, part } = one;
      // Where none is in view, the nearest.
      if (!most || part > most.part) most = one;
      if (part > 0) {
        first ??= one;
        last = one;
      }
      if (top < v.bottom + innerHeight && top + s.h > v.top - innerHeight) fill(s);
      else if (filled.has(s) && !provider.keeps?.(s.n)) empty(s);
    }
    now = (aim?.back ? null : aim?.n) ?? named ?? (port.scrollTop <= 1 ? 1 : atEnd() ? slots.length : most.s.n);
    first ??= most;
    last ??= most;
    const into = ({ s, top }, y) => s.n - 1 + (s.h ? clamp((y - top) / s.h, 0, 1) : 0);
    if (!run) {
      renote();
      place();
    }
    seen = { first: first.s.n, last: last.s.n, from: into(first, v.top), to: into(last, v.bottom) };
    tell('move');
    schedule(v);
  }

  function fill(s) {
    provider.draw(s);
    if (filled.has(s)) return;
    filled.add(s);
    dressers.forEach((fn) => dress(s, fn));
  }
  function empty(s) {
    filled.delete(s);
    uncover(s);
    s.face.replaceChildren();
    s.key = '';
    s.layers.forEach((layer) => layer.remove());
    s.layers.clear();
  }
  function dress(s, fn) {
    const layer = h('div', { class: 'layer' });
    s.layers.get(fn)?.remove();
    s.layers.set(fn, layer);
    s.leaf.append(layer);
    fn(s.n, layer);
  }

  /* ---------- asking for pages ---------- */

  // Pages flown past are not asked for: only those where the reader stops, or that go by slowly.
  function schedule(v) {
    clearTimeout(asking);
    cancelAnimationFrame(settling);
    // A frame later: on a busy machine the time may be up with the next stretch of the scroll not yet told of.
    asking = setTimeout(() => { settling = requestAnimationFrame(ask); }, ASK_MS);
    const t = performance.now();
    if (!moving || t - sample.t < STEADY_MS) return;
    const y = port.scrollTop;
    if (Math.abs(y - sample.y) < (v.bottom - v.top) / 2) ask();
    sample = { t, y };
  }
  function ask() {
    if (over || paused || paper.matches || !provider) return;
    // A scroll not yet told of, as a slow machine has when an ask falls due: the pages there may be flying past, and
    // its own event asks in turn.
    if (Math.abs(port.scrollTop - known) > 1.5) return;
    const v = view();
    const list = new Set([now]);
    for (const { s, part } of shown(origin() - (run ? gap(aim) : 0), v)) if (part > 0) list.add(s.n);
    const last = Math.max(...list);
    const near = [last + 1, last + 2, Math.min(...list) - 1].filter((n) => n >= 1 && n <= slots.length);
    provider.want([...list, ...near], sizes());
  }

  /* ---------- presses ---------- */

  // Where the first click of a double one landed.
  let begun = null;

  function onClick(e) {
    // What was pressed may have gone, and the paper moved under the pointer, between the two.
    if (e.detail > 1 && !column.el.contains(begun)) return;
    const leaf = e.target.closest('.leaf');
    const s = slots.find((one) => one.leaf === leaf);
    if (!s || e.target.closest('button, a') || !provider.taps?.(s.n)) return;
    if (pressed && Math.hypot(e.clientX - pressed.x, e.clientY - pressed.y) > 5) return;
    tell('tap', point(e.clientX, e.clientY));
  }

  const listen = (on, type, fn) => on.addEventListener(type, fn, { passive: true, signal: events.signal });
  listen(target, 'scroll', onScroll);
  document.addEventListener('click', (e) => { if (e.detail <= 1) begun = e.target; }, { capture: true, signal: events.signal });
  listen(target, 'scrollend', rested);
  listen(paper, 'change', printed);
  // The note on a print may go only after that.
  listen(window, 'afterprint', printed);
  listen(target, 'wheel', (e) => { if (!e.ctrlKey && !e.metaKey) takeOver(); });
  listen(target, 'touchstart', onTouch);
  listen(target, 'touchmove', takeOver);
  listen(target, 'keydown', (e) => {
    if (SCROLL_KEYS.has(e.key) && !e.defaultPrevented && !e.target.closest?.('input, textarea, select, button')) takeOver();
  });
  listen(column.el, 'pointerdown', (e) => { pressed = { x: e.clientX, y: e.clientY }; });
  listen(column.el, 'click', onClick);

  const scroll = {
    el: column.el,
    // The page being read; the pages in view, as numbers and as places from 0 to the number of pages; the size.
    get now() { return now; },
    get seen() { return seen; },
    get z() { return zoom; },
    get turns() { return turns; },
    // Whether a page is wider than the room there is.
    get wide() { return column.width > room() + 1; },
    go,
    // The page before or after the one being read, or the one on its way.
    next(by) {
      const n = now + by;
      return n >= 1 && n <= slots.length ? go(n) : Promise.resolve(false);
    },
    point,
    // What is on the reading line, as a point().
    get place() { return onLine(); },
    hold,
    setZoom(z, at = onLine()) {
      if (over) return zoom;
      stopRun();
      // The gaps between pages do not grow, so this errs on the low side.
      const to = Math.min(z, zoom * TALLEST / Math.max(1, column.height));
      aim = kept = named = null;
      hold(() => {
        zoom = to;
        setTail(0);
      }, at);
      look();
      return zoom;
    },
    // Puts what a provider draws in the pages, and leaves the reader at the same place of the same page.
    use(next) {
      if (over) return next.end();
      // What was gone to leaves with what drew it: the reader is kept on the spot they see.
      if (aim?.el) {
        named = aim.n;
        aim = kept = null;
      }
      notice();
      // All is drawn anew, so it is the page on the line that is kept.
      const back = !aim && kept?.origin ? { ...kept.origin, fx: undefined } : undefined;
      if (provider && column.el.isConnected && port.scrollTop > 1) {
        if (!kept || kept.spare) kept = onLine();
        kept.firm = true;
      }
      hold(() => {
        setTail(0);
        [...filled].forEach(empty);
        unlisten?.();
        provider?.end();
        provider = next;
        unlisten = next.listen((n) => {
          if (over) return;
          const s = slots[n - 1];
          notice();
          // Noted before the page is drawn: what shows something now is what stays.
          if (!run && column.el.isConnected && !paper.matches) place();
          const stood = s && !drawn(s) ? [...s.face.children] : null;
          if (s && (filled.has(s) || provider.keeps?.(n))) fill(s);
          // A place noted before its page had a picture is noted again, on the picture.
          if (kept?.n === n && !kept.el && !kept.pic && pictured(s) && Math.abs(gap(kept)) <= 1 && point(kept.x, kept.y).n === n) kept = { ...point(kept.x, kept.y, true), origin: kept.origin };
          reshape();
          if (stood) cover(s, stood);
          look();
        });
        slots.filter((s) => provider.keeps?.(s.n)).forEach(fill);
      }, back);
      if (column.el.isConnected) look();
    },
    // Where each page near the window is, for glide() to start from.
    rects: () => new Map([...filled].map((s) => [s.n, s.leaf.getBoundingClientRect()])),
    glide(was) {
      if (calm()) return;
      for (const s of filled) {
        const to = s.leaf.getBoundingClientRect();
        const from = was.get(s.n);
        if (!to.width || to.bottom < 0 || to.top > innerHeight) continue;
        s.leaf.animate(from
          ? [{ transformOrigin: '0 0', transform: `translate(${from.left - to.left}px, ${from.top - to.top}px) scale(${from.width / to.width})` }, { transformOrigin: '0 0', transform: 'none' }]
          : [{ opacity: 0 }, { opacity: 1 }], { duration: 320, easing: EASE });
      }
    },
    // While something covers the pages, none is asked for, not even one already waiting its turn.
    pause() {
      paused = true;
      provider?.drop();
    },
    resume() {
      paused = false;
      look();
    },
    // To be called once the pages are on screen, and as the room for them changes.
    resize() {
      if (paper.matches) return;
      notice();
      const turned = widthChanged();
      // A phone's bars come and go with the scroll, which is no change of the window.
      if (turned || Math.abs(innerHeight - high) > 150) high = innerHeight;
      // They do so mid-flick, where putting a height right moves the page under the finger. Never before the first lay.
      if (!turned && column.height && (moving || fingers || run)) {
        pending = true;
        return;
      }
      const v = view();
      if (kept) {
        // A place pulled into a smaller window goes back to its height once there is room for it again.
        kept.rest ??= kept.y;
        kept.y = kept.rest < v.top || kept.rest > v.bottom ? v.line : kept.rest;
      }
      // Where they were sent may be below the window now, too.
      if (aim?.y > v.bottom) aim.y = v.line;
      hold(() => {
        if (!turned) return;
        setTail(0);
        // And once more after this, as a text can be measured only once its page has its width.
        lay();
      });
      if (!pinched()) {
        across = innerWidth;
        turning = 0;
      }
      look();
      // Once the caller is done: it may go to a page next, and only that one is to be asked for.
      queueMicrotask(ask);
    },
    on(type, fn) {
      ears[type].add(fn);
      return () => ears[type].delete(fn);
    },
    // Has fn(n, layer) fill a layer over each page as it comes near. Returns what fills them all anew.
    decorate(fn) {
      dressers.push(fn);
      const redo = () => filled.forEach((s) => dress(s, fn));
      redo();
      return redo;
    },
    end() {
      stopRun();
      over = true;
      events.abort();
      unlisten?.();
      provider?.end();
      cancelAnimationFrame(frame);
      cancelAnimationFrame(settling);
      clearTimeout(resting);
      clearTimeout(asking);
    },
  };
  return scroll;
}
