// What the parts of the Activity screen share.
import { h } from '../dom.js';

// The screen as it is now shown; st is null once the person has left it.
export const A = { st: null };

export const count = (text) => h('span', { class: 'fn t3 count-note' }, text);

const key = (el) => el.dataset.key || `${el.tagName} ${el.className}`;
const typing = (el) => el.contains(document.activeElement) && document.activeElement.matches('input');
// In use: the person is on it, or has typed something that has not been sent.
const inUse = (el) => el.contains(document.activeElement) || [...el.querySelectorAll('input')].some((i) => i.value !== i.defaultValue);

export const REACHABLE = 'a[href], button:not(:disabled)';

// Gives the keyboard to what now stands where the thing it was on stood, or failing that before it.
export function focusNear(shown, at) {
  const all = [...shown.children];
  let to = [...all.slice(at), ...all.slice(0, at).reverse()]
    .map((el) => (el.matches(REACHABLE) ? el : el.querySelector(REACHABLE))).find(Boolean);
  if (!to) {
    to = shown.closest('.column')?.querySelector('h1');
    if (to) to.tabIndex = -1;
  }
  to?.focus({ preventScroll: true });
}

// Brings what is shown up to date in place: an unchanged element stays, and so does one in use, though it
// goes once the server no longer has it and nothing is being typed in it.
export function patch(shown, fresh) {
  // What stands for the thing that had the keyboard, where that was built anew.
  let refocus = null;
  let rowGone = false;
  const was = new Map([...shown.children].map((el) => [key(el), el]));
  const next = [...fresh.children].map((el) => {
    const old = was.get(key(el));
    if (!old) return el;
    was.delete(key(el));
    if ('box' in el.dataset && 'box' in old.dataset) {
      patch(old, el);
      return old;
    }
    // A card that says what it was built from is replaced when that changes, in use or not.
    if (el.dataset.as) {
      if (old.dataset.as === el.dataset.as) return old;
      // A button is known by what it does, since its label may have changed; a row is itself what had it.
      if (old === document.activeElement) refocus = el;
      else if (old.contains(document.activeElement)) refocus = el.querySelector(`[data-act="${document.activeElement.dataset.act}"]`);
      return el;
    }
    return old.isEqualNode(el) || inUse(old) ? old : el;
  });
  const kept = new Set(next);
  let lost = -1;
  [...shown.children].forEach((el, i) => {
    if (kept.has(el) || typing(el)) return;
    if (el.matches('a.entry') && el === document.activeElement) rowGone = true;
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

// What stands in the middle of the screen is what is being read. An open group is followed wherever it goes, by
// the row there or else as a whole, and a document is held even where a group above it moves.
function reading(shown) {
  const box = shown.getBoundingClientRect();
  const at = document.elementFromPoint(box.x + box.width / 2, innerHeight / 2);
  if (!at || !shown.contains(at)) return [];
  const group = at.closest('.chg');
  const open = group?.querySelector(':scope > [aria-expanded="true"]');
  return (open ? [at.closest('.chg-row'), group] : [at.closest('a.entry')]).filter(Boolean);
}

// Runs a change to the screen with what is being read left where it is. The browser's own scroll anchoring
// does not do that just after an upload.
export function hold(shown, change) {
  // Failing that, what is first in view. Rows before headings: what is added under one must not push them down.
  const inView = ['.li, a.entry, .chg-line, .chg-row', 'h2, .lately-day'].flatMap((what) => [...shown.querySelectorAll(what)])
    .filter((el) => { const { top } = el.getBoundingClientRect(); return top >= 0 && top < innerHeight; });
  const seen = scrollY > 0 ? [...reading(shown), ...inView].map((el) => [() => el.isConnected && el, el.getBoundingClientRect().top]) : [];
  // A change whose button is waiting on this drawing comes first, though its row may be built anew.
  const pressed = shown.querySelector('[data-change] [aria-busy]')?.closest('[data-change]');
  const top = pressed?.getBoundingClientRect().top;
  if (scrollY > 0 && top >= 0 && top < innerHeight) {
    const id = CSS.escape(pressed.dataset.change);
    seen.unshift([() => shown.querySelector(`[data-change="${id}"]`), top]);
  }
  change();
  for (const [find, was] of seen) {
    const still = find();
    if (still) return scrollBy(0, still.getBoundingClientRect().top - was);
  }
}
