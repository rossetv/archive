// The notice above the details: trashed, needs a look or still processing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { stepLabel, steps } from '../common.js';
import { st, can, patch } from './state.js';
import { rerun, restore, deleteForever, noDate } from './actions.js';

export function callout() {
  const d = st.doc;
  if (d.in_trash) {
    return h('div', { class: 'callout neutral', role: 'status' }, icon('trash'), h('div', null,
      h('strong', null, 'This document is in the Trash.'), ' Restore it to edit or open it from the library again.',
      h('div', { class: 'c-actions' },
        can('restore') && h('button', { type: 'button', class: 'btn primary small', onclick: restore }, icon('restore', 's'), 'Restore'),
        can('delete_forever') && h('button', { type: 'button', class: 'btn ghost small', onclick: deleteForever }, 'Delete forever…'))));
  }
  if (d.status === 'needs') {
    let fix;
    if (d.fix === 'date' && can('edit')) {
      const input = h('input', { class: 'field compact auto', type: 'date', 'aria-label': 'Date of the document' });
      fix = [input, h('button', { type: 'button', class: 'btn primary small', onclick: () => {
        if (!input.value) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
        patch({ date: input.value }).then(() => st && st.ctx.refreshMe());
      } }, 'Set date'), h('button', { type: 'button', class: 'btn small', onclick: noDate }, 'It has no date')];
    } else if (can('rerun')) {
      fix = h('button', { type: 'button', class: 'btn primary small', onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now');
    }
    return h('div', { class: 'callout', role: 'status' }, icon('warning'), h('div', null,
      h('strong', null, 'Needs a look.'), ' ' + (d.reason || ''), fix && h('div', { class: 'c-actions' }, fix)));
  }
  if (d.status === 'processing') {
    return h('div', { class: 'callout neutral', role: 'status' }, icon('clock'), h('div', null,
      h('strong', null, stepLabel(d) + '.'), ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d.step))));
  }
  return null;
}
