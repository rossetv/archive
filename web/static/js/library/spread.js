// The papers laid out.
import { h } from '../dom.js';
import { T } from './state.js';
import { card } from './card.js';

export function spread(docs, options) {
  const host = h('div', { class: 'l-card-spread' });
  blocks(host, docs, (d) => card(d, options));
  return host;
}

// The element of a paper, which may have left the page.
export const reveal = (id) => (T.openEl && !T.openEl.hidden ? T.openEl : T.deskEl)?.querySelector(`.l-card[data-id="${id}"]`) ?? null;

export function blocks(host, items, draw) {
  host.append(...items.map(draw));
}

export function resized() {}
export function scrolled() {}
