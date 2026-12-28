// The folders papers came from, under the tray. Pressing one keeps only what came from it.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { openMenu } from '../menu.js';
import { st, kept, key, redraw, asked } from './state.js';
import { colour, bigFolder } from './things.js';
import { folders } from './filed.js';
import * as words from './words.js';

// With more folders than this, the row has the ones most papers here came from and a way to all of them.
const ROW = 5;
const SHOWN = ROW - 1;

// The row of the screen on show. filed: what was last read; order: by how many papers came from each, set once on coming.
let screen = null;
let row = null;
let filed = null;
let order = null;
let reading = 0;
const cards = new Map();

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
    : bigFolder(f, { count, pages: f.count === 0 ? [] : f.papers.map(firstPage) });
  const attrs = { class: ['td-fold', size && `td-fold-${size}`], 'data-c': f.id, 'aria-label': label };
  return press && !hidden
    ? h('button', {
      ...attrs, type: 'button', title: `Show what came from ${name}`, 'data-key': `fold-${f.id}`,
      'aria-pressed': String(kept.folder === f.id), onclick: press,
    }, art)
    : h('div', { ...attrs, role: 'img', title: name }, art);
}

const loaded = () => st.phase !== 'loading' && st.phase !== 'failed';
const from = (id) => st.rows.filter((d) => key(d) === id).length;

// The folders the reader may see, in the order of their ids, which is the order of their colours.
function named() {
  const list = filed || (st.ctx.me()?.collections || []).map((c) => ({ id: c.id, name: c.name, count: null, papers: [] }));
  return [...list].sort((a, b) => a.id - b.id);
}

// Those in the row, and the rest of them, which the menu also lists.
function parts() {
  const all = named();
  if (all.length <= ROW) return { all, row: all };
  if (!order && loaded()) order = [...all].sort((a, b) => from(b.id) - from(a.id)).map((f) => f.id);
  const rank = (f) => (order?.includes(f.id) ? order.indexOf(f.id) : all.length);
  const sorted = [...all].sort((a, b) => rank(a) - rank(b));
  return { all: sorted, row: sorted.slice(0, SHOWN), more: sorted.length - SHOWN };
}

const press = (id) => () => { kept.folder = kept.folder === id ? null : id; redraw(); };

// The card that stands there is brought up to date, never replaced, so that a press leans it, it keeps the focus, and a
// paper on its way into it is not lost.
function reuse(id, says, make) {
  const have = cards.get(id);
  if (have?.says === says) return have.el;
  let el = make();
  // The way to all folders holds the list it was made with.
  if (id !== 'all' && have?.el.tagName === el.tagName) {
    for (const name of ['aria-label', 'title']) have.el.setAttribute(name, el.getAttribute(name));
    for (const part of ['.art-held', '.art-cover']) {
      have.el.querySelector(part).replaceChildren(...el.querySelector(part).childNodes);
    }
    el = have.el;
    // One that has risen for a paper counts it too.
    const risen = rise?.querySelector(`[data-c="${id}"] small`);
    if (risen) risen.textContent = el.querySelector('small')?.textContent;
  }
  cards.set(id, { says, el });
  return el;
}

function moreCard(all, more) {
  const el = h('button', {
    type: 'button', class: ['td-fold', 'td-fold-all'], 'aria-label': 'All folders', 'aria-haspopup': 'menu', 'data-key': 'fold-all',
    onclick: () => openMenu(el, all.map((f) => ({
      label: [h('i', { class: ['td-dot', colour(f.id)], 'aria-hidden': 'true' }), f.name],
      count: from(f.id) ? `${from(f.id)} here` : null,
      checked: kept.folder === null ? undefined : kept.folder === f.id,
      fn: press(f.id),
    }))),
  }, bigFolder({ id: 0 }, { label: `+${more}`, count: 'All folders', grey: true, stacked: true }));
  return el;
}

function paint() {
  const { all, row: shown, more } = parts();
  const hidden = st.rows.find((d) => d.collection && d.collection.id == null);
  const list = hidden ? [...shown, { id: 0 }] : shown;
  const canPress = (loaded() || (st.phase === 'loading' && filed)) && all.length + (hidden ? 1 : 0) > 1;
  const els = list.map((f) => {
    const says = JSON.stringify([f.name, f.count, f.papers?.map((d) => d.id), canPress]);
    const el = reuse(f.id, says, () => folderCard({ ...f, papers: f.papers || [] }, { press: canPress ? press(f.id) : undefined }));
    if (el.matches('button')) el.setAttribute('aria-pressed', String(kept.folder === f.id));
    return el;
  });
  if (more) {
    const el = reuse('all', JSON.stringify([more, all.map((f) => [f.id, f.name])]), () => moreCard(all, more));
    el.querySelector('.art-bigfold').classList.toggle('art-open', kept.folder !== null && !list.some((f) => f.id === kept.folder));
    // The hidden folder stays last.
    els.splice(shown.length, 0, el);
  }
  row.className = ['td-folds', `td-n${Math.min(els.length, ROW + 1)}`, !asked().length && 'td-alone', st.phase === 'failed' && 'td-broke'].filter(Boolean).join(' ');
  if (els.length === row.children.length && els.every((el, i) => row.children[i] === el)) return;
  const at = document.activeElement;
  const held = row.contains(at) && at.dataset.key;
  row.replaceChildren(...els);
  // Moving an element takes its focus, as making it anew does.
  if (held && document.activeElement !== at) row.querySelector(`[data-key="${held}"]`)?.focus({ preventScroll: true });
}

export function drawFolders() {
  if (screen !== st) {
    screen = st;
    row = h('div', { class: 'td-folds' });
    filed = order = null;
    cards.clear();
  }
  paint();
  if (loaded()) {
    const mine = st;
    const turn = ++reading;
    folders(mine.ctx, parts().row.map((f) => f.id)).then((list) => {
      if (st !== mine || turn !== reading) return;
      filed = list;
      paint();
    });
  }
  return row.children.length ? row : null;
}

const inSight = (el) => {
  const r = el.getBoundingClientRect();
  return r.top > 60 && r.bottom < innerHeight - (innerWidth < 700 ? 70 : 0);
};

// A folder that is out of sight comes up at the foot for the paper, and goes again once the last has landed.
let rise = null;
let leave = null;
function raised(id, el) {
  if (!rise?.isConnected) {
    rise = h('div', { class: 'td-rise', 'aria-hidden': 'true' });
    // Beside the page, so that it goes when the page does, yet shows while a laid-out day hides the rest of it.
    row.closest('.td-page').after(rise);
  }
  let up = rise.querySelector(`[data-c="${id}"]`);
  if (!up) {
    up = h('div', { class: 'td-fold td-fold-mid', 'data-c': id }, el.querySelector('.art-bigfold').cloneNode(true));
    rise.append(up);
  }
  // Each paper sets off 80ms after the one before and flies for 860ms.
  const calls = Number(rise.dataset.calls || 0) + 1;
  rise.dataset.calls = calls;
  clearTimeout(leave);
  leave = setTimeout(() => rise.remove(), 1100 + 80 * Math.min(calls - 1, 13));
  return up;
}

// Where a paper of this folder flies to: the folder in the row, the one the others stand behind, or one that rises.
export function folderEl(id) {
  if (id == null || !row?.isConnected) return null;
  const el = row.querySelector(`.td-fold[data-c="${Number(id)}"]`) || row.querySelector('.td-fold-all');
  if (!el || inSight(el) || matchMedia('(prefers-reduced-motion: reduce)').matches) return el;
  return raised(Number(id), el);
}
