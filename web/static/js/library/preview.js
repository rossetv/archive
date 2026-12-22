// The pane that previews one document on very wide screens.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, pageOf, put, title, T, M } from './state.js';
import { docQuery } from './list.js';

function previewDoc() {
  const known = T.docs.concat(T.arrivals ? T.arrivals.needs_look.concat(T.arrivals.processing) : []);
  return known.find((d) => d.id === T.current) || T.docs.find((d) => d.status === 'ready');
}

export function drawPreview() {
  const box = T.preview;
  if (!box) return;
  const d = previewDoc();
  if (!d) return clear(box);
  const page = d.match && d.match.page ? d.match.page : 1;
  const sub = [d.sender && d.sender.name, d.date && fmtDate(d.date), d.type && d.type.name].filter(Boolean).join(' · ');
  const shot = h('img', { src: `/api/documents/${d.id}/pages/${page}`, alt: 'Page ' + page + ' of ' + title(d), loading: 'lazy',
    onerror: () => shot.classList.add('gone') });
  put(box, h('div', { class: 'reader', style: 'gap:var(--space-16)' },
    d.status === 'processing' ? h('div', { class: 'thumb processing big' }) : h('div', { class: 'paper shot' }, shot),
    h('div', null, h('h2', { class: 'title-2', style: 'font-size:var(--font-size-title-3)' }, title(d)), h('p', { class: 'sub' }, sub)),
    d.tags.length > 0 && h('div', { class: 'row-flex' }, d.tags.map((t) => h('span', { class: 'badge' }, t.name))),
    h('div', { class: 'row-flex' },
      h('a', { class: 'btn primary', href: `#/doc/${d.id}` + docQuery(d) }, 'Open'),
      M.ctx.can('download') && h('a', { class: 'btn', href: `/api/documents/${d.id}/download`, download: '' }, icon('download', 's'), 'Download'),
      h('span', { class: 'spacer' }), h('span', { class: 'fn t3' }, pageOf(d.pages, 'page', 'pages'))),
    h('p', { class: 'fn t3' }, h('kbd', null, '↑'), ' ', h('kbd', null, '↓'), ' to move · ', h('kbd', null, 'Enter'), ' to open · ', h('kbd', null, 'x'), ' to select')));
}
