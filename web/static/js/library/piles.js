// The regular post of what is open, in piles.
import { h } from '../dom.js';
import { T, fmtN, narrow } from './state.js';

export function piles() {
  return h('div', { class: 'l-open-piles' }, (T.piles?.piles || []).map((p) => h('button', {
    type: 'button', class: 'btn', 'data-nav': true, 'data-key': p.key, onclick: () => narrow('pile', p.key),
  }, `${p.name} ${fmtN(p.count)}`)));
}
