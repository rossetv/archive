// Going through the documents that need a look: their order, the answers, saves and undos, and the answers that were
// lost. It draws nothing and knows no address: the view it is given shows what is asked and holds the field.
//
// view.draw(how)      the step on show anew, the end, or the problem in the way of either
// view.question()     the question alone, on the same page
// view.progress()     what is left has changed, and nothing on show
// view.mark()         the value that is meant, on the page
// view.field()        the input that is open, or null
// view.busy(on)       a save is on its way
// view.loading()      the next step is being read, until the next draw
// view.filed(step, doc, picks)  a paper was filed, before the next one is asked about; it may answer the message for it,
//                     { text, mark }. A view may do without it.
// view.ask(text)      asks before typed text is lost: { answer, leave, words }, words being the element with the text
import { settles } from '../document/callout.js';
import { uncovered } from '../steps.js';
import { composed, joinable, likeliest, pressed } from './answers.js';
import { fetchAhead } from './pages.js';
import { askOn, DOUBT, late, LEFT_IN_DOUBT, needsKey, patiently, ran, whenBack } from './pile.js';
import { addKey } from './sheets.js';
import { arrived, asAsked, attributeOf, current, file, isMany, isOn, namesIn, onScreen, read, said, settled, shown, takeBack, undoable } from './step.js';

// The sitting on screen; null once the person has left it.
let R = null;
// The message of this sitting now showing: a new one takes its place.
let message;
const LOSE = 'What you typed is not saved. If you leave, it is lost.';
// What leaving would lose, or may not have been kept.
const lossSaid = () => {
  if (R.steps.some((s) => !s.done && s.lost)) return LEFT_IN_DOUBT;
  // Nothing typed is waiting but what is on its way.
  const sending = R.answering && R.steps.every((s) => s.done || s === cur() || !s.typed.size);
  return sending ? 'Your answer is still being saved. If that fails, it is lost.' : LOSE;
};
// The question about leaving while it is open.
let leaving = null;

const cur = () => R.trail[R.pos];
const waiting = () => R.steps.filter((s) => !s.done);
const docsIn = (steps) => steps.reduce((n, s) => n + s.docs.length, 0);
const nameOf = (s) => s.docs[0].title || s.docs[0].file;
const doubt = () => cur().data?.doubts[cur().at] ?? { field: 'none' };

// Something of the person's is in the open field and not sent: typed, emptied, half typed, or changed and still
// being worked on.
const unsent = () => {
  const input = R?.view.field();
  return !!input && (input.value !== input.defaultValue || input.validity.badInput
    || (input === document.activeElement && 'changed' in input.dataset));
};

// What the field's box holds for an answer: of several names the typed one, which is last.
const typedPart = (field, value) => String((isMany(field) ? namesIn(value).pop() : value) ?? '');

// Whether moving on by itself would lose or leave behind something of the person's on the step on show. sent
// holds the answers of theirs that have reached the server, if any have.
function holding(sent) {
  const input = R.view.field();
  const typedSince = unsent() && (input.validity.badInput || !sent || input.value.trim() !== typedPart(doubt().field, sent[doubt().field]));
  return typedSince || Object.entries(cur().picks).some(([field, value]) => sent?.[field] !== value);
}

const notSent = (step, sent, ctx = R.ctx) => ctx.toast(sent
  ? `Your earlier answer for “${nameOf(step)}” was saved. What you changed since was not sent.`
  : `“${nameOf(step)}” was sorted out meanwhile. What you changed was not sent.`, { kind: 'bad' });

// Whether an answer picked on step differs from what was on show, which accepting it does not.
const changed = (step) => Object.entries(step.picks).some(([field, value]) => value !== undefined && String(value ?? '') !== String(step.seen[field]));

// Whether step holds answers of the person's that are not sent: typed ones, those kept for a later question too,
// or one picked in place of what was on show.
const theirs = (step) => step.typed.size > 0 || changed(step);

// Somebody else settled the document on show. What of the person's is not sent holds the screen, and is told
// once: what they do next moves on.
function hold(step) {
  step.told = true;
  notSent(step);
}

const passSettled = (step) => (!step.told && (unsent() || theirs(step)) ? hold(step) : passOver(step));

// A typed answer to a document's first question is not saved until its last one is answered.
const typed = () => unsent() || !!R && R.steps.some((s) => !s.done && s.typed.size > 0);

// kept holds typed answers that were not saved, which their fields open with again.
function fresh(step, kept = {}) {
  Object.assign(step, { at: 0, picks: {}, seen: {}, kept, typed: new Set(Object.keys(kept)), lost: null, rerun: null, told: false });
}

async function mayLeave(mine) {
  const saved = mine.answering;
  // An answer on its way is worth waiting for, and not for ever.
  if (saved) await patiently(saved);
  if (R !== mine || !typed()) return true;
  const question = mine.view.ask(lossSaid());
  if (!saved) return question.answer;
  return askOn(question, question.words, saved, () => (R === mine && typed() ? lossSaid() : ''));
}

async function start(mine, wanted) {
  mine.problem = null;
  const rows = [];
  try {
    let cursor = '';
    do {
      const page = await mine.ctx.api.get(`/api/documents?status=needs&sort=added&limit=200${cursor && '&cursor=' + encodeURIComponent(cursor)}`);
      rows.push(...page.documents);
      cursor = page.next_cursor;
    } while (cursor);
  } catch (e) {
    if (R !== mine) return;
    mine.problem = e;
    draw();
    return;
  }
  if (R !== mine) return;
  // Someone who cannot change settings cannot give the AI its key, so those documents are not theirs to review.
  const admin = mine.ctx.can('manage_settings');
  const step = (docs, key) => ({ docs, key, at: 0, picks: {}, seen: {}, kept: {}, how: {}, typed: new Set(), skips: 0, done: null, undo: [] });
  R.steps = rows.filter((d) => !needsKey(d)).map((d) => step([d], false));
  const held = admin ? rows.filter(needsKey) : [];
  if (held.length) R.steps.push(step(held, true));
  if (!R.steps.length) { finish(); return; }
  const at = R.steps.findIndex((s) => s.docs.some((d) => d.id === wanted));
  if (wanted && at < 0) mine.ctx.toast('That one was already sorted out');
  await visit(R.steps[Math.max(0, at)]);
}

/* ---------- moving between documents ---------- */

async function visit(step, how) {
  const mine = R;
  const seq = ++mine.seq;
  const current = () => R === mine && mine.seq === seq;
  if (cur() !== step) {
    mine.trail = mine.trail.slice(0, mine.pos + 1);
    mine.trail.push(step);
    mine.pos = mine.trail.length - 1;
  }
  Object.assign(mine, { editing: false, ended: false, loading: true, problem: null });
  // One read before is shown at once, and looked at again afterwards.
  const known = !step.done && !step.key && step.data;
  if (!step.done && !step.key && !known) {
    mine.view.loading();
    mine.view.field()?.setAttribute('readonly', '');
    let data, problem;
    try { data = await read(step.docs[0].id, mine.ctx); } catch (e) { problem = e; }
    if (!current()) return;
    mine.loading = false;
    if (problem) {
      mine.problem = problem;
      return draw();
    }
    if (!data) return passOver(step, data === false, theirs(step));
    take(step, data);
  }
  mine.loading = false;
  draw(how);
  const next = nextOpen(step);
  if (next && !next.key) readAhead(next);
  if (known) check(step, current);
}

const take = (step, data) => Object.assign(step, { data, accepts: settles(data.doc), at: Math.min(step.at, data.doubts.length - 1) });

function readAhead(step) {
  fetchAhead(step.docs[0].id);
  // A failure is left for the visit, which reads it then.
  if (!step.data) read(step.docs[0].id, R.ctx).then((data) => { if (data && !step.data && !step.done) take(step, data); }, () => {});
}

// What is on show may have changed or gone since it was read.
async function check(step, stillHere) {
  const before = step.data;
  let data;
  // With no answer from the server, what is shown stays; saving it says what is wrong.
  try { data = await read(step.docs[0].id, R.ctx); } catch { return; }
  // A save on its way finds out for itself.
  if (!stillHere() || R.saving || step.data !== before) return;
  if (!data) {
    if (data === null && (await recognised(step, stillHere) || !stillHere())) return;
    if (data === null && (unsent() || theirs(step))) return hold(step);
    return passOver(step, data === false, unsent() || theirs(step));
  }
  if (asAsked(data) === asAsked(before)) return;
  const touched = unsent() || Object.keys(step.picks).length > 0;
  const typedNow = unsent() && { [doubt().field]: R.view.field().value };
  // After a lost answer the change may be the person's own.
  const own = step.lost || step.rerun;
  fresh(step, { ...Object.fromEntries([...step.typed].map((f) => [f, step.picks[f] ?? step.kept[f]])), ...typedNow });
  take(step, data);
  R.editing = false;
  draw();
  if (!own) R.ctx.toast(`“${nameOf(step)}” was changed meanwhile${touched ? ', so nothing was saved' : ''}`);
}

// A step found settled on coming back to it may be the person's own doing, by a request whose answer was lost.
async function recognised(step, stillHere) {
  if (!step.lost && !step.rerun) return false;
  const doc = await R.ctx.api.get(`/api/documents/${step.docs[0].id}`).catch(() => null);
  if (!doc) return false;
  if (!stillHere()) return true;
  if (step.rerun && ran(doc, step.rerun.had)) {
    Object.assign(step, { done: 'again', rerun: null });
    draw();
    R.ctx.toast('Reading it again', { kind: 'ok' });
    return true;
  }
  const sent = arrived(doc, step.lost);
  if (!sent) return false;
  if (holding(sent)) { notSent(step, sent); return true; }
  // Trashed, or no longer theirs, with more still to ask: there is no question to show.
  if (doc.status === 'needs') {
    step.lost = null;
    passOver(step);
    return true;
  }
  const title = nameOf(step);
  asHeld(step, doc, sent);
  const words = filing(step, title, sent);
  draw();
  toastFiled(step, R.ctx, words);
  return true;
}

// Shows a step as the server has it, after a lost answer of the person's reached it. Nothing is sent from here.
function asHeld(step, doc, sent) {
  step.undo = undoable(step.lost.had, [...step.undo, ...(step.lost.undo || [])], doc);
  step.typed.clear();
  step.lost = null;
  R.ctx.refreshMe();
  if (doc.status === 'needs') {
    // One more thing to ask.
    fresh(step);
    step.data = null;
    return;
  }
  Object.assign(step, { done: 'filed', picks: { ...sent }, summary: summary(sent), partly: false });
  step.data.doc = doc;
}

// Somebody else settled it, or it is gone: said in a word, and the next one comes. One that is gone or
// hidden from this person is not named, and lost says that answers of theirs for it go with it.
function passOver(step, gone, lost) {
  step.done = 'gone';
  // Never seen, or not to be seen any more, there is nothing to stay with.
  if (!R.ends && !gone && step.data) {
    R.ctx.refreshMe();
    draw();
    return undefined;
  }
  const next = nextOpen(step);
  if (R.ends) {
    R.trail.splice(R.pos, 1);
    R.pos--;
  } else drop([step]);
  if (gone && lost) R.ctx.toast('That one is no longer here. What you changed was not sent.', { kind: 'bad' });
  else R.ctx.toast(gone ? 'That one is no longer here' : `“${nameOf(step)}” was already sorted out`);
  R.ctx.refreshMe();
  return next ? visit(next, 'next') : finish('next');
}

// Takes steps out of the sitting; the one on show may be among them only where another is turned to at once.
function drop(steps) {
  const stays = (s) => !steps.includes(s);
  const before = R.trail.slice(0, R.pos + 1).filter(stays);
  R.steps = R.steps.filter(stays);
  R.trail = R.trail.filter(stays);
  R.pos = before.length - 1;
}

// The next one still open: in order from here, those not skipped yet first, so skipped ones come round at the end.
function nextOpen(from) {
  const left = waiting().filter((s) => s !== from);
  if (!left.length) return null;
  const least = Math.min(...left.map((s) => s.skips));
  const i = R.steps.indexOf(from);
  const round = R.steps.slice(i + 1).concat(R.steps.slice(0, i + 1));
  return round.find((s) => left.includes(s) && s.skips === least);
}

function forward(how) {
  const from = cur();
  // While a save is on its way the screen stays where it is.
  const filed = how === 'filed';
  if (!from || (R.saving && !filed)) return false;
  // After going back, forward returns to where the person was.
  if (R.pos < R.trail.length - 1 && !filed) { R.pos++; visit(cur(), 'next'); return; }
  if (!filed && !from.done) from.skips++;
  let next = nextOpen(from);
  const last = R.trail[R.trail.length - 1];
  if (filed && last !== from && !last.done) next = last;
  // The only one left stays where it is.
  if (!next && !filed && !from.done && !R.ends) return false;
  if (!next || (R.ends && !filed && next.skips > 1)) { finish(how); return; }
  if (R.ends && !filed && next.skips === 1 && !R.round) { R.round = true; R.note = R.ctx.toast('Back to what you skipped'); }
  visit(next, how);
}

// Text typed into the open field stays with its document, whose field opens with it again.
function keepTyped() {
  const step = cur();
  if (!step?.data || step.done || R.ended || R.loading || R.saving || !R.view.field()) return;
  const { field } = doubt();
  if (unsent()) {
    step.kept[field] = R.view.field().value;
    step.typed.add(field);
    delete step.picks[field];
  } else if (field in step.kept) {
    delete step.kept[field];
    step.typed.delete(field);
  }
}

// Turns to the document id, whatever is on show. False where it is not here, or a save is on its way.
function visitDocument(id) {
  const step = !R.saving && pull(id);
  if (!step) return false;
  if (step === cur() && !R.ended && !R.problem && (step.data || step.key || step.done)) return true;
  keepTyped();
  visit(step, 'next');
  return true;
}

const pull = (id) => R.steps.find((s) => s.docs.some((d) => d.id === id));

function backward() {
  if (R.saving) return false;
  if (R.ended) {
    if (R.pos >= 0) visit(cur(), 'back');
    return;
  }
  if (R.pos < 1) return;
  R.pos--;
  visit(cur(), 'back');
}

/* ---------- what is asked ---------- */

// Something else is asked from here on: on is a new object each time.
function begin() {
  R.since = performance.now();
  R.on = cur() && !R.ended ? { step: cur(), at: cur().at } : null;
}

// What was typed for the question on show and not saved, as its field opens with it again.
function kept() {
  const step = cur();
  const { field } = doubt();
  const value = !step.done && !step.key && step.data ? step.kept[field] : undefined;
  return value === undefined ? undefined : typedPart(field, value);
}

const reopenField = () => { if (kept() !== undefined) R.editing = true; };

function draw(how) {
  begin();
  if (!R.problem && !R.ended) reopenField();
  R.view.draw(how);
}

function question() {
  reopenField();
  R.view.question();
}

// None is left to go to.
function finish(how) {
  R.ended = true;
  R.seq++;
  R.loading = false;
  R.problem = null;
  R.note?.close();
  draw(how);
}

/* ---------- answers ---------- */

// One answer at a time. A press this soon after a question appears was meant for the one before it, which nobody
// has read yet, and so was the second click of a double click, which a system may allow a long second for.
// on is the question the answer was drawn for: once another is asked, it is nobody's answer.
const once = (on, e, fn) => {
  if (!R || !on || on !== R.on || R.loading || R.saving) return false;
  const age = (e?.timeStamp ?? performance.now()) - R.since;
  if (age < 350 || (e?.detail > 1 && age < 1000)) return false;
  fn();
  return true;
};

// Runs a save; the screen stays as it is, with what was typed, until the server has it.
// about is the step the save is of, where that is not the one on show; again is offered if it fails.
async function sending(send, failed = 'Not saved', about, again) {
  const mine = R;
  const step = cur();
  mine.saving = true;
  mine.view.busy(true);
  const input = R.view.field();
  if (input) input.readOnly = true;
  const done = () => {
    mine.saving = false;
    if (R === mine) mine.view.busy(false);
  };
  try {
    // Asked once the server has answered: whether the person is still looking at this step.
    await send(() => { done(); return R === mine && !mine.ended && cur() === step; });
    if (input && !mine.loading) input.readOnly = false;
  } catch (e) {
    done();
    if (e.status === 404 && R === mine && !mine.ended && cur() === step && (about ?? step) === step) return passOver(step, true, unsent() || theirs(step));
    // While another document loads, the field still shows what is already saved.
    if (input && !mine.loading) input.readOnly = false;
    mine.ctx.toast(e.unanswered ? e.said || DOUBT : `${failed}: ${e.message || 'something went wrong'}`, { kind: 'bad', undo: again });
  }
  done();
}

function summary(picks, ctx = R.ctx) {
  const text = Object.entries(picks).map(([field, value]) => (field === 'collection'
    ? ctx.me().collections.find((c) => c.id === value)?.name : shown(field, value)));
  return text.join(', ') || 'As it is';
}

function answer(value, byHand) {
  const step = cur();
  const q = doubt();
  if (q.field !== 'none' && q.field !== 'read') {
    // Given with the box open, a name does what the button that opened it said.
    if (!R.editing) delete step.how[q.field];
    else if (value && step.how[q.field]) value = composed(step.data.doc, q, step.how[q.field], value);
    step.picks[q.field] = value;
    step.seen[q.field] = current(step.data.doc, q.field) ?? '';
    step.typed[byHand ? 'add' : 'delete'](q.field);
    delete step.kept[q.field];
    const input = R.view.field();
    // A suggestion taken with the field open is what the field says from here on, and is not something typed.
    if (input && !byHand) {
      input.value = input.defaultValue = typedPart(q.field, value);
      delete input.dataset.changed;
    }
  }
  if (step.at < step.data.doubts.length - 1) {
    step.at++;
    R.editing = false;
    begin();
    question();
    R.view.mark();
    return;
  }
  submit(step);
}

function submit(step) {
  const mine = R;
  mine.answering = sending(async (stillHere) => {
    const ctx = R.ctx;
    const title = nameOf(step);
    let result;
    try {
      // With nothing picked, what the person accepts is all they were shown.
      result = await file(step.docs[0].id, step.picks, Object.keys(step.picks).length ? step.seen : onScreen(step.data.doc), step.lost);
    } catch (e) {
      // Turned off or deleted while it was asked about: the question goes with it, and nothing was saved.
      if (e.status === 400 && await gone(step)) {
        fresh(step, Object.fromEntries([...step.typed].filter(isOn).map((f) => [f, step.picks[f] ?? step.kept[f]])));
        step.data = null;
        if (stillHere()) await visit(step);
        return;
      }
      if (e.status !== 409) {
        if ('lost' in e) step.lost = e.lost;
        if (e.unanswered && R?.steps.includes(step)) settleLater(step);
        throw e;
      }
      // Unless it has been settled altogether, which is met below.
      if (await read(step.docs[0].id, ctx).catch(() => {}) !== null) {
        fresh(step, Object.fromEntries([...step.typed].map((f) => [f, step.picks[f] ?? step.kept[f]])));
        step.data = null;
        if (stillHere()) await visit(step);
        if (step.done !== 'gone') ctx.toast(`“${title}” was changed meanwhile, so nothing was saved`);
        return;
      }
    }
    const here = stillHere();
    if (!result) {
      step.lost = null;
      // Settled because what was asked about went: there is no answer of theirs to hold the screen for.
      const dropped = here && await gone(step);
      // Asked again: the screen was free while that was looked up.
      if (here && stillHere()) await (dropped ? passOver(step) : passSettled(step));
      else if (theirs(step)) notSent(step, undefined, ctx);
      return;
    }
    step.typed.clear();
    step.lost = null;
    step.undo.push(...result.undo);
    ctx.refreshMe();
    if (!result.done) {
      // One more thing to ask, such as which collection it goes to.
      fresh(step);
      step.data = null;
      if (here) await visit(step);
      return;
    }
    const picks = { ...step.picks };
    Object.assign(step, { done: 'filed', summary: summary(picks, ctx), partly: false });
    step.data.doc = result.doc;
    const words = R === mine ? filing(step, title, picks) : { text: said(title, picks) };
    if (here) forward('filed');
    toastFiled(step, ctx, words);
  }).finally(() => { mine.answering = null; });
}

// Whether something the save named is no longer an attribute that is on.
async function gone(step) {
  await R?.ctx.refreshMe();
  return [...Object.keys(step.picks), ...step.data.doc.asked, ...(step.data.doc.attributes || []).map((v) => v.key)].some((f) => !isOn(f));
}

// An answer lost with the line down is looked for once it is back. Only reads: nothing is sent without a press.
function settleLater(step) {
  const mine = R;
  step.waiting?.();
  const stillAsked = () => R === mine && !mine.ended && cur() === step && !!step.lost;
  step.waiting = whenBack(async () => {
    if (!stillAsked()) return;
    const doc = await mine.ctx.api.get(`/api/documents/${step.docs[0].id}`);
    if (!stillAsked() || mine.saving || mine.loading) return;
    const sent = arrived(doc, step.lost);
    if (!sent) {
      // The server may yet do what the gateway gave up on.
      if (step.lost.late) throw new Error('still in doubt');
      step.lost = null;
      mine.ctx.toast(`Not saved: “${nameOf(step)}”`, { kind: 'bad' });
      return;
    }
    if (holding(sent)) { notSent(step, sent); return; }
    const title = nameOf(step);
    asHeld(step, doc, sent);
    if (step.done) {
      const words = filing(step, title, sent);
      forward('filed');
      toastFiled(step, mine.ctx, words);
      return;
    }
    // One more thing to ask, so not filed yet.
    await visit(step);
    if (!step.done) mine.ctx.toast(`Your answer for “${title}” was saved`, { kind: 'ok' });
  });
}

// The view hears of a filing first, and may word it.
const filing = (step, title, picks) => R.view.filed?.(step, step.data.doc, picks) || { text: said(title, picks) };

function toastFiled(step, ctx, words, kind = 'ok') {
  const back = async () => {
    // One answer or Undo of this sitting is on its way: this one waits for it.
    if (R?.steps.includes(step) && R.saving) return toastFiled(step, ctx, words, kind);
    // Undo turns back to that document, so what is typed on the one on show is asked about first.
    // While another loads, the bar still holds what was typed for the answer just saved.
    let left;
    if (R?.steps.includes(step) && !R.ended && !R.loading && (unsent() || cur()?.typed.size > 0 && !cur().done)) {
      if (!await R.view.ask(lossSaid()).answer) return toastFiled(step, ctx, words, kind);
      // Going back rewrites the address.
      await uncovered();
      left = cur();
    }
    // Nothing else is answered or turned to until the server has, as with the bar's Undo.
    if (R?.steps.includes(step)) return sending(() => undo(step, ctx, left), 'Not undone', step, back);
    await undo(step, ctx);
  };
  ctx.toast(words.text, { kind, mark: words.mark, undo: step.undo.length ? back : undefined });
}

// Takes back what is left of a filed step. When the server refuses because somebody else was there, answers the
// words that say so and the document as it now is.
async function takeAll(step, ctx) {
  const had = step.undo.length;
  for (;;) {
    try {
      await takeBack(step.undo);
      return {};
    } catch (e) {
      step.partly ||= step.undo.length < had;
      const refused = e.status >= 400 && e.status < 500;
      if (!refused && !e.unanswered) throw e;
      const doc = await ctx.api.get(`/api/documents/${step.docs[0].id}`).catch((unread) => { throw refused ? unread : e; });
      // An undo whose answer was lost has still been done: the rest is sent without it.
      const undone = new Set(doc.history.filter((entry) => entry.undone).map((entry) => entry.id));
      const left = step.undo.filter((id) => !undone.has(id));
      if (left.length < step.undo.length) {
        step.partly = true;
        step.undo.splice(0, step.undo.length, ...left);
        continue;
      }
      // Read, so it is known not to have been undone.
      if (!refused) throw Object.assign(e, { unanswered: late(e) });
      // Refused with the document still as it was saved: the server's own reason stands.
      if (JSON.stringify(doc) === JSON.stringify(step.data?.doc)) throw e;
      step.undo.length = 0;
      return { doc, refused: `${step.partly ? 'Only part was undone' : 'Not done'}: this document was changed elsewhere. It now shows the latest.` };
    }
  }
}

// As settleLater, for an Undo, from whichever document it was pressed on: how far it got is read and said.
// total is how many entries it set out to take back.
function undoLater(step, ctx, name, total, slow) {
  const mine = R;
  step.waiting?.();
  const stillFiled = () => R === mine && step.done === 'filed';
  step.waiting = whenBack(async () => {
    if (!stillFiled()) return;
    const doc = await ctx.api.get(`/api/documents/${step.docs[0].id}`);
    if (!stillFiled()) return;
    if (mine.saving || mine.loading) throw new Error('busy');
    const undone = new Set(doc.history.filter((entry) => entry.undone).map((entry) => entry.id));
    const left = step.undo.filter((id) => !undone.has(id));
    if (left.length === step.undo.length && slow) throw new Error('still in doubt');
    if (left.length < step.undo.length) step.partly = true;
    step.undo.splice(0, step.undo.length, ...left);
    const count = total - left.length;
    // Waiting again, so no longer counted as filed; the person is left where they are.
    if (doc.status === 'needs') reopen(step);
    else if (cur() === step && !mine.ended) {
      step.data.doc = doc;
      question();
    }
    const text = !left.length ? `Undone: ${name}` : count ? `${name}: ${count} of ${total} changes undone, ${left.length} left.` : `Not undone: ${name}`;
    toastFiled(step, mine.ctx, { text }, left.length ? 'bad' : 'ok');
  });
}

function reopen(step) {
  Object.assign(step, { done: null, data: null });
  fresh(step);
  R.ctx.refreshMe();
  if (cur() === step && !R.ended) visit(step, 'undo');
  else if (R.ended) finish();
  else R.view.progress();
}

// Takes a filed step back, on this screen or after it has been left. left is the step whose typed answers the
// person has agreed to lose by turning back, and keeps them unless that happens.
async function undo(step, ctx, left) {
  const mine = R;
  const seq = mine?.seq;
  const total = step.undo.length;
  let doc, refused;
  try {
    ({ doc, refused } = await takeAll(step, ctx));
  } catch (e) {
    if (e.unanswered && R?.steps.includes(step)) {
      // As it was filed, which is what the person knows it by.
      const name = `“${step.data?.doc.title || nameOf(step)}”`;
      e.said = `No answer came back, so ${name} may or may not have been undone.`;
      undoLater(step, ctx, name, total, late(e));
    }
    // Some of it may have been taken back, answered or not.
    if (!R?.steps.includes(step)) dispatchEvent(new CustomEvent('archive:uploaded'));
    throw e;
  }
  if (doc && doc.status !== 'needs') return showLatest(step, ctx, doc, refused);
  const tell = () => ctx.toast(refused || 'Undone', { kind: refused && 'bad' });
  step.done = null;
  step.data = null;
  fresh(step);
  ctx.refreshMe();
  if (!R?.steps.includes(step)) {
    // Activity and the Library read again when told something changed.
    dispatchEvent(new CustomEvent('archive:uploaded'));
    tell();
    return;
  }
  // The person has gone on to something else meanwhile: the step opens again without pulling them back to it.
  if (R === mine && R.seq !== seq && cur() !== step) {
    if (R.ended) finish();
    else R.view.progress();
    tell();
    return;
  }
  if (left && left !== step) fresh(left);
  const i = R.trail.lastIndexOf(step);
  R.trail = R.trail.slice(0, i + 1);
  R.pos = i;
  await visit(step, 'undo');
  if (refused) tell();
}

// It stays filed, as somebody else left it, with nothing to take back.
function showLatest(step, ctx, doc, text) {
  ctx.toast(text, { kind: 'bad' });
  ctx.refreshMe();
  if (!R?.steps.includes(step)) {
    dispatchEvent(new CustomEvent('archive:uploaded'));
    return;
  }
  step.data.doc = doc;
  step.picks = Object.fromEntries(Object.keys(step.picks).map((field) => [field, current(doc, field)]));
  step.summary = summary(step.picks);
  if (cur() === step && !R.ended) {
    question();
    R.view.mark();
  }
}

function retry() {
  const step = cur();
  sending(async (stillHere) => {
    const path = `/api/documents/${step.docs[0].id}`;
    const { api } = R.ctx;
    const had = step.rerun?.had || new Set(step.data.doc.history.map((e) => e.id));
    // Read first: it may have been settled elsewhere. Nothing is sent yet, so a failure leaves nothing in doubt.
    const doc = await api.get(path).catch((e) => { throw step.rerun ? e : Object.assign(e, { unanswered: false }); });
    // Pressed again after a lost answer: not sent twice.
    if (!step.rerun || !ran(doc, had)) {
      if (settled(doc)) {
        step.rerun = null;
        if (stillHere()) passSettled(step);
        return;
      }
      try {
        await api.post(path + '/rerun', { what: 'retry' });
      } catch (e) {
        if (!e.unanswered) throw e;
        const now = await api.get(path).catch(() => null);
        if (!now || !ran(now, had)) {
          const open = !now || late(e);
          if (open && R?.steps.includes(step)) {
            step.rerun = { had, late: late(e) };
            retryLater(step);
          }
          throw Object.assign(e, { unanswered: open });
        }
      }
    }
    Object.assign(step, { done: 'again', rerun: null });
    if (!stillHere()) return;
    R.ctx.refreshMe();
    forward('filed');
    R.ctx.toast('Reading it again', { kind: 'ok' });
  }, 'Not read again');
}

// As settleLater, for a "Try again".
function retryLater(step) {
  const mine = R;
  step.waiting?.();
  const stillAsked = () => R === mine && !!step.rerun;
  step.waiting = whenBack(async () => {
    if (!stillAsked()) return;
    const doc = await mine.ctx.api.get(`/api/documents/${step.docs[0].id}`);
    if (!stillAsked()) return;
    if (mine.saving || mine.loading) throw new Error('busy');
    if (!ran(doc, step.rerun.had)) {
      if (step.rerun.late) throw new Error('still in doubt');
      step.rerun = null;
      mine.ctx.toast(`Not read again: “${nameOf(step)}”`, { kind: 'bad' });
      return;
    }
    Object.assign(step, { done: 'again', rerun: null });
    mine.ctx.refreshMe();
    if (mine.ended) finish();
    else if (cur() === step) forward('filed');
    else R.view.progress();
    mine.ctx.toast('Reading it again', { kind: 'ok' });
  });
}

// The key works: what it was holding up is on its way, if this step is still on the screen.
function keyed(step) {
  if (R?.steps.includes(step)) {
    step.done = 'again';
    if (cur() === step) forward('filed');
  }
}
// The values the archive knows for what is typed, so that no second spelling of the same name is made; undefined
// when they are no longer wanted.
async function suggest(typed) {
  const mine = R;
  const { field } = doubt();
  const seq = mine.asked = (mine.asked || 0) + 1;
  let values = [];
  if (field === 'type' || typed) {
    try { ({ values } = await mine.ctx.api.get(`/api/values/${field}?q=${encodeURIComponent(typed)}`)); } catch { return undefined; }
  }
  if (R !== mine || mine.asked !== seq || !mine.editing) return undefined;
  // An account is answered by one of its IDs, not by its name.
  return values.flatMap((v) => (attributeOf(field).kind === 'id' ? v.ids?.[0] ?? [] : [v.name]));
}

function edit(replace) {
  const q = doubt();
  if (joinable(q.field)) cur().how[q.field] = pressed(cur().data.doc, q, cur().picks[q.field], undefined, replace);
  R.editing = true;
  question();
}

function addTheKey() {
  const step = cur();
  R.note?.close();
  addKey(R.ctx, step.docs, () => keyed(step));
}

function save() {
  const input = R.view.field();
  if (!input) return;
  const value = input.value.trim();
  if (!value || !input.validity.valid) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
  answer(value, input.value !== input.defaultValue);
}

// Gives up on the field, and on anything typed into it.
function cancel() {
  const { field } = doubt();
  cur().typed.delete(field);
  delete cur().kept[field];
  delete cur().picks[field];
  delete cur().seen[field];
  delete cur().how[field];
  R.editing = false;
  question();
}

/* ---------- what the view calls ---------- */

export const now = () => R;

// Resolves once the first step is on show. wanted is the id of the document to begin with.
// ends: it goes round the skipped ones once and comes to an end, and moves on past a document settled elsewhere.
// Otherwise they come round until none is left, and one settled elsewhere stays on show, saying so.
export function open(ctx, view, { wanted, ends = false } = {}) {
  const toast = (text, opts) => {
    message?.close();
    return (message = ctx.toast(text, opts));
  };
  R = {
    ctx: { ...ctx, toast }, view, wanted, ends, steps: [], trail: [], pos: -1, editing: false, ended: false, loading: false, saving: false, round: false,
    problem: null, on: null, seq: 0, since: 0,
    get step() { return this.trail[this.pos]; },
    get left() { return docsIn(this.steps.filter((s) => !s.done)); },
    ...ACTIONS,
  };
  return start(R, wanted);
}

const ACTIONS = {
  unsent,
  unsaved: typed,
  doubt,
  kept,
  visit: visitDocument,
  next() {
    keepTyped();
    return forward('next');
  },
  previous() {
    keepTyped();
    return backward();
  },
  // Tries what could not be read once more.
  reload: () => (cur() ? visit(cur()) : start(R, R.wanted)),
  // Goes through those that were skipped once more.
  again() {
    R.steps.forEach((s) => { s.skips = 0; });
    R.round = false;
    visit(waiting()[0], 'back');
  },
  // An action is given the on it was drawn for, and last the event it comes from, by which a press too early is told.
  // It answers whether it was taken.
  answer: (on, value, byHand, e) => once(on, e, () => answer(value, byHand)),
  asIs: (on, e) => once(on, e, () => answer()),
  retry: (on, e) => once(on, e, retry),
  key: (on, e) => once(on, e, addTheKey),
  edit: (on, replace, e) => once(on, e, () => edit(replace)),
  save: (on, e) => once(on, e, save),
  cancel(on) {
    if (on !== R.on || R.loading || R.saving) return false;
    cancel();
    return true;
  },
  undo(step) {
    if (R.loading || R.saving) return;
    message?.close();
    sending(() => undo(step, R.ctx), 'Not undone', step);
  },
  suggest,
  leaving() {
    if (!typed()) return true;
    // A second ask while the first is still being answered gets the same answer.
    leaving ||= mayLeave(R).finally(() => { leaving = null; });
    return leaving;
  },
  end() {
    R?.steps.forEach((s) => s.waiting?.());
    R = null;
  },
};
