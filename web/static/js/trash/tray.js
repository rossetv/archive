// The tray: each paper at the day it goes, and what stands there while there are none to show.
import { h } from '../dom.js';
import { st, kept, load, redraw, days, unlisted } from './state.js';
import { layOut } from './place.js';
import { paper } from './paper.js';
import * as words from './words.js';

export const placeOf = (id) => document.querySelector(`.td-p[data-id="${Number(id)}"]`);

function retry() {
  st.phase = 'loading';
  redraw();
  load();
}

function content() {
  if (st.phase === 'loading') return [h('p', { class: 'td-none', role: 'status' }, 'Loading the Trash…')];
  if (st.phase === 'failed') {
    return [h('div', { class: 'td-none', role: 'alert' }, h('h2', null, 'The Trash can’t be shown'), h('p', null, st.error),
      h('button', { type: 'button', class: 'btn small', onclick: retry }, 'Try again'))];
  }
  if (st.phase === 'empty') {
    return [h('div', { class: 'td-none' }, h('h2', null, 'Nothing in the Trash'),
      h('p', null, 'What you throw away waits here for 30 days, in case you want it back.'))];
  }
  const out = days().map(({ day, left, papers }) => h('div', { class: 'td-day', 'data-day': day },
    h('button', { type: 'button', class: 'td-leaf', 'data-key': `day-${day}`, onclick: () => layOut(day) }, `${words.longDay(day)}, ${words.inDays(left)}`),
    papers.map((d) => paper(d))));
  if (st.phase === 'nothing') {
    out.push(h('div', { class: 'td-none', role: 'status' },
      h('p', null, words.nothingFor(kept.query.trim())),
      h('button', { type: 'button', class: 'btn small', onclick: () => { kept.query = ''; kept.folder = null; redraw(); } }, 'Show everything')));
  }
  if (unlisted()) {
    if (kept.query.trim()) out.push(h('p', { class: 'td-searched', role: 'status' }, words.onlyNewest(st.rows.length)));
    else out.push(h('p', { class: 'td-more' }, words.more(unlisted()).join(', ')));
  }
  return out;
}

export function drawTray() {
  return h('div', { class: ['td-tray', `td-${st.phase}`], role: 'group', 'aria-label': 'Papers by the day they go' }, content());
}
