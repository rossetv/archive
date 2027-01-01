// Going through the documents that need a look: their order, the answers, saves and undos, and the answers that were
// lost. It draws nothing and knows no address: the view it is given shows what is asked and holds the field.
//
// view.draw(how)      the step on show anew, the end, or the problem in the way of either
// view.question(how)  the question alone, on the same page
//                     how is 'filed' only where the answer the person has just given leads to what is asked now, and
//                     'late' where one of theirs is found to have arrived after all.
// view.progress()     what is left has changed, and nothing on show
// view.mark()         the value that is meant, on the page
// view.field()        the input that is open, or null
// view.fields()       every input that is open, for a view that shows more than one; it may do without it
// view.busy(on)       a save is on its way, or a password is being tried. Drawn meanwhile, a view asks S.trying instead.
// view.loading()      the next step is being read, until the next draw
// view.filed(step, doc, picks)  a paper was filed, before the next one is asked about; it may answer the message for it,
//                     { text, mark, undone }; undone is called should the filing be taken back.
// view.started()      whether the person has begun on the question in a way only the view knows, such as by typing a key;
//                     it may do without it
// view.wrong(text, again)  an answer to the step on show was refused or lost: true where the view says so itself. It may
//                     do without it. With no text, what it said no longer holds. again: whether again() can give it anew.
// view.needs(input)   the open box is empty, or holds what is no answer. It may do without it.
// view.ask(text)      asks before typed text is lost: { answer, leave, words }, words being the element with the text
// view.unlocked(step, result)  a password opened the paper, before the next one is asked about; it may do without it
// view.refused(step, result)   a password left the paper locked: true where the view says so itself. It may do without
//                     it. unlock.js says what result holds and where a password must never be.
import { toast } from '../toast.js';
import { onceSeen } from '../dom.js';
import { composed, joinable, pressed, settles } from './answers.js';
import { fetchAhead } from './pages.js';
import { askOn, DOUBT, late, LEFT_IN_DOUBT, needsKey, patiently, ran, tell, telling, whenBack } from './pile.js';
import { addKey } from './sheets.js';
import { KEPT, outcome, WENT } from './pair.js';
import { markAnother, opened, refused, tryPassword, unlocked } from './unlock.js';
import { dayOf, longDay } from '../trash/words.js';
import { arrived, asAsked, asPaper, attributeOf, current, file, filedAlong, isMany, isOn, isOwn, namesIn, offerOthers, onScreen, orderGone, othersBack, plural, read, said, saidWithOthers, settled, shown, takeBack, takeOrder, teaches, undoable } from './step.js';

// The sitting on screen; null once the person has left it.
let R = null;
// The password being tried: of which paper, by id and name, and nothing else of it. It outlasts the sitting it was typed
// in. The server takes one at a time and tries it on every locked paper, so whichever of them is asked about meanwhile
// waits for it.
let trying = null;
addEventListener('archive:signout', () => { trying = null; });
const isTried = (doc) => !!trying && doc?.cause === 'locked';
// Whether the message of how a password went tells of a paper, or will once it has been tried on the rest.
export const isTold = (doc) => doc.id === trying?.id || opened.has(doc.id) || isTried(doc);
// The message of this sitting now showing: a new one takes its place.
let message;
// What leaving would lose, or may not have been kept.
const lossSaid = () => {
  if (R.steps.some((s) => !s.done && s.lost)) return LEFT_IN_DOUBT;
  // Nothing typed is waiting but what is on its way.
  const sending = R.answering && R.steps.every((s) => s.done || s === cur() || !unkept(s).length);
  return sending ? 'Your answer is still being saved. If that fails, it is lost.' : unsentSaid();
};
// By its words where it is one, else by how many there are.
function unsentSaid() {
  const kept = R.steps.filter((s) => !s.done).flatMap((s) => unkept(s).map((field) => [s, field, s.picks[field] ?? s.kept[field]]));
  const here = fields().filter(unsentIn).map((input) => [cur(), fieldOf(input), input.value.trim()]);
  const all = [...kept.filter(([s, f]) => s !== cur() || !here.some(([, field]) => field === f)), ...here];
  const [, only, value] = all[0];
  if (all.length === 1 && value) return `“${shown(only, value)}” is not sent yet.`;
  return `${plural(all.length, 'answer')} ${all.length === 1 ? 'is' : 'are'} not sent yet.`;
}
// The question about leaving while it is open.
let leaving = null;

// Kept from one sitting to the next, for the same person and until the page is loaded anew: what they filed in
// Activity, the oldest first, for Back; and what they had picked on a paper with more to ask, by its document.
let earlier = { of: null, ctx: null, filed: [] };
const halves = new Map();
// Whether one holds an answer, and not only that the box was asked for.
const holds = (half) => Object.keys({ ...half.picks, ...half.was }).length > 0;
export const keeps = () => [...halves.values()].some(holds);
// A reload loses them, on whichever screen the person is by then. Not once they have signed out: a question would keep
// the page from whoever comes next.
addEventListener('archive:signout', () => halves.clear());
addEventListener('beforeunload', (e) => {
  if (!keeps() || !earlier.of || whose(earlier.ctx) !== earlier.of) return;
  e.preventDefault();
  e.returnValue = '';
});
// So many papers can be gone back to.
const FAR = 30;
const whose = (ctx) => ctx.me()?.user?.id ?? null;

// A save that ended after its sitting was left: for Back in the one that is open now, else in the next.
function keepFiled(step, ctx) {
  if (!step.undo.length || earlier.of !== whose(ctx)) return;
  if (!R?.groups) {
    earlier.filed = [...earlier.filed, step].slice(-FAR);
    return;
  }
  R.earlier.push(step);
  if (R.ready) R.view.progress();
}

// What was picked and is being thought over, which is not what a filing that was taken back had.
const reconsidered = (step) => (step.back ? [] : Object.keys(step.was).filter((field) => !step.typed.has(field)));

function keepForNext() {
  if (R.groups) {
    const filed = R.steps.filter((s) => s.done === 'filed' && !s.group && s.undo.length).sort((a, b) => a.turned - b.turned);
    earlier = { of: whose(R.ctx), ctx: R.ctx, filed: [...R.earlier, ...filed].slice(-FAR) };
  }
  for (const step of R.steps) {
    // What is on its way to the server is sent, not half answered.
    if (step.done || !step.data || R.saving && step === R.about) continue;
    // What was typed is asked about on leaving. What was picked is kept without a word.
    const losing = unkept(step);
    const picked = Object.keys(step.picks).filter((field) => !losing.includes(field));
    const over = reconsidered(step);
    const box = R.toType === step;
    if (!picked.length && !over.length && !box) continue;
    const only = (all) => Object.fromEntries(picked.filter((f) => f in all).map((f) => [f, all[f]]));
    halves.set(step.docs[0].id, { at: step.at, asked: asAsked(step.data), picks: only(step.picks), seen: only(step.seen), how: only(step.how), was: Object.fromEntries(over.map((f) => [f, step.was[f]])), typed: picked.filter((f) => step.typed.has(f)), lost: step.lost, box });
  }
}

// What was picked on this paper before the last sitting was left, where the same is still asked.
function resume(step) {
  const half = halves.get(step.docs[0].id);
  if (!half) return;
  halves.delete(step.docs[0].id);
  if (half.asked !== asAsked(step.data)) {
    if (arrived(step.data.doc, half.lost)) R.ctx.toast(`Your answer for “${nameOf(step)}” was saved`, { kind: 'ok' });
    else if (holds(half)) R.ctx.toast(`“${nameOf(step)}” was changed meanwhile, so nothing was saved`);
    return;
  }
  Object.assign(step, { picks: half.picks, seen: half.seen, how: half.how, was: half.was, typed: new Set(half.typed), lost: half.lost });
  // One that only asks to leave things as they are has no answer to keep: it was passed where a later one was asked.
  const open = step.data.doubts.findIndex((q, i) => !(q.field in half.picks) && !(i < half.at && ['none', 'read'].includes(q.field)));
  step.at = Math.max(0, open);
  // Only Activity has the box.
  step.box = R.groups && half.box;
}

// Forgets what was kept for papers that no longer wait, and says so. rows are all that do.
async function forgetSettled(rows) {
  const mine = R;
  const listed = new Set(rows.map((d) => d.id));
  const read = await Promise.all([...halves.keys()].filter((id) => !listed.has(id))
    .map(async (id) => [id, await mine.ctx.api.get(`/api/documents/${id}`).catch((e) => (e.status === 404 ? null : undefined))]));
  if (R !== mine) return;
  // One that could not be read, or waits after all, is kept.
  const over = read.filter(([id, doc]) => halves.has(id) && (doc === null || doc && settled(doc)));
  // Whoever settled it themselves, on the document's own page say, knows.
  const known = (id, doc) => arrived(doc, halves.get(id).lost) || doc.history[0] && isOwn(doc.history[0], mine.ctx);
  const unsentTo = over.filter(([id, doc]) => holds(halves.get(id)) && !(doc && known(id, doc)));
  over.forEach(([id]) => halves.delete(id));
  if (!unsentTo.length) return;
  const [[, doc]] = unsentTo;
  if (unsentTo.length > 1) mine.ctx.toast(`${plural(unsentTo.length, 'paper')} were sorted out meanwhile. What you changed was not sent.`, { kind: 'bad' });
  else if (doc) notSent({ docs: [doc] });
  else mine.ctx.toast(NO_LONGER, { kind: 'bad' });
}

const cur = () => R.trail[R.pos];
const waiting = () => R.steps.filter((s) => !s.done);
const lockedWaiting = () => waiting().filter((s) => s.docs[0]?.cause === 'locked');
const docsIn = (steps) => steps.reduce((n, s) => n + s.docs.length, 0);
const nameOf = (s) => s.docs[0].title || s.docs[0].file;
const calledOf = (s) => (s.group ? plural(s.docs.length, 'document') : `“${nameOf(s)}”`);
// Asked about by its cause, without reading a document.
const unopened = (step) => step.key || !!step.group;
const doubt = () => cur().data?.doubts[cur().at] ?? { field: 'none' };
// A form has a field for each of its questions, and says which one an input is for.
const fieldOf = (input) => input.dataset.field || doubt().field;

// The open fields. While the next paper loads, they still show what is already saved.
const fields = () => (!R || R.ended || R.loading ? [] : R.view.fields?.() ?? [R.view.field()].filter(Boolean));

// Something of the person's is in the field and not sent: typed, emptied, half typed, or changed and still
// being worked on.
const unsentIn = (input) => input.value !== input.defaultValue || input.validity.badInput
  || (input === document.activeElement && 'changed' in input.dataset);
const unsent = () => fields().some(unsentIn);

// What the field's box holds for an answer: of several names the typed one, which is last. Two IDs of one account fit
// in no box.
const typedPart = (field, value) => {
  const text = String((isMany(field) ? namesIn(value).pop() : value) ?? '');
  return text.includes('\n') ? '' : text;
};

// Whether moving on by itself would lose or leave behind something of the person's on the step on show. sent
// holds the answers of theirs that have reached the server, if any have.
function holding(sent) {
  // One changed back to what was suggested differs from what was sent, too.
  const typedSince = fields().some((input) => (unsentIn(input) || 'changed' in input.dataset)
    && (input.validity.badInput || !sent || input.value.trim() !== typedPart(fieldOf(input), sent[fieldOf(input)])));
  return typedSince || Object.entries(cur().picks).some(([field, value]) => sent?.[field] !== value);
}

const NO_LONGER = 'That one is no longer here. What you changed was not sent.';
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
  step.told = performance.now();
  notSent(step);
}

const passSettled = (step) => (!step.told && (unsent() || theirs(step)) ? hold(step) : passOver(step));

// A typed answer to a document's first question is not saved until its last one is answered.
const typed = () => unsent() || !!R && R.steps.some((s) => !s.done && unkept(s).length > 0);

// The typed answers that leaving would lose: those already given on a paper go along to the box asked for on it.
const unkept = (step) => [...step.typed].filter((field) => !(R.toType === step && field in step.picks));

// The typed answers of a step that are not saved, each as its field holds it.
const typedOn = (step) => Object.fromEntries([...step.typed].map((f) => [f, step.picks[f] ?? step.kept[f]]));

// kept holds typed answers that were not saved, which their fields open with again.
function fresh(step, kept = {}) {
  Object.assign(step, { at: 0, picks: {}, seen: {}, kept, typed: new Set(Object.keys(kept)), lost: null, saved: false, rerun: null, told: 0 });
}

// Settles a step, or takes that back with null. When is kept, so that an older list does not undo it.
const turn = (step, done, more) => Object.assign(step, { done, turned: performance.now(), ...more });

async function mayLeave(mine) {
  const saved = mine.answering;
  // An answer on its way is worth waiting for, and not for ever.
  if (saved) await patiently(saved);
  if (R !== mine || !typed()) return true;
  const question = mine.view.ask(lossSaid());
  if (!saved) return question.answer;
  return askOn(question, question.words, saved, () => (R === mine && typed() ? lossSaid() : ''));
}

// Every document that waits, newest first.
async function everything(ctx) {
  const rows = [];
  let cursor = '';
  do {
    const page = await ctx.api.get(`/api/documents?status=needs&sort=added&limit=200${cursor && '&cursor=' + encodeURIComponent(cursor)}`);
    rows.push(...page.documents);
    cursor = page.next_cursor;
  } while (cursor);
  return rows;
}

// The rows of a list that holds them all; the newest of a longer one are not enough to start with.
async function start(mine, { rows, total, asked } = {}) {
  mine.problem = null;
  mine.reading = true;
  if (!rows || rows.length < total) rows = null;
  mine.heard = rows ? asked : performance.now();
  try { rows ||= await everything(mine.ctx); } catch (e) {
    if (R !== mine) return;
    mine.reading = false;
    mine.problem = e;
    draw();
    return;
  }
  if (R !== mine) return;
  Object.assign(mine, { reading: false, ready: true });
  // Unlocked while the list was on its way.
  lay(rows.filter((d) => !(mine.away.get(d.id) > mine.heard)));
  forgetSettled(rows);
  if (!R.steps.length) { finish(); return; }
  const { wanted } = mine;
  // One left with some of its questions answered comes first.
  const first = wanted ? pull(wanted) : R.steps.find((s) => !s.group && !s.key && !s.others && halves.has(s.docs[0].id));
  if (wanted && !first && !isTold({ id: wanted })) mine.ctx.toast('That one was already sorted out');
  await visit(first || R.steps[0]);
}

const newStep = (docs, more) => ({ docs, key: needsKey(docs[0]), group: '', others: false, at: 0, picks: {}, seen: {}, kept: {}, how: {}, was: {}, answered: {}, back: false, refused: '', old: false, typed: new Set(), skips: 0, done: null, turned: 0, undo: [], order: null, along: null, ...more });

// Someone who cannot change settings cannot give the AI its key, so those documents are not theirs to review.
const notTheirs = (d) => needsKey(d) && !R.ctx.can('manage_settings');

function lay(rows) {
  layOut(rows.filter((d) => !notTheirs(d)));
  const others = R.others ? rows.filter(notTheirs) : [];
  if (others.length) R.steps.push(newStep(others, { others: true }));
}

function layOut(mine) {
  if (!R.groups) {
    const held = mine.filter(needsKey);
    R.steps = mine.filter((d) => !needsKey(d)).map((d) => newStep([d]));
    if (held.length) R.steps.push(newStep(held));
    return;
  }
  R.steps = mine.map((d) => newStep([d]));
  gather();
  R.steps.sort((a, b) => !!b.group - !!a.group);
}

/* ---------- many for one reason ---------- */

// Causes that have nothing to do with the document itself.
const RETRIED_TOGETHER = new Set(['no_credit', 'ai_down', 'ai_refused', 'failed', 'unread_pages', 'no_text']);
const sharedCause = (d) => (needsKey(d) || d.can_retry && !d.retried && RETRIED_TOGETHER.has(d.cause) ? d.cause : '');

// Something of the person's is on it, sent or not, or in doubt.
const touched = (step) => step.typed.size > 0 || Object.keys(step.picks).length > 0 || step.undo.length > 0 || !!step.lost || !!step.rerun;
// Whether a step may change by itself: never the one on show, but for others joining it, nor one that is being saved.
const free = (step) => !step.done && !step.others && !touched(step) && step !== R.about && (R.ended || step !== cur());

// The one on show, while nobody has begun on it: others may still join it.
const unbegun = (step) => step === cur() && !step.done && !step.others && !touched(step) && !R.ended && !R.loading && !R.saving && !R.editing && !R.problem && !R.view.started?.();

// Asks once about documents that wait for the same cause, but for those the person has taken out.
function gather() {
  const shown = R.steps.find(unbegun);
  const byCause = new Map();
  // One whose cause has changed since is asked about by itself.
  for (const step of R.steps.filter((s) => s.group && free(s))) {
    const strays = step.docs.filter((d) => sharedCause(d) !== step.group);
    step.docs = step.docs.filter((d) => !strays.includes(d));
    R.steps.splice(R.steps.indexOf(step) + 1, 0, ...strays.map((d) => newStep([d])));
  }
  drop(R.steps.filter((s) => s.group && !s.docs.length));
  // The one on show comes first, so that its paper stays on top.
  for (const step of [shown, ...R.steps.filter(free)].filter(Boolean)) {
    const cause = !R.alone.has(step.docs[0].id) && sharedCause(step.docs[0]);
    if (cause) byCause.set(cause, [...(byCause.get(cause) || []), step]);
  }
  for (const [cause, [first, ...rest]] of byCause) {
    if (first === shown && !rest.length) continue;
    const docs = [first, ...rest].flatMap((s) => s.docs);
    const group = docs.length > 1 ? cause : '';
    if (group || first.group) Object.assign(first, { docs, group, key: needsKey(docs[0]), data: null });
    drop(rest);
    if (first !== shown) continue;
    // Its answer is now for all of them.
    begin();
    question();
    R.view.mark();
  }
}

// The step of the document id. One asked about with others gets a step of its own.
function pull(id) {
  const step = R.steps.find((s) => s.docs.some((d) => d.id === id));
  if (!step || step.done) return step;
  // Turned to by its address, it stays its own; others still join the one that is on show already.
  if (step.group || step !== cur()) R.alone.add(id);
  if (!step.group) return step;
  if (step.docs.length < 2) {
    step.group = '';
    return step;
  }
  const own = newStep(step.docs.filter((d) => d.id === id));
  step.docs = step.docs.filter((d) => d.id !== id);
  R.steps.splice(R.steps.indexOf(step), 0, own);
  return own;
}

function apart() {
  const step = cur();
  const each = step.docs.map((d) => newStep([d], { skips: step.skips }));
  step.docs.forEach((d) => R.alone.add(d.id));
  R.steps.splice(R.steps.indexOf(step), 0, ...each);
  drop([step]);
  visit(each[0], 'next');
}

/* ---------- moving between documents ---------- */

// Whether what is on show now still is, once something has been waited for.
function stillShown() {
  const mine = R;
  const { seq } = mine;
  return () => R === mine && mine.seq === seq;
}

async function visit(step, how) {
  const mine = R;
  mine.seq++;
  const current = stillShown();
  if (cur() !== step) {
    mine.trail = mine.trail.slice(0, mine.pos + 1);
    mine.trail.push(step);
    mine.pos = mine.trail.length - 1;
  }
  Object.assign(mine, { editing: false, ended: false, loading: true, problem: null });
  // One read before is shown at once, and looked at again afterwards.
  const known = !step.done && !unopened(step) && step.data;
  if (!step.done && !unopened(step) && !known) {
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
    if (!data) return passOver(step, data === false, theirs(step), how === 'to');
    take(step, data);
  }
  mine.loading = false;
  draw(how);
  const next = nextOpen(step);
  if (next && !unopened(next)) readAhead(next);
  if (known) check(step, current);
}

function take(step, data) {
  Object.assign(step, { data, accepts: settles(data.doc), at: Math.min(step.at, data.doubts.length - 1) });
  resume(step);
}

function readAhead(step) {
  // A locked PDF has no page to fetch.
  if (step.docs[0].pages) fetchAhead(step.docs[0].id);
  const mine = R;
  // A failure is left for the visit, which reads it then. So is an answer that comes after the step or the sitting has gone.
  if (!step.data) read(step.docs[0].id, mine.ctx).then((data) => { if (R === mine && data && R.steps.includes(step) && !step.data && !step.done && !unopened(step)) take(step, data); }, () => {});
}

// What is on show may have changed or gone since it was read.
async function check(step, stillHere) {
  const before = step.data;
  let data;
  // With no answer from the server, what is shown stays; saving it says what is wrong.
  try { data = await read(step.docs[0].id, R.ctx); } catch { return; }
  // A save on its way finds out for itself.
  // The look for a lost answer may have settled it meanwhile.
  if (!stillHere() || R.saving || step.data !== before || step.done) return;
  // A scan that somebody else's answer dropped has no question to read, though it is in the Trash to be shown: it stays
  // and says who settled it, as the kept one does.
  if (data === false && before.copy) {
    const there = await R.ctx.api.get(`/api/documents/${step.docs[0].id}`).catch(() => null);
    if (!stillHere() || R.saving || step.data !== before || step.done) return;
    if (there) return passOver(step);
  }
  if (!data) {
    if (data === null && (await recognised(step, stillHere) || !stillHere())) return;
    if (data === null && (unsent() || theirs(step))) return hold(step);
    return passOver(step, data === false, unsent() || theirs(step));
  }
  if (asAsked(data) === asAsked(before)) {
    // Clearer words made since are taken on without drawing the question anew, which would shut what is open.
    before.doubts.forEach((q, i) => { q.clearer = data.doubts[i].clearer; });
    R.view.clearer?.();
    return;
  }
  const touched = unsent() || Object.keys(step.picks).length > 0;
  const typedNow = Object.fromEntries(fields().filter(unsentIn).map((input) => [fieldOf(input), input.value]));
  // After a lost answer the change may be the person's own.
  const own = step.lost || step.rerun;
  // An answer about another paper may change what is asked about this one, and nothing on it.
  const same = JSON.stringify(asPaper(data)) === JSON.stringify(asPaper(before));
  fresh(step, { ...typedOn(step), ...typedNow });
  take(step, data);
  R.editing = false;
  draw();
  if (!own && (touched || !same && !telling())) R.ctx.toast(`“${nameOf(step)}” was changed meanwhile${touched ? ', so nothing was saved' : ''}`);
}

// A step found settled on coming back to it may be the person's own doing, by a request whose answer was lost.
async function recognised(step, stillHere) {
  if (!step.lost && !step.rerun) return false;
  if (step.lost?.question) {
    const { had, question } = step.lost;
    const entry = await landed(step.docs[0].id, had, R.ctx).catch(() => null);
    if (!stillHere() || step.done) return true;
    if (entry) await answered(step, R, inferred(step, question, entry, R.ctx), stillHere, 'late');
    return !!entry;
  }
  const doc = await R.ctx.api.get(`/api/documents/${step.docs[0].id}`).catch(() => null);
  if (!doc) return false;
  // Settled by now: whoever did that has shown and said it.
  if (!stillHere() || step.done) return true;
  if (step.rerun && ran(doc, step.rerun.had)) {
    turn(step, 'again', { rerun: null });
    draw();
    R.ctx.toast('Reading it again', { kind: 'ok' });
    return true;
  }
  const sent = arrived(doc, step.lost);
  if (!sent) return false;
  const left = await listAfter(filedAlong(doc, step.lost.batch, []), R);
  if (!stillHere() || step.done) return true;
  if (holding(sent)) { notSent(step, sent); return true; }
  if (doc.status === 'needs') {
    passSaved(step, left);
    return true;
  }
  const title = nameOf(step);
  asHeld(step, doc, sent);
  if (left) feed(left);
  const words = filing(step, title, sent);
  draw();
  toastFiled(step, R.ctx, words);
  return true;
}

// Shows a step as the server has it, after a lost answer of the person's reached it. Nothing is sent from here.
function asHeld(step, doc, sent) {
  step.undo = undoable(step.lost.had, [...step.undo, ...(step.lost.undo || [])], doc);
  alongWith(step, filedAlong(doc, step.lost.batch, step.undo));
  step.typed.clear();
  step.lost = null;
  if (doc.status === 'needs') {
    R.ctx.refreshMe();
    // One more thing to ask.
    step.answered = { ...step.answered, ...sent };
    fresh(step);
    step.data = null;
    return;
  }
  turn(step, 'filed', { picks: { ...sent }, partly: false });
  step.data.doc = doc;
  R.ctx.refreshMe();
}

// Takes out a document the person has just put in Trash, without a word. A list asked for from here on may bring it
// back, as after that is undone.
function remove(id) {
  const step = R.steps.find((s) => s.docs.some((d) => d.id === id));
  if (R.saving || !step || step.done) return false;
  R.away.set(id, performance.now());
  step.docs = step.docs.filter((d) => d.id !== id);
  const shown = step === cur() && !R.ended;
  if (step.docs.length) {
    if (shown) { begin(); question(); }
    R.view.progress();
    return true;
  }
  step.waiting?.();
  // What only others can settle is shown before all is said to be filed.
  const next = shown && (nextOpen(step) ?? R.steps.find((s) => s.others && !s.done && s !== step));
  drop([step]);
  if (!shown) R.view.progress();
  else if (next) visit(next, 'next');
  else finish('next');
  return true;
}

// Somebody else settled it, or it is gone: said in a word, and the next one comes. One that is gone or
// hidden from this person is not named, and lost says that answers of theirs for it go with it. asked: the person has
// just pressed something for this paper.
function passOver(step, gone, lost, asked) {
  turn(step, 'gone');
  // Never seen, or not to be seen any more, there is nothing to stay with.
  if (!gone && (step.data || unopened(step))) {
    R.ctx.refreshMe();
    draw();
    return undefined;
  }
  const next = nextOpen(step);
  step.docs.forEach((d) => R.away.set(d.id, step.turned));
  drop([step]);
  if (gone && lost) R.ctx.toast(NO_LONGER, { kind: 'bad' });
  else if ((gone || !isTold(step.docs[0])) && (asked || !telling())) R.ctx.toast(gone ? 'That one is no longer here' : `“${nameOf(step)}” was already sorted out`);
  R.ctx.refreshMe();
  return next ? visit(next, 'next') : finish('next');
}

// A lost answer reached the server, with more still to ask of a paper that is trashed by now or no longer theirs: there
// is no question to show, and nobody is moved on. left is what still waits, where the answer filed others along.
function passSaved(step, left) {
  Object.assign(step, { lost: null, saved: true });
  passOver(step);
  if (left) feed(left);
}

// Takes steps out of the sitting; the one on show may be among them only where another is turned to at once.
function drop(steps) {
  const stays = (s) => !steps.includes(s);
  const before = R.trail.slice(0, R.pos + 1).filter(stays);
  R.steps = R.steps.filter(stays);
  R.trail = R.trail.filter(stays);
  R.pos = before.length - 1;
}

// Those still open after this one: in order from here, those not skipped yet first, so skipped ones come round at the end.
function ahead(from) {
  let left = waiting().filter((s) => s !== from);
  // What only others can settle comes when nothing of the person's own is left.
  const mine = left.filter((s) => !s.others);
  if (mine.length || !from.done) left = mine;
  const open = new Set(left);
  const i = R.steps.indexOf(from);
  return R.steps.slice(i + 1).concat(R.steps.slice(0, i + 1)).filter((s) => open.has(s)).sort((a, b) => a.skips - b.skips);
}
const nextOpen = (from) => ahead(from)[0] ?? null;

function forward(how) {
  const from = cur();
  // While a save is on its way the screen stays where it is.
  const filed = how === 'filed' || how === 'late';
  if (!from || (R.saving && !filed)) return false;
  // Settled elsewhere, and kept only for what was typed: the person has seen that, and goes on.
  if (!filed && from.told) turn(from, 'gone');
  // After going back, forward returns to where the person was.
  if (R.pos < R.trail.length - 1 && !filed) { R.pos++; visit(cur(), 'next'); return; }
  if (!filed && !from.done) from.skips++;
  let next = nextOpen(from);
  const last = R.trail[R.trail.length - 1];
  if (filed && last !== from && !last.done) next = last;
  // The only one left stays where it is.
  if (!next && !filed && !from.done) return false;
  if (!next) { finish(how); return; }
  visit(next, how);
}

// Text typed into the open field stays with its document, whose field opens with it again.
function keepTyped() {
  if (!R.saving) stow();
}

function stow() {
  const step = cur();
  if (!step?.data || step.done) return;
  for (const input of fields()) {
    const field = fieldOf(input);
    if (unsentIn(input)) {
      step.kept[field] = input.value;
      step.typed.add(field);
      delete step.picks[field];
    } else if (field in step.kept) {
      delete step.kept[field];
      step.typed.delete(field);
    }
  }
}

// Turns to a step, or to the document of an id, whatever is on show. False where it is not here, or a save is on its way;
// a password being tried holds nobody.
function turnTo(which) {
  if (!R.ready) {
    R.wanted = which;
    return true;
  }
  const step = !R.sending && (R.steps.includes(which) ? which : pull(which));
  if (!step) return false;
  if (step === cur() && !R.ended && !R.problem && (step.data || unopened(step) || step.done)) return true;
  keepTyped();
  // Picked out by the person, which is not coming round to it.
  visit(step, 'to');
  return true;
}

function backward() {
  if (R.saving) return false;
  if (R.ended) {
    if (R.pos >= 0) visit(cur(), 'back');
    return;
  }
  if (R.pos < 1) {
    // They go round this way too.
    const last = cur() && ahead(cur()).at(-1);
    if (!last) return false;
    R.trail.unshift(last);
  } else R.pos--;
  visit(cur(), 'back');
}

// What Back leads to: the question of this paper answered before, else what was saved of this paper's answers, else
// this paper where it is filed and only looked back at, else the paper before, else one filed on an earlier visit.
// Those that somebody else settled are passed over. null where there is nothing behind.
function behind() {
  const step = R.ended ? null : cur();
  if (step?.at > 0 && !step.done) return { step, question: step.at - 1 };
  if (step && (!step.done || step.done === 'filed') && step.undo.length && !step.refused) return { step, at: R.pos, takes: true };
  for (let at = R.ended ? R.pos : R.pos - 1; at >= 0; at--) if (R.trail[at].done !== 'gone') return { step: R.trail[at], at };
  const old = R.earlier.findLast((s) => s.undo.length && !R.steps.some((other) => other.done !== 'gone' && other.docs.some((d) => d.id === s.docs[0].id)));
  return old ? { step: old, old: true } : null;
}

// One step back, asked again. A paper that was filed waits again from here on; one the server does not give back is
// shown as it is, with why.
function stepBack() {
  const to = !R.saving && !R.loading && behind();
  if (!to) return false;
  if (to.question !== undefined) {
    change(to.question);
    return true;
  }
  keepTyped();
  const { step } = to;
  if (to.old) {
    // Filed on an earlier visit, so no part of what this one says it filed.
    step.old = true;
    R.earlier.splice(R.earlier.indexOf(step), 1);
    R.steps.unshift(step);
    R.trail.unshift(step);
    R.pos++;
  }
  const at = R.trail.indexOf(step, to.old ? 0 : to.at);
  const show = () => {
    R.pos = at;
    return visit(step, 'back');
  };
  if (!to.takes && (step.done !== 'filed' || !step.undo.length)) {
    show();
    return true;
  }
  message?.close();
  const { ctx } = R;
  const refuse = async (text) => {
    step.refused = text;
    await show();
    // The card of a filed one says why itself.
    if (step.done !== 'filed') ctx.toast(text, { kind: 'bad' });
  };
  sending(async () => {
    try {
      await undo(step, ctx, refuse);
    } catch (e) {
      if (e.unanswered || !(e.status >= 400 && e.status < 500)) throw e;
      await refuse(e.message);
    }
  }, 'Not undone', step);
  return true;
}

/* ---------- what a later list brings ---------- */

// What still waits once an answer has filed other papers along, for feed(): they leave the pile before the next one is
// turned to. null where it filed none, or where nobody knows.
async function listAfter(order, mine) {
  if (!order || R !== mine || !mine.ready) return null;
  const asked = performance.now();
  const rows = await everything(mine.ctx).catch(() => null);
  return rows && R === mine ? { rows, total: rows.length, asked } : null;
}

// What an answer on step filed along. Nothing is told any more of what an earlier one had.
function alongWith(step, order) {
  step.order = order ?? step.order;
  step.along = null;
}

// Takes in a list read since. asked is when its request was sent, by performance.now(). What is on show stays there.
function feed({ rows, total, asked }) {
  if (!R.ready) {
    // After a list that could not be read, this one will do.
    if (!R.reading) start(R, { rows, total, asked });
    return;
  }
  if (asked < R.heard) return;
  R.heard = asked;
  R.total = total;
  const all = rows.length >= total;
  hear(rows, asked, all);
  // How many wait as this list has it, by what is known here.
  const known = docsIn(R.steps.filter((s) => (s.turned > asked ? s.done : !s.done)));
  const off = all ? 0 : known - total;
  if (!off) R.off = 0;
  else if (off !== R.off && !R.reading) readAll(total);
}

// The rows of a longer list do not say which of the others has gone. What stays different after that, such as one
// kept for what is typed on it, is not read for again.
async function readAll(total) {
  const mine = R;
  const asked = performance.now();
  mine.reading = true;
  const rows = await everything(mine.ctx).catch(() => null);
  mine.reading = false;
  if (R !== mine || !rows) return;
  hear(rows, asked, true);
  // A list taken in while this one was under way may count what it missed.
  const newer = mine.heard > asked;
  if (newer) total = mine.total;
  mine.off = docsIn(waiting()) - total;
  if (newer && mine.off) readAll(total);
}

function hear(rows, asked, all) {
  const shown = R.ended ? null : cur();
  const stepOf = new Map(R.steps.flatMap((s) => s.docs.map((d) => [d.id, s])));
  const listed = new Set(rows.map((d) => d.id));
  const takeOut = (step, id) => { step.docs = step.docs.filter((d) => d.id !== id); };
  const news = [];
  for (const d of rows) {
    R.seen.set(d.id, Math.max(asked, R.seen.get(d.id) ?? 0));
    const step = stepOf.get(d.id);
    // Put back to wait since the person was told that it was settled.
    if (step?.told < asked) step.told = 0;
    if (!step) {
      if (!(R.away.get(d.id) > asked)) news.push(d);
    } else if (step.done) {
      // It waits again, unless this list is from before it was settled.
      if (step === shown || step === R.about || step.turned > asked) continue;
      if (step.group || step.key) {
        takeOut(step, d.id);
        news.push(d);
      } else {
        step.docs = [d];
        backAgain(step, !!step.partly);
      }
    } else if (free(step) || step.others) {
      // Whose it is to settle goes by its cause, which may have changed.
      if (step.others === (R.others && notTheirs(d))) step.docs = step.docs.map((old) => (old.id === d.id ? d : old));
      else {
        takeOut(step, d.id);
        news.push(d);
      }
    }
  }
  if (all) leaveOut(listed, asked, shown);
  add(news);
  // Only what others settle can be on show here without a document left.
  drop(R.steps.filter((s) => !s.docs.length && (s !== shown || !R.saving)));
  if (R.groups) gather();
  R.view.progress();
  if (R.saving || R.loading || shown && !(shown.others && (!shown.docs.length || nextOpen(shown)))) return;
  // Nothing on show is the person's to answer, so what is theirs comes at once.
  const next = R.steps.find((s) => !s.done);
  if (next) visit(next, 'next');
  else if (shown) finish('next');
}

// Takes away what a whole list no longer has. The one on show is looked at instead, and what is typed or in doubt stays.
function leaveOut(listed, asked, shown) {
  for (const step of waiting()) {
    if (step.turned > asked) continue;
    const left = step.docs.filter((d) => listed.has(d.id) || R.seen.get(d.id) > asked);
    if (left.length === step.docs.length) continue;
    if (free(step) || step.others) step.docs = left;
    else if (step !== shown || R.saving || R.loading) continue;
    else if (unopened(step)) {
      if (left.length) step.docs = left;
      else passOver(step);
    } else if (step.data && !step.told) check(step, stillShown());
  }
}

function add(rows) {
  const theirs = R.others ? rows.filter(notTheirs) : [];
  const last = R.steps.find((s) => s.others);
  const mine = rows.filter((d) => !notTheirs(d));
  // As they are laid out: without groups, one step holds all that waits for the key.
  const held = R.groups ? [] : mine.filter(needsKey);
  const steps = mine.filter((d) => !held.includes(d)).map((d) => newStep([d]));
  const key = R.steps.find((s) => s.key && !s.done && !s.others);
  if (key) key.docs.push(...held);
  else if (held.length) steps.push(newStep(held));
  R.steps.splice(last ? R.steps.indexOf(last) : R.steps.length, 0, ...steps);
  if (last) last.docs.push(...theirs);
  else if (theirs.length) R.steps.push(newStep(theirs, { others: true }));
}

/* ---------- what is asked ---------- */

// Something else is asked from here on: on is a new object each time.
function begin() {
  R.since = Infinity;
  R.on = cur() && !R.ended ? { step: cur(), at: cur().at } : null;
  laid();
}

// Something else lies under the pointer from here on. It counts from when it is seen: until then every press is meant
// for what stood there before.
function laid() {
  const mine = R;
  // Of two calls before a paint, only the later one says when.
  const call = mine.newest = {};
  mine.laid = Infinity;
  onceSeen(() => {
    if (mine.newest !== call) return;
    mine.laid = performance.now();
    mine.since = Math.min(mine.since, mine.laid);
  });
}

// What was typed for the question on show and not saved, as its field opens with it again.
function kept() {
  const step = cur();
  const { field } = doubt();
  const value = !step.done && !unopened(step) && step.data ? step.kept[field] : undefined;
  return value === undefined ? undefined : typedPart(field, value);
}

function reopenField() {
  const step = cur();
  if (kept() !== undefined) R.editing = true;
  else if (step.box && step.data && !step.done) openBox(true);
  step.box = false;
}

function draw(how) {
  begin();
  if (!R.problem && !R.ended) reopenField();
  R.view.draw(how);
}

function question(how) {
  reopenField();
  R.view.question(how);
}

// None is left to go to.
function finish(how) {
  R.ended = true;
  R.editing = false;
  R.seq++;
  R.loading = false;
  R.problem = null;
  draw(how);
}

/* ---------- answers ---------- */

// One answer at a time. A press this soon after a question appears was meant for the one before it, which nobody
// has read yet, and so was the second click of a double click, which a system may allow a long second for.
// on is the question the answer was drawn for: once another is asked, it is nobody's answer.
const tooSoon = (e) => {
  const at = e?.timeStamp ?? performance.now();
  return at - R.since < 350 || (e?.detail > 1 && at - R.laid < 1000);
};
const once = (on, e, fn) => {
  if (!R || !on || on !== R.on || R.loading || R.saving || tooSoon(e)) return false;
  fn();
  return true;
};

// Says that an answer to step came to nothing: where it was given while that is on show, else in a message.
function failed(mine, step, text) {
  if (R !== mine || mine.ended || cur() !== step || !mine.view.wrong?.(text, !!mine.on && mine.tried === mine.on)) mine.ctx.toast(text, { kind: 'bad' });
}

// Runs a save; the screen stays as it is, with what was typed, until the server has it.
// about is the step the save is of, where that is not the one on show; again is offered if it fails.
async function sending(send, not = 'Not saved', about, again) {
  const mine = R;
  const step = cur();
  mine.sending = true;
  mine.about = about ?? step;
  mine.view.busy(true);
  const input = R.view.field();
  if (input) input.readOnly = true;
  const done = () => {
    mine.sending = false;
    mine.about = null;
    // By now a paper may be on show that waits for a password being tried.
    if (R === mine) mine.view.busy(mine.saving);
  };
  try {
    // Asked once the server has answered: whether the person is still looking at this step.
    await send(() => { done(); return R === mine && !mine.ended && cur() === step; });
    if (input && !mine.loading) input.readOnly = false;
  } catch (e) {
    done();
    if (e.status === 404 && R === mine && !mine.ended && cur() === step && (about ?? step) === step) return passOver(step, true, unsent() || theirs(step), true);
    // While another document loads, the field still shows what is already saved.
    if (input && !mine.loading) input.readOnly = false;
    const text = e.unanswered ? e.said || DOUBT : `${not}: ${e.message || 'something went wrong'}`;
    if (about) mine.ctx.toast(text, { kind: 'bad', undo: again });
    else failed(mine, step, text);
  }
  done();
}

// Takes in what was answered to q, one of the step on show's questions. Nothing is sent yet.
function record(q, value, byHand) {
  const step = cur();
  if (q.field === 'none' || q.field === 'read') return;
  // Given with the box open, a name does what the button that opened it said.
  if (!R.editing) delete step.how[q.field];
  else if (value && step.how[q.field]) value = composed(step.data.doc, q, step.how[q.field], value);
  step.picks[q.field] = value;
  delete step.was[q.field];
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

function answer(value, byHand) {
  const step = cur();
  // Which scan to keep is only ever answered by keep(): accepting a paper as it is must not drop one.
  if (step.data.copy) return;
  record(doubt(), value, byHand);
  if (step.at < step.data.doubts.length - 1) {
    step.at++;
    R.editing = false;
    begin();
    question('filed');
    R.view.mark();
    return;
  }
  submit(step);
}

// All that is still asked, from one press. The step stays where it is, so that a save that fails leaves every field up.
function answerEach(answers) {
  const step = cur();
  if (step.data.copy) return;
  answers.forEach(([value, byHand], i) => record(step.data.doubts[step.at + i], value, byHand));
  submit(step);
}

/* ---------- which of two scans to keep ---------- */

// The entry of this person's answer about the two scans that the history of id has and had did not.
async function landed(id, had, ctx) {
  const doc = await ctx.api.get(`/api/documents/${id}`);
  return doc.history.find((e) => e.field === 'copy' && !e.undone && !had.has(e.id) && isOwn(e, ctx));
}

// The answer as the server would have given it, where only the history says that it arrived. That entry is the asking
// paper's, and it says which answer got there, which need not be the last one pressed.
function inferred(step, question, entry, ctx) {
  const { answer, left } = entry;
  const kept = answer === 'both' ? step.docs[0].id : question[answer].id;
  const goes = answer === 'both' ? '' : new Date(Date.now() + ctx.me().trash_days * 86_400_000).toISOString();
  return { answer, left, entry: entry.id, kept, goes_at: goes, on: step.docs[0].id };
}

function keep(answer) {
  const step = cur();
  const mine = R;
  const question = step.data.copy;
  step.chosen = answer;
  mine.tried = mine.on;
  mine.answering = sending(async (stillHere) => {
    const ctx = R.ctx;
    const title = nameOf(step);
    const had = step.lost?.had ?? new Set(step.data.doc.history.map((e) => e.id));
    let out;
    try {
      out = await ctx.api.post(`/api/copies/${question.id}/answer`, { answer });
    } catch (e) {
      if (e.unanswered || late(e)) {
        const entry = await landed(step.docs[0].id, had, ctx).catch(() => null);
        if (!entry) {
          step.lost = { had, tries: [], question, answer, late: late(e) };
          if (R?.steps.includes(step)) settleKeptLater(step);
          throw Object.assign(e, { unanswered: true });
        }
        out = inferred(step, question, entry, ctx);
      } else {
        if (e.status !== 409) throw e;
        const data = await read(step.docs[0].id, ctx).catch(() => undefined);
        // Still the question it was, so the server's reason stands.
        if (data === undefined || data?.copy?.id === question.id) throw e;
        if (data) {
          fresh(step);
          step.data = null;
          if (stillHere()) await visit(step);
          if (step.done !== 'gone') ctx.toast(`“${title}” was changed meanwhile, so nothing was saved`);
          return;
        }
        // Nothing left to ask: perhaps by this answer, sent before and lost.
        const entry = step.lost && await landed(step.docs[0].id, had, ctx).catch(() => null);
        if (!entry) {
          step.lost = null;
          if (stillHere()) await passSettled(step);
          return;
        }
        out = inferred(step, question, entry, ctx);
      }
    }
    await answered(step, mine, { answer, ...out }, stillHere);
  }).finally(() => { mine.answering = null; });
}

// Takes in an answer the server has: the next thing this paper asks, or the paper done.
async function answered(step, mine, out, stillHere, how = 'filed') {
  const { ctx } = mine;
  const { answer } = out;
  step.lost = null;
  step.copy = { entry: out.entry, on: out.on ?? out.kept, answer, goes: out.goes_at, left: out.left, question: step.data.copy };
  step.undo.push(out.entry);
  step.answered = { ...step.answered, copy: answer };
  const doc = await ctx.api.get(`/api/documents/${out.kept}`).catch(() => null);
  const text = `${KEPT[answer]}. ${outcome(answer, out.goes_at && longDay(dayOf(out.goes_at)))}${out.left ? `. ${WENT}` : ''}`;
  // Only a paper that is kept and still has questions asks them.
  if (doc && out.kept === step.docs[0].id && !settled(doc)) {
    ctx.refreshMe();
    fresh(step);
    step.data = null;
    step.refused = '';
    if (stillHere()) await visit(step, 'filed');
    toastFiled(step, ctx, { text });
    return;
  }
  turn(step, 'filed', { partly: false });
  if (doc) step.data.doc = doc;
  ctx.refreshMe();
  if (R !== mine && mine.groups) keepFiled(step, ctx);
  const words = { ...(R === mine && R.view.filed?.(step, step.data.doc, {})), text };
  step.undone = words.undone;
  step.refused = '';
  if (stillHere()) forward(how);
  else if (R === mine) draw();
  toastFiled(step, ctx, words);
}

// As settleLater, for an answer about two scans.
function settleKeptLater(step) {
  const mine = R;
  const { seq } = mine;
  step.waiting?.();
  const stillAsked = () => R === mine && !mine.ended && cur() === step && !!step.lost;
  step.waiting = whenBack(async () => {
    if (!stillAsked()) return;
    const { had, question } = step.lost;
    const entry = await landed(step.docs[0].id, had, mine.ctx);
    if (!stillAsked() || mine.saving || mine.loading) return;
    if (!entry) {
      // The server may yet do what the gateway gave up on.
      if (step.lost.late) throw new Error('still in doubt');
      step.lost = null;
      failed(mine, step, `Not saved: “${nameOf(step)}”`);
      return;
    }
    await answered(step, mine, inferred(step, question, entry, mine.ctx), () => mine.seq === seq, 'late');
  });
}

function submit(step) {
  const mine = R;
  mine.tried = mine.on;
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
        fresh(step, Object.fromEntries(Object.entries(typedOn(step)).filter(([f]) => isOn(f))));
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
        fresh(step, typedOn(step));
        step.data = null;
        if (stillHere()) await visit(step);
        if (step.done !== 'gone') ctx.toast(`“${title}” was changed meanwhile, so nothing was saved`);
        return;
      }
    }
    const left = await listAfter(result?.order, mine);
    if (left && R === mine) feed(left);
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
    alongWith(step, result.order);
    if (!result.done) {
      ctx.refreshMe();
      // One more thing to ask, such as which collection it goes to.
      step.answered = { ...step.answered, ...step.picks };
      fresh(step);
      step.data = null;
      if (here) await visit(step, 'filed');
      if (result.order) toastFiled(step, ctx, { text: saidWithOthers('', {}, result.order) });
      return;
    }
    const picks = { ...step.picks };
    turn(step, 'filed', { partly: false });
    step.data.doc = result.doc;
    // Only now: a desk read at once tells what still waits by what counts as filed here.
    ctx.refreshMe();
    if (R !== mine && mine.groups) keepFiled(step, ctx);
    const words = R === mine ? filing(step, title, picks) : withOthers(step, { text: said(title, picks) }, picks);
    if (here) forward('filed');
    toastFiled(step, ctx, words);
  }).finally(() => { mine.answering = null; });
}

// Gives the answers that came to nothing once more, unless the open box has been changed since.
function tryAgain() {
  const input = R.view.field();
  const { field } = doubt();
  if (field === 'copy') keep(cur().chosen);
  else if (input && 'changed' in input.dataset && (input.validity.badInput || input.value.trim() !== typedPart(field, cur().picks[field]))) save();
  else submit(cur());
}

// Sends the password of the locked paper on show. It is held by nothing that outlasts the request, so there is no
// trying it again but by typing it. How it went is told on the screen that is there by then.
async function unlock(password) {
  const { ctx } = R;
  const { id } = cur().docs[0];
  const mine = trying = { id, name: calledOf(cur()) };
  R.tried = null;
  R.view.busy(true);
  let result, problem;
  try { result = await tryPassword(ctx.api, id, password); } catch (e) { problem = e; }
  // Signed out meanwhile.
  if (trying !== mine) return;
  // The paper on show that waited for it.
  const step = R?.trying && !R.loading ? cur() : null;
  trying = null;
  R?.view.busy(R.saving);
  if (result) takeUnlock(mine, step, result, R?.ctx ?? ctx);
  else notUnlocked(mine, step?.docs[0].id === id ? step : null, problem, R?.ctx ?? ctx);
}

// name is that of the paper it was typed for, and step that paper where it is on show.
function notUnlocked({ name }, step, e, ctx) {
  if (step && e.status === 404) return passOver(step, true, false, true);
  // Whether it opened anything is for the next list to say.
  const text = e.unanswered ? 'No answer came back, so it may or may not be unlocked.' : `Not unlocked: ${e.message || 'something went wrong'}`;
  if (!step || !R.view.wrong?.(text)) tell(ctx, `${name}: ${text}`, 'bad');
  return undefined;
}

// Takes in what the password typed for the paper of this id and name did: the papers it opened go, the one on show last,
// and those still locked have been tried. step is the locked paper on show, if any, which need not be that one.
function takeUnlock({ id, name }, step, result, ctx) {
  const opened = new Set(result.opened);
  const front = R && cur()?.docs[0]?.id;
  if (R) {
    const asked = performance.now();
    // Some failed for another reason, and the answer does not say which: none of the others is known to have another.
    const failed = result.this_stuck || result.this_failed;
    const unsure = result.stuck > (failed ? 1 : 0);
    for (const { docs: [doc] } of lockedWaiting()) {
      const other = doc.id === id ? !failed : !unsure;
      if (result.opened.length && !opened.has(doc.id) && other) markAnother([doc.id]);
    }
    for (const n of opened) {
      // A list asked for before now still has it.
      R.away.set(n, asked);
      if (n !== front) remove(n);
    }
  }
  if (opened.size) {
    // The screen that waited reads itself again; any other is told.
    if (!step) dispatchEvent(new CustomEvent('archive:uploaded'));
    ctx.refreshMe();
  }
  if (step && opened.has(front)) R.view.unlocked?.(step, result);
  if (result.unlocked) tell(ctx, unlocked(result), 'ok');
  else if (!(step && front === id && R.view.refused?.(step, result))) tell(ctx, `${name}: ${refused(result)}`, 'bad');
  if (opened.has(front)) remove(front);
}

// Whether something the save named is no longer an attribute that is on.
async function gone(step) {
  await R?.ctx.refreshMe();
  return [...Object.keys(step.picks), ...step.data.doc.asked, ...(step.data.doc.attributes || []).map((v) => v.key)].some((f) => !isOn(f));
}

// An answer lost with the line down is looked for once it is back. Only reads: nothing is sent without a press.
function settleLater(step) {
  const mine = R;
  // Changes once the person turns to anything, this paper again included.
  const { seq } = mine;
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
      failed(mine, step, `Not saved: “${nameOf(step)}”`);
      return;
    }
    const left = await listAfter(filedAlong(doc, step.lost.batch, []), mine);
    if (!stillAsked() || mine.saving || mine.loading) return;
    if (holding(sent)) {
      // No longer in doubt.
      if (cur() === step) mine.view.wrong?.('');
      notSent(step, sent);
      return;
    }
    if (doc.status === 'needs' && settled(doc)) {
      passSaved(step, left);
      return;
    }
    const title = nameOf(step);
    asHeld(step, doc, sent);
    if (left) feed(left);
    if (step.done) {
      const words = filing(step, title, sent);
      // Somebody who has gone to it since is looking at it, and is not moved on.
      if (mine.seq === seq) forward('late');
      else draw();
      toastFiled(step, mine.ctx, words);
      return;
    }
    // One more thing to ask, so not filed yet.
    await visit(step);
    if (step.done) return;
    const text = `Your answer for “${title}” was saved`;
    if (step.order) toastFiled(step, mine.ctx, { text: saidWithOthers(text, {}, step.order) });
    else mine.ctx.toast(text, { kind: 'ok' });
  });
}

// Its one Undo takes back all that the message tells of.
const withOthers = (step, words, picks) => (step.order ? { ...words, text: saidWithOthers(words.text, picks, step.order) } : words);

// The view hears of a filing first, and may word it.
function filing(step, title, picks) {
  const words = withOthers(step, { text: said(title, picks), ...R.view.filed?.(step, step.data.doc, picks) }, picks);
  step.undone = words.undone;
  step.refused = '';
  return words;
}

// What was settled waits again. By the person's own Undo, what that has not reached can still be taken back; otherwise
// the old answer has nothing to do with the one it gets now.
function backAgain(step, own = true) {
  step.waiting?.();
  if (own) step.undone?.();
  // What they had answered stays in sight while it is asked again.
  turn(step, null, { data: null, undone: null, undo: own ? step.undo : [], order: own ? step.order : null, along: own ? step.along : null, was: own ? { ...step.answered, ...step.picks } : {}, answered: {}, back: own, old: false, copy: null });
  fresh(step, typedOn(step));
}

function toastFiled(step, ctx, words, kind = 'ok') {
  const back = async () => {
    // It waits again already.
    if (!step.undo.length) return;
    // One answer or Undo of this sitting is on its way: this one waits for it.
    if (R?.steps.includes(step) && R.saving) return toastFiled(step, ctx, words, kind);
    // Nothing else is answered or turned to until the server has, as with the bar's Undo.
    if (R?.steps.includes(step)) return sending(() => undo(step, ctx), 'Not undone', step, back);
    await undo(step, ctx);
  };
  ctx.toast(words.text, { kind, mark: words.mark, undo: step.undo.length ? back : undefined });
  // The opposite of an earlier answer leaves what that one filed. Told beside the message above, which ctx.toast would close.
  if (step.done === 'filed' && !step.order && Object.keys({ ...step.answered, ...step.picks }).some(teaches)) offerOthers({ ...ctx, toast }, step.data.doc, () => dispatchEvent(new CustomEvent('archive:uploaded')));
}

// The paper the last answer is written on, as it is now, and which entries have been taken back. The first answer about
// two scans is written on the one that asked, which need not be that paper.
async function takenBack(step, ctx) {
  const on = step.copy?.on ?? step.docs[0].id;
  const ids = [...new Set([on, step.copy ? step.docs[0].id : on])];
  const docs = await Promise.all(ids.map((id) => ctx.api.get(`/api/documents/${id}`)));
  return { doc: docs[0], undone: new Set(docs.flatMap((d) => d.history).filter((entry) => entry.undone).map((entry) => entry.id)) };
}

// Takes back what is left of a filed step. When the server refuses because somebody else was there, answers the
// words that say so and the document as it now is.
async function takeAll(step, ctx) {
  const had = step.undo.length;
  for (;;) {
    try {
      if (step.order) await takeOrder(step, step.docs[0].id);
      return { stayed: await takeBack(step.undo) };
    } catch (e) {
      step.partly ||= step.undo.length < had;
      const refused = e.status >= 400 && e.status < 500;
      if (!refused && !e.unanswered) throw e;
      // An answer about two scans is refused in a sentence of its own.
      if (refused && step.undo.length === 1 && step.undo[0] === step.copy?.entry) throw e;
      const { doc, undone } = await takenBack(step, ctx).catch((unread) => { throw refused ? unread : e; });
      // An undo whose answer was lost has still been done: the rest is sent without it.
      const left = step.undo.filter((id) => !undone.has(id));
      if (e.unanswered && orderGone(step, doc) || left.length < step.undo.length) {
        step.partly = true;
        step.undo.splice(0, step.undo.length, ...left);
        continue;
      }
      // Read, so it is known not to have been undone.
      if (!refused) throw Object.assign(e, { unanswered: late(e) });
      // Refused with the document still as it was saved: the server's own reason stands.
      if (JSON.stringify(doc) === JSON.stringify(step.data?.doc)) throw e;
      // The newest is the first to be undone.
      const field = step.order ? 'date' : doc.history.find((entry) => entry.id === Math.max(...step.undo))?.field;
      step.undo.length = 0;
      const why = doc.in_trash ? 'this document is in the Trash.' : 'this document was changed elsewhere. It now shows the latest.';
      return { doc, field, refused: `${step.partly ? 'Only part was undone' : 'Not done'}: ${why}` };
    }
  }
}

// As settleLater, for an Undo, from whichever document it was pressed on: how far it got is read and said.
// total is how many entries it set out to take back.
function undoLater(step, ctx, name, total, slow) {
  const mine = R;
  step.waiting?.();
  const stillFiled = () => R === mine && (step.done === 'filed' || !step.done && step.undo.length > 0);
  step.waiting = whenBack(async () => {
    if (!stillFiled()) return;
    const { doc, undone } = await takenBack(step, ctx);
    if (!stillFiled()) return;
    if (mine.saving || mine.loading) throw new Error('busy');
    const left = step.undo.filter((id) => !undone.has(id));
    const over = orderGone(step, doc);
    if (left.length === step.undo.length && !over && slow) throw new Error('still in doubt');
    if (left.length < step.undo.length) step.partly = true;
    step.undo.splice(0, step.undo.length, ...left);
    const count = total - left.length;
    // Waiting again, so no longer counted as filed; the person is left where they are.
    if ((count || over) && (doc.status === 'needs' || step.copy && !left.length)) reopen(step);
    else if (cur() === step && !mine.ended) {
      step.data.doc = doc;
      question();
    }
    const text = !left.length ? `Undone: ${name}` : count ? `${name}: ${count} of ${total} changes undone, ${left.length} left.` : `Not undone: ${name}`;
    const others = othersBack(step.along, !left.length);
    toastFiled(step, mine.ctx, { text: others ? `${text}. ${others}` : text }, left.length ? 'bad' : 'ok');
  });
}

function reopen(step) {
  backAgain(step);
  R.ctx.refreshMe();
  if (cur() === step && !R.ended) visit(step, 'undo');
  else if (R.ended) finish();
  else R.view.progress();
}

// Takes a filed step back, on this screen or after it has been left. refuse: told why it stays as it is, in place of a
// message.
async function undo(step, ctx, refuse) {
  const mine = R;
  const seq = mine?.seq;
  const total = step.undo.length;
  let doc, field, refused, stayed;
  try {
    ({ doc, field, refused, stayed } = await takeAll(step, ctx));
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
  if (doc && doc.status !== 'needs') return showLatest(step, ctx, doc, field, refused, refuse);
  const others = othersBack(step.along, !refused);
  // By its title, as this is not its page. Not why: that may tell what the other scan held.
  const kept = stayed ? `“${stayed.title || stayed.file}” stays in ${stayed.collection.name}.` : '';
  const also = [kept, others].filter(Boolean).join(' ');
  const tell = () => ctx.toast(refused ? `${refused} ${others}`.trim() : also ? `Undone. ${also}` : 'Undone', { kind: refused && 'bad' });
  if (R?.steps.includes(step)) stow();
  // The question about two scans says in a message too that it is taken back.
  const scans = Boolean(step.copy);
  backAgain(step, !refused || !!step.partly);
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
  const i = R.trail.lastIndexOf(step);
  R.trail = R.trail.slice(0, i + 1);
  R.pos = i;
  await visit(step, 'undo');
  if (refused || scans) tell();
}

// It stays filed, as somebody else left it, with nothing more to take back.
function showLatest(step, ctx, doc, field, text, refuse) {
  // Nothing of an earlier try is looked for any more.
  step.waiting?.();
  const others = othersBack(step.along, false);
  const also = (words) => `${words} ${others}`.trim();
  if (!refuse) ctx.toast(also(text), { kind: 'bad' });
  const had = new Set(step.data.doc.history.map((e) => e.id));
  const since = doc.history.filter((e) => !had.has(e.id) && !e.undone);
  const last = since.find((e) => e.field === field) ?? since[0];
  ctx.refreshMe();
  if (!R?.steps.includes(step)) {
    dispatchEvent(new CustomEvent('archive:uploaded'));
    return;
  }
  step.data.doc = doc;
  step.picks = Object.fromEntries(Object.keys(step.picks).map((field) => [field, current(doc, field)]));
  if (refuse) {
    const who = last && (last.by_claude ? 'Claude' : isOwn(last) ? 'You' : last.who);
    const kept = step.partly ? 'only part of your answer could be taken back' : 'your answer can’t be taken back';
    if (doc.in_trash) return refuse(also(`It’s in the Trash now, so ${kept}.`));
    return refuse(also(`${who ? `${who} changed it since` : 'It was changed since'}, so ${kept}. This is how it stands now.`));
  }
  if (cur() === step && !R.ended) {
    question();
    R.view.mark();
  }
}

function retry() {
  const step = cur();
  R.tried = null;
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
    turn(step, 'again', { rerun: null });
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
  const name = calledOf(step);
  step.waiting = whenBack(async () => {
    if (!stillAsked()) return;
    const left = step.group ? await stillWaiting(step, mine.ctx) : [];
    const doc = step.group ? null : await mine.ctx.api.get(`/api/documents/${step.docs[0].id}`);
    if (!stillAsked()) return;
    if (mine.saving || mine.loading) throw new Error('busy');
    if (step.group ? left.length : !ran(doc, step.rerun.had)) {
      if (step.rerun.late) throw new Error('still in doubt');
      step.rerun = null;
      if (step.group) only(step, left);
      failed(mine, step, `Not read again: ${name}`);
      return;
    }
    turn(step, 'again', { rerun: null });
    mine.ctx.refreshMe();
    if (mine.ended) finish();
    else if (cur() === step) forward('late');
    else R.view.progress();
    mine.ctx.toast('Reading it again', { kind: 'ok' });
  });
}

// One bulk change takes no more.
const MOST = 500;

const stillWaiting = async (step, ctx) => {
  const ids = new Set((await everything(ctx)).map((d) => d.id));
  return step.docs.map((d) => d.id).filter((id) => ids.has(id));
};

// A group is about these of its documents from here on, which are asked about anew if it is on show.
function only(step, ids) {
  if (ids.length === step.docs.length) return;
  step.docs = step.docs.filter((d) => ids.includes(d.id));
  if (cur() === step && !R.ended) {
    begin();
    question();
  }
  R.view.progress();
}

// As retry, for a group. Those settled elsewhere, or that a lost try has reached, no longer wait: they are not sent.
function retryAll() {
  const step = cur();
  const mine = R;
  mine.tried = null;
  sending(async (stillHere) => {
    const { ctx } = mine;
    let ids = await stillWaiting(step, ctx).catch((e) => { throw step.rerun ? e : Object.assign(e, { unanswered: false }); });
    if (!ids.length && !step.rerun) {
      if (stillHere()) passSettled(step);
      return;
    }
    const count = ids.length || step.docs.length;
    while (ids.length) {
      try {
        await ctx.api.post('/api/bulk', { op: 'rerun', what: 'retry', ids: ids.slice(0, MOST) });
        ids = ids.slice(MOST);
      } catch (e) {
        const left = e.unanswered ? await stillWaiting(step, ctx).catch(() => null) : ids;
        if (left && !left.length) break;
        e.unanswered &&= !left || late(e);
        if (R === mine) {
          step.rerun = e.unanswered ? { late: late(e) } : null;
          only(step, left || ids);
          if (step.rerun) retryLater(step);
        }
        throw e;
      }
    }
    turn(step, 'again', { rerun: null });
    if (!stillHere()) return;
    ctx.refreshMe();
    forward('filed');
    ctx.toast(`Trying ${plural(count, 'document')} again`, { kind: 'ok' });
  }, 'Not read again');
}

// The key works: what it was holding up is on its way, if this step is still on the screen. The person has been free
// to do something else while it was tried.
function keyed(step) {
  if (R?.steps.includes(step)) {
    turn(step, 'again');
    if (cur() === step) forward('late');
  }
}
// The values the archive knows for what is typed, so that no second spelling of the same name is made; undefined
// when they are no longer wanted.
async function suggest(typed) {
  const mine = R;
  const { on } = mine;
  const { field } = doubt();
  const seq = mine.asked = (mine.asked || 0) + 1;
  let values = [];
  if (field === 'type' || typed) {
    try { ({ values } = await mine.ctx.api.get(`/api/values/${field}?q=${encodeURIComponent(typed)}`)); } catch { return undefined; }
  }
  if (R !== mine || mine.asked !== seq || mine.on !== on || !mine.editing) return undefined;
  // An account is answered by one of its IDs, not by its name.
  return values.flatMap((v) => (attributeOf(field).kind === 'id' ? v.ids?.[0] ?? [] : [v.name]));
}

function openBox(replace) {
  const q = doubt();
  if (joinable(q.field)) cur().how[q.field] = pressed(cur().data.doc, q, cur().picks[q.field], undefined, replace);
  R.editing = true;
}

function edit(replace) {
  openBox(replace);
  laid();
  question();
}

function addTheKey() {
  const step = cur();
  const mine = R;
  addKey(R.ctx, step.docs, () => keyed(step), () => R === mine && !mine.ended && cur() === step);
}

function save() {
  const input = R.view.field();
  if (!input) return;
  const value = input.value.trim();
  if (!value || !input.validity.valid) {
    input.setAttribute('aria-invalid', 'true');
    R.view.needs?.(input);
    input.focus();
    return;
  }
  answer(value, input.value !== input.defaultValue);
}

// Gives up on the answer to what is asked, typed or picked, and so on trying it again.
function forget() {
  const { field } = doubt();
  cur().typed.delete(field);
  delete cur().kept[field];
  delete cur().picks[field];
  delete cur().seen[field];
  delete cur().how[field];
  R.editing = false;
  R.tried = null;
}

function cancel() {
  forget();
  laid();
  question();
}

// Back to an earlier question of the same document, which is asked anew. What is typed for this one waits.
function change(at) {
  stow();
  cur().at = at;
  // An answer of theirs that was typed is asked again with the box holding it, to be added as before.
  const step = cur();
  if (doubt().field in step.picks) step.was[doubt().field] = step.picks[doubt().field];
  step.back = false;
  const { field } = doubt();
  const [typedValue, how] = step.typed.has(field) ? [step.picks[field] ?? step.kept[field], step.how[field]] : [];
  forget();
  if (typedValue) {
    step.kept[field] = typedValue;
    step.typed.add(field);
    step.how[field] = how;
  }
  begin();
  question();
  R.view.mark();
}

/* ---------- what the view calls ---------- */

export const now = () => R;

// Resolves once the first step is on show, which may come before it returns. rows are the documents that wait, newest
// first, total how many there are and asked when they were asked for, as in feed(): with fewer rows, or none, the whole list is read. wanted is the id of the document to begin with.
// Skipped ones come round until none is left, and one settled elsewhere stays on show, saying so.
// groups: documents that wait for one same cause are one step, whose group names it.
// others: those only others can settle are a last step, with others set, and are not counted. Without it they are left out.
export function open(ctx, view, { rows, total, asked, wanted, groups = false, others = groups } = {}) {
  const inTurn = (text, opts) => {
    message?.close();
    return (message = ctx.toast(text, opts));
  };
  if (earlier.of !== whose(ctx)) {
    earlier = { of: whose(ctx), ctx, filed: [] };
    halves.clear();
  }
  R = {
    ctx: { ...ctx, toast: inTurn }, view, wanted, groups, others, alone: new Set(), about: null, away: new Map(), seen: new Map(), heard: 0, off: 0, ready: false, reading: false, steps: [], trail: [], pos: -1, editing: false, ended: false, loading: false, sending: false,
    problem: null, on: null, earlier: groups && earlier.of === whose(ctx) ? earlier.filed.filter((s) => s.undo.length) : [],
    // The question whose answer was sent last, while that can be sent again.
    tried: null,
    // The step whose question is to be typed an answer to in Activity, where the box for it then opens at once.
    toType: null, seq: 0, since: 0, laid: 0,
    get step() { return this.trail[this.pos]; },
    // Whether the paper on show waits for a password being tried, whichever screen sent it.
    get trying() { return !this.ended && !this.problem && !this.step?.done && isTried(this.step?.docs[0]); },
    // Nothing is taken while an answer or a password is on its way.
    get saving() { return this.sending || this.trying; },
    // Those that come after the one on show, in their order.
    get ahead() { return cur() ? ahead(cur()) : waiting(); },
    // What Back leads to, or null.
    get behind() { return behind(); },
    // How many locked papers wait beside the one on show.
    get lockedOthers() { return lockedWaiting().filter((s) => s !== cur()).length; },
    get left() { return docsIn(this.steps.filter((s) => !s.done && !s.others)); },
    ...ACTIONS,
  };
  return start(R, { rows, total, asked });
}

const ACTIONS = {
  unsent,
  unsaved: typed,
  // Answers picked and not sent, which a reload loses.
  halfway: () => R.steps.some((s) => !s.done && (Object.keys(s.picks).length > 0 || reconsidered(s).length > 0)),
  doubt,
  kept,
  feed,
  visit: turnTo,
  next() {
    keepTyped();
    return forward('next');
  },
  previous() {
    keepTyped();
    return backward();
  },
  // As the button Back does it: what was filed is taken back. previous() only shows it. It is told from a press
  // meant for what stood there before as an answer is, though the end has no question to hold it to.
  back: (e) => !tooSoon(e) && stepBack(),
  // From one that is settled straight to the next that waits, past others that are settled.
  onward() {
    if (!cur()?.done || R.ended || R.loading || R.saving) return;
    const next = nextOpen(cur());
    if (next) visit(next);
    else finish();
  },
  // Tries what could not be read once more.
  reload: () => (cur() ? visit(cur()) : start(R)),
  // An action is given the on it was drawn for, and last the event it comes from, by which a press too early is told.
  // It answers whether it was taken.
  answer: (on, value, byHand, e) => once(on, e, () => answer(value, byHand)),
  // Every answer the document still asks for, as [value, byHand] each, from one press: one save.
  answerAll: (on, answers, e) => on?.at + answers.length === on?.step.data?.doubts.length
    && once(on, e, () => answerEach(answers)),
  // A press on something that is not an answer, told the same way.
  press: (on, fn, e) => once(on, e, fn),
  drop: (id) => remove(id),
  asIs: (on, e) => once(on, e, () => answer()),
  // Which of two scans to keep: "new", "old" or "both".
  keep: (on, scan, e) => once(on, e, () => keep(scan)),
  retry: (on, e) => once(on, e, retry),
  // A locked PDF's password. The view sends none that is empty.
  unlock: (on, password, e) => once(on, e, () => unlock(password)),
  // For a group: all of it again, or one by one from here on.
  retryAll: (on, e) => !!on?.step.group && once(on, e, retryAll),
  apart: (on, e) => !!on?.step.group && once(on, e, apart),
  key: (on, e) => once(on, e, addTheKey),
  edit: (on, replace, e) => once(on, e, () => edit(replace)),
  save: (on, e) => once(on, e, save),
  // Leaves the question on show to a box in Activity, which is opened next.
  typeNext() {
    // One that was refused is not the answer any more.
    delete cur().picks[doubt().field];
    R.toType = cur();
  },
  again: (on, e) => on === R?.tried && once(on, e, tryAgain),
  cancel(on) {
    if (on !== R.on || R.loading || R.saving) return false;
    cancel();
    return true;
  },
  change(on, at) {
    if (on !== R.on || R.loading || R.saving) return false;
    change(at);
    return true;
  },
  undo(step) {
    if (R.loading || R.saving) return;
    message?.close();
    sending(() => undo(step, R.ctx), 'Not undone', step);
  },
  suggest,
  // Other buttons lie under the pointer from here on, with the same question.
  moved: laid,
  leaving() {
    if (!typed()) return true;
    // A second ask while the first is still being answered gets the same answer.
    const mine = R;
    leaving ||= mayLeave(mine).then((go) => {
      if (!go) mine.toType = null;
      return go;
    }).finally(() => { leaving = null; });
    return leaving;
  },
  end() {
    if (R) keepForNext();
    R?.steps.forEach((s) => s.waiting?.());
    R = null;
  },
};
