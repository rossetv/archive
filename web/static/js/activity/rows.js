// The row for a document that came in, which stands under its day.
import { h } from '../dom.js';
import { thumb, viaText } from '../common.js';

export function recentRow(d) {
  const time = new Date(d.added_at).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  const row = h('a', { class: 'entry', href: '#/doc/' + d.id },
    h('span', { class: 'thumbwrap' }, thumb(d)),
    h('span', { class: 'text' },
      h('span', { class: ['ttl', !d.title && 'untitled'] }, d.title || d.file),
      h('span', { class: 'meta' }, h('span', null, viaText(d.via)))),
    h('span', { class: 'side' },
      h('span', { class: 'date' }, time),
      h('span', { class: 'kind' }, (d.type && d.type.name) || '')));
  // What a refresh compares, so that the picture laid over the drawn thumbnail later does not make the row look changed.
  row.dataset.as = JSON.stringify([d.title, d.file, viaText(d.via), time, d.type?.name, thumb(d).className]);
  return row;
}
