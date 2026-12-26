// Goes through the documents that need a look, one at a time.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { replace, waiting } from './router.js';
import { settles } from './document/callout.js';
import { barParts, chips, endScreen, others } from './review/bar.js';
import { addKey, details } from './review/sheets.js';
import { beside, calm, doubtPage, fan, fetchAhead, frame, gestures, goTo, mark, pagesOf, placeOf, swap } from './review/pages.js';
import { cameFrom, needsKey, whenBack, late, ran, askOn, patiently, DOUBT, LEFT_IN_DOUBT } from './review/pile.js';
import { composed, joinable, likeliest, pressed } from './review/answers.js';
import { arrived, asAsked, attributeOf, current, file, isMany, isOn, namesIn, onScreen, plural, read, said, settled, shown, takeBack, undoable } from './review/step.js';
import { askLeave } from './settings/ui.js';
import { uncovered } from './steps.js';

// The sitting on screen; null once the person has left it.
let R = null;
// The message of this screen now showing: a new one takes its place.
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

const $ = (selector) => R.root.querySelector(selector);
const cur = () => R.trail[R.pos];
const open = () => R.steps.filter((s) => !s.done);
const docsIn = (steps) => steps.reduce((n, s) => n + s.docs.length, 0);
const nameOf = (s) => s.docs[0].title || s.docs[0].file;
const doubt = () => cur().data?.doubts[cur().at] ?? { field: 'none' };
const SCROLL_KEYS = ['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '];

export async function render(root, params, ctx) {
  if (!ctx.can('edit')) { location.replace('#/activity'); return; }
  const bg = document.querySelector('.bg');
  const toast = (text, opts) => {
    message?.close();
    return (message = ctx.toast(text, opts));
  };
  const mine = R = {
    root, ctx: { ...ctx, toast }, bg, from: cameFrom(), steps: [], trail: [], pos: -1, edit: false, ended: false, loading: false, saving: false, round: false,
    seq: 0, since: 0, zoomed: false, scrolled: false, width: innerWidth,
  };
  const view = h('div', { class: 'rv' },
    h('h1', { class: 'vh' }, 'Review'),
    h('div', { class: 'rv-stage' }),
    h('div', { class: 'fade-top' }), h('div', { class: 'fade-bottom' }),
    h('header', { class: 'rv-top' },
      h('button', { type: 'button', class: 'rv-round glass rv-leave', 'aria-label': 'Leave review', onclick: leave }, icon('close')),
      h('div', { class: 'rv-prog' }),
      h('button', { type: 'button', class: 'rv-round glass rv-info', 'aria-label': 'Details of this document', hidden: true, onclick: info }, icon('info'))),
    h('section', { class: 'rv-bar glass dense', 'aria-label': 'What needs a look', hidden: true }));
  root.append(view);
  // While a save or the next document is on its way the bar still shows the question before it.
  $('.rv-bar').addEventListener('click', (e) => {
    if (R.loading || R.saving) { e.preventDefault(); e.stopPropagation(); }
  }, true);
  addEventListener('keydown', onKey, true);
  addEventListener('resize', onResize);
  addEventListener('beforeunload', beforeUnload);
  // Asked before a session that has ended is left.
  addEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.addEventListener('resize', onKeyboard);
  gestures($('.rv-stage'), {
    active: () => R && !R.ended && R.pos >= 0 && !R.saving,
    canBack: () => R.pos > 0 || unsent(),
    next: () => forward('next'),
    back: () => backward(),
    tap: (point) => { if (!cur().key) R.zoomed = frame(sheet(), doubt(), barHeight(), { smooth: true, point: R.zoomed ? false : point }); },
  });
  $('.rv-stage').addEventListener('scroll', (e) => {
    if (e.target.matches('.rv-sheet:not(.leaving)')) mine.place = placeOf(e.target);
  }, true);
  // Their own scrolling; from then on only an answer or a button of theirs moves the page.
  for (const type of ['wheel', 'touchmove', 'pointerdown']) $('.rv-stage').addEventListener(type, () => { mine.scrolled = true; }, { passive: true });
  view.addEventListener('pointerover', (e) => { if (e.pointerType === 'mouse') peek(e, true); });
  view.addEventListener('pointerout', (e) => { if (e.pointerType === 'mouse') peek(e, false); });
  view.addEventListener('focusin', (e) => peek(e, true));
  view.addEventListener('focusout', (e) => peek(e, false));
  await start(mine, Number(params.id));
}

export function destroy() {
  removeEventListener('keydown', onKey, true);
  removeEventListener('resize', onResize);
  removeEventListener('beforeunload', beforeUnload);
  removeEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.removeEventListener('resize', onKeyboard);
  R?.bg?.classList.add('dim');
  document.body.style.removeProperty('--rv-bar');
  document.body.style.removeProperty('--rv-kb');
  R?.steps.forEach((s) => s.waiting?.());
  R = null;
}

// Something of the person's is in the open field and not sent: typed, emptied, half typed, or changed and still
// being worked on.
const unsent = () => {
  const input = R && $('#rv-input');
  return !!input && (input.value !== input.defaultValue || input.validity.badInput
    || (input === document.activeElement && 'changed' in input.dataset));
};

// What the field's box holds for an answer: of several names the typed one, which is last.
const typedPart = (field, value) => String((isMany(field) ? namesIn(value).pop() : value) ?? '');

// Whether moving on by itself would lose or leave behind something of the person's on the step on show. sent
// holds the answers of theirs that have reached the server, if any have.
function holding(sent) {
  const input = $('#rv-input');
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

export function canLeave() {
  if (!typed()) return true;
  // A second ask while the first is still being answered gets the same answer.
  leaving ||= mayLeave(R).finally(() => { leaving = null; });
  return leaving;
}

async function mayLeave(mine) {
  const saved = mine.answering;
  // An answer on its way is worth waiting for, and not for ever.
  if (saved) await patiently(saved);
  if (R !== mine || !typed()) return true;
  const words = h('span', null, lossSaid());
  const question = askLeave(mine.ctx, words);
  if (!saved) return question.answer;
  return askOn(question, words, saved, () => (R === mine && typed() ? lossSaid() : ''));
}

// A reload, closing the tab or leaving an ended session goes past canLeave.
function beforeUnload(e) {
  // Not once the page has been emptied for someone else.
  if (!R.ctx.me() || !R.root.isConnected || !typed()) return;
  e.preventDefault();
  e.returnValue = '';
}

async function start(mine, wanted) {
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
    $('.rv-stage').replaceChildren(h('div', { class: 'rv-end' }, h('h2', { class: 'title-1' }, 'Review can’t be shown'), h('p', { class: 't2', role: 'alert' }, e.message),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn large', onclick: () => { clear($('.rv-stage')); start(mine, wanted); } }, 'Try again'))));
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
  Object.assign(mine, { edit: false, ended: false, loading: true });
  // One read before is shown at once, and looked at again afterwards.
  const known = !step.done && !step.key && step.data;
  if (!step.done && !step.key && !known) {
    $('.rv-bar .rv-skip')?.setAttribute('aria-busy', 'true');
    $('#rv-input')?.setAttribute('readonly', '');
    const slow = setTimeout(() => { if (current()) $('.rv-stage').append(waiting()); }, 400);
    let data, problem;
    try { data = await read(step.docs[0].id, mine.ctx); } catch (e) { problem = e; }
    clearTimeout(slow);
    if (!current()) return;
    $('.rv-stage > .wait')?.remove();
    mine.loading = false;
    if (problem) return unread(step, problem);
    if (!data) return passOver(step, data === false, theirs(step));
    take(step, data);
  }
  mine.loading = false;
  if (!step.key) replace('#/review/' + step.docs[0].id);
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
  const typedNow = unsent() && { [doubt().field]: $('#rv-input').value };
  // After a lost answer the change may be the person's own.
  const own = step.lost || step.rerun;
  fresh(step, { ...Object.fromEntries([...step.typed].map((f) => [f, step.picks[f] ?? step.kept[f]])), ...typedNow });
  take(step, data);
  R.edit = false;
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
  asHeld(step, doc, sent);
  draw();
  toastFiled(step, R.ctx, said(nameOf(step), sent));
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
  R.trail.splice(R.pos, 1);
  R.pos--;
  if (gone && lost) R.ctx.toast('That one is no longer here. What you changed was not sent.', { kind: 'bad' });
  else R.ctx.toast(gone ? 'That one is no longer here' : `“${nameOf(step)}” was already sorted out`);
  R.ctx.refreshMe();
  const next = nextOpen(step);
  return next ? visit(next, 'next') : finish('next');
}

function unread(step, problem) {
  swap($('.rv-stage'), h('div', { class: 'rv-end' }, h('p', { role: 'alert' }, `“${nameOf(step)}” couldn’t be loaded. ${problem.message}`)));
  const bar = $('.rv-bar');
  bar.hidden = false;
  $('.rv-info').hidden = true;
  clear(bar).append(h('div', { class: 'rv-acts' },
    h('button', { type: 'button', class: 'btn ghost rv-skip', onclick: () => forward('next') }, 'Skip'),
    h('button', { type: 'button', class: 'btn primary', 'data-main': true, onclick: () => visit(step) }, 'Try again')));
  measure();
  progress();
}

// The next one still open: in order from here, those not skipped yet first, so skipped ones come round at the end.
function nextOpen(from) {
  const left = open().filter((s) => s !== from);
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
  if (!filed && unsent()) return turn(1);
  // After going back, forward returns to where the person was.
  if (R.pos < R.trail.length - 1 && !filed) { R.pos++; visit(cur(), 'next'); return; }
  if (!filed && !from.done) from.skips++;
  let next = nextOpen(from);
  const last = R.trail[R.trail.length - 1];
  if (filed && last !== from && !last.done) next = last;
  if (!next || (!filed && next.skips > 1)) { finish(how); return; }
  if (!filed && next.skips === 1 && !R.round) { R.round = true; R.note = R.ctx.toast('Back to what you skipped'); }
  visit(next, how);
}

function backward() {
  if (R.saving) return false;
  if (unsent()) return turn(-1);
  if (R.ended) {
    if (R.pos >= 0) visit(cur(), 'back');
    return;
  }
  if (R.pos < 1) return;
  R.pos--;
  visit(cur(), 'back');
}

// While the field holds something not sent, a turn goes through this document's pages, so the text stays.
function turn(by) {
  const el = sheet();
  const tops = [...el.querySelectorAll('.rv-page')].map((p) => p.offsetTop - 4);
  const to = by > 0 ? tops.find((t) => t > el.scrollTop + 1) : tops.findLast((t) => t < el.scrollTop - 1);
  if (to === undefined) return false;
  el.style.transform = '';
  R.scrolled = true;
  el.scrollTo({ top: Math.max(0, to), behavior: calm() ? 'auto' : 'smooth' });
}

function leave() {
  if (R.from) history.back();
  else R.ctx.navigate('#/activity');
}

/* ---------- answers ---------- */

// One answer at a time. A press this soon after a question appears was meant for the one before it, which nobody
// has read yet, and so was the second click of a double click, which a system may allow a long second for.
const once = (fn) => (e) => {
  const age = (e?.timeStamp ?? performance.now()) - R.since;
  if (R.loading || R.saving || age < 350 || (e?.detail > 1 && age < 1000)) return;
  fn();
};

// Runs a save; the screen stays as it is, with what was typed, until the server has it.
// about is the step the save is of, where that is not the one on show; again is offered if it fails.
async function sending(send, failed = 'Not saved', about, again) {
  const mine = R;
  const step = cur();
  mine.saving = true;
  const bar = $('.rv-bar');
  bar.setAttribute('aria-busy', 'true');
  const input = $('#rv-input');
  if (input) input.readOnly = true;
  const done = () => { mine.saving = false; bar.removeAttribute('aria-busy'); };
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

function summary(picks) {
  const text = Object.entries(picks).map(([field, value]) => (field === 'collection'
    ? R.ctx.me().collections.find((c) => c.id === value)?.name : shown(field, value)));
  return text.join(', ') || 'As it is';
}

function answer(value, byHand) {
  const step = cur();
  const q = doubt();
  if (q.field !== 'none' && q.field !== 'read') {
    // Given with the box open, a name does what the button that opened it said.
    if (!R.edit) delete step.how[q.field];
    else if (value && step.how[q.field]) value = composed(step.data.doc, q, step.how[q.field], value);
    step.picks[q.field] = value;
    step.seen[q.field] = current(step.data.doc, q.field) ?? '';
    step.typed[byHand ? 'add' : 'delete'](q.field);
    delete step.kept[q.field];
    const input = $('#rv-input');
    // A suggestion taken with the field open is what the field says from here on, and is not something typed.
    if (input && !byHand) {
      input.value = input.defaultValue = typedPart(q.field, value);
      delete input.dataset.changed;
    }
  }
  if (step.at < step.data.doubts.length - 1) {
    step.at++;
    R.edit = false;
    R.since = performance.now();
    R.scrolled = false;
    drawBar();
    show();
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
    Object.assign(step, { done: 'filed', summary: summary(picks), partly: false });
    step.data.doc = result.doc;
    if (here) forward('filed');
    toastFiled(step, ctx, said(title, picks));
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
      forward('filed');
      toastFiled(step, mine.ctx, said(title, sent));
      return;
    }
    // One more thing to ask, so not filed yet.
    await visit(step);
    if (!step.done) mine.ctx.toast(`Your answer for “${title}” was saved`, { kind: 'ok' });
  });
}

function toastFiled(step, ctx, text, kind = 'ok') {
  const back = async () => {
    // One answer or Undo of this sitting is on its way: this one waits for it.
    if (R?.steps.includes(step) && R.saving) return toastFiled(step, ctx, text, kind);
    // Undo turns back to that document, so what is typed on the one on show is asked about first.
    // While another loads, the bar still holds what was typed for the answer just saved.
    let left;
    if (R?.steps.includes(step) && !R.ended && !R.loading && (unsent() || cur()?.typed.size > 0 && !cur().done)) {
      if (!await askLeave(R.ctx, lossSaid()).answer) return toastFiled(step, ctx, text, kind);
      // Going back rewrites the address.
      await uncovered();
      left = cur();
    }
    // Nothing else is answered or turned to until the server has, as with the bar's Undo.
    if (R?.steps.includes(step)) return sending(() => undo(step, ctx, left), 'Not undone', step, back);
    await undo(step, ctx);
  };
  ctx.toast(text, { kind, undo: step.undo.length ? back : undefined });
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
      drawBar();
    }
    const words = !left.length ? `Undone: ${name}` : count ? `${name}: ${count} of ${total} changes undone, ${left.length} left.` : `Not undone: ${name}`;
    toastFiled(step, mine.ctx, words, left.length ? 'bad' : 'ok');
  });
}

function reopen(step) {
  Object.assign(step, { done: null, data: null });
  fresh(step);
  R.ctx.refreshMe();
  if (cur() === step && !R.ended) visit(step, 'undo');
  else if (R.ended) finish();
  else progress();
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
    else progress();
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
    drawBar();
    show();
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
    else progress();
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

function info() {
  if (!cur()?.data) return;
  R.note?.close();
  details(R.ctx, cur().data.doc, cur().done ? '' : doubt().field);
}

/* ---------- the lists ---------- */

// The values the archive knows, so that no second spelling of the same name is made.
async function offer(field, typed) {
  const mine = R;
  const seq = mine.asked = (mine.asked || 0) + 1;
  let values = [];
  if (field === 'type' || typed) {
    try { ({ values } = await mine.ctx.api.get(`/api/values/${field}?q=${encodeURIComponent(typed)}`)); } catch { return; }
  }
  if (R !== mine || mine.asked !== seq || !mine.edit) return;
  // An account is answered by one of its IDs, not by its name.
  const names = values.flatMap((v) => (attributeOf(field).kind === 'id' ? v.ids?.[0] ?? [] : [v.name]));
  const pick = (v, e) => once(() => answer(v))(e);
  $('.rv-chips').replaceChildren(...(field === 'type' ? chips(names, pick, current(cur().data.doc, field))
    : typed ? chips(names.slice(0, 3), pick) : others(doubt(), pick)));
  measure();
}

/* ---------- drawing ---------- */

const sheet = () => $('.rv-sheet:not(.leaving)');
// How much of the foot of the page the bar covers.
const barHeight = () => (beside() ? 0 : $('.rv-bar').offsetHeight);
function measure() {
  const bar = $('.rv-bar');
  // Answers that would push the actions out of the bar get a scroller of their own instead.
  bar.classList.remove('tall');
  bar.classList.toggle('tall', bar.scrollHeight > bar.clientHeight);
  document.body.style.setProperty('--rv-bar', barHeight() + 'px');
}

function progress() {
  const n = docsIn(open());
  const here = R.ended ? null : cur();
  const box = $('.rv-prog');
  // The end says how many still wait.
  box.hidden = R.ended;
  const total = docsIn(R.steps);
  // Too many for a mark each to be seen: one bar fills instead.
  const one = total > 40;
  if (!box.firstChild) {
    box.append(h('span', { class: ['rv-segs', one && 'one'], 'aria-hidden': 'true' },
      one ? h('i', { class: 'done' }) : R.steps.flatMap((s) => s.docs.map(() => h('i')))),
    h('span', { class: 'rv-left', 'aria-live': 'polite' }));
  }
  const segments = [...box.querySelectorAll('i')];
  if (one) segments[0].style.setProperty('width', `${(100 * (total - n)) / total}%`);
  else R.steps.flatMap((s) => s.docs.map(() => s)).forEach((s, i) => { segments[i].className = s.done ? 'done' : s === here ? 'here' : ''; });
  $('.rv-left').textContent = n ? `${n} left` : 'All done';
}

function draw(how) {
  const step = cur();
  R.since = performance.now();
  R.scrolled = false;
  R.bg?.classList.add('dim');
  $('.rv-bar').hidden = false;
  $('.rv-info').hidden = step.key || !step.data;
  const content = step.key ? fan(step.docs) : step.data && pagesOf(step.data.doc, step.data.doubts);
  swap($('.rv-stage'), content, how);
  drawBar();
  show();
  // The doubt is found once its page has a size; pages that load after that one move nothing.
  sheet().querySelectorAll('img:not(.page-soft)').forEach((img) => img.addEventListener('load', () => {
    if (!R || cur() !== step || !img.isConnected || R.scrolled) return;
    const target = img.closest('.rv-sheet').querySelector(`[data-page="${doubtPage(doubt())}"]`);
    if (!target || target === img.closest('.rv-page') || target.classList.contains('loading')) settle();
  }, { once: true }));
  progress();
}

function settle() {
  if (R.edit || R.ended || cur().key || !cur().data) return;
  R.zoomed = frame(sheet(), doubt(), barHeight());
}

// Shows on the page which value is meant.
function show(value) {
  const step = cur();
  if (step.key || !step.data) return;
  const q = doubt();
  const meant = step.done ? step.picks[q.field] : value ?? likeliest(step.data.doc, q);
  mark(sheet(), step.done ? '' : q.field, meant == null ? undefined : String(meant));
  if (value === undefined) settle();
}

function peek(e, on) {
  const chip = R && !R.ended && !R.edit && !R.loading && !R.saving && e.target.closest?.('.rv-chips [data-value]');
  if (!chip) return;
  if (on) show(chip.dataset.value);
  else mark(sheet(), doubt().field, String(likeliest(cur().data.doc, doubt())));
}

function drawBar() {
  const step = cur();
  const bar = $('.rv-bar');
  const kept = !step.done && !step.key && step.data ? step.kept[doubt().field] : undefined;
  if (kept !== undefined) R.edit = true;
  const parts = barParts({
    step, data: step.data, edit: R.edit, previous: R.pos > 0, me: R.ctx.me(),
    on: {
      back: () => backward(),
      skip: () => forward('next'),
      undo: () => { message?.close(); sending(() => undo(step, R.ctx), 'Not undone'); },
      pick: (value, e) => once(() => answer(value))(e),
      asIs: once(() => answer()),
      retry: once(retry),
      key: once(() => { R.note?.close(); addKey(R.ctx, step.docs, () => keyed(step)); }),
      open: () => R.ctx.navigate('#/doc/' + step.docs[0].id),
      // A second press meant for the question before would open this one to type in.
      edit: (e, replace) => once(() => {
        const q = doubt();
        if (joinable(q.field)) cur().how[q.field] = pressed(cur().data.doc, q, cur().picks[q.field], undefined, replace);
        R.edit = true;
        drawBar();
        if (q.field === 'type') offer('type', '');
        R.zoomed = frame(sheet(), q, barHeight());
      })(e),
      cancel,
      save: once(save),
      suggest: (e) => offer(doubt().field, e.target.value.trim()),
    },
  });
  bar.classList.toggle('editing', R.edit);
  const q = h('div', { class: 'rv-q rv-swap', tabindex: '-1', 'aria-live': 'polite' },
    parts.name, h('p', { class: 'rv-why' }, parts.why), parts.value && h('div', { class: 'rv-val' }, parts.value));
  clear(bar).append(q, h('div', { class: 'rv-chips rv-swap' }, parts.chips), h('div', { class: 'rv-acts' }, parts.actions.filter(Boolean)));
  measure();
  const input = $('#rv-input');
  if (!input) { q.focus({ preventScroll: true }); return; }
  input.addEventListener('input', () => { input.dataset.changed = ''; });
  if (kept !== undefined) input.value = typedPart(doubt().field, kept);
  input.focus();
  if (input.type === 'text') input.select();
  // With a mouse the calendar would open over the question; the field takes typing and has its own icon.
  else if (matchMedia('(pointer: coarse)').matches) try { input.showPicker(); } catch { /* some browsers only open it from a tap on the field */ }
}

function save() {
  const input = $('#rv-input');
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
  R.edit = false;
  drawBar();
}

function finish(how) {
  R.ended = true;
  R.seq++;
  R.loading = false;
  R.note?.close();
  const rest = docsIn(open());
  const filed = docsIn(R.steps.filter((s) => s.done === 'filed'));
  const going = docsIn(R.steps.filter((s) => s.done === 'again'));
  const did = [filed && `${plural(filed, 'document')} filed`, going && `${going} on the way`].filter(Boolean).join(', ');
  const where = R.from.startsWith('#/library') ? 'Library' : R.from.startsWith('#/doc') ? 'the document' : 'Activity';
  if (!rest) R.bg?.classList.remove('dim');
  $('.rv-bar').hidden = true;
  $('.rv-info').hidden = true;
  document.body.style.setProperty('--rv-bar', '0px');
  const again = () => {
    R.steps.forEach((s) => { s.skips = 0; });
    R.round = false;
    visit(open()[0], 'back');
  };
  const end = endScreen({ rest, did, where, again, leave });
  swap($('.rv-stage'), end, how);
  const heading = end.querySelector('h2');
  heading.focus({ preventScroll: true });
  progress();
}

/* ---------- keys and the window ---------- */

function onKey(e) {
  if (!R || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('.overlay, .menu')) return;
  const typing = e.target.matches?.('input');
  const take = () => { e.preventDefault(); e.stopPropagation(); };
  if (SCROLL_KEYS.includes(e.key)) R.scrolled = true;
  if (e.key === 'Escape') {
    take();
    if (!R.edit) leave();
    else if (!R.saving) cancel();
  } else if (typing) {
    if (e.key === 'Enter' && !e.repeat) { take(); once(save)(e); }
  } else if (R.ended) {
    if (e.key === 'Enter' && !e.target.closest('button,a')) { take(); leave(); }
    else if (e.key === 'ArrowLeft') backward();
  } else if (R.pos < 0) {
    // Nothing is on show yet.
  } else if (e.key === 'ArrowRight') { take(); forward('next'); }
  else if (e.key === 'ArrowLeft') { take(); backward(); }
  else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { take(); sheet()?.scrollBy({ top: e.key === 'ArrowDown' ? 120 : -120, behavior: calm() ? 'auto' : 'smooth' }); }
  else if (e.key === 'Enter' && !e.repeat && !e.target.closest?.('button,a')) { take(); $('.rv-bar [data-main]')?.click(); }
}

function onResize() {
  if (!R || R.ended || R.pos < 0) return;
  const turned = innerWidth !== R.width;
  R.width = innerWidth;
  measure();
  // A phone resizes as its toolbar or keyboard comes and goes, under a finger that is scrolling.
  if (!R.scrolled && !$('#rv-input')) settle();
  else if (turned) {
    const place = R.place;
    sheet().querySelector('.rv-pages')?.removeAttribute('style');
    R.zoomed = false;
    goTo(sheet(), place);
  }
}

// The on-screen keyboard covers the foot of the page, so the bar rides on top of it.
function onKeyboard() {
  const v = window.visualViewport;
  // A zoom shortens what is seen too, and pans it, neither of which is a keyboard.
  const panned = v.scale < 1.01 ? v.offsetTop : 0;
  document.body.style.setProperty('--rv-kb', Math.max(0, Math.round(innerHeight - v.height * v.scale - panned)) + 'px');
}
