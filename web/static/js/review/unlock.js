// A locked PDF's password, typed by a person: sending it, the words around it and its field.
//
// The password is a secret, never an answer to a question. A view reads it from the field and hands it to S.unlock
// (sitting.js), and keeps it nowhere else: the field is in neither view.field() nor view.fields(), whose values are
// kept, offered again and quoted on leaving. While it holds something view.started() says yes, and view.busy() makes
// it read-only. A press on an empty field sends nothing.
//
// S.unlock says the message of a paper that opened, so a view's unlocked(step, result) only moves. Where the paper stays
// locked, the view's refused(step, result) shows refused(result); a view without one has it said in a message. step is
// the sitting's step, and result what the server answered. The number of other locked papers is
// step.data.review.locked_others.
import { ApiError } from '../api.js';
import { h } from '../dom.js';
import { late } from './pile.js';
import { plural } from './step.js';

const APART = 2000;
const TRIES = 3;

// Sends the password, once, and answers how it went. A pile takes longer than one request may, so the server may answer
// that it is still at work, and is then asked until it is done.
export async function tryPassword(api, id, password) {
  let result = await api.post(`/api/documents/${id}/unlock`, { password });
  let lost = 0;
  while (result.try) {
    try {
      result = await api.get(`/api/unlocks/${result.try}`);
      lost = 0;
    } catch (e) {
      // Forgotten by the server, which says nothing of the paper.
      if (e.status === 404) throw Object.assign(new ApiError(0, 'Archive can’t say how it went'), { unanswered: true });
      // The server works on, whether or not it can be asked.
      if (!(e.status === 0 || late(e)) || lost++ === TRIES) throw Object.assign(e, { unanswered: true });
      await new Promise((done) => setTimeout(done, APART));
    }
  }
  result.opened.forEach((n) => opened.add(n));
  return result;
}

// The papers a password has opened in this visit. One message told of them together.
const opened = new Set();
addEventListener('archive:signout', () => opened.clear());
export const wasOpened = (id) => opened.has(id);

const other = (n) => plural(n, 'other');

export const whyNote = (others, another) => {
  const tried = others === 1 ? 'the other locked paper' : `the ${others} other locked papers`;
  if (!others) return `${another ? 'This one has another password' : 'Type its password'}. Archive takes it off, and keeps it for new ones you add.`;
  return `${another ? 'It has another password' : 'Type its password'}. Archive tries it on ${tried}, and keeps it for new ones you add.`;
};

export const whyReview = (others, another) => {
  const first = another ? 'It has another password. Type it,' : 'Type its password,';
  const tried = others === 1 ? 'the other locked paper' : `the other ${others} locked papers`;
  return `${first} and Archive takes it off, reads the paper and files it. It is ${others ? `tried on ${tried} too, and ` : ''}remembered for new ones you add.`;
};

export const refused = ({ opened, left, stuck, this_stuck: thisStuck, this_failed: thisFailed }) => {
  const n = opened.length;
  if (thisFailed) return `It opened ${other(n)}. Archive couldn’t open this one just now. Try again.`;
  if (thisStuck) {
    return n ? `The password is right, but Archive couldn’t take it off this paper. It opened ${other(n)}.`
      : 'The password is right, but Archive couldn’t take it off. The paper stays as it was.';
  }
  if (n) return `Not this one’s, but it opened ${other(n)}.`;
  if (stuck) return `Not this one’s, and Archive couldn’t open ${other(stuck)}.`;
  return left > 1 ? 'It opens none of them.' : 'That isn’t its password.';
};

export const unlocked = ({ opened, left, stuck }) => {
  const n = opened.length;
  const rest = left - stuck;
  return [
    n === 1 ? 'Unlocked.' : `Unlocked ${n} papers.`,
    !rest && `Archive is reading ${n === 1 ? 'it' : 'them'}.`,
    rest === 1 && 'The other one has another password.',
    rest > 1 && `The other ${rest} have another password.`,
    stuck && `Archive couldn’t open ${other(stuck)}.`,
  ].filter(Boolean).join(' ');
};

// The locked papers a password has been tried on in this visit, to no avail.
const another = new Set();
addEventListener('archive:signout', () => another.clear());
export const isAnother = (id) => another.has(id);
export const markAnother = (ids) => ids.forEach((id) => another.add(id));

// Not type="password": browsers ignore autocomplete="off" there, and would offer the person's Archive password in it,
// then offer to save the PDF's over that. Only a browser that cannot mask a text field gets one.
export function passwordField(attrs) {
  return h('input', {
    ...attrs, type: CSS.supports('-webkit-text-security', 'disc') ? 'text' : 'password', class: [attrs.class, 'masked'].flat(),
    autocomplete: 'off', autocapitalize: 'none', autocorrect: 'off', spellcheck: 'false', 'data-1p-ignore': true, 'data-lpignore': 'true', 'data-bwignore': true,
  });
}
