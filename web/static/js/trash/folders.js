// The folders papers came from. Pressing one keeps only what came from it.
import { h, clear } from '../dom.js';
import { openMenu } from '../menu.js';
import { st, kept, key, redraw } from './state.js';
import { folders } from './filed.js';
import * as words from './words.js';

const ROW = 5;

export const folderEl = (id) => document.querySelector(`.td-fold[data-c="${Number(id)}"]`);

export function folderCard(f, { size } = {}) {
  const name = f.count == null ? f.name : words.folderName(f.name, f.count);
  return h('button', {
    type: 'button', class: ['td-fold', size && `td-fold-${size}`], 'data-c': f.id, 'data-key': `fold-${f.id}`,
    'aria-label': name, 'aria-pressed': String(kept.folder === f.id),
    onclick: () => { kept.folder = kept.folder === f.id ? null : f.id; redraw(); },
  }, name);
}

export function drawFolders() {
  if (st.phase === 'loading' || st.phase === 'failed') return null;
  const mine = st;
  const row = h('div', { class: 'td-folds' });
  const hidden = mine.rows.find((d) => d.collection && d.collection.id == null);
  const fill = (list) => {
    if (st !== mine) return;
    const all = hidden ? [...list, { id: 0, name: hidden.collection.name, count: null }] : list;
    // The order of the row: those papers here came from first.
    const from = (f) => mine.rows.filter((d) => key(d) === f.id).length;
    const ordered = [...all].sort((a, b) => from(b) - from(a));
    const out = ordered.slice(0, ROW).map((f) => folderCard(f));
    if (ordered.length > ROW) {
      const menu = h('button', {
        type: 'button', class: 'td-fold', 'aria-haspopup': 'menu', 'data-key': 'fold-all',
        onclick: () => openMenu(menu, ordered.map((f) => ({
          label: f.name, count: `${from(f)} here`, checked: kept.folder === f.id,
          fn: () => { kept.folder = kept.folder === f.id ? null : f.id; redraw(); },
        }))),
      }, 'All folders');
      out.push(menu);
    }
    clear(row).append(...out);
  };
  folders(mine.ctx).then(fill);
  return row;
}
