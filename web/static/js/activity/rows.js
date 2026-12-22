// The rows for what is arriving and what came in lately.
import { h } from '../dom.js';
import { fmtDate, stepLabel, steps, thumb, viaText, when } from '../common.js';
import { A, count } from './ui.js';

export function arriving() {
  const rows = A.st.data.processing;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Arriving ', count(A.st.data.processing_total || 'Nothing in progress')),
    rows.length > 0 && h('div', { class: 'card list-card' }, rows.map((d) => h('div', { class: 'li col' }, thumb(d), h('div', { class: 'grow' },
      h('div', { class: 't mono' }, d.file), h('div', { class: 's' }, `${viaText(d.via)} · ${when(d.added_at)}`)),
    h('div', { class: 'acts arriving-state' }, h('span', { class: 'fn t2' }, stepLabel(d)), steps(d.step))))));
}

export function recentRow(d) {
  const meta = [d.sender && d.sender.name, d.person && d.person.name !== 'Household' && d.person.name].filter(Boolean);
  return h('a', { class: 'entry', href: '#/doc/' + d.id, 'aria-label': d.title || d.file },
    h('span', { class: 'thumbwrap' }, thumb(d)),
    h('span', { class: 'text' },
      h('span', { class: ['ttl', !d.title && 'untitled'] }, d.title || d.file),
      h('span', { class: 'meta' }, meta.flatMap((m, i) => (i ? [h('span', { class: 'sep' }, '·'), h('span', null, m)] : [h('span', null, m)])))),
    h('span', { class: 'side' },
      h('span', { class: 'date' }, d.date ? fmtDate(d.date) : h('span', { class: 't3' }, 'No date')),
      h('span', { class: 'kind' }, (d.type && d.type.name) || '')));
}
