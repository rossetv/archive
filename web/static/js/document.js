// A document: its pages and text on the left, its details, note, tags and history on the right.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { loadStyles } from './shell.js';
import { st, setState, url } from './document/state.js';
import { reader, strip } from './document/reader.js';
import { callout } from './document/callout.js';
import { head, details, tags, note, historyList } from './document/side.js';
import { drawBar, placeBar } from './document/bar.js';

export async function render(root, params, ctx) {
  const query = new URLSearchParams(location.hash.split('?')[1] || '');
  const q = query.get('q') || '';
  const page = Math.max(1, parseInt(query.get('page'), 10) || 1);
  setState({ root, ctx, id: params.id, doc: null, mode: q ? 'text' : 'page', page, jump: page > 1 && q ? page : 0, q, editing: null, addingTag: false, pill: null, timer: null, observer: null });
  const mine = st;
  addEventListener('resize', placeBar);
  await Promise.all(['document', 'doc-side'].map(loadStyles));
  if (st === mine) await load();
}

export function destroy() {
  if (!st) return;
  removeEventListener('resize', placeBar);
  clearTimeout(st.timer);
  if (st.observer) st.observer.disconnect();
  clear(st.ctx.barHost);
  document.title = 'Archive';
  setState(null);
}

export async function load() {
  const mine = st;
  let doc;
  try {
    doc = await mine.ctx.api.get(url());
  } catch (e) {
    if (st !== mine) return;
    return missing(e.status === 404 || e.status === 403 ? null : e.message);
  }
  if (st !== mine) return;
  st.doc = doc;
  st.page = Math.min(st.page, Math.max(1, doc.pages));
  draw();
  clearTimeout(st.timer);
  if (doc.status === 'processing') st.timer = setTimeout(load, 3000);
}

function missing(problem) {
  clear(st.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('document', 'xl'),
    h('h2', null, problem ? 'This document can’t be shown' : 'This document isn’t here'),
    h('p', null, problem || 'It may have moved to a collection you can’t see, or been deleted.'),
    h('div', { class: 'actions' }, h('a', { class: 'btn', href: '#/library' }, 'Back to Library')))));
  clear(st.ctx.barHost);
}

export function draw() {
  const { root, doc } = st;
  const y = scrollY;
  st.pill = h('span', { id: 'savepill' });
  if (st.observer) st.observer.disconnect();
  clear(root).append(h('div', { class: 'docframe' },
    h('div', { class: 'reader' }, reader(), strip()),
    h('aside', { class: 'doc-side', 'aria-label': 'Details' }, callout(), head(), details(), tags(), note(), historyList())));
  drawBar();
  document.title = (doc.title || doc.file) + ' · Archive';
  scrollTo(0, y);
}
