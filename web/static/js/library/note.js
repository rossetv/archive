// The question on a paper.
import { h } from '../dom.js';

// One box for the whole visit: whoever draws around it moves or hides it, and never empties or redraws it.
let box = null;

// The paper in front, its place ("1 of 3") and those behind it, or null.
export const asking = () => null;

// at: 'desk' or 'view', one of them at a time.
export function note(d, { at = 'desk' } = {}) {
  box ||= h('div', { class: 'l-note', hidden: true });
  box.dataset.at = at;
  return box;
}

// What needs a look has changed.
export function feed() {}

// Whether the Library may be left.
export const leaving = () => true;
