// A locked PDF's password, typed by a person: sending it, the words around it and its field.
//
// The password is a secret, never an answer to a question. A view reads it from the field and hands it to S.unlock
// (sitting.js), and keeps it nowhere else: the field is in neither view.field() nor view.fields(), whose values are
// kept, offered again and quoted on leaving. While it holds something view.started() says yes. While S.trying holds, a
// view draws the field read-only, a spinner in Unlock and the other answers dimmed, whichever screen sent the password.
// A press on an empty field sends nothing, and a field that has left the page is empty.
//
// S.unlock says the message of a paper that opened, so a view's unlocked(step, result) only moves. Where the paper stays
// locked, the view's refused(step, result) shows refused(result) and answers true; else a message says it, with the
// paper's name. step is the sitting's step, and result what the server answered. The number of other locked papers is
// S.lockedOthers.
import { ApiError } from '../api.js';
import { h } from '../dom.js';
import { late } from './pile.js';
import { plural } from './step.js';

// The server answers within 20 seconds, be it only that it is still at work.
const LIMIT = { timeout: 30_000 };
const APART = 2000;
const TRIES = 3;

// Sends the password, once, and answers how it went. A pile takes longer than one request may, so the server may answer
// that it is still at work, and is then asked until it is done.
export async function tryPassword(api, id, password) {
  let result = await api.post(`/api/documents/${id}/unlock`, { password }, LIMIT);
  let lost = 0;
  while (result.try) {
    try {
      result = await api.get(`/api/unlocks/${result.try}`, LIMIT);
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

// The papers a password has opened, until Activity has seen them read. One message told of them together.
export const opened = new Set();
addEventListener('archive:signout', () => opened.clear());

// The message of how a password went. While it stands, one that nobody asked for holds back: who has one asks telling().
let told = null;
export function tell(ctx, text, kind) { told = ctx.toast(text, { kind }); }
export const telling = () => (told?.shown() ? told : null);

const other = (n) => plural(n, 'other');

export const whyNote = (others, another) => {
  const tried = others === 1 ? 'the other locked paper' : `the ${others} other locked papers`;
  if (!others) return another ? 'It has another password. Type it, and Archive takes it off and keeps it for new ones you add.' : 'Type its password. Archive takes it off, and keeps it for new ones you add.';
  return `${another ? 'It has another password' : 'Type its password'}. Archive tries it on ${tried}, and keeps it for new ones you add.`;
};

export const whyReview = (others, another) => {
  const first = another ? 'It has another password. Type it,' : 'Type its password,';
  const tried = others === 1 ? 'the other locked paper' : `the other ${others} locked papers`;
  return `${first} and Archive takes it off, reads the paper and files it. It is ${others ? `tried on ${tried} too, and ` : ''}remembered for new ones you add.`;
};

export const refused = ({ opened, left, stuck, this_stuck: thisStuck, this_failed: thisFailed }) => {
  const n = opened.length;
  if (thisFailed) return `It opened ${other(n)}. Archive couldn’t open this one.`;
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

// Firefox lists the saved Archive password on a password field that takes the focus, fills it in by itself unless the
// field is for a new one, and offers to save what is typed as the address changes.
const isFirefox = () => CSS.supports('-moz-orient', 'inline');

function keepFirefoxOut(input, attrs) {
  // It looks before the page hears of the focus, and finds a text field. A screen reader says aloud what is typed in one,
  // so this is a password before the first key. Firefox never forgets that it was one, so an empty one that gets the focus
  // again makes way for a new one.
  input.addEventListener('focusin', () => {
    if (input.type === 'text') Object.assign(input, { autocomplete: 'new-password', type: 'password' });
    else if (!input.value) {
      const fresh = passwordField(attrs);
      fresh.readOnly = input.readOnly;
      input.replaceWith(fresh);
      fresh.focus({ preventScroll: true });
    }
  });
  // Empty while the router rewrites the address, and as it was again where the screen stays.
  const hide = () => {
    const { value, selectionStart, selectionEnd } = input;
    if (!value) return;
    input.value = '';
    setTimeout(() => {
      if (!input.isConnected) return;
      input.value = value;
      input.setSelectionRange(selectionStart, selectionEnd);
    });
  };
  const moves = ['popstate', 'hashchange'];
  for (const move of moves) addEventListener(move, hide, true);
  return () => { for (const move of moves) removeEventListener(move, hide, true); };
}

// The dots are the browser's own: a text field that is only drawn as dots is read out as it was typed. With any other
// autocomplete Chromium offers to save what is typed over the person's Archive password.
export function passwordField(attrs) {
  const firefox = isFirefox();
  const input = h('input', {
    ...attrs, type: firefox ? 'text' : 'password', autocomplete: firefox ? 'off' : 'one-time-code', autocapitalize: 'none', autocorrect: 'off', spellcheck: 'false',
    'data-1p-ignore': true, 'data-lpignore': 'true', 'data-bwignore': true,
  });
  const done = firefox && keepFirefoxOut(input, attrs);
  // Emptied once it has left the page. Drawn anew, it is back by the time this is asked.
  const gone = new MutationObserver(() => {
    if (input.isConnected) return;
    input.value = '';
    gone.disconnect();
    if (done) done();
  });
  gone.observe(document, { childList: true, subtree: true });
  return input;
}

// Draws what the field is in. Firefox offers to save what a field holds as it goes, even to be put back at once, so it is
// empty meanwhile. It has its text again before draw's caller gives it the focus, as Firefox's list is for an empty one.
export function drawAround(input, draw) {
  const { value, selectionStart, selectionEnd } = input ?? {};
  if (value) input.value = '';
  draw();
  if (!value || !input.isConnected) return;
  input.value = value;
  input.setSelectionRange(selectionStart, selectionEnd);
}

// The field is the form's first element, and not always the same one. Alone in a form, Firefox takes no other field of
// the page for its username. Enter is the screen's own to answer.
export const passwordForm = (attrs, ...children) => h('form', { ...attrs, onsubmit: (e) => e.preventDefault() }, ...children);
