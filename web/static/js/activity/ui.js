// What the parts of the Activity screen share.
import { getActivity, setActivity } from '../library/context.js';
import { onceSeen } from '../dom.js';
import { zoomOf } from './motion.js';

// The screen as it is now shown; st is null once the person has left it.
export const A = { st: null };

// How many entries of "Everything lately" are asked for at a time.
export const PAGE = 30;

// The widths at which the desk holds less, or is one column.
export const narrow = matchMedia('(width < 900px)');
export const middle = matchMedia('(900px <= width < 1180px)');

// Held mail, the top one first. That one stays on top for as long as it is held, since it is being read: what arrives
// lies beneath it. It is in no collection yet, so only someone who sees them all is shown it.
export function lettersOf(st) {
  const { ctx, data } = st;
  if (!ctx.isAdmin() || ctx.me().all_collections === false) return [];
  const top = data.held.find((m) => m.id === st.letter) ?? data.held[0];
  st.letter = top?.id;
  return top ? [top, ...data.held.filter((m) => m !== top)] : [];
}
export const rulesOf = ({ ctx, data }) => (ctx.can('manage_settings') ? data.rules_need : []);

// Drops a press meant for what stood there a moment ago: one that comes sooner than anybody reads, or the second
// click of a double click. For what is pressed in the pile's place, on the envelopes and in what has just opened.
export const guarded = (fn) => (e) => {
  const age = (e?.timeStamp ?? performance.now()) - (A.st?.since ?? 0);
  if (age < 350 || (e?.detail > 1 && age < 1000)) return undefined;
  return fn(e);
};
// Starts that moment anew: until it is seen, every press is meant for what stood there before.
export function newlyThere() {
  const { st } = A;
  if (!st) return;
  // Of two calls before a paint, only the later one says when.
  const call = st.newly = {};
  st.since = Infinity;
  onceSeen(() => { if (st.newly === call) st.since = performance.now(); });
}

// Counts what this person has settled since opening Activity: 1 for an answer, a filing or a discard, -1 for its
// Undo, also where that comes once Activity has been left.
export function settled(by) {
  const add = (n) => Math.max(0, (n || 0) + by);
  if (A.st) A.st.settled = add(A.st.settled);
  else if (getActivity()) setActivity({ ...getActivity(), settled: add(getActivity().settled) });
}

const key = (el) => el.dataset.key || `${el.tagName} ${el.className}`;
const typing = (el) => el.contains(document.activeElement) && document.activeElement.matches('input');
// In use: the person is on it, or has typed something that has not been sent.
const inUse = (el) => el.contains(document.activeElement) || [...el.querySelectorAll('input')].some((i) => i.value !== i.defaultValue);

export const REACHABLE = 'a[href], button:not(:disabled)';

// Gives the keyboard to what now stands where the thing it was on stood, or failing that before it.
function focusNear(shown, at) {
  const all = [...shown.children];
  let to = [...all.slice(at), ...all.slice(0, at).reverse()]
    .map((el) => (el.matches(REACHABLE) ? el : el.querySelector(REACHABLE))).find(Boolean);
  if (!to) {
    to = shown.closest('.column, .dk-open, .dk-desk')?.querySelector('h1, h2');
    if (to) to.tabIndex = -1;
  }
  to?.focus({ preventScroll: true });
}

// Brings what is shown up to date in place: an unchanged element stays, and so does one in use, though it
// goes once the server no longer has it and nothing is being typed in it. One marked data-box is gone into, child by
// child; one marked data-own is never touched; one marked data-as is built anew when that changes, in use or not.
export function patch(shown, fresh) {
  // What stands for the thing that had the keyboard, where that was built anew.
  let refocus = null;
  let rowGone = false;
  const was = new Map([...shown.children].map((el) => [key(el), el]));
  const next = [...fresh.children].map((el) => {
    const old = was.get(key(el));
    if (!old) return el;
    was.delete(key(el));
    if ('own' in old.dataset) return old;
    if ('box' in el.dataset && 'box' in old.dataset) {
      if (old.className !== el.className) old.className = el.className;
      patch(old, el);
      return old;
    }
    // A card that says what it was built from is replaced when that changes, in use or not.
    if (el.dataset.as) {
      if (old.dataset.as === el.dataset.as) return old;
      // A button is known by what it does, since its label may have changed; a row is itself what had it.
      if (old === document.activeElement) refocus = el;
      else if (old.contains(document.activeElement)) {
        const { act, f } = document.activeElement.dataset;
        refocus = el.querySelector(f ? `[data-f="${CSS.escape(f)}"]` : `[data-act="${CSS.escape(act)}"]`);
      }
      return el;
    }
    return old.isEqualNode(el) || inUse(old) ? old : el;
  });
  const kept = new Set(next);
  let lost = -1;
  [...shown.children].forEach((el, i) => {
    if (kept.has(el) || typing(el)) return;
    if (el.matches('.dk-doc') && el === document.activeElement) rowGone = true;
    else if (el.contains(document.activeElement)) lost = i;
    el.remove();
  });
  next.forEach((el, i) => {
    // Moving an element drops its focus, so the ones before it move past it instead.
    while (shown.children[i] !== el && el.parentNode === shown && el.contains(document.activeElement)) shown.insertBefore(shown.children[i], el.nextSibling);
    if (shown.children[i] !== el) shown.insertBefore(el, shown.children[i] || null);
  });
  refocus?.focus({ preventScroll: true });
  // The row beside one that has gone is another document, which Enter would open unawares.
  const heading = !refocus && rowGone && shown.parentElement.querySelector(':scope > h2, :scope > div > h2');
  if (heading) {
    heading.tabIndex = -1;
    heading.focus({ preventScroll: true });
  }
  if (lost >= 0 && !shown.contains(document.activeElement)) focusNear(shown, lost);
}

// The rows that hold a place. What has its own drawing is one thing, whatever is in it.
const ROWS = '.chg-line, .chg-row, [data-k], [data-own]';
const inside = (el) => el.parentElement?.closest('[data-own]');

// What scrolls: a box, or the window when none is given.
const topOf = (box) => (box ? box.getBoundingClientRect().top : 0);
const heightOf = (box) => (box ? box.clientHeight * zoomOf(box) : innerHeight);
export const scrolledBy = (box) => (box ? box.scrollTop : scrollY);
// by is as measured on screen.
export const scrollOn = (box, by) => (box ?? window).scrollBy(0, by / zoomOf(box));
// Whether something at top stands in what the box shows.
export const inSight = (box, top) => top >= topOf(box) && top < topOf(box) + heightOf(box);

// What stands in the middle of the screen is what is being read.
function reading(shown, box) {
  const { x, width } = shown.getBoundingClientRect();
  const at = document.elementFromPoint(x + width / 2, topOf(box) + heightOf(box) / 2);
  if (!at || !shown.contains(at)) return [];
  const found = at.closest('[data-own]') ?? at.closest('[data-k]');
  return found ? [found] : [];
}

// Runs a change to the screen with what is being read left where it is. The browser's own scroll anchoring
// does not do that just after an upload. box: what scrolls, the window when none is given.
export function hold(shown, change, box = null) {
  const scrolled = scrolledBy(box) > 0;
  // Failing that, what is first in view. Rows before headings: what is added under one must not push them down.
  const inView = scrolled ? [ROWS, 'h2'].flatMap((what) => [...shown.querySelectorAll(what)])
    .filter((el) => !inside(el) && inSight(box, el.getBoundingClientRect().top)) : [];
  // What has no box of its own, such as one that only wraps, measures 0 wherever it is.
  const seen = scrolled ? [...reading(shown, box), ...inView].filter((el) => el.getClientRects().length).map((el) => {
    // One built anew is known by its name.
    const name = el.dataset.k && `[data-k="${CSS.escape(el.dataset.k)}"]`;
    return [() => (el.isConnected ? el : name && shown.querySelector(name)), el.getBoundingClientRect().top];
  }) : [];
  // A change whose button is waiting on this drawing comes first, though its row may be built anew.
  const pressed = shown.querySelector('[data-change] [aria-busy]')?.closest('[data-change]');
  const top = pressed?.getBoundingClientRect().top;
  if (scrolled && pressed && inSight(box, top)) {
    const id = CSS.escape(pressed.dataset.change);
    seen.unshift([() => shown.querySelector(`[data-change="${id}"]`), top]);
  }
  change();
  for (const [find, was] of seen) {
    const now = find();
    if (now) { scrollOn(box, now.getBoundingClientRect().top - was); return; }
  }
}
