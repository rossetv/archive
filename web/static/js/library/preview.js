// The pane that previews one document on very wide screens.
import { h, clear } from '../dom.js';
import { pageWidth, widthOf } from '../common.js';
import { icon } from '../icons.js';
import { WIDE, fmtDate, pageOf, put, title, plain, T, M } from './state.js';
import { docQuery } from './list.js';

// The document shown where none is chosen. In a search that is the first row, which Enter goes to.
export const shownByDefault = () => (plain() ? T.docs.find((d) => d.status === 'ready') : T.docs[0]);

function previewDoc() {
  const known = T.docs.concat(T.arrivals ? T.arrivals.needs_look.concat(T.arrivals.processing) : []);
  // What is close in meaning is in no list held here: its row carries its document.
  const near = [...T.main?.querySelectorAll('#close .entry') ?? []];
  return known.find((d) => d.id === T.current) || near.find((el) => Number(el.dataset.id) === T.current)?.doc
    || shownByDefault() || near[0]?.doc;
}

// The row marked is the one the pane shows, chosen or not; with no pane, the one chosen.
export function markShown() {
  if (!T.main) return;
  // Not innerWidth: a phone lays the page out to answer it.
  const id = matchMedia(`(width >= ${WIDE}px)`).matches ? previewDoc()?.id : T.current;
  for (const row of T.main.querySelectorAll('.entry[data-id]')) row.classList.toggle('current', Number(row.dataset.id) === id);
}

// The previewed page. A redraw of the same page keeps it as it is; another starts without it,
// as pictures blend into the paper and two pages would be read through each other.
function sheet(box, src, alt, d) {
  const old = box.querySelector('.paper.shot');
  if (old?.dataset.src === src) {
    const img = old.querySelector('img:not([alt=""])');
    if (img) img.alt = alt;
    old.dataset.alt = alt;
    return old;
  }
  const el = h('div', { class: 'paper shot', 'data-src': src, 'data-alt': alt });
  // The row's picture of the first page, where it has one already, stands in until the page has come.
  const had = d && T.main.querySelector(`.entry[data-id="${d.id}"] .thumb.has-image img`);
  if (had) {
    el.classList.add('has-image');
    el.append(h('img', { alt: '', src: had.getAttribute('src') }));
  }
  return el;
}

// Asks for the page at the width it is shown at; a window too narrow to show the preview asks for nothing.
export function loadShot() {
  const el = T.preview?.querySelector('.paper.shot');
  if (!el?.clientWidth) return;
  const width = pageWidth(el.clientWidth);
  if (width <= Number(el.dataset.width || 0)) return;
  el.dataset.width = width;
  loadPage(el, `${el.dataset.src}?w=${width}`);
}

function loadPage(el, src) {
  const same = `[src^="${el.dataset.src}?"]`;
  const shownPage = () => el.querySelector(`img.ready${same}`);
  // A page already on screen stays as it is while a sharper one comes, and if that fails.
  const had = shownPage();
  const img = h('img', { alt: had ? '' : el.dataset.alt, src });
  const wait = !had && h('span', { class: 'spinner big shot-wait', role: 'status', 'aria-label': 'Loading page' });
  img.onload = () => {
    // Pages arrive in any order: a coarser one never replaces a sharper one.
    const shown = shownPage();
    if (shown && widthOf(shown) > widthOf(img)) return img.remove();
    img.alt = el.dataset.alt;
    img.classList.add('ready', 'fresh');
    img.onanimationend = () => img.classList.remove('fresh');
    el.classList.toggle('wide-page', img.naturalWidth > img.naturalHeight);
    el.replaceChildren(img);
  };
  img.onerror = () => {
    img.remove();
    // Shown, or still on its way: nothing to report, and a later resize may ask again.
    const other = el.querySelector(`img${same}`);
    if (other) {
      el.dataset.width = widthOf(other);
      return;
    }
    put(el, h('div', { class: 'shot-failed', role: 'alert' }, h('p', null, 'This page didn’t load.'),
      h('button', { type: 'button', class: 'btn small', onclick: () => { clear(el); loadPage(el, src); } }, 'Try again')));
  };
  el.querySelector('.shot-wait')?.remove();
  el.append(img);
  if (wait) el.append(wait);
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
  loadShot();
}
