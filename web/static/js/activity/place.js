// The place on Activity to come back to: what was shown, what was open, and where the row last pressed stood.
import { parse, replace } from '../router.js';
import { getActivity, setActivity } from '../library/context.js';
import { A } from './ui.js';

const ROWS = 'a.entry, [data-change], .li';

// What the row at or around el is found by in a list built anew.
export function nameOf(el) {
  const row = el.closest(ROWS);
  if (row?.dataset.change) return `[data-change="${CSS.escape(row.dataset.change)}"]`;
  const part = row?.closest('.sect[data-key]');
  return part && row.dataset.key ? `.sect[data-key="${part.dataset.key}"] [data-key="${CSS.escape(row.dataset.key)}"]` : null;
}

// Whether the page's own way back to the list was taken, which adds a history entry like any other link.
let returning = false;
export const wayBack = () => { returning = true; };

// The place to go back to, or null for a visit that starts at the top. Every entry Activity is drawn on is marked,
// which Back, Forward and a reload find again, and a link followed to Activity does not.
export function arrive() {
  const back = returning || history.state?.activity;
  returning = false;
  replace(location.hash, { activity: true });
  return back ? getActivity() : null;
}

export function keepPlace() {
  const mine = A.st;
  if (!mine?.data || mine.left || mine.mail) return;
  const inView = (name) => {
    const box = mine.root.querySelector(name)?.getBoundingClientRect();
    return box && box.bottom > 0 && box.top < innerHeight ? [name, box.top] : null;
  };
  // The row pressed, then others in view, one of which holds the place should that one have gone. At the very top,
  // where WebKit may give a fraction, no row is held: what has arrived since is to be seen.
  const rows = scrollY < 1 ? [] : [mine.pressed, ...[...mine.root.querySelectorAll(ROWS)].map(nameOf)].filter(Boolean)
    .map(inView).filter(Boolean).slice(0, 5);
  setActivity({ show: mine.shown.show, count: mine.shown.count, from: mine.data.lately.entries.at(-1)?.at, open: [...mine.open], y: scrollY, rows });
}

// Puts the list back as it stood. Rows coming into view take their own heights on the next frames.
export function goTo(root, place) {
  scrollTo(0, place.y);
  const settle = (frames) => {
    if (!root.isConnected) return;
    const found = place.rows.map(([name, top]) => [root.querySelector(name), top]).find(([el]) => el);
    if (found) scrollBy(0, found[0].getBoundingClientRect().top - found[1]);
    if (frames) requestAnimationFrame(() => settle(frames - 1));
  };
  settle(3);
}

// Back and Forward move the old page's scroll before it is taken down, so the place is kept here, ahead of that.
export function onPopstate() {
  const { name, params } = parse();
  if (name === 'activity' && !params.mail) return;
  keepPlace();
  if (A.st) A.st.left = true;
}
