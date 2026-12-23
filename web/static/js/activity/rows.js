// The rows for what is arriving and what came in lately.
import { h } from '../dom.js';
import { stepLabel, steps, thumb, viaText, when } from '../common.js';
import { A, count } from './ui.js';

export function arriving() {
  const rows = A.st.data.processing;
  if (!A.st.data.processing_total) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Arriving ', count(A.st.data.processing_total)),
    h('div', { class: 'card list-card' }, rows.map((d) => h('div', { class: 'li col' }, thumb(d), h('div', { class: 'grow' },
      h('div', { class: 't mono' }, d.file), h('div', { class: 's' }, `${viaText(d.via)} · ${when(d.added_at)}`)),
    h('div', { class: 'acts arriving-state' }, h('span', { class: 'fn t2' }, stepLabel(d)), steps(d.step))))));
}

export function recentRow(d) {
  const row = h('a', { class: 'entry', href: '#/doc/' + d.id },
    h('span', { class: 'thumbwrap' }, thumb(d)),
    h('span', { class: 'text' },
      h('span', { class: ['ttl', !d.title && 'untitled'] }, d.title || d.file),
      h('span', { class: 'meta' }, h('span', null, viaText(d.via)))),
    h('span', { class: 'side' },
      h('span', { class: 'date' }, when(d.added_at)),
      h('span', { class: 'kind' }, (d.type && d.type.name) || '')));
  // What a refresh compares, so that the picture laid over the drawn thumbnail later does not make the row look changed.
  row.dataset.as = JSON.stringify([d.title, d.file, viaText(d.via), when(d.added_at), d.type?.name, thumb(d).className]);
  return row;
}
