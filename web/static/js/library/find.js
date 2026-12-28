// Search: what was typed, and what is said of it.
import { S, T, dropSearch } from './state.js';
import { changed } from './filters.js';
import * as meaning from './meaning.js';
import { h } from '../dom.js';

export function typed(value) {
  meaning.typed();
  const q = value.trim();
  if (q) Object.assign(S, { q, ask: '' });
  else dropSearch();
  T.current = null;
  changed();
}

// The heading of what was found.
export const found = () => h('p', { class: 'l-find-heading' }, `“${S.q}”`);
// What stands under the heading, and what comes close in meaning.
export const line = () => null;
export const under = () => null;

export function close() {
  meaning.stop();
  T.close = null;
  dropSearch();
}

export function changedByHand() {}
export const unread = () => false;
export function take() {}
export function outside() {}
// What came close has arrived, for what is up.
export function closeIn() {}
export const fallBack = () => false;
