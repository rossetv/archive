// The notice above the details: trashed, needs a look or still processing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { stepLabel, steps } from '../common.js';
import { st, can, value, patch } from './state.js';
import { setDate } from './side.js';
import { rerun, restore, deleteForever, noDate } from './actions.js';

export function callout() {
  const d = st.doc;
  if (d.in_trash) {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('trash'), h('div', null,
      h('strong', null, 'This document is in the Trash.'), ' Restore it to edit or open it from the library again.',
      d.status === 'processing' && h('p', null, 'Filing paused while in the Trash.'),
      h('div', { class: 'c-actions' },
        can('restore') && h('button', { type: 'button', class: 'btn primary small', onclick: restore }, icon('restore', 's'), 'Restore'),
        can('delete_forever') && h('button', { type: 'button', class: 'btn ghost small', onclick: deleteForever }, 'Delete forever…'))));
  }
  if (d.status === 'needs') {
    let fix;
    if (d.fix === 'date' && can('edit')) {
      // Kept in st, so that a redraw does not empty the field.
      const input = h('input', { class: 'field compact auto', type: 'date', value: value('date', st.needsDate || ''), 'aria-label': 'Date of the document' });
      // Looked up by where the event came from: a redraw may swap the field and keep the button beside it.
      const set = (e) => {
        const input = e.target.closest('.c-actions').querySelector('input');
        if (!input.value || Number(input.value.split('-')[0]) < 1000) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
        const mine = st;
        input.dataset.done = 'true';
        setDate(input.value).then((ok) => ok && mine.ctx.refreshMe());
      };
      input.addEventListener('input', () => { st.needsDate = input.value; delete input.dataset.done; });
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); set(e); } });
      fix = [input, h('button', { type: 'button', class: 'btn primary small', onclick: set }, 'Set date'),
        h('button', { type: 'button', class: 'btn small', onclick: noDate }, 'It has no date')];
    } else if (can('rerun')) {
      fix = h('button', { type: 'button', class: 'btn primary small', onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now');
    }
    // The collection picker cannot confirm the one already chosen, and is not offered to someone with only one.
    const keep = d.fix === 'collection' && can('edit') && ((st.ctx.me() || {}).collections || []).find((c) => c.id === d.collection.id);
    if (keep) {
      const file = () => { const mine = st; patch({ collection: keep.id }).then((ok) => ok && mine.ctx.refreshMe()); };
      fix = [h('button', { type: 'button', class: 'btn primary small keep', onclick: file }, icon('check', 's'), h('span', null, `Keep in ${keep.name}`)),
        can('rerun') && h('button', { type: 'button', class: 'btn small', onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now')];
    }
    return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
      h('strong', null, 'Needs a look.'), ' ' + (d.reason || ''), fix && h('div', { class: 'c-actions' }, fix)));
  }
  if (d.status === 'processing') {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('clock'), h('div', null,
      h('strong', null, stepLabel(d) + '.'), ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d.step))));
  }
  return null;
}
