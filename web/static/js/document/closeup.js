// The paper close up: the same scroll of all the pages over the whole window, only larger.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { sheet } from '../sheet.js';
import { layer } from './keys.js';
import { frames } from './marks.js';
import { pictures } from './pictures.js';
import { pageScroll } from './scroll.js';

const STEPS = [0.5, 0.75, 1, 1.25, 1.5, 2, 3, 4];
const MOST = STEPS.at(-1);
const LINE = 40;
// A wheel tells no end of a gesture.
const WHEEL_END_MS = 160;

const clamp = (v, low, high) => Math.min(high, Math.max(low, v));
const span = ([a, b]) => Math.hypot(a.clientX - b.clientX, a.clientY - b.clientY);
const middle = ([a, b]) => [(a.clientX + b.clientX) / 2, (a.clientY + b.clientY) / 2];

let context = null;
let open = null;
// When a press closed it: the second click of a double click must not open it again.
let pressedShut = -Infinity;

export const closeupOpen = () => open !== null;
export const closeCloseup = () => open?.close();

// point: a point() of the page's scroll; without one, the middle of the window. A gesture opens it at the normal
// size, to take it from there.
export function openCloseup(point, gesture = false) {
  const { st, scroll: main } = context ?? {};
  if (open || !main || st.mode === 'text' || !st.doc.pages) return;
  open = view(point ?? main.point(innerWidth / 2, innerHeight / 2), gesture);
}

function view(from, gesture) {
  const { st, scroll: main, pages: store, wide } = context;
  const doc = st.doc;
  const box = main.el.parentElement;
  const events = new AbortController();
  let idle = 0;
  let pinch = null;
  // The spot a press asked to be left at.
  let pressed = null;
  // The spot the last gesture held, kept while the pointer rests and the view is as that left it: a paper narrower
  // than the window stands in the middle, so by then something else may be under the pointer.
  let held = null;

  const tool = (label, content, fn) => h('button', { type: 'button', class: 'tool', 'aria-label': label, onclick: fn }, content);
  const out = tool('Smaller', h('span', { class: 'sign', 'aria-hidden': 'true' }, '−'), () => step(-1));
  const inn = tool('Larger', icon('plus'), () => step(1));
  const percent = h('span', { class: 'percent', role: 'status' });
  const count = h('span', { class: 'count' });
  // The counter follows the scroll; what is read out waits until the paper rests.
  const said = h('span', { class: 'vh', 'aria-live': 'polite' });
  const pad = h('div', { class: 'closeup-pad' });
  const scroller = h('div', { class: 'closeup-scroll', tabindex: '0', role: 'group', 'aria-label': 'Pages, enlarged' }, pad);
  const bar = h('div', { class: 'bar glass dense fit' }, out, percent, inn,
    h('button', { type: 'button', class: 'tool whole', onclick: () => whole() }, 'Whole page'),
    doc.pages > 1 && count, h('span', { class: 'sep' }), tool('Close', icon('close'), () => shut()));
  const content = h('div', { class: 'closeup' }, scroller, bar, doc.pages > 1 && said);

  main.pause();
  const was = main.rects();
  // What opened it may be far above what is being read by the time it closes.
  const dialog = sheet(content, { label: 'Close up', onClose, stay: true });
  dialog.panel.classList.add('closeup-panel');
  const over = dialog.panel.parentElement;

  const edges = () => getComputedStyle(pad);
  const room = () => scroller.clientWidth - parseFloat(edges().paddingLeft) - parseFloat(edges().paddingRight);
  // offsetTop is where the bar rests; its rect is not, while it rises into place.
  const inset = () => ({ top: parseFloat(edges().paddingTop), bottom: scroller.getBoundingClientRect().bottom - bar.offsetTop + 8 });
  // 100% is the size of the page under this one.
  const scroll = pageScroll({ doc, scroller, inset, fit: () => box.clientWidth, room });
  pad.append(scroll.el);
  const unframe = frames(scroll);
  const shown = pictures(doc, store);
  scroll.use({ ...shown, box: (n, sizes) => shown.box(n, { ...sizes, room: sizes.fit }) });
  scroll.resize();

  // The size at which all of the page being read is in the window.
  function least() {
    const leaf = scroll.el.children[scroll.now - 1].firstChild;
    const { top, bottom } = inset();
    return Math.min(1, scroll.z * Math.min(room() / leaf.offsetWidth, (scroller.clientHeight - top - bottom) / leaf.offsetHeight));
  }

  // Said on every scroll, and a write restyles the whole page, so only what has changed is written.
  const write = (el, text) => { if (el.textContent !== text) el.textContent = text; };
  function say(z = scroll.z) {
    write(percent, `${Math.round(z * 100)}%`);
    write(count, `${scroll.now} of ${doc.pages}`);
    for (const [button, off] of [[out, z <= least() + 0.001], [inn, z >= MOST - 0.001]]) {
      // A button switched off drops the focus, and the keys with it.
      if (off && document.activeElement === button) scroller.focus({ preventScroll: true });
      if (button.disabled !== off) button.disabled = off;
    }
    scroller.classList.toggle('pans', scroller.scrollHeight > scroller.clientHeight || scroller.scrollWidth > scroller.clientWidth);
  }

  const centre = () => {
    const r = scroller.getBoundingClientRect();
    return scroll.point(r.left + r.width / 2, r.top + r.height / 2);
  };
  function resizeTo(z) {
    finish();
    scroll.setZoom(z, centre());
    say();
  }
  function step(by) {
    const next = by > 0 ? STEPS.find((s) => s > scroll.z * 1.001) : STEPS.findLast((s) => s < scroll.z * 0.999);
    resizeTo(clamp(next ?? (by > 0 ? MOST : 0), least(), MOST));
  }
  function whole() {
    finish();
    const n = scroll.now;
    scroll.setZoom(least(), centre());
    scroll.go(n, { jump: true });
    say();
  }

  /* ---------- gestures: scaled as they go, laid out at their end ---------- */

  const asIs = () => `${scroller.scrollLeft} ${scroller.scrollTop} ${scroll.z}`;
  const hold = (at, x, y) => { held = { at, x, y, view: asIs() }; };

  function begin(x, y) {
    finish();
    const at = held?.view === asIs() && Math.hypot(x - held.x, y - held.y) <= 4 ? held.at : scroll.point(x, y);
    // It grows about where that spot is now, and is carried to the pointer.
    const leaf = scroll.el.children[at.n - 1].firstChild.getBoundingClientRect();
    const from = [leaf.left + at.fx * leaf.width + at.beside, leaf.top + at.fy * leaf.height + at.over];
    const r = scroll.el.getBoundingClientRect();
    scroll.el.style.transformOrigin = `${from[0] - r.left}px ${from[1] - r.top}px`;
    pinch = { at, x, y, from, k: 1, low: Math.min(least(), scroll.z) / scroll.z, high: MOST / scroll.z };
  }
  // by: how much larger than at the start; x, y: where the spot held is now.
  function stretch(by, x = pinch.x, y = pinch.y) {
    Object.assign(pinch, { k: clamp(by, pinch.low, pinch.high), to: [x, y] });
    scroll.el.style.transform = `translate(${x - pinch.from[0]}px, ${y - pinch.from[1]}px) scale(${pinch.k})`;
    say(scroll.z * pinch.k);
  }
  function finish() {
    clearTimeout(idle);
    if (!pinch) return;
    const { at, x, y, k, to } = pinch;
    pinch = null;
    scroll.el.style.transform = scroll.el.style.transformOrigin = '';
    // Nothing to lay out anew, which would also stop a page on its way.
    if (!to || (k === 1 && to[0] === x && to[1] === y)) return;
    scroll.setZoom(scroll.z * k, { ...at, x: to[0], y: to[1] });
    hold(at, ...to);
    say();
  }

  // Scrolled or resized since it opened; if not, the page under it is left exactly as it was.
  const size = gesture ? 1 : wide.matches ? 2 : 2.4;
  scroll.setZoom(clamp(size, least(), MOST), from);
  const started = [scroller.scrollLeft, scroller.scrollTop, scroll.z];
  const moved = () => Math.abs(scroller.scrollLeft - started[0]) > 1 || Math.abs(scroller.scrollTop - started[1]) > 1 || scroll.z !== started[2];
  // A gesture measures the pages where they stand, not on their way there, and takes the spot it found under the
  // pointer before the paper moved to the middle.
  if (gesture) hold(from, from.x, from.y);
  else scroll.glide(was);
  say();
  scroller.focus({ preventScroll: true });
  // No ring for the focus it opens with, which some browsers draw even after a press; it shows once come back to.
  scroller.classList.add('as-opened');
  scroller.addEventListener('blur', () => scroller.classList.remove('as-opened'), { once: true });
  scroll.on('move', () => say(pinch ? scroll.z * pinch.k : scroll.z));
  scroll.on('still', () => write(said, `Page ${scroll.now} of ${doc.pages}`));
  scroll.on('tap', (p) => {
    pressed = p;
    pressedShut = performance.now();
    shut();
  });

  /* ---------- a mouse drags; fingers and trackpads scroll by themselves ---------- */

  let drag = null;
  let dragged = false;
  const on = (el, type, fn, options) => el.addEventListener(type, fn, { signal: events.signal, ...options });
  on(scroller, 'pointerdown', (e) => {
    dragged = false;
    // Past the client size is a scrollbar.
    if (e.pointerType !== 'mouse' || e.button !== 0 || e.target.closest('button')
      || (e.target === scroller && (e.offsetX >= scroller.clientWidth || e.offsetY >= scroller.clientHeight))) return;
    // Or the browser drags the picture away, or selects it.
    e.preventDefault();
    scroller.focus({ preventScroll: true });
    drag = { x: e.clientX, y: e.clientY, left: scroller.scrollLeft, top: scroller.scrollTop };
  });
  on(scroller, 'pointermove', (e) => {
    if (!drag) return;
    if (!dragged && Math.hypot(e.clientX - drag.x, e.clientY - drag.y) <= 4) return;
    if (!dragged) {
      dragged = true;
      scroller.setPointerCapture(e.pointerId);
      scroller.classList.add('dragging');
    }
    scroller.scrollTo({ left: drag.left + drag.x - e.clientX, top: drag.top + drag.y - e.clientY, behavior: 'instant' });
  });
  const drop = () => { drag = null; scroller.classList.remove('dragging'); };
  on(scroller, 'pointerup', drop);
  on(scroller, 'lostpointercapture', drop);
  // Ahead of the pages' own listener: the second click of the double click that opened it is no press. A drag's
  // click goes to the scroller, which holds the pointer by then.
  on(scroller, 'click', (e) => { if (e.detail > 1) e.stopPropagation(); }, { capture: true });

  /* ---------- keys ---------- */

  function moveBy(left, top) {
    scroller.scrollBy({ left, top, behavior: 'instant' });
  }
  const sideways = (by) => () => {
    if (scroll.wide) moveBy(by * LINE * 2, 0);
    else scroll.next(by);
  };
  // With the focus on it the scroller moves itself.
  const down = (by) => (e) => (e.target === scroller ? false : moveBy(0, by()));
  const screen = () => scroller.clientHeight * 0.9;
  const keys = layer({
    '+': () => step(1),
    '=': () => step(1),
    '-': () => step(-1),
    0: () => shut(),
    ArrowLeft: sideways(-1),
    ArrowRight: sideways(1),
    k: () => { scroll.next(-1); },
    j: () => { scroll.next(1); },
    Home: () => { scroll.go(1, { home: true }); },
    End: () => { scroll.go(doc.pages, { fy: 1, y: scroller.getBoundingClientRect().bottom - inset().bottom }); },
    ArrowUp: down(() => -LINE),
    ArrowDown: down(() => LINE),
    PageUp: down(() => -screen()),
    PageDown: down(screen),
    // Space on a button presses it.
    ' ': (e) => (e.target === scroller || e.target.closest('button') ? false : moveBy(0, screen())),
  }, { over });

  on(window, 'resize', () => {
    finish();
    scroll.resize();
    say();
  });
  const gone = gestures(over, events.signal);

  function onClose() {
    finish();
    // Its pictures are still where they were, out of sight.
    const at = moved() ? pressed ?? centre() : null;
    const rects = scroll.rects();
    events.abort();
    gone();
    keys();
    unframe();
    scroll.end();
    open = null;
    main.resume();
    if (!at) return;
    main.go(at.n, { jump: true, fy: at.fy, y: at.y - at.over });
    main.glide(rects);
  }
  const shut = () => dialog.close();

  return {
    close: shut,
    get now() { return scroll.now; },
    wheel(e) {
      const by = e.deltaY * (e.deltaMode === 1 ? 16 : e.deltaMode === 2 ? innerHeight : 1);
      if (!pinch) begin(e.clientX, e.clientY);
      // A notch of a mouse's wheel is many times a trackpad's step.
      stretch(pinch.k * Math.exp(-clamp(by, -30, 30) / 100));
      clearTimeout(idle);
      idle = setTimeout(finish, WHEEL_END_MS);
    },
    begin,
    stretch: (by, x, y) => { if (pinch) stretch(by, x, y); },
    finish,
  };
}

// Ctrl or Cmd with the wheel, a trackpad's pinch and two fingers, on el. Over the normal page (opening is given)
// they open the view; two fingers there stay the browser's own zoom. Returns what forgets the fingers.
function gestures(el, signal, opening = null) {
  let fingers = 0;
  let safari = false;
  let span0 = 0;
  const on = (type, fn) => el.addEventListener(type, fn, { passive: false, signal });
  const enter = (e) => {
    if (opening && !open) opening(e);
    return open;
  };

  on('wheel', (e) => {
    if (!(e.ctrlKey || e.metaKey)) return;
    if (safari) {
      e.preventDefault();
      return;
    }
    const view = enter(e);
    if (!view) return;
    e.preventDefault();
    view.wheel(e);
  });
  // Safari on a Mac tells of a trackpad's pinch by these as well as by the wheel; on a touch screen, of fingers.
  on('gesturestart', (e) => {
    if (fingers) {
      if (!opening) e.preventDefault();
      return;
    }
    const view = enter(e);
    if (!view) return;
    e.preventDefault();
    safari = true;
    view.begin(e.clientX, e.clientY);
  });
  on('gesturechange', (e) => {
    if (safari || !opening) e.preventDefault();
    if (safari) open?.stretch(e.scale);
  });
  on('gestureend', (e) => {
    if (!safari) return;
    e.preventDefault();
    safari = false;
    open?.finish();
  });
  on('touchstart', (e) => {
    fingers = e.touches.length;
    if (opening || fingers !== 2) return;
    span0 = span(e.touches);
    open?.begin(...middle(e.touches));
  });
  on('touchmove', (e) => {
    if (opening || e.touches.length !== 2 || !span0) return;
    e.preventDefault();
    open?.stretch(span(e.touches) / span0, ...middle(e.touches));
  });
  const lifted = (e) => {
    fingers = e.touches.length;
    if (opening || fingers > 1 || !span0) return;
    span0 = 0;
    open?.finish();
  };
  on('touchend', lifted);
  on('touchcancel', lifted);
  return () => {
    fingers = 0;
    safari = false;
  };
}

export function mountCloseup(given) {
  const { scroll } = given;
  if (!scroll) return () => {};
  context = given;
  const events = new AbortController();
  const off = scroll.on('tap', (point) => {
    if (performance.now() - pressedShut > 500) openCloseup(point);
  });
  gestures(scroll.el, events.signal, (e) => {
    const leaf = e.target.closest?.('.leaf');
    if (leaf) openCloseup(scroll.point(e.clientX, e.clientY), true);
  });
  return () => {
    const { st } = given;
    // Pages built anew go where this was looking.
    if (open && st.doc?.pages) st.page = Math.min(open.now, st.doc.pages);
    closeCloseup();
    off();
    events.abort();
    if (context === given) context = null;
  };
}
