// What the parts of the Activity screen share.
import { h } from '../dom.js';

// The screen as it is now shown; st is null once the person has left it.
export const A = { st: null };

export const count = (text) => h('span', { class: 'fn t3 count-note' }, text);

const key = (el) => el.dataset.key || `${el.tagName} ${el.className}`;
const typing = (el) => el.contains(document.activeElement) && document.activeElement.matches('input');
// In use: the person is on it, or has typed something that has not been sent.
const inUse = (el) => el.contains(document.activeElement) || [...el.querySelectorAll('input')].some((i) => i.value !== i.defaultValue);

const REACHABLE = 'a[href], button:not(:disabled)';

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
  // What the button that had the keyboard does, before its card was built anew. Its label may have changed since.
  let refocus = null;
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
      if (old.contains(document.activeElement)) refocus = [el, document.activeElement.dataset.act];
      return el;
    }
    return old.isEqualNode(el) || inUse(old) ? old : el;
  });
  const kept = new Set(next);
  let lost = -1;
  [...shown.children].forEach((el, i) => {
    if (kept.has(el) || typing(el)) return;
    if (el.contains(document.activeElement)) lost = i;
    el.remove();
  });
  next.forEach((el, i) => {
    // Moving an element drops its focus, so the ones before it move past it instead.
    while (shown.children[i] !== el && el.parentNode === shown && el.contains(document.activeElement)) shown.insertBefore(shown.children[i], el.nextSibling);
    if (shown.children[i] !== el) shown.insertBefore(el, shown.children[i] || null);
  });
  if (refocus) refocus[0].querySelector(`[data-act="${refocus[1]}"]`)?.focus({ preventScroll: true });
  if (lost >= 0 && !shown.contains(document.activeElement)) focusNear(shown, lost);
}

// Runs a change to the screen with what is being read left where it is. The browser's own scroll anchoring
// does not do that just after an upload.
export function hold(shown, change) {
  const seen = scrollY > 0 ? [...shown.querySelectorAll('h2, .li, .entry')]
    .map((el) => [el, el.getBoundingClientRect().top]).filter(([, top]) => top >= 0 && top < innerHeight) : [];
  change();
  const still = seen.find(([el]) => el.isConnected);
  if (still) scrollBy(0, still[0].getBoundingClientRect().top - still[1]);
}
