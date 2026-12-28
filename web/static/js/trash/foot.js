// The bar at the foot: search, and what is picked.
import { h, clear } from '../dom.js';
import { st, kept, may, redraw, shown } from './state.js';
import { putBack } from './actions.js';
import * as words from './words.js';

let bar = null;
let input;
let rest;

function build() {
  input = h('input', { class: 'field compact', type: 'search', 'aria-label': 'Search the Trash', 'data-key': 'search' });
  input.addEventListener('input', () => { kept.query = input.value; redraw(); });
  rest = h('div', { class: 'td-bar-rest' });
  bar = h('div', { class: 'td-foot' }, input, rest);
}

export const focusSearch = () => input?.focus();

function picking() {
  const visible = shown().map((d) => d.id);
  const all = visible.length > 0 && visible.every((id) => kept.picked.has(id));
  const hidden = [...kept.picked].filter((id) => !visible.includes(id)).length;
  const toggleAll = () => {
    visible.forEach((id) => (all ? kept.picked.delete(id) : kept.picked.add(id)));
    redraw();
  };
  const n = kept.picked.size;
  const busy = [...kept.picked].some((id) => document.querySelector(`.td-p[data-id="${id}"][aria-busy]`)) ? 'true' : null;
  return h('div', { class: 'td-picked', role: 'toolbar', 'aria-label': 'Picked papers' },
    h('span', null, `${n} picked`),
    h('button', { type: 'button', class: 'btn small', 'data-key': 'all', onclick: toggleAll }, all ? 'None' : `All ${visible.length}`),
    n > 0 && h('button', {
      type: 'button', class: 'btn small', 'data-key': 'put-picked', 'aria-busy': busy, 'aria-disabled': busy,
      onclick: () => putBack([...kept.picked]),
    }, busy && h('span', { class: 'spinner', 'aria-hidden': 'true' }), `Put ${n} back`),
    hidden > 0 && h('span', null, `${hidden} not shown`),
    h('button', {
      type: 'button', class: 'btn ghost small', 'aria-label': 'Stop picking', 'data-key': 'stop',
      onclick: () => { kept.picking = false; kept.picked.clear(); redraw(); },
    }, '×'));
}

export function drawFoot() {
  if (!bar) build();
  if (st.phase === 'loading' || st.phase === 'failed' || st.phase === 'empty') return null;
  if (input.value !== kept.query) input.value = kept.query;
  input.placeholder = words.searchHint(st.rows.length);
  clear(rest);
  if (may('restore')) {
    rest.append(kept.picking ? picking() : h('button', {
      type: 'button', class: 'btn small', 'data-key': 'select', onclick: () => { kept.picking = true; redraw(); },
    }, 'Select'));
  }
  return bar;
}
