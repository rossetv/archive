// The place on Activity to come back to: how far the desk and "Everything lately" were scrolled, and what that showed.
import { parse, replace } from '../router.js';
import { getActivity, setActivity } from '../library/context.js';
import { A, inSight, scrolledBy, scrollOn } from './ui.js';

const ROWS = '[data-change], [data-k]';

// What the thing at or around el is found by when it is built anew.
export function nameOf(el) {
  const row = el.closest(ROWS);
  if (!row || row.closest('[data-own]')) return null;
  return row.dataset.change ? `[data-change="${CSS.escape(row.dataset.change)}"]` : `[data-k="${CSS.escape(row.dataset.k)}"]`;
}

// The place to go back to, or null for a visit that starts at the desk. Every entry Activity is drawn on is marked,
// which Back, Forward and a reload find again, and a link followed to Activity does not.
export function arrive() {
  const back = history.state?.activity;
  mark();
  return back ? getActivity() : null;
}
export const mark = (more) => replace(location.hash, { activity: true, ...more });

// box: what scrolls, the window, and so the desk, when none is given.
export function keepPlace(box = null) {
  const mine = A.st;
  if (!mine?.data || mine.left) return;
  const root = box ?? mine.desk;
  const inView = (name) => {
    const at = root.querySelector(name)?.getBoundingClientRect();
    return at && (inSight(box, at.top) || inSight(box, at.bottom)) ? [name, at.top] : null;
  };
  const y = scrolledBy(box);
  // The row pressed, then others in view, one of which holds the place should that one have gone. At the very top,
  // where WebKit may give a fraction, no row is held: what has arrived since is to be seen.
  const rows = y < 1 ? [] : [mine.pressed, ...[...root.querySelectorAll(ROWS)].map(nameOf)].filter(Boolean)
    .map(inView).filter(Boolean).slice(0, 5);
  Object.assign(mine.kept, box
    ? { lately: { y, rows }, show: mine.shown.show, count: mine.shown.count, from: mine.data.lately.entries.at(-1)?.at, open: [...mine.open] }
    : { desk: { y, rows } });
  setActivity({ ...mine.kept, settled: mine.settled });
}

// Puts root back as it stood. Rows coming into view take their own heights on the next frames.
export function goTo(root, { y, rows }, box = null) {
  (box ?? window).scrollTo(0, y);
  const settle = (frames) => {
    if (!root.isConnected) return;
    const found = rows.map(([name, top]) => [root.querySelector(name), top]).find(([el]) => el);
    if (found) scrollOn(box, found[0].getBoundingClientRect().top - found[1]);
    if (frames) requestAnimationFrame(() => settle(frames - 1));
  };
  settle(3);
}

// Whether next, as parse() gives it, is still Activity.
export const ours = (next) => Boolean(next.route) && ['activity', 'review'].includes(next.name);

// Back and Forward move the old page's scroll before it is taken down, so the place is kept here, ahead of that.
// keep: keeps every place that stands, the desk's and the open list's.
export function onPopstate(keep) {
  if (ours(parse())) return;
  keep();
  if (A.st) A.st.left = true;
}
