// The regular post of what is open, in piles.
import { h } from '../dom.js';
import { ENTRY } from '../api.js';
import { showFirstPage } from '../common.js';
import { T, M, fmtN, narrow } from './state.js';
import { blocks } from './spread.js';
import { zoomOf } from './fly.js';
import { picking, pickPile } from './pick.js';

// The names of the piles the server has named to this person, by key: a pile opened has no name in its list.
const names = new Map();
addEventListener('hashchange', () => { if (ENTRY.test(location.hash)) names.clear(); });

// Who is to be told of a name that is still on its way.
const waiting = new Map();

const remember = (list) => { for (const p of list) names.set(p.key, p.name); };

// The stem of the key, capitalised, stands until the server has said the name.
const fromKey = (key) => {
  const stem = key.split('.').slice(2).join('.');
  return stem.charAt(0).toUpperCase() + stem.slice(1);
};

// ready: called when a name that had to be asked for has come.
export function pileName(key, ready) {
  if (!names.has(key)) {
    names.set(key, fromKey(key));
    const told = new Set();
    waiting.set(key, told);
    M.ctx.api.get(`/api/piles?${new URLSearchParams({ pile: key })}`).then((r) => {
      remember(r.piles);
      if (T.lib) for (const call of told) call();
    }, () => names.delete(key)).finally(() => waiting.delete(key));
  }
  waiting.get(key)?.add(ready);
  return names.get(key);
}

function sheet(cls, id) {
  const el = h('span', { class: ['l-open-sheet', cls] });
  // A pile is 112 wide at its narrowest, and that much more where the page stands larger.
  if (id) showFirstPage(el, { id }, 112 * zoomOf(T.openEl) * devicePixelRatio > 240 ? 480 : 240);
  return el;
}

function pile(p) {
  return h('button', {
    type: 'button', class: 'l-open-pile', 'data-nav': true, 'data-key': p.key, 'aria-label': `${p.name}, pile of ${fmtN(p.count)}`,
    onclick: (e) => {
      if (picking()) return pickPile(p);
      T.from = e.currentTarget.querySelector('.l-open-heap').getBoundingClientRect();
      return narrow('pile', p.key);
    },
  },
  h('span', { class: 'l-open-cap', 'aria-hidden': 'true' }, h('b', null, p.name), ' ', h('i', null, fmtN(p.count))),
  h('span', { class: 'l-open-heap', 'aria-hidden': 'true' },
    p.count > 2 && sheet('l-open-b2', p.papers[2]),
    p.count > 1 && sheet('l-open-b1', p.papers[1]),
    sheet('l-open-front', p.papers[0]),
    h('span', { class: 'l-open-clip' })));
}

export function piles(list = T.piles?.piles || []) {
  remember(T.piles?.piles || []);
  const host = h('div', { class: 'l-open-piles' });
  blocks(host, list, pile);
  return host;
}
