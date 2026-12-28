// A paper: its first page, which can be pressed, picked and put back.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { st, kept, may, toggle } from './state.js';
import { grow } from './place.js';
import { putBack, onItsWay } from './actions.js';
import * as words from './words.js';

// A paper drawn again keeps the picture it has.
function picture(d) {
  let el = st.pictures.get(d.id);
  if (!el) st.pictures.set(d.id, el = showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 240));
  return el;
}

// flat: without its pick and its Put back, as under Claude's question.
export function paper(d, { flat = false } = {}) {
  const busy = onItsWay(d.id) ? 'true' : null;
  const picked = kept.picked.has(d.id);
  const press = (e) => {
    if (may('restore') && (kept.picking || e.metaKey || e.ctrlKey || e.shiftKey)) toggle(d.id);
    else grow(d.id, e.currentTarget);
  };
  return h('div', { class: ['td-p', picked && 'td-picked-paper'], 'data-id': d.id, 'aria-busy': busy },
    !flat && may('restore') && h('button', {
      type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(picked), 'aria-label': `Select ${d.title}`,
      'data-key': `tick-${d.id}`, onclick: () => toggle(d.id),
    }),
    h('button', { type: 'button', class: 'td-name', 'aria-label': words.paperName(d), 'data-role': 'name', 'data-key': `name-${d.id}`, title: d.title, onclick: press },
      picture(d),
      h('span', { class: 'td-title' }, d.title),
      h('span', { class: 'td-under' }, words.under(d))),
    !flat && may('restore') && h('button', {
      type: 'button', class: 'btn small td-put', 'aria-label': `Put back ${d.title}`, 'aria-busy': busy, 'aria-disabled': busy,
      'data-key': `put-${d.id}`, onclick: () => putBack([d.id]),
    }, busy && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Put back'));
}
