// The line that says when a paper goes, and who threw it away.
import { h } from '../dom.js';
import { leaf } from './things.js';
import * as words from './words.js';

export function goes(d) {
  const left = words.daysTo(d.goes_at);
  const day = words.dayOf(d.goes_at);
  return h('div', { class: ['td-goes', left <= 7 && 'td-soon'] },
    leaf(day, { tone: left <= 7 ? 'soon' : 'quiet', turn: -2 }),
    h('div', null,
      h('b', null, `Goes ${words.inDays(left)}`),
      h('span', { class: 'td-unseen' }, `, on ${words.longDay(day)}. `),
      h('p', null, h('span', null, `${words.threwAway(d)} `), h('span', null, words.since(d.moved_at)))));
}
