// The pane that previews one document on very wide screens.
import { h, clear } from '../dom.js';
import { showFirstPage } from '../common.js';
import { icon } from '../icons.js';
import { fmtDate, pageOf, put, title, T, M } from './state.js';
import { docQuery } from './list.js';

function previewDoc() {
  const known = T.docs.concat(T.arrivals ? T.arrivals.needs_look.concat(T.arrivals.processing) : []);
  return known.find((d) => d.id === T.current) || T.docs.find((d) => d.status === 'ready');
}

// The previewed page. A redraw of the same page keeps it as it is; another page replaces it once loaded.
function sheet(box, src, alt, d) {
  const old = box.querySelector('.paper.shot');
  if (old?.dataset.src === src) {
    const img = old.querySelector('img:not([alt=""])');
    if (img) img.alt = alt;
    return old;
  }
  const el = h('div', { class: 'paper shot', 'data-src': src });
  const before = old?.querySelector('img.ready');
  if (before) {
    before.alt = '';
    el.append(before);
  }
  loadPage(el, src, alt);
  // The small picture of the first page stands in until the sharp one has come.
  if (d) showFirstPage(el, d);
  return el;
}

function loadPage(el, src, alt) {
  const wait = h('span', { class: 'spinner big shot-wait', role: 'status', 'aria-label': 'Loading page' });
  // Lazy, so a window too narrow to show the preview never asks for the page.
  const img = h('img', { alt, loading: 'lazy', src });
  img.onload = () => {
    img.classList.add('ready', 'fresh');
    img.onanimationend = () => img.classList.remove('fresh');
    el.classList.toggle('wide-page', img.naturalWidth > img.naturalHeight);
    el.replaceChildren(img);
  };
  img.onerror = () => put(el, h('div', { class: 'shot-failed', role: 'alert' }, h('p', null, 'This page didn’t load.'),
    h('button', { type: 'button', class: 'btn small', onclick: () => { clear(el); loadPage(el, src, alt); } }, 'Try again')));
  el.append(img, wait);
}

export function drawPreview() {
  const box = T.preview;
  if (!box) return;
  const d = previewDoc();
  if (!d) return clear(box);
  const page = d.match && d.match.page ? d.match.page : 1;
  const sub = [d.sender && d.sender.name, d.date && fmtDate(d.date), d.type && d.type.name].filter(Boolean)
    .flatMap((x, i) => (i ? [' · ', h('bdi', null, x)] : [h('bdi', null, x)]));
  put(box, h('div', { class: 'reader', style: 'gap:var(--space-16)' },
    d.status === 'processing' ? h('div', { class: 'thumb processing big' }) : sheet(box, `/api/documents/${d.id}/pages/${page}`, 'Page ' + page + ' of ' + title(d), page === 1 && d),
    h('div', null, h('h2', { class: 'title-2', style: 'font-size:var(--font-size-title-3)' }, title(d)), h('p', { class: 'sub' }, sub)),
    d.tags.length > 0 && h('div', { class: 'row-flex' }, d.tags.map((t) => h('span', { class: 'badge' }, t.name))),
    h('div', { class: 'row-flex' },
      h('a', { class: 'btn primary', href: `#/doc/${d.id}` + docQuery(d) }, 'Open'),
      M.ctx.can('download') && h('a', { class: 'btn', href: `/api/documents/${d.id}/download`, download: '' }, icon('download', 's'), 'Download'),
      h('span', { class: 'spacer' }), h('span', { class: 'fn t3' }, pageOf(d.pages, 'page', 'pages'))),
    h('p', { class: 'fn t3' }, h('kbd', null, '↑'), ' ', h('kbd', null, '↓'), ' to move · ', h('kbd', null, 'Enter'), ' to open · ', h('kbd', null, 'x'), ' to select')));
}
