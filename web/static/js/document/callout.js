// The notice above the details: trashed, needs a look or still processing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { stepLabel, steps } from '../common.js';
import { st, url, can, value, patch } from './state.js';
import { draw } from '../document.js';
import { takeDate, unsaved } from './side.js';
import { rerun, restore, deleteForever, noDate, looksRight } from './actions.js';

// The reason a document carries while its reading job waits to try the AI again.
const PROVIDER_DOWN = 'AI provider unavailable, will retry';

// Whether no text has been read from it; asked once, and drawn when the answer comes.
function textless() {
  const mine = st;
  if (mine.textless === undefined) {
    mine.textless = false;
    mine.ctx.api.get(url('/text?page=1')).then((t) => {
      mine.textless = !t.text.trim();
      if (st === mine && mine.textless) draw();
    }, () => {});
  }
  return mine.textless;
}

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
  if (d.status !== 'needs') delete st.textless;
  else {
    const retry = (kind) => can('rerun') && h('button', { type: 'button', class: ['btn', kind, 'small'], onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now');
    // The collection picker cannot confirm the one already chosen, and is not offered to someone with only one.
    const keep = d.fix === 'collection' && can('edit') && ((st.ctx.me() || {}).collections || []).find((c) => c.id === d.collection.id);
    // Only where the server takes it, and not where another button here already says the same.
    const settles = can('edit') && !d.waiting && !keep && d.reason !== PROVIDER_DOWN && !(d.fix === 'date' && !d.date);
    const accept = settles && h('button', { type: 'button', class: 'btn primary small confirm', 'aria-busy': st.confirming && 'true', 'aria-disabled': st.confirming && 'true', onclick: looksRight },
      st.confirming ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : icon('check', 's'), 'Looks right');
    let fix;
    if (d.fix === 'date' && can('edit')) {
      const input = h('input', { class: 'field compact auto', type: 'date', 'data-field': 'date', 'aria-label': 'Date of the document' });
      // Kept in st, so that a redraw does not empty the field; set as the value, not the default, so that
      // it counts as typed until it is saved.
      input.value = value('date', st.needsDate || '');
      // The date already saved is nothing waiting to be sent.
      if (input.value === d.date) input.defaultValue = input.value;
      const take = (box) => {
        const mine = st;
        takeDate(box).then((ok) => ok && mine.ctx.refreshMe());
        draw();
      };
      // Also asked on leaving the page, where the button has not been pressed.
      input.commit = () => { if (input.value || input.validity.badInput) take(input); };
      // Looked up by where the event came from: a redraw may swap the field and keep the button beside it.
      const set = (e) => {
        const box = e.target.closest('.c-actions').querySelector('input');
        if (!box.value && !box.validity.badInput) { box.setAttribute('aria-invalid', 'true'); box.focus(); return; }
        take(box);
      };
      input.addEventListener('input', () => { st.needsDate = input.value; delete input.dataset.done; delete input.dataset.held; });
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); set(e); } });
      fix = [accept, input, h('button', { type: 'button', class: ['btn', !accept && 'primary', 'small'], onclick: set }, 'Set date'),
        !d.date && h('button', { type: 'button', class: 'btn small', onclick: noDate }, 'It has no date')];
    } else fix = [accept, retry(!accept && 'primary')];
    if (keep) {
      const file = () => { const mine = st; patch({ collection: keep.id }, 'collection', String(keep.id)).then((ok) => ok && mine.ctx.refreshMe()); };
      fix = [h('button', { type: 'button', class: 'btn primary small keep', onclick: file }, icon('check', 's'), h('span', null, `Keep in ${keep.name}`)),
        retry()];
    }
    let why = d.reason || '';
    if (accept) {
      if (why) why = why.replace(/[.!?]?$/, (end) => end || '.') + ' ';
      why += '“Looks right” keeps it as it is.';
      if (d.fix === 'retry' && textless()) why += ' It has no text yet: if the AI stopped it, it is still read once the AI works again.';
    }
    const any = [fix].flat().some(Boolean);
    return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
      h('strong', null, 'Needs a look.'), ' ' + why, any && h('div', { class: 'c-actions' }, fix),
      d.fix === 'date' && can('edit') && unsaved('date')));
  }
  if (d.status === 'processing') {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('clock'), h('div', null,
      h('strong', null, stepLabel(d) + '.'), ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d.step))));
  }
  if (d.text_cut) {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('paragraph'), h('div', null,
      h('strong', null, 'This document has more text than Archive keeps.'), ' The rest is not searchable.'));
  }
  return null;
}
