// What the passkey sheet says will go.
import { h } from '../dom.js';
import * as words from './words.js';

export function going(papers, { total, waiting, all }) {
  const line = all ? words.emptyLine(total, papers.length, waiting) : words.ONE_LINE;
  return h('div', { class: 'td-going' }, h('p', null, line));
}
