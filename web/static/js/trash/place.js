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

// Resolves once the page shows what was under.
export async function stepBack() {
  if (!where().paper && !where().day) return;
  await uncovered();
  if (history.state?.over) {
    await new Promise((resolve) => {
      landed = resolve;
      history.back();
    });
  } else {
    replace('#/trash');
    arrived();
  }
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
