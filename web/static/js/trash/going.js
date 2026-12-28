// What the passkey sheet says will go: up to eleven small first pages and a sentence. A paper of the list or a document.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import * as words from './words.js';

const SHOWN = 11;

// total and waiting are the server's, so they hold past what is listed.
export function going(papers, { total, waiting, all }) {
  return h('div', { class: 'td-going' },
    h('div', { class: 'td-minis', 'aria-hidden': 'true' },
      papers.slice(0, SHOWN).map((d) => h('span', null, showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 240)))),
    h('p', null, all ? words.emptyLine(total, papers.length, waiting) : words.ONE_LINE));
}
