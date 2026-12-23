// Rows of a list, moved by dragging their handles.

// How near the window's top or bottom scrolls it: clear of the app's bar, the save bar and a phone's nav.
const EDGE = 110;
const SLOP = 4;
// Pixels scrolled each millisecond, for each pixel into the edge.
const SPEED = 0.0075;

// The card's .rule children are the rows, each with a .grip. onMove is given the row's old and new index.
export function reorder(card, { onMove }) {
  // A property, so that calling again after a redraw replaces the handler instead of adding one.
  card.onpointerdown = (e) => {
    const grip = e.target.closest('.grip');
    if (!grip || !e.isPrimary || e.button !== 0 || card.classList.contains('sorting')) return;
    e.preventDefault();
    drag(card, grip, e, onMove);
  };
}

function drag(card, grip, down, onMove) {
  const rows = [...card.children].filter((el) => el.matches('.rule'));
  const row = grip.closest('.rule');
  const from = rows.indexOf(row);
  const tops = rows.map((el) => el.offsetTop);
  const heights = rows.map((el) => el.offsetHeight);
  const size = heights[from];
  const least = tops[0] - tops[from];
  const most = tops.at(-1) + heights.at(-1) - tops[from] - size;
  const startScroll = scrollY;
  let y = down.clientY;
  let to = from;
  // A press near an edge must not scroll before the pointer has gone anywhere.
  let moved = false;
  // Nor may the edge it was picked up beside, until the pointer has left it or headed for it.
  let upward = down.clientY >= EDGE;
  let downward = down.clientY <= innerHeight - EDGE;
  let frame;
  let drawn;
  let owed = 0;

  const place = () => {
    const by = Math.max(least, Math.min(most, y - down.clientY + scrollY - startScroll));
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
    // The page was left or drawn again under the pointer.
    if (!row.isConnected) return end(false);
    if (moved) {
      const near = (upward ? Math.min(0, y - EDGE) : 0) + (downward ? Math.max(0, y - innerHeight + EDGE) : 0);
      // Whole pixels only, as some browsers drop the rest: what is left over goes into the next step.
      owed = near ? owed + Math.max(-EDGE, Math.min(EDGE, near)) * SPEED * ms : 0;
      const step = Math.trunc(owed);
      owed -= step;
      // CSS may make scrolling smooth, which a step each frame would keep restarting.
      if (step) scrollBy({ top: step, behavior: 'instant' });
      place();
    }
    frame = requestAnimationFrame(tick);
  };

  const follow = (e) => {
    y = e.clientY;
    moved ||= Math.abs(y - down.clientY) > SLOP;
    upward ||= y >= EDGE || y < down.clientY - SLOP;
    downward ||= y <= innerHeight - EDGE || y > down.clientY + SLOP;
  };

  const on = {
    pointermove: follow,
    pointerup: (e) => {
      follow(e);
      if (moved) place();
      end(row.isConnected);
    },
    pointercancel: () => end(false),
    lostpointercapture: () => end(false),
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
    for (const type in on) grip.removeEventListener(type, handle);
    removeEventListener('keydown', escape, true);
    row.classList.remove('dragged');
    card.classList.remove('sorting');
    for (const el of rows) el.style.translate = '';
    if (keep && to !== from) onMove(from, to);
  }

  grip.setPointerCapture(down.pointerId);
  for (const type in on) grip.addEventListener(type, handle);
  addEventListener('keydown', escape, true);
  row.classList.add('dragged');
  card.classList.add('sorting');
  frame = requestAnimationFrame(tick);
}
