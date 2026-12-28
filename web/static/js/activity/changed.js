// The newest changes, as handwritten notes.
import { h } from '../dom.js';
import { A } from './ui.js';

// n: how many notes there is room for.
export const changed = (n) => A.st.data.lately.changes && h('section', { class: 'dk-notes', 'data-key': 'notes' },
  h('div', { class: 'dk-line' }, h('h2', null, 'Changed')), h('div', { class: `dk-spread of-${n}` }));
