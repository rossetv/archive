// What came in: the letterbox and the newest papers.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { openLately } from '../activity.js';

export const came = () => h('section', { class: 'dk-came', 'data-key': 'came' },
  h('div', { class: 'dk-line' }, h('h2', null, 'Came in'),
    h('button', { type: 'button', class: 'btn small ghost', 'data-f': 'lately', onclick: () => openLately() }, 'Everything lately', icon('chevron-right', 's'))));
