// The document's floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { draw } from '../document.js';
import { turn, beingRead } from './reader.js';
import { st, url, can } from './state.js';
import { rerun, moveToTrash, restore, deleteForever } from './actions.js';

function actions() {
  const d = st.doc;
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
  return items;
}

export function drawBar() {
  const { ctx, doc: d } = st;
  const paged = st.mode === 'page' && d.pages > 1 && !d.photo && !beingRead(d);
  const next = h('div', { class: 'bar glass fit doc', role: 'toolbar', 'aria-label': 'Document' },
    h('a', { class: 'tool', href: '#/library', 'aria-label': 'Library' }, icon('chevron-left'), h('span', { class: 'lbl' }, 'Library')), h('span', { class: 'sep' }),
    paged && h('span', { class: 'walk' },
      h('span', { class: 'pages row-flex' },
        h('button', { type: 'button', class: 'tool', 'aria-label': 'Previous page', disabled: st.page <= 1, onclick: () => turn(st.page - 1) }, icon('chevron-up', 's')),
        h('span', { class: 'count' }, `${st.page} of ${d.pages}`),
        h('button', { type: 'button', class: 'tool', 'aria-label': 'Next page', disabled: st.page >= d.pages, onclick: () => turn(st.page + 1) }, icon('chevron-down', 's'))),
      h('span', { class: 'sep' })),
    !beingRead(d) && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
      ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), onclick: () => { st.mode = m; draw(); } },
        m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Page'))),
    h('span', { class: 'sep' }),
    can('download') && h('a', { class: 'tool', href: url('/download'), download: '', 'aria-label': 'Download' }, icon('download', 's'), h('span', { class: 'lbl' }, 'Download')),
    actions().length > 0 && h('button', { type: 'button', class: 'tool', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', onclick: (e) => ctx.menu(e.currentTarget, actions()) }, icon('more'), h('span', { class: 'lbl' }, 'More')));
  // The bar on screen is changed, not replaced, so that it neither blinks nor drops the focus.
  const bar = ctx.barHost.querySelector('.bar.doc');
  if (bar) update(bar, next);
  else ctx.barHost.replaceChildren(next);
  placeBar();
}

const alike = (a, b) => a.nodeName === b.nodeName && a.className === b.className && a.ariaLabel === b.ariaLabel;

// Makes the children of one element say what another's do. A kept control keeps its handler, so no
// handler here may hold anything from the draw that made it.
function update(old, next) {
  const wanted = [...next.childNodes];
  wanted.forEach((want, i) => {
    const has = old.childNodes[i];
    if (!has) old.append(want);
    else if (has.nodeType === 3 && want.nodeType === 3) has.data = want.data;
    else if (has.nodeType === 1 && want.nodeType === 1 && alike(has, want) && has.nodeName !== 'svg') {
      for (const name of ['href', 'disabled', 'aria-pressed']) {
        if (want.hasAttribute(name)) has.setAttribute(name, want.getAttribute(name));
        else has.removeAttribute(name);
      }
      update(has, want);
    } else has.replaceWith(want);
  });
  while (old.childNodes.length > wanted.length) old.lastChild.remove();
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
