// Held mail on the desk, as envelopes.
import { h } from '../dom.js';

export const strangers = () => h('section', { class: 'dk-post', 'data-key': 'post' }, h('div', { class: 'dk-line' }, h('h2', null, 'From strangers')));

// In the pile's place.
export const strangersLarge = () => h('section', { class: 'dk-post-large', 'data-key': 'letters' });
