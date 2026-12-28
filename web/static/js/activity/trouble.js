// What is broken: in the line at the top right, and in the pile's place when nothing else is left.
import { h } from '../dom.js';

export const trouble = () => null;
export const troubleLarge = () => h('section', { class: 'dk-clear dk-trouble', 'data-key': 'trouble' });
