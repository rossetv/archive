// The document's floating bar.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { draw } from '../document.js';
import { st, url, can } from './state.js';
import { rerun, moveToTrash, restore, deleteForever } from './actions.js';

export function drawBar() {
  const { ctx, doc: d } = st;
  const paged = st.mode === 'page' && d.pages > 1 && !d.photo && d.status !== 'processing';
  const items = [];
  if (!d.in_trash) {
    if (can('rerun')) {
      items.push({ label: 'Re-read text', icon: 'paragraph', fn: () => rerun('text', 'Reading the text again') },
        { label: 'Classify again', icon: 'sparkle', fn: () => rerun('classify', 'Classifying again') });
    }
    if (can('trash')) items.push({ sep: true }, { label: 'Move to Trash', icon: 'trash', danger: true, fn: moveToTrash });
  } else {
    if (can('restore')) items.push({ label: 'Restore', icon: 'restore', fn: restore });
    if (can('delete_forever')) items.push({ label: 'Delete forever…', icon: 'trash', danger: true, fn: deleteForever });
  }
  const step = (by) => () => { st.page += by; draw(); };
  const bar = h('div', { class: 'bar glass fit doc', role: 'toolbar', 'aria-label': 'Document' },
    h('a', { class: 'tool', href: '#/library' }, icon('chevron-left'), h('span', { class: 'lbl' }, 'Library')), h('span', { class: 'sep' }),
    paged && h('span', { class: 'stepper-tools row-flex' },
      h('button', { type: 'button', class: 'tool', 'aria-label': 'Previous page', disabled: st.page <= 1, onclick: step(-1) }, icon('chevron-up', 's')),
      h('span', { class: 'count' }, `${st.page} of ${d.pages}`),
      h('button', { type: 'button', class: 'tool', 'aria-label': 'Next page', disabled: st.page >= d.pages, onclick: step(1) }, icon('chevron-down', 's')),
      h('span', { class: 'sep' })),
    d.status !== 'processing' && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
      ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), onclick: () => { st.mode = m; draw(); } },
        m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Page'))),
    h('span', { class: 'sep' }),
    can('download') && h('a', { class: 'tool', href: url('/download'), download: '' }, icon('download', 's'), h('span', { class: 'lbl' }, 'Download')),
    items.length > 0 && h('button', { type: 'button', class: 'tool', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', onclick: (e) => ctx.menu(e.currentTarget, items) }, icon('more')));
  clear(ctx.barHost).append(bar);
  placeBar();
}

// The bar stays inside the reader's column on wide screens.
export function placeBar() {
  if (!st) return;
  const bar = st.ctx.barHost.querySelector('.bar');
  const col = st.root.querySelector('.reader');
  if (!bar) return;
  bar.classList.remove('tight');
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  if (col && innerWidth >= 700) {
    const r = col.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
  }
}
