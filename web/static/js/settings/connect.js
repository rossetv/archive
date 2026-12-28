// The numbered steps of a guide, and what is said under one.
import { h } from '../dom.js';

export const step = (n, ...body) => h('div', { class: 'rule' }, h('span', { class: 'num' }, n), h('div', { class: 'body' }, body));
export const note = (...text) => h('div', { class: 's' }, text);
