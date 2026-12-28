// The Trash's addresses: #/trash, ?paper=12 (grown) and ?day=2027-01-27 or ?day=claude (laid out). Each opening is
// one step in history, so that Back closes it.
import { navigate, replace } from '../router.js';
import { uncovered } from '../steps.js';

let from = null;
let landed = null;

// A paper's address holds no day, so the day it was opened from is kept in its entry.
export function where() {
  const [path, query] = location.hash.split('?');
  if (path !== '#/trash') return { paper: null, day: null };
  const q = new URLSearchParams(query);
  const paper = Number(q.get('paper')) || null;
  return { paper, day: q.get('day') || (paper && history.state?.under) || null };
}

// Where the paper being opened grew from, once.
export function takeFrom() {
  const el = from;
  from = null;
  return el;
}

export function grow(id, el) {
  from = el;
  navigate(`#/trash?paper=${id}`);
}

// Next and previous take the step they are on.
export function turnTo(id) {
  replace(`#/trash?paper=${id}`);
  arrived();
}

export const layOut = (day) => navigate(`#/trash?day=${day}`);

// A step back that has been asked for and has not landed, which a second close shares.
let pending = null;

// Resolves once the page shows what was under.
export function stepBack() {
  if (!where().paper && !where().day) return Promise.resolve();
  pending ??= back();
  return pending;
}

async function back() {
  await uncovered();
  if (history.state?.over) {
    await new Promise((resolve) => {
      landed = resolve;
      addEventListener('popstate', () => { pending = null; }, { once: true });
      history.back();
    });
  } else {
    pending = null;
    replace('#/trash');
    arrived();
  }
}

// What the address names is not there: leaves it at once, so that the page can be drawn. A step that opened it
// is taken back too, or the first Back would do nothing. False while a close is already leaving it.
export function abandon() {
  if (pending) return false;
  const { over, overlay, n } = history.state || {};
  replace('#/trash');
  // Under a sheet the step on top is the sheet's.
  if (over && !overlay) {
    // The entry beneath has the same address, so the router hears nothing and still counts from this one.
    addEventListener('popstate', () => { if (location.hash === '#/trash') history.replaceState({ ...history.state, n }, ''); }, { once: true });
    history.back();
  }
  return true;
}

// The screen calls this once the address has changed and it is drawn.
let changed = () => {};
export function onChange(fn) {
  changed = fn;
}
export function arrived() {
  changed();
  landed?.();
  landed = null;
}
