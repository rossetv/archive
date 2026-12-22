// Documents that could not be filed without a person.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, thumb } from '../common.js';
import { act } from '../activity.js';
import { A, count } from './ui.js';

export function needsLook() {
  const rows = A.st.data.needs_look;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Needs a look ', count(A.st.data.needs_look_total || 'Nothing waiting')),
    rows.length ? h('div', { class: 'card list-card' }, rows.map(needsRow)) : h('p', { class: 't2' }, 'Everything has been filed.'),
    A.st.data.needs_look_total > rows.length && h('p', { class: 't2' }, h('a', {
      href: '#/library',
      onclick: (e) => { e.preventDefault(); import('../library.js').then((lib) => { lib.showNeedsLook(); A.st.ctx.navigate('#/library'); }); },
    }, `Show all ${A.st.data.needs_look_total} in the Library`)));
}

function needsRow(d) {
  const name = d.title || d.file;
  let fix;
  if (!A.st.ctx.can('edit')) fix = null;
  else if (d.fix === 'date') {
    const input = h('input', { class: 'field compact auto', type: 'date', 'aria-label': `Date for ${name}` });
    fix = [input, h('button', { type: 'button', class: 'btn primary small', onclick: () => {
      if (!input.value) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
      act(A.st.ctx.api.patch(`/api/documents/${d.id}`, { date: input.value }), `Filed under ${fmtDate(input.value)}`);
    } }, 'Set date'),
    h('button', { type: 'button', class: 'btn small', onclick: () => act(A.st.ctx.api.post(`/api/documents/${d.id}/no-date`), 'Filed without a date') }, 'It has no date')];
  } else if (d.fix === 'retry') {
    fix = h('button', { type: 'button', class: 'btn primary small', onclick: () => act(A.st.ctx.api.post(`/api/documents/${d.id}/rerun`, { what: 'retry' }), 'Trying again') }, icon('refresh', 's'), 'Retry');
  } else fix = h('a', { class: 'btn primary small', href: '#/doc/' + d.id }, 'Open');
  return h('div', { class: 'li col' }, thumb(d), h('div', { class: 'grow' },
    h('a', { class: 't', href: '#/doc/' + d.id }, name),
    h('div', { class: 's' }, icon('warning', 's'), ' ' + (d.reason || ''))),
  h('div', { class: 'acts' }, fix));
}
