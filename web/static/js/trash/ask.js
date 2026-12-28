// Claude's question, and the line that says when a paper goes.
import { h } from '../dom.js';
import { asked, may, st } from './state.js';
import { agree, askAgain, putBack, onItsWay } from './actions.js';
import { paper } from './paper.js';
import * as words from './words.js';

const LAST = {
  restore: 'Someone who may throw papers away can say yes.',
  trash: 'Someone who may put papers back can say no.',
  neither: 'Someone who may put papers back or throw them away has to answer.',
};

// size: 'page', or 'large' beside a grown paper. by: also say who Claude acted for and since when.
// from: what answers are given from, where no Trash is on screen.
export function question(papers, { size = 'page', by = false, from } = {}) {
  const ctx = from?.ctx || st?.ctx;
  const ids = papers.map((d) => d.id);
  const title = papers.length === 1 ? 'Can this one go?' : `Can these ${papers.length} go?`;
  const names = papers.length < 3 ? papers.map((d) => d.title) : [papers[0].title, `and ${papers.length - 1} more`];
  const waiting = ids.some(onItsWay);
  const restore = may('restore', ctx);
  const trash = may('trash', ctx);
  const press = (label, fn) => h('button', {
    type: 'button', class: 'btn small', 'aria-busy': waiting ? 'true' : null, 'aria-disabled': waiting ? 'true' : null,
    'data-key': `${size}-${label}`, onclick: fn,
  }, waiting && h('span', { class: 'spinner', 'aria-hidden': 'true' }), label);
  return h('div', { class: ['td-note', `td-note-${size}`], role: 'group', 'aria-label': title },
    h('h3', null, title),
    h('ul', null, names.map((n) => h('li', { title: n }, n))),
    by && papers.length === 1 && h('p', null, `Claude${papers[0].moved_by_id ? `, for ${papers[0].moved_by}` : ''}, ${words.since(papers[0].moved_at)}. It stays until somebody decides.`),
    restore && press('No, put back', () => putBack(ids)),
    trash && press('Yes, let go', () => agree(ids, from)),
    !(restore && trash) && h('p', null, restore ? LAST.restore : trash ? LAST.trash : LAST.neither));
}

export function goes(d, { size = 'large', from } = {}) {
  const left = words.daysTo(d.goes_at);
  const busy = onItsWay(d.id) ? 'true' : null;
  return h('div', { class: ['td-goes', `td-goes-${size}`] },
    h('p', null, `Goes ${words.inDays(left)}, on ${words.longDay(words.dayOf(d.goes_at))}`),
    d.agreed_at && h('p', null, words.agreedBy(d)),
    d.agreed_at && may('trash', from?.ctx || st?.ctx) && h('button', {
      type: 'button', class: 'btn small', 'aria-label': 'Ask again whether this paper can go', 'aria-busy': busy, 'aria-disabled': busy,
      'data-key': `${size}-again`, onclick: () => askAgain([d.id], from),
    }, 'Ask again'));
}

export function drawAsk() {
  const papers = asked();
  if (!papers.length) return null;
  return h('section', { class: 'td-ask', 'aria-label': 'Claude asks' },
    h('h2', null, 'Claude asks'),
    h('div', { class: 'td-asked' }, papers.slice(0, 2).map((d) => paper(d, { flat: true }))),
    question(papers));
}
