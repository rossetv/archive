// The lines of a list, moved by dragging them: with a mouse or a pen anywhere on a line, with a finger by the grip a
// closed line shows on a touch screen. Elsewhere on the line a finger scrolls the page.

import { zoomOf } from '../library/fly.js';

// How near the window's top or bottom scrolls it: clear of the app's bar and a phone's nav.
const EDGE = 110;
const SLOP = 4;
// Pixels scrolled each millisecond, for each pixel into the edge.
const SPEED = 0.0075;

// list's `.sb-line` children are the rows. onMove is given the row's old and new index.
export function reorder(list, { onMove }) {
  // A property, so that calling again after a redraw replaces the handler instead of adding one.
  list.onpointerdown = (down) => {
    const row = down.target.closest('.sb-line');
    const finger = down.pointerType === 'touch' && !down.target.closest('.grip');
    if (!row || row.matches('.open') || down.target.closest('.under-line') || finger || !down.isPrimary || down.button !== 0) return;
    // A press is still a press until the pointer has gone somewhere.
    const move = (e) => {
      if (e.pointerId !== down.pointerId || Math.hypot(e.clientX - down.clientX, e.clientY - down.clientY) <= SLOP) return;
      stop();
      drag(list, row, down, onMove);
    };
    const stop = () => {
      removeEventListener('pointermove', move);
      removeEventListener('pointerup', stop);
      removeEventListener('pointercancel', stop);
    };
    addEventListener('pointermove', move);
    addEventListener('pointerup', stop);
    addEventListener('pointercancel', stop);
  };
}

function scroller(el) {
  for (let at = el.parentElement; at; at = at.parentElement) if (/(auto|scroll)/.test(getComputedStyle(at).overflowY) && at.scrollHeight > at.clientHeight) return at;
  return document.scrollingElement;
}

function drag(list, row, down, onMove) {
  const rows = [...list.children].filter((el) => el.matches('.sb-line'));
  const from = rows.indexOf(row);
  const tops = rows.map((el) => el.offsetTop);
  const heights = rows.map((el) => el.offsetHeight);
  const size = heights[from];
  const least = tops[0] - tops[from];
  const most = tops.at(-1) + heights.at(-1) - tops[from] - size;
  const box = scroller(list);
  const startScroll = box.scrollTop;
  // The pointer is measured on screen, the lines in the list's own units.
  const zoom = zoomOf(list);
  const frameTop = () => (box === document.scrollingElement ? { top: 0, bottom: innerHeight } : box.getBoundingClientRect());
  let y = down.clientY;
  let to = from;
  let frame;
  let drawn;
  let owed = 0;

  const place = () => {
    const by = Math.max(least, Math.min(most, (y - down.clientY) / zoom + box.scrollTop - startScroll));
    const top = tops[from] + by;
    to = from;
    rows.forEach((_, i) => {
      const mid = tops[i] + heights[i] / 2;
      if (i < from && top < mid) to = Math.min(to, i);
      if (i > from && top + size > mid) to = Math.max(to, i);
    });
    rows.forEach((el, i) => {
      const aside = i > from && i <= to ? -size : i < from && i >= to ? size : 0;
      el.style.translate = el === row ? `0 ${by}px` : aside ? `0 ${aside}px` : '';
    });
  };

  const tick = (now) => {
    // By the time since the last frame, so that every screen scrolls alike; after a long pause it does not leap.
    const ms = Math.min(100, now - (drawn ?? now));
    drawn = now;
    // The panel was left or drawn again under the pointer.
    if (!row.isConnected) return end(false);
    const { top, bottom } = frameTop();
    const near = Math.min(0, y - Math.max(top, 0) - EDGE / 2) + Math.max(0, y - Math.min(bottom, innerHeight) + EDGE / 2);
    // Whole pixels only, as some browsers drop the rest: what is left over goes into the next step.
    owed = near ? owed + Math.max(-EDGE, Math.min(EDGE, near)) * SPEED * ms : 0;
    const step = Math.trunc(owed);
    owed -= step;
    if (step) box.scrollBy({ top: step, behavior: 'instant' });
    place();
    frame = requestAnimationFrame(tick);
  };

  const on = {
    pointermove: (e) => { y = e.clientY; },
    pointerup: (e) => {
      y = e.clientY;
      place();
      end(row.isConnected);
    },
    pointercancel: () => end(false),
    // The one a finger's press gives its first target passes through here as the row takes over.
    lostpointercapture: (e) => { if (e.target === row) end(false); },
  };
  const handle = (e) => { if (e.pointerId === down.pointerId) on[e.type](e); };

  const escape = (e) => {
    if (e.key !== 'Escape') return;
    e.preventDefault();
    e.stopImmediatePropagation();
    end(false);
  };

  function end(keep) {
    cancelAnimationFrame(frame);
    for (const type in on) row.removeEventListener(type, handle);
    removeEventListener('keydown', escape, true);
    row.classList.remove('dragged');
    list.classList.remove('sorting');
    for (const el of rows) el.style.translate = '';
    if (keep && to !== from) onMove(from, to);
  }

  row.setPointerCapture(down.pointerId);
  for (const type in on) row.addEventListener(type, handle);
  addEventListener('keydown', escape, true);
  row.classList.add('dragged');
  list.classList.add('sorting');
  frame = requestAnimationFrame(tick);
}
