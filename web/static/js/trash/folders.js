// The folders papers came from. Pressing one keeps only what came from it.
import { h, clear } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { openMenu } from '../menu.js';
import { bigFolder } from './things.js';
import { st, kept, key, redraw } from './state.js';
import { folders } from './filed.js';
import * as words from './words.js';

const ROW = 5;

export const folderEl = (id) => document.querySelector(`.td-fold[data-c="${Number(id)}"]`);

// A folder the reader may not see gives nothing away: not its name, colour, count or pages.
const HIDDEN = 'Another collection';

const firstPage = (d) => showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 240);

// One folder with what is filed in it. press: what a press does; without it the card is a picture.
// size: '' (148px) 'big' (200) 'mid' (132) 'small' (112).
export function folderCard(f, { size = '', press } = {}) {
  const hidden = f.id === 0;
  const count = hidden || f.count == null ? '' : f.count === 0 ? 'Empty' : words.papers(f.count);
  const name = hidden ? HIDDEN : f.name;
  const label = count ? words.folderName(name, f.count) : name;
  const art = hidden
    ? bigFolder({ id: 0 }, { label: name, grey: true })
    : bigFolder(f, { count, pages: f.papers.map(firstPage) });
  const attrs = { class: ['td-fold', size && `td-fold-${size}`], 'data-c': f.id, 'aria-label': label };
  return press && !hidden
    ? h('button', {
      ...attrs, type: 'button', title: `Show what came from ${name}`, 'data-key': `fold-${f.id}`,
      'aria-pressed': String(kept.folder === f.id), onclick: press,
    }, art)
    : h('div', { ...attrs, role: 'img', title: name }, art);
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
    const out = ordered.slice(0, ROW).map((f) => folderCard(f, {
      press: () => { kept.folder = kept.folder === f.id ? null : f.id; redraw(); },
    }));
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
