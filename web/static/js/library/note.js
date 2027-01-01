// The question on a paper, on the desk and beside the paper shown large. It is a view on the review's sitting, which
// holds the answers, saves and undos them.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { face } from '../art.js';
import { api } from '../api.js';
import { askLeave } from '../settings/ui.js';
import { askOf, boxLabels, choices, valueOf } from '../review/answers.js';
import { doubtPage } from '../review/pages.js';
import * as sitting from '../review/sitting.js';
import { drawAround, isAnother, passwordField, passwordForm, refused as stillLocked, whyNote } from '../review/unlock.js';
import { asAsked, attributeOf, isAdded, longDate, othersBack, plural, shown, unpaidTitle, wordFor } from '../review/step.js';
import { openReview } from '../review/pile.js';
import { reason } from '../review/pair.js';
import { firstSentence } from '../common.js';
import * as words from '../trash/words.js';
import { T, M, S, layer } from './state.js';
import { redrawDesk } from './desk.js';
import { intoFolder } from './adding.js';
import { MOTION, still } from './fly.js';
import * as view from './view.js';

// The causes Review words itself.
const HEADLINE = {
  no_text: 'No text could be read', unreadable: 'This file can’t be read', too_large: 'Too large to read', ai_refused: 'The AI wouldn’t read it',
};

// One box for the whole visit: whoever draws around it moves or hides it, and never empties or redraws it.
let box = null;
// The sitting of this visit, and what was typed for a paper's form, by the paper.
let sit = null;
let drafts = new Map();
// What is drawn, so that a redraw with nothing new leaves what is being typed alone.
let drawn = '';
// The paper shown large, and whether the desk has nothing left to say.
let viewed = 0;
let settled = false;
// The question the buttons on the note were drawn for, as the sitting names it.
let on = null;
// What the person pressed, and for which step: the server's words about it stand on the note.
let pressed = null;
let refused = '';
// The password field of the locked paper in front, {id, input, form, wrong}. It is kept through every redraw, as what
// is typed in it is held nowhere else.
let lock = null;
let answeringAll = false;
// A save is on its way. The sitting may say more than once that it has ended.
let saving = false;
let waitTimer = 0;
let queued = false;
let refocus = null;
let waited = null;
// A paper has been answered on the desk, and the next one is yet to be lifted into its place.
let lift = false;
// The sheet that asks for the AI's key.
let keySheet = null;

const can = (right) => M.ctx.can(right);
const waiting = () => sit.steps.filter((s) => !s.done && !s.others);
// All but a password, which is no answer: these are kept, offered again and quoted on leaving.
const inputs = () => [...(box?.querySelectorAll('input:not(.l-note-password)') ?? [])];
const paperOf = (step) => step.docs[0];
const isLocked = (step) => !step.done && !step.key && step.data?.review?.cause === 'locked';
const lockedWhy = (step) => whyNote(sit.lockedOthers, isAnother(paperOf(step).id));

// The paper in front, which of its questions is asked, its place ("1 of 3") and those behind it, or null. Until what
// waits has been read, the one the desk was left with, so that nothing moves.
export function asking() {
  const step = sit?.step;
  if (!step && awaited()) return T.deskHeld?.front ?? null;
  if (!step || sit.ended || !step.docs.length || !can('edit')) return null;
  const after = sit.steps.indexOf(step);
  const rest = [...sit.steps.slice(after + 1), ...sit.steps.slice(0, after)].filter((s) => !s.done && !s.others && s.docs.length);
  const open = waiting().length;
  // The page the question is about, which is known once the paper has been read.
  const doubt = step.data?.doubts[step.at];
  const page = doubt ? Math.min(doubtPage(doubt), step.data.doc.pages || 1) : 1;
  return { paper: paperOf(step), at: step.at, page, place: open > 1 ? `1 of ${open}` : 'The last one', behind: [...step.docs.slice(1), ...rest.map(paperOf)] };
}

// Whether what waits is still to be read, so that nobody knows yet what is asked.
export const awaited = () => can('edit') && (sit ? !sit.ready : T.deskArrivals?.needs_look_total > 0);

// at: 'desk' or 'view', one of them at a time.
export function note(d, { at = 'desk', settled: done = false } = {}) {
  box ||= h('div', { class: 'l-note', hidden: true, onkeydown: onKey });
  // The note moves between the desk and the large paper, so other buttons lie under the pointer.
  if (box.dataset.at !== at) {
    sit?.moved();
    // Its place on the desk stays as tall as it was, so that what lies below does not move.
    if (at === 'view' && box.parentNode) box.parentNode.style.minHeight = getComputedStyle(box.parentNode).height;
  }
  box.dataset.at = at;
  if (at === 'view') viewed = d.id;
  else settled = done;
  if (at === 'view' && can('edit')) turnTo(d);
  // Seen large, a paper that waits for an admin is turned to before its time.
  else if (at === 'desk' && sit?.step?.others && waiting().length) sit.visit(waiting()[0]);
  render();
  return box;
}

// Puts the note in el, with what is typed in it. Moving it, even to where it is, would take the keyboard from whoever is
// typing in it.
export function put(el) {
  if (box.parentNode !== el) drawAround(lock?.input, () => el.append(box));
}

// Takes el off the desk, where the note may lie in it.
export function takeOff(el) {
  drawAround(el.contains(box) ? lock?.input : null, () => el.remove());
}

// The paper beside which the note stands is the one to ask about.
function turnTo(d) {
  if (!sit) return start(undefined, d.id);
  if (!sit.ready) return sit.visit(d.id);
  if (sit.step?.docs.some((x) => x.id === d.id) || !sit.steps.some((s) => !s.done && s.docs.some((x) => x.id === d.id))) return undefined;
  return sit.visit(d.id);
}

// What needs a look has changed. first: the paper to begin with, if it still waits. A list kept from before is not
// asked about: its papers may have been answered elsewhere since.
export function feed(first) {
  const list = T.deskArrivals;
  if (!list || T.deskAsked == null || !can('edit')) return;
  const read = { rows: list.needs_look, total: list.needs_look_total, asked: T.deskAsked };
  if (sit) sit.feed(read);
  else if (read.total || sitting.keeps()) start(read, read.rows.some((d) => d.id === first) ? first : undefined);
}

// Whether the Library may be left.
export const leaving = () => sit?.leaving() ?? true;

const beforeUnload = (e) => {
  // Not once the page has been emptied for someone else.
  if (!M.ctx.me() || !box?.isConnected || !(sit?.unsaved() || sit?.halfway())) return;
  e.preventDefault();
  e.returnValue = '';
};

function start(read, wanted) {
  addEventListener('beforeunload', beforeUnload);
  addEventListener('archive:unsaved', beforeUnload);
  M.stops.push(stop);
  const ctx = { ...M.ctx, toast, keyBox };
  sitting.open(ctx, seen, { ...read, wanted, others: true });
  sit = sitting.now();
}

function stop() {
  removeEventListener('beforeunload', beforeUnload);
  removeEventListener('archive:unsaved', beforeUnload);
  clearTimeout(waitTimer);
  if (sit && sitting.now() === sit) sit.end();
  sit = box = on = pressed = refocus = waited = keySheet = lock = null;
  drafts = new Map();
  drawn = refused = '';
  settled = answeringAll = saving = false;
}

// A message about what was just pressed stands under the answers, where it is in sight.
function toast(text, opts = {}) {
  const here = pressed && sit?.step === pressed && opts.kind !== 'ok' && !opts.undo && box && !box.hidden && box.checkVisibility();
  if (!here) return M.ctx.toast(text, opts);
  tell(text);
  return { close() {}, shown: () => false, update() {} };
}

// Says it under the answers, and leaves whoever is typing in their field. The press it is about is over.
function tell(text) {
  const at = document.activeElement;
  const field = box.contains(at) && at.dataset.field;
  refused = text;
  render();
  const input = field && inputs().find((i) => i.dataset.field === field);
  if (input) input.focus();
  else follow();
  refocus = null;
}

// The key's form, in a sheet of its own; null takes it away.
function keyBox(form) {
  if (!form) return keySheet?.close();
  const title = form.getAttribute('aria-label');
  const content = document.createDocumentFragment();
  content.append(h('div', { class: 'panel-head' }, h('h2', null, title),
    h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => keySheet.close() }, icon('close'))),
  h('div', { class: 'panel-body' }, form));
  keySheet = M.ctx.sheet(content, { label: title });
  return undefined;
}

/* ---------- what the sitting calls ---------- */

function changed() {
  sit = sitting.now();
  if (!sit.loading && !sit.saving) box?.removeAttribute('aria-busy');
  if (on !== sit.on) {
    // Something else is asked: what was said was about the question before, and focus in the note goes along.
    on = sit.on;
    refused = '';
    if (pressed !== sit.step) pressed = null;
    // Whoever is typing the password of the paper still in front stays there.
    const typing = lock && document.activeElement === lock.input && sit.step?.docs[0]?.id === lock.id;
    if (box?.contains(document.activeElement) && !typing) refocus ||= {};
  }
  render();
  redraw();
}

const seen = {
  draw: changed,
  question: changed,
  progress: changed,
  mark() {},
  // A refusal or a lost answer stands under the answers it was about.
  wrong(text) {
    if (!box || box.hidden || !box.checkVisibility()) return false;
    tell(text);
    return true;
  },
  // While every answer of a form is handed over, there is no field to write one into.
  field() {
    if (answeringAll) return null;
    return inputs()[0] ?? null;
  },
  fields: inputs,
  started: () => Boolean(lock?.input.value) && lock.id === sit?.step?.docs[0]?.id,
  busy(is) {
    clearTimeout(waitTimer);
    const ended = saving && !is;
    saving = is;
    if (!box) return;
    for (const input of inputs()) input.readOnly = is;
    drawTrying();
    if (!is) {
      box.removeAttribute('aria-busy');
      box.querySelector('[data-waiting]')?.removeAttribute('data-waiting');
      if (!ended) return;
      // Counts, the tray and the paper on show are not what they were.
      dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] }));
      if (box.dataset.at === 'view') view.answered?.();
      return;
    }
    if (sit.trying) return;
    const button = waited;
    waitTimer = setTimeout(() => { box?.setAttribute('aria-busy', 'true'); button?.setAttribute('data-waiting', ''); }, 300);
  },
  // What is up is the paper before, and takes no answer.
  loading() { box?.setAttribute('aria-busy', 'true'); },
  filed(step, doc, picks) {
    fileAway(doc);
    drafts.delete(paperOf(step).id);
    pressed = null;
    const folder = M.ctx.me().collections.length > 1 ? ` in ${doc.collection.name}` : '';
    return { text: `Filed${folder}${said(picks)}` };
  },
  unlocked(step) {
    // Open now, it goes as a plain page.
    T.deskEl?.querySelector(`.l-desk-asked[data-id="${paperOf(step).id}"] .l-desk-lock`)?.remove();
    fileAway(step.data.doc);
    pressed = null;
  },
  refused(step, result) {
    if (!box || box.hidden || !box.checkVisibility() || lock?.id !== paperOf(step).id) return false;
    refused = stillLocked(result);
    lock.wrong = true;
    render();
    refocus = null;
    const now = document.activeElement;
    if (now && now !== document.body && !box.contains(now)) return true;
    lock.input.focus({ preventScroll: true });
    lock.input.select();
    return true;
  },
  ask(text) {
    const words = h('span', null, text);
    return { ...askLeave(M.ctx, words), words };
  },
};

function said(picks) {
  const parts = Object.entries(picks).filter(([field]) => field !== 'collection').map(([field, value]) => {
    if (field === 'person') return `for ${shown(field, value)}`;
    if (field === 'sender') return value ? `from ${value}` : shown(field, value);
    if (field === 'date') return value ? longDate(value) : 'without a date';
    return shown(field, value);
  });
  return parts.length ? `, ${parts.join(', ')}` : '';
}

/* ---------- the desk around it ---------- */

// The answered paper is still up, and it is what goes to the folder. Beside a large paper nothing is in sight to go.
function fileAway(doc) {
  const paper = box?.dataset.at === 'desk' && T.deskEl?.querySelector(`.l-desk-asked[data-id="${doc.id}"] .l-desk-page`);
  if (paper) intoFolder(doc.collection.id, paper, MOTION.send);
  lift = Boolean(paper);
}

// After the sitting has finished what it was doing: the desk draws around the note, and focus follows the question.
function redraw() {
  if (queued) return;
  queued = true;
  queueMicrotask(() => {
    queued = false;
    if (!T.lib || !sit) return;
    if (layer() === 'desk' && !S.paper) {
      redrawDesk();
      if (lift) rise();
    }
    lift = false;
    follow();
  });
}

// The next paper asked about comes up from a little below, turning straight.
function rise() {
  if (still()) return;
  const easing = getComputedStyle(document.documentElement).getPropertyValue(MOTION.rise.ease).trim() || 'ease-out';
  T.deskEl?.querySelector('.l-desk-asked')?.animate([{ transform: `translateY(${MOTION.rise.by}px) rotate(3deg)`, opacity: 0.3 }, {}], { duration: MOTION.rise.ms, easing });
}

function follow() {
  if (!refocus || !box) return;
  // Whoever has gone elsewhere meanwhile, such as to search or to an Undo, stays there.
  const now = document.activeElement;
  if (now && now !== document.body && now.id !== 'page' && !box.contains(now)) {
    refocus = null;
    return;
  }
  // The note has left the paper shown large, which takes the keyboard it had.
  if (box.dataset.at === 'view' && box.hidden) {
    refocus = null;
    box.closest('.l-view-box')?.focus({ preventScroll: true });
    return;
  }
  const { step, at, keys } = refocus;
  // The same question can be drawn anew under the focus, which then has nowhere to be.
  if (!sit.ended && sit.step === step && step.at === at && document.activeElement !== document.body) return;
  if (sit.loading) return;
  const next = !box.hidden && box.querySelector('.l-note-opts :is(button, input), .l-note-next');
  if (!next && !sit.ended && !sit.step?.others) return;
  refocus = null;
  if (!next) return T.deskEl?.querySelector('.l-desk-paper')?.focus();
  // A field focused after a tap would raise a phone's keyboard over the question.
  if (next.matches('input') && !keys) return box.firstElementChild.focus({ preventScroll: true });
  next.focus();
}

/* ---------- drawing ---------- */

function render() {
  if (!box) return;
  const at = box.dataset.at;
  const step = sit?.step;
  const here = step && !sit.ended && step.docs.length && (at === 'desk' || step.docs.some((d) => d.id === viewed));
  if (!here) return rest(at === 'desk' && settled && (!sit || sit.ended));
  // Read, the question; unread, what is up stays until it has come.
  if (!step.done && !step.key && !step.data && !sit.problem) return undefined;
  // The key's note has a way past only while something else waits to be asked.
  const foot = at === 'desk' && (!step.key || (!step.others && waiting().length > 1)) ? footOf() : null;
  const locked = isLocked(step);
  const sig = JSON.stringify([at, step.docs.map((d) => [d.id, d.cause]), step.at, step.done, step.key, step.data ? asAsked(step.data) : null, step.back && step.along, sit.problem?.message, locked || refused]);
  box.hidden = false;
  if (sig !== drawn) {
    drawn = sig;
    // A paper that joins those the key holds up draws the note anew under whoever stands on its button.
    const onKey = step.key && box.querySelector('.l-note-go') === document.activeElement;
    paint(step);
    if (onKey) box.querySelector('.l-note-go')?.focus({ preventScroll: true });
  }
  drawTrying();
  // A locked file's refusal, and how many others are locked, are put in without a drawing.
  if (locked) {
    mark();
    const why = whyOf(step, lockedWhy(step));
    const line = box.querySelector('.l-note-why');
    if (line.textContent !== why) line.textContent = why;
  }
  // The count changes by itself, and the buttons in the foot are not typed into.
  const paper = box.firstElementChild;
  paper.querySelector('.l-note-foot')?.remove();
  if (foot) paper.append(foot);
  return undefined;
}

// Nothing to ask: all filed, or nothing to show.
function rest(done) {
  const sig = done ? 'done' : '';
  box.hidden = !done;
  if (sig === drawn) return;
  drawn = sig;
  box.classList.remove('l-note-form', 'l-note-hard', 'l-note-locked');
  drawAround(lock?.input, () => box.replaceChildren(...(done ? [h('div', { class: 'l-note-done', role: 'status' }, icon('check'), h('span', null, 'Everything is filed.'))] : [])));
  // A field that has left the page no longer empties itself as the address changes.
  lock = null;
}

function footOf() {
  const n = waiting().length;
  return h('div', { class: 'l-note-foot' }, h('span', null, n > 1 ? `1 of ${n}` : 'The last one'),
    n > 1 && h('button', { type: 'button', class: 'l-note-later', 'data-nav': true, onclick: (e) => act(e, () => sit.press(on, () => sit.next(), e)) }, 'Not now'));
}

// A press the sitting takes: what to show the wait on, and where focus goes when it is answered. One that opens
// something else has no answer to wait for.
function act(e, fn, opens) {
  const before = [pressed, refocus];
  waited = e.currentTarget;
  // A click that a key made counts no clicks.
  refocus = !opens && box.contains(document.activeElement) ? { step: sit.step, at: sit.step.at, keys: e.detail === 0 } : null;
  pressed = sit.step;
  refused = '';
  if (!fn()) [pressed, refocus] = before;
}

const button = (text, fn, more = '', opens = false) => h('button', { type: 'button', class: `l-note-opt${more ? ` l-note-${more}` : ''}`, 'data-nav': true, onclick: (e) => act(e, () => fn(e), opens) }, ...[text].flat());
const pickButton = (text, value, more = 'plain') => button(text, (e) => sit.answer(on, value, false, e), more);
const goButton = (text, fn, opens) => button(text, fn, 'go', opens);
// A button for what is not an answer. A press meant for another question, or a second click, does nothing.
const other = (text, fn, more, opens) => button(text, (e) => sit.press(on, fn, e), more, opens);
const toReview = (text, step, more = 'go') => other(text, () => openReview(M.ctx.navigate, paperOf(step).id), more, true);
// To the same question there, with the box to type in open.
const toBox = (text, step) => other(text, () => { sit.typeNext(); openReview(M.ctx.navigate, paperOf(step).id); }, 'plain', true);
// The first click also counts as a move, for a second one that comes before the paper has gone.
const trash = (step) => can('trash') && other('Trash', () => { sit.moved(); putInTrash(step); }, 'plain');

const refusal = (text) => h('p', { class: 'l-note-refused', role: 'alert' }, text);

// What a password being tried looks like, whichever screen sent it.
function drawTrying() {
  const go = lock && box.querySelector('.l-note-unlock ~ .l-note-save');
  const is = Boolean(go) && sit.trying;
  box.classList.toggle('l-note-trying', is);
  if (!go) return;
  lock.input.readOnly = sit.saving;
  go.toggleAttribute('data-waiting', is);
  if (!is) return;
  box.setAttribute('aria-busy', 'true');
  saving = true;
}

// The refusal of a password stands between the field and Unlock.
function mark() {
  const { input, wrong } = lock;
  const now = box.querySelector('.l-note-refused');
  if (now?.textContent !== refused) {
    now?.remove();
    if (refused) input.after(h('p', { class: 'l-note-refused', id: 'l-note-wrong', role: 'alert' }, refused));
  }
  if (refused && wrong) input.setAttribute('aria-invalid', 'true');
  else input.removeAttribute('aria-invalid');
  if (refused) input.setAttribute('aria-describedby', 'l-note-wrong');
  else input.removeAttribute('aria-describedby');
}

function lockOf(step) {
  const { id } = paperOf(step);
  if (lock?.id === id) return lock;
  // The desk gives the keyboard back to what has a key, once it has moved things.
  const form = passwordForm({ class: 'l-note-unlock' }, passwordField({
    class: 'l-note-field l-note-password', 'data-key': 'l-note-password', 'data-nav': true, placeholder: 'Password', 'aria-label': 'Password of this file',
    oninput: () => {
      if (!refused) return;
      refused = '';
      mark();
    },
  }));
  lock = { id, form, get input() { return form.elements[0]; }, wrong: false };
  return lock;
}

// Sends what is typed, as it is. It answers whether the press was taken.
function unlock(e) {
  const { input } = lock;
  if (!input.value) {
    input.focus();
    return false;
  }
  if (!sit.unlock(on, input.value, e)) return false;
  lock.wrong = false;
  mark();
  return true;
}

// What an Undo that brought the question back did with the papers its answer had filed along is said after it.
function whyOf(step, asks) {
  const others = step.back && othersBack(step.along, true);
  return asks && others ? `${asks.replace(/\.?$/, '.')} ${others}` : asks || others;
}

function paint(step) {
  const was = lock?.input;
  const typing = lock && document.activeElement === lock.input;
  const { title, why: asks, opts, form, hard } = content(step);
  if (!isLocked(step)) lock = null;
  const why = whyOf(step, asks);
  box.classList.toggle('l-note-form', !!form);
  box.classList.toggle('l-note-hard', !!hard);
  box.classList.toggle('l-note-locked', isLocked(step));
  // The new paper takes the field out of the old one as it is built.
  drawAround(was, () => box.replaceChildren(h('div', { class: 'l-note-paper', role: 'group', 'aria-labelledby': 'l-note-q', tabindex: '-1' },
    h('p', { class: 'l-note-q', id: 'l-note-q' }, title),
    why && h('p', { class: 'l-note-why' }, why),
    h('div', { class: 'l-note-opts' }, opts),
    refused && !isLocked(step) && refusal(refused))));
  if (lock && typing) lock.input.focus({ preventScroll: true });
}

function content(step) {
  if (step.done) return { title: 'Sorted out', why: 'There is nothing left to settle.', opts: [other('Next', () => sit.next(), 'go l-note-next')] };
  if (step.key) return keyNote(step);
  if (!step.data) return { title: 'This paper didn’t load', why: sit.problem.message, hard: true, opts: [other('Try again', () => sit.reload(), 'go')] };
  const { data } = step;
  // Which of two scans to keep is chosen with both in sight, so nothing here answers it.
  if (data.copy) return { title: 'Is this a second copy?', why: firstSentence(reason(data.copy)), hard: true, opts: [toReview('See both', step)] };
  const q = data.doubts[step.at];
  if (q.field === 'none' || q.field === 'read') return hardNote(step, q);
  if (q.field === 'collection') return folderNote(step);
  const rest = data.doubts.slice(step.at);
  if (rest.every((d) => bare(data, d))) return formNote(step, rest);
  if (bare(data, q)) return formNote(step, [q]);
  return choiceNote(step, q);
}

function keyNote(step) {
  const n = step.docs.length;
  const refusedKey = step.docs.every((d) => d.cause === 'key_refused');
  const help = step.others ? `An admin can ${refusedKey ? 'replace' : 'add'} it in Settings.` : `One key files ${n === 1 ? 'it' : 'them all'}.`;
  return {
    title: refusedKey ? 'The AI key was refused' : 'There is no AI key',
    why: `${plural(n, 'paper')} ${n === 1 ? 'is' : 'are'} waiting, as nothing can read ${n === 1 ? 'it' : 'them'}. ${help}`,
    hard: true,
    opts: step.others ? [] : [goButton(refusedKey ? 'Replace the key' : 'Add the key', (e) => sit.key(on, e), true)],
  };
}

function hardNote(step, q) {
  const { review } = step.data;
  const cause = review.cause;
  const retry = review.can_retry && goButton('Try again', (e) => sit.retry(on, e));
  const fill = (more) => toReview('Fill it in', step, more);
  const note = (title, why, ...opts) => ({ title, why, opts: opts.filter(Boolean), hard: true });
  if (cause === 'locked') {
    const two = h('div', { class: 'l-note-two' }, fill('plain'), trash(step));
    return note('This file is locked', lockedWhy(step), lockOf(step).form, button('Unlock', unlock, 'go l-note-save'), two);
  }
  if (cause === 'no_credit') {
    const title = unpaidTitle(review.reason);
    // The server's reason says what to do about a limit, which topping up does not lift.
    return note(title, title.endsWith('no credit') ? 'Top it up with the provider, then try again.' : review.reason, retry || fill('go'));
  }
  if (cause === 'ai_down' || cause === 'failed') return note(cause === 'failed' ? 'Filing it failed' : 'The AI didn’t answer', 'Trying again often helps.', retry, fill(retry ? 'plain' : 'go'));
  if (cause in HEADLINE) return note(HEADLINE[cause], 'Fill it in yourself, and it is filed like any other.', fill('go'), trash(step));
  if (cause === 'unread_pages' || q.field === 'read') {
    return note('Some pages weren’t read', 'The rest is filed as it should be.', retry, step.accepts && button('Leave it so', (e) => sit.asIs(on, e), retry ? 'plain' : 'go'));
  }
  return note('Is this right?', q.why, step.accepts && goButton('Looks right', (e) => sit.asIs(on, e)), toReview('Something else…', step, 'plain'));
}

function folderNote(step) {
  const now = step.data.doc.collection.id;
  const folders = M.ctx.me().collections;
  const mine = folders.find((c) => c.id === now);
  const others = folders.filter((c) => c !== mine);
  return {
    title: 'Where does it belong?',
    // A button for each of many folders would hang far under the tray.
    opts: [mine && pickButton(`Keep in ${mine.name}`, mine.id, 'go'), ...others.slice(0, 3).map((c) => pickButton(c.name, c.id)), others.length > 3 && toReview('Something else…', step, 'plain')].filter(Boolean),
  };
}

const bare = (data, q) => (q.field === 'date' || q.field === 'sender') && choices(data, q).length < 2;

function choiceNote(step, q) {
  const { data } = step;
  const all = choices(data, q);
  if (q.field === 'person' && all.length === 2) {
    return { title: `Is this for ${all[0]} or ${all[1]}?`, opts: [...all.map((name) => personButton(name)), toBox(boxLabels(q.field)[0], step)] };
  }
  const idKind = isAdded(q.field) && attributeOf(q.field).kind === 'id';
  const candidates = [q.guess, ...q.others].filter(Boolean);
  const written = (v) => (idKind ? candidates.find((c) => valueOf(c) === v)?.value ?? v : shown(q.field, v));
  if (all.length === 2 && isAdded(q.field)) {
    const word = attributeOf(q.field).builtin ? wordFor(q.field).toLowerCase() : wordFor(q.field);
    return { title: `Is the ${word}…`, opts: [...all.map((v) => pickButton(written(v), v)), toBox(boxLabels(q.field)[0], step)] };
  }
  return { title: askOf(q.field), opts: [...all.slice(0, 3).map((v) => pickButton(written(v), v)), toBox(boxLabels(q.field)[0], step)] };
}

function personButton(name) {
  const id = T.desk?.people.find((p) => p.name === name)?.id ?? 0;
  return button([face({ id, name }, 's', { fly: false }), h('span', null, name)], (e) => sit.answer(on, name, false, e), 'person');
}

// Who it is from and when, where nothing is offered to pick between.
function formNote(step, doubts) {
  const { data } = step;
  const id = paperOf(step).id;
  const draft = drafts.get(id) ?? {};
  const fields = doubts.map((q) => {
    const date = q.field === 'date';
    const guess = choices(data, q)[0] ?? '';
    const input = h('input', {
      class: 'l-note-field', 'data-field': q.field, 'data-nav': true, ...(date ? { type: 'date' } : { type: 'text', autocomplete: 'off', list: 'l-note-senders' }),
      value: guess, required: true,
      oninput: (e) => {
        e.target.dataset.changed = '';
        empty();
        if (e.target.hasAttribute('aria-invalid')) say('');
        e.target.removeAttribute('aria-invalid');
        drafts.set(id, { ...drafts.get(id), [q.field]: e.target.value });
        if (whole) whole.dataset.said = e.target.value;
      },
    });
    if (q.field in draft) {
      input.value = draft[q.field];
      input.dataset.changed = '';
    }
    // An empty date is written by Safari as today's.
    const empty = () => input.classList.toggle('rv-empty', date && !input.value);
    empty();
    // A box holds one line, so a name longer than it is written out over it while it is not being typed in. The
    // stylesheet writes it, so that the label says the field's name alone.
    const whole = !date && h('i', { class: 'l-note-whole', 'aria-hidden': 'true', 'data-said': input.value });
    return { q, label: h('label', null, h('span', null, date ? 'Date' : 'From'), input, whole), input };
  });
  const both = doubts.length === 2;
  const title = both ? 'Who is it from, and when?' : askOf(doubts[0].field);
  const save = (e, undated) => {
    const none = ({ q }) => undated && q.field === 'date';
    for (const { input } of fields) input.removeAttribute('aria-invalid');
    const wrong = fields.find((f) => !none(f) && (!f.input.value.trim() || !f.input.validity.valid));
    if (wrong) {
      const half = wrong.input.validity.badInput || wrong.input.value.trim();
      wrong.input.setAttribute('aria-invalid', 'true');
      say(wrong.q.field === 'sender' ? 'Type who it is from first.' : half ? 'That is not a whole date yet.' : 'Choose a date first, or press No date.');
      wrong.input.focus();
      return false;
    }
    const answers = fields.map((f) => (none(f) ? [null, false] : [f.input.value.trim(), f.input.value !== f.input.defaultValue]));
    if (!both) return sit.answer(on, ...answers[0], e);
    answeringAll = true;
    try { return sit.answerAll(on, answers, e); } finally { answeringAll = false; }
  };
  const senders = fields.some(({ q }) => q.field === 'sender') && h('datalist', { id: 'l-note-senders' }, (T.facets?.sender ?? []).map((s) => h('option', { value: s.name })));
  // From before when, whichever the server asked first; the answers go in its order.
  const labels = [...fields].sort((a, b) => (a.q.field === 'sender' ? -1 : 1) - (b.q.field === 'sender' ? -1 : 1)).map((f) => f.label);
  return { title, form: true, opts: [...labels, senders, button('Save', (e) => save(e), 'go l-note-save'),
    doubts.some((q) => q.field === 'date') && button('No date', (e) => save(e, true), 'plain')].filter(Boolean) };
}

// Says what a field lacks, under the answers, with nothing drawn anew: a date typed half way would be lost.
function say(text) {
  box.querySelector('.l-note-refused')?.remove();
  if (text) box.querySelector('.l-note-opts').after(refusal(text));
}

function onKey(e) {
  if (e.key !== 'Enter' || e.repeat || !e.target.matches('input')) return;
  e.preventDefault();
  box.querySelector('.l-note-save')?.dispatchEvent(new MouseEvent('click', { bubbles: true }));
}

/* ---------- Trash ---------- */

async function putInTrash(step) {
  const doc = paperOf(step);
  const path = `/api/documents/${doc.id}`;
  try {
    await api.post(path + '/trash');
  } catch (e) {
    // A lost answer may have been a yes.
    const now = (e.unanswered || e.status === 404) && await api.get(path).catch(() => null);
    if (!now?.in_trash) {
      refocus = null;
      return M.ctx.toast(`Not moved to Trash: ${e.message}`, { kind: 'bad' });
    }
  }
  sit?.drop(doc.id);
  M.ctx.refreshMe();
  dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] }));
  const filed = { title: doc.title || doc.file, collection: doc.collection };
  const until = new Date(Date.now() + M.ctx.me().trash_days * 86_400_000).toISOString();
  M.ctx.toast(words.thrownAway(filed.title, until), {
    kind: 'ok',
    undo: can('restore') ? () => api.post(path + '/restore').then(() => {
      M.ctx.toast(words.backOne(filed), { kind: 'ok' });
      M.ctx.refreshMe();
      dispatchEvent(new CustomEvent('archive:uploaded', { detail: [] }));
      return askAgain();
    }).catch((e) => M.ctx.toast(e.unanswered ? 'No answer came back, so it may or may not have been saved.' : e.message, { kind: 'bad' })) : undefined,
  });
  return undefined;
}

// The desk tells of a change in what waits only, and may not have seen this one go.
async function askAgain() {
  const asked = performance.now();
  const list = await api.get('/api/arrivals');
  sit?.feed({ rows: list.needs_look, total: list.needs_look_total, asked });
}
