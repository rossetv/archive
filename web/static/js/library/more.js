// More ways to choose.
import { h } from '../dom.js';

export function openMore() {}
// What is chosen, each with its cross.
export const chips = () => [];
export function learnNames() {}
export const list = () => [];
export const nameParts = (v) => (v.of
  ? [h('span', { class: 'of' }, v.of), h('span', { class: 'id' }, ` · ${v.id}`)]
  : h('span', { class: 'id' }, v.name));
export const chipFor = (k, v) => h('button', { type: 'button', class: 'chip small', 'data-key': k + ':' + v.value }, v.name);
