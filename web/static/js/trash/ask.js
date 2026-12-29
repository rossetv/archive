// Claude's question, and the line that says when a paper goes.
import { h } from '../dom.js';
import { asked, kept, may, st, toggle } from './state.js';
import { agree, askAgain, putBack, onItsWay } from './actions.js';
import { grow, layOut, where } from './place.js';
import { paper } from './paper.js';
import { face, leaf } from './things.js';
import * as words from './words.js';

const LAST = {
  restore: 'Someone who may throw papers away can say yes.',
  trash: 'Someone who may put papers back can say no.',
  neither: 'Someone who may put papers back or throw them away has to answer.',
};
const RING_AFTER = 150;

// The answer on its way from each note or leaf row, by the papers it covers. Both are redrawn while it is.
const sending = new Map();

const covered = (box) => box.dataset.ids.split(',').map(Number);

function show(box) {
  const sent = sending.get(box.dataset.ids);
  const waiting = Boolean(sent) || covered(box).some(onItsWay);
  for (const b of box.querySelectorAll('[data-answer]')) {
    for (const name of ['aria-busy', 'aria-disabled']) {
      if (waiting) b.setAttribute(name, 'true');
      else b.removeAttribute(name);
    }
    b.querySelector('.spinner')?.remove();
    if (sent?.ring && b.dataset.answer === sent.answer) b.prepend(h('span', { class: 'spinner', 'aria-hidden': 'true' }));
  }
}

const showAll = (ids) => document.querySelectorAll(`[data-ids="${ids}"]`).forEach(show);

async function send(button, answer, act) {
  const box = button.closest('[data-ids]');
  const { ids } = box.dataset;
  if (sending.has(ids) || covered(box).some(onItsWay)) return;
  // Safari gives a pressed button no focus, and what follows moves the focus on from the button.
  button.focus({ preventScroll: true });
  const sent = { answer, ring: false };
  sending.set(ids, sent);
  showAll(ids);
  setTimeout(() => {
    if (sending.get(ids) !== sent) return;
    sent.ring = true;
    showAll(ids);
  }, RING_AFTER);
  try {
    await act(box);
  } finally {
    sending.delete(ids);
    showAll(ids);
  }
}

// Under "Claude asks" the focus waits on a paper that is leaving, so that it then moves on as after any put back.
async function putBackFocused(box, ids) {
  const button = document.activeElement;
  const first = box.closest('.td-ask')?.querySelector('[data-role="name"]');
  if (!first || !box.contains(button)) return putBack(ids);
  first.focus({ preventScroll: true });
  await putBack(ids);
  // Refused: the question still stands.
  const at = document.activeElement;
  const again = document.querySelector(`[data-key="${button.dataset.key}"]`);
  if (again && (at === document.body || at.dataset.key === first.dataset.key)) again.focus({ preventScroll: true });
}

function named(d) {
  const removed = !d.moved_by_id;
  const who = face({ id: d.moved_by_id, name: d.moved_by }, 'xs', { fly: false, removed });
  if (!removed) who.title = `For ${d.moved_by}`;
  const press = (e) => {
    if (may('restore') && kept.picking) toggle(d.id);
    else grow(d.id, e.currentTarget);
  };
  // A shortcut to the papers beside the note, which are the ones the keyboard goes to.
  // Focusable, so that a pointer press brings no keyboard ring to what it opens.
  return h('li', null, h('span', { class: 'td-which', tabindex: '-1', title: d.title, onclick: press },
    who, h('span', null, d.title)));
}

// size: 'page', or 'large' beside a grown paper. by: say who Claude acted for and since when, in place of the titles.
// from: what answers are given from, where no Trash is on screen: { ctx, papers, putBack }.
export function question(papers, { size = 'page', by = false, from } = {}) {
  const ctx = from?.ctx || st?.ctx;
  const ids = papers.map((d) => d.id);
  const title = papers.length === 1 ? 'Can this one go?' : `Can these ${papers.length} go?`;
  const restore = may('restore', ctx);
  const trash = may('trash', ctx);
  const answer = (label, act) => h('button', {
    type: 'button', class: 'btn td-opt', 'data-answer': label, 'data-key': `${size}-${label}`,
    onclick: (e) => send(e.currentTarget, label, act),
  }, label);
  const box = h('div', { class: ['art-note', 'td-note', `td-note-${size}`], role: 'group', 'aria-label': title, 'data-ids': ids.join(','),
    // Can take the focus where neither answer should.
    tabindex: '-1', 'data-key': `${size}-note` },
    h('h3', { class: 'td-q' }, title),
    !by && h('ul', { class: 'td-whiches' },
      papers.slice(0, papers.length > 2 ? 1 : 2).map(named),
      papers.length > 2 && h('li', null, h('button', { type: 'button', class: 'td-which', 'data-key': `${size}-more`, onclick: () => layOut('claude') }, `and ${papers.length - 1} more`))),
    by && papers.length === 1 && h('p', { class: 'td-by' },
      `Claude${papers[0].moved_by_id ? `, for ${papers[0].moved_by}` : ''}, ${words.since(papers[0].moved_at)}. It stays until somebody decides.`),
    (restore || trash) && h('div', { class: ['td-opts', !(restore && trash) && 'td-one'] },
      restore && answer('No, put back', (el) => (from?.putBack ? from.putBack(ids) : putBackFocused(el, ids))),
      trash && answer('Yes, let go', () => agree(ids, from))),
    !(restore && trash) && h('p', { class: 'td-else' }, restore ? LAST.restore : trash ? LAST.trash : LAST.neither));
  show(box);
  return box;
}

function whoAndWhen(d) {
  if (d.agreed_at) {
    const line = words.agreedBy(d);
    const at = line.lastIndexOf(d.agreed_by || 'Somebody');
    return [line.slice(0, at), line.slice(at)];
  }
  return [`${d.moved_by_id ? d.moved_by : 'A removed user'} threw it away `, words.since(d.moved_at)];
}

export function goes(d, { size = 'large', from } = {}) {
  const left = words.daysTo(d.goes_at);
  const day = words.dayOf(d.goes_at);
  const box = h('div', { class: ['td-goes', `td-goes-${size}`, left <= 7 && 'td-soon'], 'data-ids': String(d.id) },
    leaf(day, { tone: left <= 7 ? 'soon' : 'quiet', turn: -2 }),
    h('div', null,
      h('b', null, `Goes ${words.inDays(left)}`),
      h('span', { class: 'td-unseen' }, `, on ${words.longDay(day)}. `),
      h('p', null, whoAndWhen(d).map((line) => h('span', null, line))),
      d.agreed_at && may('trash', from?.ctx || st?.ctx) && h('button', {
        type: 'button', class: 'btn small td-again', 'aria-label': 'Ask again whether this paper can go', 'data-answer': 'Ask again',
        'data-key': `${size}-again`, onclick: (e) => send(e.currentTarget, 'Ask again', () => askAgain([d.id], from)),
      }, 'Ask again')));
  show(box);
  return box;
}

// A day laid out takes the desk's place, and Claude's own day has the answers with it.
export function drawAsk() {
  const papers = asked();
  if (!papers.length || where().day) return null;
  return h('section', { class: 'td-ask', 'aria-label': 'Claude asks' },
    h('h2', null, 'Claude asks'),
    h('div', { class: 'td-asked' }, papers.slice(0, 2).map((d) => paper(d, { flat: true, width: 124 }))),
    question(papers));
}
