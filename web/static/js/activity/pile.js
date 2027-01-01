// The pile: the papers that need an answer, one element in two sizes, on the desk and grown over it. It is mounted once
// and shows the sitting, which asks and saves; growing gives it another layout and draws nothing anew.
import { h, clear, onceSeen } from '../dom.js';
import { icon } from '../icons.js';
import { pageSrc, pageWidth, reasonText, sameName, when } from '../common.js';
import { parse, replace, waiting } from '../router.js';
import { close, load, redraw } from '../activity.js';
import { likeliest, placeOfValue } from '../review/answers.js';
import { clearer } from '../review/clearer.js';
import { barParts, chips, filedAs, inLibrary, lockedWhy, others, unlockBox } from '../review/bar.js';
import { calm, doubtPage, frame, gestures, goTo, mark, pagesOf, placeOf, restore, standing, swap } from '../review/pages.js';
import { pairView, versus } from '../review/pair.js';
import { keyless, cameFrom, reviewable } from '../review/pile.js';
import { facts } from '../review/sheets.js';
import * as sitting from '../review/sitting.js';
import { attributeOf, current, isAdded, plural, said } from '../review/step.js';
import { drawAround, refused as refusedWords } from '../review/unlock.js';
import { askLeave } from '../settings/ui.js';
import { fly, pictureOf, rect, spring, zoomOf } from './motion.js';
import { folder, sheet as paperOf } from './things.js';
import { A, settled } from './ui.js';

// The pile on screen; null once the person has left Activity.
let V = null;
// The sitting it shows; null for somebody who may not answer.
let S = null;

const SCROLL_KEYS = ['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '];
// How the two papers under the top one lie.
const ANGLES = [2.2, -1.7];
// How far above the card the place asked about stays.
const CLEAR = 28;
// How long the pointer rests on an answer before the page turns for it, and how long the page waits once it has gone:
// crossing the answers turns nothing, and going from one to the next does not go home between.
const REST = 90;
const LINGER = 160;
// How far the desk's paper gives way to the words that only its page is known.
const UNDER = 40;
// Between an instruction’s note and the card, which also leaves the reach of its last button uncovered.
const ABOVE = 14;
// So many small papers at most.
const PIPS = 7;

const put = (el, ...children) => clear(el).append(...children.filter(Boolean));
const press = (label, onclick, more) => h('button', { type: 'button', class: 'btn ghost', onclick, ...more }, label);

// Called once, when the desk is first drawn. box stays where it is in the document until unmount().
export function mount(box, ctx) {
  const part = {
    stage: h('div', { class: 'rv-stage' }),
    look: h('button', { type: 'button', class: 'rv-look', 'data-f': 'pile', hidden: true, onclick: open }, h('span', null, icon('expand', 's'))),
    strip: h('nav', { class: 'rv-strip', 'aria-label': 'The pile', hidden: true }),
    name: h('span', { class: 'rv-name' }),
    left: h('button', { type: 'button', class: 'rv-left', 'data-f': 'count', onclick: open }),
    q: h('div', { class: 'rv-q', tabindex: '-1', 'aria-live': 'polite' }),
    chips: h('div', { class: 'rv-chips' }),
    field: h('div', { class: 'rv-field' }),
    acts: h('div', { class: 'rv-acts' }),
    given: h('div', { class: 'rv-givens' }),
    now: h('p', { class: 'rv-now' }),
    hint: h('p', { class: 'rv-new', role: 'status' }),
    pager: h('div', { class: 'rv-pageno', hidden: true },
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Previous page', onclick: () => turnPage(-1) }, icon('chevron-left', 's')),
      h('span', null),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Next page', onclick: () => turnPage(1) }, icon('chevron-right', 's'))),
    // Said of an answer whose place on its page is not known.
    unsure: h('p', { class: 'rv-unsure', 'aria-hidden': 'true', hidden: true }, 'Read on this page. The exact place isn’t known.'),
    wrong: h('div', { class: 'rv-wrong' }),
    facts: h('div', { class: 'rv-facts', id: 'rv-facts' }),
    back: press([icon('chevron-left', 's'), 'Back'], back, { class: 'btn ghost rv-back' }),
    told: press('Details', tell, { class: 'btn ghost rv-told', 'aria-expanded': 'false', 'aria-controls': 'rv-facts' }),
    fwd: press(['Skip', icon('chevron-right', 's')], forward, { class: 'btn ghost rv-skip' }),
    clearer: clearer(ctx, { leave: () => V && toQuestion(), changed: () => V && S?.step && !S.ended && offerWords() }),
  };
  part.head = h('div', { class: 'dk-ask-top' }, part.name, part.left);
  part.answers = h('div', { class: 'rv-answers' }, part.chips, part.field, part.acts);
  part.over = h('div', { class: 'rv-over' }, part.pager, part.unsure);
  part.foot = h('div', { class: 'rv-foot' }, part.back, part.told, part.clearer.opener, part.fwd);
  part.bar = h('section', { class: 'rv-bar', 'aria-label': 'What needs a look', hidden: true }, part.head,
    h('div', { class: 'rv-body' }, part.q, part.given, part.answers, part.hint, part.wrong, part.now, part.facts), part.foot);
  // The paper first: it is what is seen in both sizes. The two under it are only drawn.
  part.under = h('div', { class: 'rv-under', 'aria-hidden': 'true' });
  box.append(part.stage, part.under, part.look, part.strip, part.bar, part.clearer.panel);
  V = { ...part, box, ctx, grown: false, feeding: false, lies: '', on: null, asked: null, slow: 0, zoomed: false, scrolled: false, place: null, width: innerWidth, typing: false, round: false, from: '', extras: [], shown: null, wayBack: null, keyFor: null, keyed: null, changed: -Infinity, since: -Infinity, lock: null, unlocked: false, group: 0, at: 0, bound: null, rest: 0, home: null, seeing: undefined, pointed: null, wait: 0, pointer: null, glide: null, asks: null, onQuestion: null, putting: false, opener: '', due: 1 };
  const mine = V;
  part.bar.addEventListener('click', (e) => {
    // The second click of a double click on "Change" was not meant for what it brought back. While a paper is looked up,
    // Enter still reaches the button it is on.
    const soon = e.timeStamp - mine.changed < 350;
    if ((!S || V.search || S.loading || S.saving || soon) && !e.target.closest('.rv-leave, .rv-told, a')) { e.preventDefault(); e.stopPropagation(); }
  }, true);
  addEventListener('keydown', onKey, true);
  addEventListener('resize', onResize);
  addEventListener('beforeunload', beforeUnload);
  // Asked before a session that has ended is left.
  addEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.addEventListener('resize', onKeyboard);
  mine.sizes = new ResizeObserver(() => { if (V === mine) clearOfCard(); });
  mine.sizes.observe(part.bar);
  gestures(part.stage, {
    active: () => V.grown && S && !S.ended && S.pos >= 0 && !S.saving,
    // Only shown: a finger that slips takes nothing back. The button does.
    canBack: () => S.pos > 0 || S.ahead.length > 0 || S.unsent(),
    next: forward,
    back: backward,
    tap: (point) => { if (S.step.data) V.zoomed = frame(sheet(), S.doubt(), { smooth: true, point: V.zoomed ? false : point }); },
  });
  part.stage.addEventListener('scroll', (e) => {
    if (V !== mine || !mine.grown || !e.target.matches('.rv-sheet')) return;
    mine.place = placeOf(e.target);
    paged();
    if (mine.bound !== null) arrive(200);
  }, true);
  // Their own scrolling; from then on only an answer or a button of theirs moves the page.
  for (const type of ['wheel', 'touchmove', 'pointerdown']) {
    part.stage.addEventListener(type, (e) => {
      mine.scrolled = true;
      mine.home = null;
      // A press of the pager's own buttons does not stop the page on its way.
      if (!e.target.closest?.('.rv-pageno')) mine.bound = null;
    }, { passive: true });
  }
  part.look.addEventListener('wheel', slidePage, { passive: false });
  // By its moves and not by what it is over: a question that comes under a pointer lying still turns no page.
  part.bar.addEventListener('pointermove', (e) => {
    if (e.pointerType !== 'mouse' || mine.pointer?.x === e.clientX && mine.pointer?.y === e.clientY) return;
    mine.pointer = { x: e.clientX, y: e.clientY };
    point(answerAt(e));
  });
  part.bar.addEventListener('pointerleave', (e) => { if (e.pointerType === 'mouse') point(null); });
  part.bar.addEventListener('focusin', (e) => { if (!mine.putting && answerAt(e) && e.target.matches(':focus-visible')) focused(answerAt(e)); });
  part.bar.addEventListener('focusout', (e) => { if (answerAt(e) && !answerAt({ target: e.relatedTarget }) && mine.focused) unsee(); });
  // Pointed at, or come to by Tab, an answer about two scans shows which paper it keeps.
  for (const [type, on] of [['pointerover', true], ['pointerout', false], ['focusin', true], ['focusout', false]]) {
    part.bar.addEventListener(type, (e) => {
      const answer = e.target.closest('[data-answer]');
      if (!answer || (e.pointerType && e.pointerType !== 'mouse')) return;
      if (type === 'focusin' && (mine.putting || !answer.matches(':focus-visible'))) return;
      mine.pair?.keep(on ? answer.dataset.answer : null);
    });
  }
}

// After each read of /api/activity. asked: performance.now() as it was asked for.
export function feed(data, asked) {
  const list = { rows: data.needs_look, total: data.needs_look_total, asked };
  V.feeding = true;
  if (!V.ctx.can('edit')) onlyLooked(list, keyless(data.needs_look_causes) >= data.needs_look_total);
  else if (S) S.feed(list);
  else begin(list);
  V.feeding = false;
  V.lies = lies();
}

function begin(list) {
  const { name, params } = parse();
  // What was settled or taken back changes what the rest of the desk says.
  const { refreshMe } = V.ctx;
  const ctx = { ...V.ctx, refreshMe: () => { load(); return refreshMe(); }, keyBox };
  sitting.open(ctx, { draw, question, progress, clearer: () => V && S?.step && !S.ended && offerWords(), mark: show, field: () => V && V.field.querySelector('input'), started, busy, loading, ask, filed, unlocked, refused, wrong, needs },
    { ...list, wanted: name === 'review' && Number(params.id), groups: true });
  S = sitting.now();
}

// params: { id } of the paper asked for, if any.
export function grow(params) {
  // An answer looked at stays looked at, from where the larger paper opens.
  const { seeing, on } = V;
  unsee();
  V.grown = true;
  V.unlocked = false;
  V.from = cameFrom();
  layout();
  if (!S) return;
  moved();
  readied(() => move(params));
  // On from the page turned to on the desk, else at the one asked about.
  if (V.scrolled && V.at !== first()) toPage(V.at);
  else if (sheet() && S.step?.data) V.zoomed = frame(sheet(), S.doubt());
  if (seeing !== undefined && V.on === on) see(seeing);
  requestAnimationFrame(paged);
}

export function move({ id }) {
  if (!S) return;
  found();
  // The pile stays on its paper until the answer is in; the address goes back to it.
  if (!S.ended && S.sending && id && Number(id) !== S.step.docs[0].id) S.ctx.toast('Your answer is still being saved');
  if (S.ended || (id && !S.visit(id) && !S.sending)) find(id);
  else address();
}

// What the pile does not hold may have come in since it last heard: the list is read again before that is given up.
async function find(id) {
  const mine = V;
  const search = mine.search = {};
  // Nothing on it is what was asked for.
  mine.bar.inert = true;
  if (S.ended) mine.bar.hidden = true;
  mine.slow = setTimeout(() => mine.stage.append(waiting()), 400);
  // Another read may have taken the place of this one.
  do await load(); while (V === mine && mine.search === search && A.st.loading);
  if (V !== mine || mine.search !== search) return;
  found();
  const unread = A.st.stale;
  if (unread) S.ctx.toast('The papers can’t be shown', { kind: 'bad' });
  if (S.ended) {
    if (unread) close();
    else shut();
    return;
  }
  if (id && !S.visit(id) && !S.sending && !unread && !sitting.isTold(Number(id))) S.ctx.toast('That one was already sorted out');
  address();
  if (S.step?.data) settle();
}

function found() {
  if (!V.search) return;
  V.search = null;
  V.bar.inert = false;
  // What is still on show is not what was asked for.
  if (onPage() || V.bar.contains(document.activeElement)) toQuestion();
  if (!S.loading) loaded();
}

export function shrink() {
  unsee();
  if (!V.scrolled) V.at = first();
  V.grown = false;
  found();
  if (S) moved();
  V.zoomed = false;
  V.home = null;
  V.scrolled = V.at !== first();
  const el = sheet();
  if (el) {
    el.style.transform = '';
    el.scrollTop = 0;
    el.classList.remove('close');
    el.querySelector('.rv-pages')?.removeAttribute('style');
    if (!V.pair) lay1(V.at);
  }
  V.pair?.reset();
  layout();
  paged();
  clearOfCard();
  // The desk shows what waits, not what was looked back at.
  S?.onward();
}

export const mayLeave = () => S?.leaving() ?? true;

export function unmount() {
  removeEventListener('keydown', onKey, true);
  removeEventListener('resize', onResize);
  removeEventListener('beforeunload', beforeUnload);
  removeEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.removeEventListener('resize', onKeyboard);
  clearTimeout(V.slow);
  clearTimeout(V.wait);
  V.sizes.disconnect();
  V.pair?.destroy();
  V.clearer.stop();
  if (S && V.grown && V.from && !V.unlocked && location.hash === V.from) tellCount();
  S?.end();
  V = S = null;
}

// Whose the papers on it are: 'mine', 'others' or ''.
export function lies() {
  const { data, ctx } = A.st;
  if (!S?.ready) {
    if (!data.needs_look_total) return '';
    return reviewable(data.needs_look_causes, data.needs_look_total, ctx.can) ? 'mine' : 'others';
  }
  if (S.ended) return '';
  return S.step?.others ? 'others' : 'mine';
}

/* ---------- its two sizes ---------- */

function layout() {
  const { grown, box, bar, strip, head, foot, facts: known, under, answers } = V;
  box.classList.toggle('told', grown && V.told.getAttribute('aria-expanded') === 'true');
  bar.classList.toggle('dk-ask', !grown);
  bar.classList.toggle('dk-col', grown);
  answers.classList.toggle('tall', grown);
  strip.hidden = known.hidden = !grown;
  head.hidden = under.hidden = grown;
  ways();
  // On the desk a card with nowhere to go to from it has no foot.
  foot.hidden = !S || footless();
  V.look.hidden = grown || !V.looks;
  // The card asks without the small print.
  V.now.hidden = !grown && box.classList.contains('of-two');
}

// Nor has one with a box open in it, or one being typed in: the card grows upwards, so a foot that comes would move the box.
// The offer of a clearer rule stands in the foot, which is then always there.
const footless = () => !V.grown && !V.clearer.there && Boolean(V.keyed || V.field.firstChild || V.chips.querySelector('.rv-find:focus') || V.back.disabled && (V.fwd.hidden || V.fwd.disabled));

function open() {
  const { step } = S;
  V.ctx.navigate(alone(step) ? '#/review/' + step.docs[0].id : '#/review');
}

// Whether a step is about one paper, which then has an address.
const alone = (step) => !step.group && !step.key && !step.others;
// Which question of which paper is asked.
const questionOf = (step) => step && `${step.docs[0].id} ${step.at}`;

// Only the grown pile has an address, and only while the person is still on it.
function address() {
  if (!V.grown || !S?.step || S.ended || parse().name !== 'review') return;
  const hash = alone(S.step) ? '#/review/' + S.step.docs[0].id : '#/review';
  if (location.hash !== hash) replace(hash);
}

// Nothing is left on it for this person.
function shut() {
  if (V.from && !V.unlocked && !S.steps.length) V.ctx.toast('Nothing needs a look');
  close();
}

function tellCount() {
  const n = (done) => S.steps.filter((s) => s.done === done && !s.old).reduce((sum, s) => sum + s.docs.length, 0);
  const [filedNow, again] = [n('filed'), n('again')];
  const reading = `${again} ${again === 1 ? 'is' : 'are'} being read again`;
  if (filedNow) V.ctx.toast(`${plural(filedNow, 'paper')} filed${again ? `, ${reading}` : ''}`, { kind: 'ok' });
  else if (again) V.ctx.toast(`${plural(again, 'paper')} ${again === 1 ? 'is' : 'are'} being read again`, { kind: 'ok' });
}

/* ---------- drawing ---------- */

const sheet = () => V.stage.querySelector('.rv-sheet');

function draw(how) {
  // The first one can be drawn before open() has returned.
  S = sitting.now();
  const { step } = S;
  if (!S.ended) V.unlocked = false;
  loaded();
  // One sent to be read again goes back to the letterbox.
  if (how && V.shown && V.shown !== step && V.shown.done === 'again') flyTo(document.querySelector('.dk-box .dk-chute, .dk-came'));
  const more = how === 'filed' && V.shown === step;
  V.shown = step;
  V.keyFor = V.keyed = null;
  // Two scans of one paper lie side by side in place of its page.
  V.pair?.destroy();
  V.pair = !S.ended && !S.problem && !step.done && step.data?.copy ? pairView(step.data.copy) : null;
  V.box.classList.toggle('of-two', Boolean(V.pair));
  // Nothing is asked from here on, so what was typed goes with its field.
  if (S.ended || S.problem) dropLock();
  if (S.ended) {
    clear(V.stage);
    clear(V.field);
    if (V.grown) shut();
  } else if (S.problem) {
    swap(V.stage, pagesOf({ pages: 0 }, []));
    fill(unread(step, S.problem));
    drawTrying();
  } else {
    if (step.skips && how === 'next' && !V.round) {
      V.round = true;
      S.ctx.toast('Back to what you skipped');
    }
    const [doc, doubts] = step.data ? [step.data.doc, step.data.doubts] : [{ ...step.docs[0], pages: Math.min(1, step.docs[0].pages) }, [{}]];
    // One more question about the same paper leaves its page alone.
    swap(V.stage, V.pair?.el ?? pagesOf(doc, doubts), more ? undefined : how === 'to' ? 'next' : how, !V.grown && angleOf(step));
    if (V.pair) V.stage.append(V.pair.which, V.pair.over);
    question(how);
    show();
    if (!V.pair) warm();
    // The doubt is found once its page has a size; pages that load after that one move nothing.
    for (const img of V.pair ? [] : V.stage.querySelectorAll('img:not(.page-soft)')) {
      img.addEventListener('load', () => {
        if (!V || S?.step !== step || !img.isConnected) return;
        // The place looked at is known once its page has a size.
        if (V.seeing !== undefined && Number(img.closest('.rv-page').dataset.page) === placeOfValue(S.doubt(), V.seeing)?.page) seeAnew();
        // Its height has put the pages right again, which stops them on their way to the one turned to.
        if (V.grown && V.bound !== null) toPage(V.bound, true);
        if (V.scrolled || V.home) return;
        const target = V.stage.querySelector(`[data-page="${doubtPage(S.doubt())}"]`);
        if (!target || target === img.closest('.rv-page') || target.classList.contains('loading')) settle();
      }, { once: true });
    }
    // What is left waits for somebody else.
    if (V.grown && step.others && how) shut();
    if (V.pair) V.pager.hidden = V.unsure.hidden = true;
    else pages();
    if (step.done === 'gone') whoSettled(step);
  }
  address();
  progress();
  // What lies here has changed: the desk is drawn from it.
  const now = lies();
  if (now === V.lies) return;
  V.lies = now;
  if (!V.feeding) redraw();
  // The pile is back only now, for the question to take the keyboard from the message.
  if (how === 'undo' && document.activeElement?.closest('.toast')) toQuestion();
}

function unread(step, problem) {
  const again = h('button', { type: 'button', class: 'btn primary', 'data-main': true, onclick: () => S.reload() }, 'Try again');
  if (!step) return { ask: 'The papers can’t be shown', why: problem.message, answers: [again], bad: true };
  const name = step.docs[0].title || step.docs[0].file;
  return { title: name, ask: `“${name}” couldn’t be loaded.`, why: problem.message, answers: [again], bad: true };
}

function question(how) {
  const { step, on } = S;
  // Another question: from here on the page may move to its place again.
  if (V.on !== on) {
    V.scrolled = false;
    V.home = V.pointed = V.bound = null;
    V.seeing = undefined;
    clearTimeout(V.wait);
  }
  V.on = on;
  // Firefox offers to save what a field holds as the address changes and as it goes.
  if (V.lock && V.lock.step !== step) V.lock.input.value = '';
  address();
  fill(barParts({
    step, data: step.data, edit: S.editing, me: V.ctx.me(), by: step.by, lockedOthers: S.lockedOthers,
    on: {
      skip: forward,
      undo: () => S.undo(step),
      pick: (value, e) => S.answer(on, value, false, e),
      keep: (scan, e) => S.keep(on, scan, e),
      asIs: (e) => S.asIs(on, e),
      lock: () => lockOf(step),
      retry: (e) => S.retry(on, e),
      retryAll: (e) => S.retryAll(on, e),
      apart: (e) => S.apart(on, e),
      key: (e) => {
        const had = V.keyFor;
        V.keyFor = step;
        V.opener = e.currentTarget.textContent;
        // Only a press that is taken holds others off the paper a key is asked for.
        if (!S.key(on, e)) V.keyFor = had;
      },
      change,
      open: () => V.ctx.navigate('#/doc/' + step.docs[0].id),
      // A second press meant for the question before would open this one to type in.
      edit: (e, replacing) => {
        V.typing = true;
        V.opener = e.currentTarget.textContent;
        if (S.edit(on, replacing, e)) {
          if (V.grown) V.zoomed = frame(sheet(), S.doubt());
        }
        V.typing = false;
      },
      cancel,
      // The finger's way to look: on, and off again.
      see: (value) => (V.seeing === value ? unsee() : see(value)),
      save: (e) => S.save(on, e),
      suggest: (e) => {
        // The names above the box come and go from here on, in the room they have now, so that the box stays put.
        if (V.listed) holdNames();
        offer(e.target.value.trim());
      },
    },
  }), how);
  // What was typed for one paper is not kept for when it is asked about again. Dropped only now, as fill has to find
  // the keyboard still in the field.
  if (V.lock && !V.lock.el.isConnected) V.lock = null;
  drawTrying();
}

function fill({ title = '', label, ask: asked, why, warn, told, bad, given, now, chips: offered, extras = [], field, answers, shelf, acts }, how) {
  const { bar } = V;
  const at = document.activeElement;
  // Undone in the message at the foot, the question it brings back has the keyboard, which goes with the message.
  const undone = how === 'undo' && Boolean(at?.closest('.toast'));
  const had = V.typing || V.box.contains(at) || undone || onPage();
  const { step } = S;
  // Still typing the same answer, though what is asked was read anew.
  const typing = field && at?.id === 'rv-input' && V.asks === step && at.getAttribute('aria-label') === field.getAttribute('aria-label');
  const asking = V.onQuestion === questionOf(step);
  V.onQuestion = questionOf(step);
  V.asks = step;
  bar.hidden = false;
  // Another question, also the next one about the same paper, is read from its top. The same one drawn again stays
  // where the person scrolled it.
  const reads = `${questionOf(step)} ${step?.data?.copy?.id} ${step?.data?.doubts[step.at]?.field}`;
  if (V.reads !== reads) bar.querySelector('.rv-body').scrollTop = 0;
  V.reads = reads;
  bar.classList.toggle('editing', Boolean(field));
  named(title);
  V.looks = Boolean(step && !step.others && !bad);
  V.look.setAttribute('aria-label', V.pair ? 'See both larger' : `See ${title.split(' · ')[0]} larger`);
  put(V.q, label ? h('p', { class: 'rv-lab' }, label) : null, h('h2', { class: 'dk-q' }, asked), why ? h('p', { class: 'dk-why rv-why', role: (bad || told) && 'alert' }, why) : null, warn || null);
  V.group = step?.docs.length ?? 0;
  V.extras = extras;
  const key = step && V.keyed && V.keyFor === step ? V.keyed : null;
  bar.classList.toggle('editing', Boolean(field || key));
  put(V.given, ...(key ? [] : given ?? []));
  drawAround(V.lock?.input, () => put(V.chips, ...(key ? [key] : [...(field ? unoffered(offered) : offered ?? answers), ...extras, shelf].flat())));
  put(V.field, field);
  bar.classList.toggle('naming', Boolean(field && 'named' in field.dataset));
  if (!typing) roomy(false);
  if (!field && !key && step?.data && !step.done) V.offered = { step, field: S.doubt()?.field, values: [...V.chips.querySelectorAll('[data-value]')].map((b) => b.dataset.value) };
  put(V.acts, ...(acts ?? []));
  V.now.textContent = now || '';
  V.hint.textContent = '';
  clear(V.wrong);
  // The table of the two scans stands in the place of the paper's facts.
  const two = step?.data?.copy && !step.done;
  put(V.facts, step?.data && !bad ? two ? versus(step.data.copy.look) : facts(V.ctx, step.data.doc, step.done ? '' : S.doubt().field) : null);
  V.told.hidden = !V.facts.firstChild;
  // An offer that comes while a box of this question is open waits for it to close: the foot it brings would move the box.
  const boxed = !V.grown && asking && Boolean(field || at?.matches?.('.rv-find'));
  V.clearer.show(step?.data && !step.done && !bad && !key && !(boxed && !V.clearer.there) ? S.doubt().clearer : null, questionOf(step));
  layout();
  clearOfCard();
  // The control that has the keyboard keeps it while it stands. Where it has gone, the keyboard goes on to the answer
  // only if the person's own answer, an arrow key or opening the pile led here: after anything else an Enter may be
  // meant for what was there before. A settled paper, and one that could not be read, have nothing to answer.
  const stays = !V.typing && stands(at);
  const ready = !stays && Boolean(V.typing || typing || step?.done || bad || how === 'filed' || V.due >= S.seq);
  V.due = 0;
  // A locked file is answered by typing. A finger would be given its keyboard with the field, unasked.
  const password = !byFinger() && V.chips.querySelector('.rv-unlock input');
  const main = password || V.chips.querySelector('[data-main]');
  if (field) opened(field, had && ready);
  if (stays) at.focus({ preventScroll: true });
  else if (key) key.querySelector('input').focus({ preventScroll: true });
  // An Enter meant for what was there before sends nothing from an empty password field.
  else if (had && !password && !(ready && (field || main))) toQuestion();
  // Only an answer takes Enter. The bare page is where the keyboard lands once the person has pressed something else.
  else if (had && !field) putOn(main);
}

// Clearer words for the rule behind the question, as they were taken, turned down or brought back by an Undo.
function offerWords() {
  const boxed = !V.grown && Boolean(V.field.firstChild || V.chips.querySelector('.rv-find:focus'));
  V.clearer.show(S.step.data && !S.step.done && !(boxed && !V.clearer.there) ? S.doubt().clearer : null, questionOf(S.step));
  layout();
}

/* ---------- a locked file ---------- */

// The same field for as long as the same paper is asked about, so that drawing the question anew loses nothing typed.
function lockOf(step) {
  if (V.lock?.step === step) return V.lock.el;
  const el = unlockBox(sendPassword);
  const button = el.querySelector('button');
  el.addEventListener('input', ({ target: input }) => {
    if (!input.hasAttribute('aria-invalid')) return;
    input.removeAttribute('aria-invalid');
    unsay();
  });
  V.lock = { step, el, button, get input() { return el.elements[0]; } };
  return el;
}

function dropLock() {
  if (V.lock) drawAround(V.lock.input, () => V.lock.el.remove());
  V.lock = null;
}

function sendPassword(e) {
  const { input } = V.lock;
  if (!input.value) input.focus({ preventScroll: true });
  // Safari gives a button that is pressed no keyboard, and the next question is to have it.
  else if (S.unlock(V.on, input.value, e) && !byFinger() && !V.box.contains(document.activeElement)) input.focus({ preventScroll: true });
}

// What a password being tried looks like, whichever screen sent it.
function drawTrying() {
  if (S.saving) V.bar.setAttribute('aria-busy', 'true');
  else V.bar.removeAttribute('aria-busy');
  if (!V.lock) return;
  const { input, button } = V.lock;
  const is = S.trying;
  input.readOnly = S.saving;
  if (is === button.hasAttribute('aria-busy')) return;
  if (is) {
    button.setAttribute('aria-busy', 'true');
    button.prepend(h('span', { class: 'spinner', 'aria-hidden': 'true' }));
  } else {
    button.removeAttribute('aria-busy');
    button.querySelector('.spinner').remove();
  }
}

// The page holds no password once it has done its work, and the paper goes without its padlock.
function unlocked() {
  // Where it was the last one, no other message takes the place of the one that says so.
  V.unlocked = true;
  if (V.lock) V.lock.input.value = '';
  V.stage.querySelector('.rv-page.blank svg')?.remove();
}

function refused(step, result) {
  // The line that says why, and the count, may have changed.
  question();
  const shown = wrong(refusedWords(result));
  const at = document.activeElement;
  V.lock.input.setAttribute('aria-invalid', 'true');
  if (at !== document.body && !V.box.contains(at)) return shown;
  V.lock.input.focus({ preventScroll: true });
  V.lock.input.select();
  return shown;
}

/* ---------- where the keyboard is ---------- */

// In the grown pile the keyboard may be on nothing in particular: the bare page counts as the pile, as there is nothing else.
const onPage = () => V.grown && [document.body, V.box, document.getElementById('page')].includes(document.activeElement);

// Whether el, a control of the pile, can still be pressed.
const stands = (el) => el !== V.q && el !== V.box && V.box.contains(el) && !el.disabled && el.getClientRects().length > 0;

// Puts the keyboard on el. An answer the person did not go to is not looked at.
export function putOn(el) {
  V.putting = true;
  el.focus({ preventScroll: true });
  V.putting = false;
}

const byFinger = () => matchMedia('(pointer: coarse)').matches;

// On the question itself Enter answers nothing, and the next Tab leads to the answers.
function toQuestion() {
  V.q.focus({ preventScroll: true });
}

// The pointer and the keyboard are on something else from here on, though the question is an old one. A second press
// that comes at once was meant for what they were on before.
function moved() {
  S.moved();
  V.since = performance.now();
}

// Makes a change that may take away or switch off what the keyboard is on.
function keeping(change) {
  const stood = stands(document.activeElement);
  change();
  if (stood && !stands(document.activeElement)) toQuestion();
}

// Turns to a paper, or opens the pile at one, with nothing pressed that Enter could be meant for again.
function readied(turn) {
  const { seq } = S;
  V.due = seq + 1;
  turn();
  // Nothing new comes of it, now or once it has been read.
  if (S.seq === seq && S.ready && !S.loading) V.due = 0;
}

// A long title gives way; which page and which question it is stay whole.
function named(title) {
  const [, name, where] = title.match(/^(.*?)((?: · (?:page|question) \d+ of \d+)*)$/s);
  put(V.name, h('span', null, name), where && h('span', null, where));
}

function opened(input, had) {
  // An empty date is written by the browser as a date all the same, in Safari as today's.
  const empty = () => input.classList.toggle('rv-empty', input.type === 'date' && !input.value);
  input.addEventListener('input', () => {
    input.dataset.changed = '';
    empty();
    if (input.hasAttribute('aria-invalid')) { input.removeAttribute('aria-invalid'); unsay(); }
  });
  const kept = S.kept();
  if (kept !== undefined) input.value = kept;
  empty();
  if (!had) return;
  input.focus({ preventScroll: !V.typing });
  if (input.type === 'text') {
    input.select();
    if (!input.value) offer('');
  }
  // With a mouse the calendar would open over the question; the field takes typing and has its own icon.
  else if (matchMedia('(pointer: coarse)').matches) try { input.showPicker(); } catch { /* some browsers only open it from a tap on the field */ }
}

// Whether what is asked for is a name, of which the most used ones are offered.
function takesNames(field) {
  const kind = isAdded(field) ? attributeOf(field).kind : null;
  return field === 'type' || field === 'sender' || field === 'person' || field === 'tag' || kind === 'one' || kind === 'several';
}

// A name that is a button on the question is not offered again under its box. While a name is being added it stays, as
// pressing it on the question replaces; and numbers and the like stay, to be compared there.
function fresh(name) {
  const was = V.offered;
  const { field } = S.doubt();
  if (!takesNames(field) || S.step.how[field]?.adds) return true;
  return !(was?.step === S.step && was.field === field && was.values.some((v) => sameName(v, name)));
}
const unoffered = (names) => names.filter((c) => fresh(c.dataset.value));

const holdNames = () => { V.chips.style.height ||= getComputedStyle(V.chips).height; };
// Lets the names take the room they need. listed: whether all there are to begin with have come.
function roomy(listed) {
  if (!V.listed || !listed) V.chips.style.height = '';
  V.listed = listed;
}

// So many names under the box at most.
const NAMES = 6;

async function offer(typed) {
  const names = await S.suggest(typed);
  if (!names || !V) return;
  const q = S.doubt();
  const { on } = S;
  const pick = (value, e) => S.answer(on, value, false, e);
  V.hint.textContent = '';
  // There are few types, so all of them are there to press.
  if (q.field === 'type' && !typed) {
    suggest(...chips(names, pick, current(S.step.data.doc, q.field)), ...V.extras);
    roomy(true);
    return;
  }
  const named = takesNames(q.field);
  if (typed) {
    suggest(...chips(names.slice(0, NAMES), pick));
    if (names.length) holdNames();
    if (named && !names.some((n) => sameName(n, typed))) V.hint.append(h('span', null, `“${typed}”`), ` would be a new ${q.field === 'type' ? 'type of paper' : 'name'}.`);
    return;
  }
  const suggested = unoffered(others(q, pick));
  suggest(...suggested, ...V.extras);
  if (!named) return roomy(true);
  // With the box still empty, the names most used here stand beside what the document suggests.
  const usual = await V.ctx.api.get(`/api/values/${q.field}?q=`).then((r) => r.values.map((v) => v.name), () => []);
  if (!V || S.on !== on || !S.editing || V.field.querySelector('input')?.value) return;
  const had = [...suggested.map((c) => c.textContent), likeliest(S.step.data.doc, q) ?? ''];
  const more = usual.filter((n) => fresh(n) && !had.some((v) => sameName(v, n))).slice(0, Math.max(0, NAMES - suggested.length));
  suggest(...suggested, ...chips(more, pick), ...V.extras);
  roomy(true);
}
// They may come while the keyboard is on one of those they take the place of.
const suggest = (...names) => keeping(() => V.chips.replaceChildren(...names));

function cancel() {
  if (S.cancel(V.on)) toOpener();
}

// The keyboard goes back to the button that opened what has just been closed. It has been drawn anew.
function toOpener() {
  if (document.activeElement !== V.q) return;
  [...V.chips.querySelectorAll('button')].find((b) => b.textContent === V.opener)?.focus({ preventScroll: true });
}

// Back to a question of this paper's that was answered, which is asked again.
function change(i) {
  if (S.change(S.on, i)) V.changed = performance.now();
}

// A key is asked for, a password is being typed, an answer that came to nothing is told of, or whether to leave is
// being asked.
const started = () => Boolean(V.keyFor || V.lock?.input.value || V.wrong.firstChild || V.asked);

// The key field stands where the answers were.
function keyBox(el) {
  if (!V) return;
  if (el && (!S.step || S.step !== V.keyFor)) return;
  V.keyed = el;
  if (!el) V.keyFor = null;
  question();
  if (!el) toOpener();
}

// Who settled the one on show, and how, where somebody else did: said in place of only that it is sorted out.
async function whoSettled(step) {
  if (step.by !== undefined || !step.data) return;
  step.by = null;
  const doc = await V.ctx.api.get(`/api/documents/${step.docs[0].id}`).catch(() => null);
  // Activity may have been left meanwhile.
  if (!V || !doc) return;
  const had = new Set(step.data.doc.history.map((e) => e.id));
  // Whoever put it back from the Trash since did not settle it, nor did whoever filed it after an answer about two scans.
  const since = doc.history.filter((e) => !had.has(e.id) && !e.undone && e.field !== 'restored');
  const last = (step.data.copy && since.find((e) => e.answer)) || since[0];
  if (!last || last.who === V.ctx.me().user.name && !last.by_claude) return;
  const field = step.data.doubts[step.at]?.field;
  const value = field && field !== 'none' && field !== 'read' && field !== 'collection' ? current(doc, field) : null;
  const how = doc.in_trash ? 'In the Trash' : value ? said(doc.title || doc.file, { [field]: value }) : doc.collection?.name ? `Filed in ${doc.collection.name}` : '';
  step.by = { who: last.by_claude ? 'Claude' : last.who, how: how && `${how}, ${when(last.at).replace(/^Today/, 'today')}` };
  if (V && S?.step === step && step.done === 'gone' && !S.ended) question();
}

/* ---------- the pages of a long paper ---------- */

const figures = () => [...V.stage.querySelectorAll('.rv-page')];

// Which page is asked about, counted from none.
const first = () => (S?.step?.data ? Math.max(0, Math.min(doubtPage(S.doubt()), figures().length) - 1) : 0);

// Which page is on show, on the paper, where there are several.
function pages() {
  const all = figures().length;
  V.pager.hidden = all < 2;
  V.unsure.hidden = true;
  V.at = Math.max(0, figures().findIndex((p) => 'big' in p.dataset));
  V.stage.append(V.over);
  // Once the pages have their places.
  if (all > 1) requestAnimationFrame(paged);
}

// The pictures of the pages an answer or a turn leads to are asked for before that, for the page not to come blank.
function warm() {
  const { step } = S;
  const doc = step.data?.doc;
  if (!(doc?.pages > 1)) return;
  const wide = pageWidth(V.stage.clientWidth * zoomOf(V.stage));
  setTimeout(() => {
    if (S?.step !== step || V.grown) return;
    const read = step.data.doubts.flatMap((q) => [q.guess, ...(q.people ?? []), ...(q.others ?? [])]).map((c) => c?.page);
    for (const n of new Set([...read, V.at + 2])) if (n && n <= doc.pages && n !== V.at + 1) new Image().src = pageSrc(doc.id, n, wide);
  }, 300);
}

// On the desk one page lies on top, whole; the others wait under it.
function lay1(at) {
  figures().forEach((p, i) => p.toggleAttribute('data-big', i === at));
  V.at = at;
}

// Turns the desk's paper to a page. It comes in from the side it lies at.
function flipTo(at) {
  const by = at - V.at;
  if (!by || !figures()[at]) return false;
  V.glide?.cancel();
  lay1(at);
  sheet().querySelector('.rv-pages').style.translate = '';
  if (!calm()) figures()[at].animate([{ transform: `translateX(${by > 0 ? 14 : -14}px)`, opacity: 0.35 }, { transform: 'none', opacity: 1 }], { duration: 180, easing: 'ease-out' });
  paged();
  return true;
}

function paged() {
  const el = V && sheet();
  if (!el || V.pager.hidden) return;
  const all = [...el.querySelectorAll('.rv-page')];
  // Not by where the pages are drawn, which is elsewhere while they move.
  const middle = el.scrollTop + el.clientHeight / 2;
  const seen = () => Math.max(0, all.findLastIndex((p) => p.offsetParent.offsetTop + p.offsetTop <= middle));
  // Until the person moves the pages it is the one asked about, though the next may fill more of the screen.
  const at = !V.grown ? V.at : V.scrolled || V.seeing !== undefined ? seen() : first();
  const [back, label, on] = V.pager.children;
  label.textContent = `Page ${at + 1} of ${all.length}`;
  keeping(() => {
    back.disabled = at === 0;
    on.disabled = at === all.length - 1;
  });
  V.at = at;
}

// From then on that is the page the person reads.
function turnPage(by) {
  if (V.seeing !== undefined) mark(V.stage, S.doubt().field, meantNow());
  unseen();
  V.home = null;
  V.scrolled = true;
  if (!V.grown) { flipTo(V.at + by); return; }
  // While the page glides, its place still says the one being left.
  V.bound = Math.max(0, Math.min((V.bound ?? V.at) + by, figures().length - 1));
  toPage(V.bound, true);
  // Nothing may scroll, at the foot of the paper.
  arrive(600);
}

// The page bound for counts until the scrolling has been still for a moment; not every browser says when it ends.
function arrive(still) {
  const mine = V;
  clearTimeout(mine.rest);
  mine.rest = setTimeout(() => { mine.bound = null; }, still);
}

function toPage(at, moving) {
  const el = sheet();
  const to = el?.querySelectorAll('.rv-page')[at];
  if (!to) return;
  // Not where the pages are drawn, which is elsewhere while a zoom is moving. A short last page stops below the top.
  const top = Math.min(to.offsetParent.offsetTop + to.offsetTop - 16, el.scrollHeight - el.clientHeight);
  const behavior = calm() || !moving ? 'auto' : 'smooth';
  // Stopped on their way there, Chromium takes the pages to be going still and drops the call, unless one for another
  // place comes between.
  if (behavior === 'smooth') el.scrollTo({ top: (el.scrollTop + top) / 2, behavior });
  el.scrollTo({ top, behavior });
}

// On the desk the card lies over the foot of the paper: the wheel slides the paper up from under it, and past either
// end scrolls the desk as before.
function slidePage(e) {
  const el = sheet()?.querySelector('.rv-pages');
  if (V.grown || !el || e.ctrlKey) return;
  const zoom = zoomOf(el);
  const now = parseFloat(el.style.translate.split(' ')[1]) || 0;
  const foot = (rect(el).bottom - rect(V.bar).top) / zoom + 14 - now;
  const to = Math.min(0, Math.max(-Math.max(0, foot), now - (e.deltaMode ? e.deltaY * 16 : e.deltaY)));
  if (Math.abs(to - now) < 0.5) return;
  e.preventDefault();
  V.glide?.cancel();
  V.scrolled = true;
  V.home = null;
  el.style.translate = `0 ${to}px`;
}

/* ---------- looking at where an answer was read ---------- */

const meantNow = () => {
  const value = likeliest(S.step.data.doc, S.doubt());
  return value == null ? undefined : String(value);
};

const answerAt = (e) => S && !S.ended && !S.loading && !S.saving && S.step?.data && !S.step.done && e.target?.closest?.('.rv-chips [data-value]') || null;

// The pointer has come to an answer, or to none.
function point(chip) {
  if (V.pointed === chip) return;
  V.pointed = chip;
  clearTimeout(V.wait);
  const mine = V;
  const then = () => {
    if (V !== mine || !S?.step?.data || S.ended || S.saving) return;
    if (chip) see(chip.dataset.value);
    // The keyboard may still be on one.
    else if (document.activeElement?.matches('.rv-chips [data-value]:focus-visible')) {
      focused(document.activeElement);
      // Also where both were on the same one.
      V.focused = true;
    } else unsee();
  };
  V.wait = setTimeout(then, chip ? (V.seeing === undefined ? REST : 0) : LINGER);
}

// The keyboard has come to an answer. A look that something else began does not end as the keyboard leaves.
function focused(chip) {
  if (V.seeing === chip.dataset.value) return;
  see(chip.dataset.value);
  V.focused = true;
}

// Turns to where a value was read and marks it there. Where only its page is known it says so, and where not even that
// is, the page stays as it was.
function see(value) {
  if (V.seeing === value || !S.step?.data) return;
  const q = S.doubt();
  V.seeing = value;
  V.focused = false;
  V.bound = null;
  mark(V.stage, q.field, value);
  for (const b of V.chips.querySelectorAll('.rv-see')) b.setAttribute('aria-pressed', String(b.dataset.see === value));
  const place = placeOfValue(q, value);
  const page = place && figures()[place.page - 1];
  V.unsure.hidden = !page || Boolean(place.box);
  if (!page) { goHome(); return; }
  if (!V.grown) {
    V.home ??= { at: V.at, translate: sheet().querySelector('.rv-pages').style.translate };
    clearOfCard(flipTo(place.page - 1) ? 'turned' : 'same');
    return;
  }
  const el = sheet();
  const m = place.box && page.querySelector('.rv-mark.cur');
  const [r, room, lid] = [rect(m || page), rect(el), rect(V.over)];
  // In sight already: nothing moves. Pages part way through a slide are not yet where they will be.
  const still = !el.querySelector('.rv-pages').getAnimations().length;
  if (still && (m && r.width && r.top > room.top + 24 && r.bottom < lid.top - 8 && r.left >= room.left && r.right <= room.right || !m && place.page - 1 === V.at)) return;
  V.home ??= { ...standing(el), at: V.at };
  V.zoomed = frame(el, q, { smooth: true, at: place.page });
  requestAnimationFrame(paged);
}

function seeAnew() {
  const { seeing, focused: byKeyboard } = V;
  V.seeing = undefined;
  see(seeing);
  V.focused = byKeyboard;
}

// Back to what the person was reading.
function unsee() {
  if (V.seeing === undefined || !S?.step?.data) return;
  unseen();
  mark(V.stage, S.step.done ? '' : S.doubt().field, meantNow());
  goHome();
}

function unseen() {
  V.seeing = undefined;
  V.unsure.hidden = true;
  for (const b of V.chips.querySelectorAll('.rv-see')) b.setAttribute('aria-pressed', 'false');
}

function goHome() {
  const { home } = V;
  V.home = null;
  if (!home || !sheet()) return;
  V.bound = null;
  if (V.grown) {
    restore(sheet(), home);
    V.at = home.at;
    V.zoomed = home.close;
    requestAnimationFrame(paged);
    return;
  }
  slideTo(home.translate, flipTo(home.at));
}

// Shows on the page which value is meant.
function show(value) {
  const { step } = S;
  // Nothing is marked for a question that is not about one paper.
  if (!step.data) return mark(V.stage, '');
  // The marks of two scans are their own, and stay.
  if (V.pair) return clearOfCard();
  const q = S.doubt();
  const meant = step.done ? step.picks[q.field] : value ?? likeliest(step.data.doc, q);
  mark(V.stage, step.done ? '' : q.field, meant == null ? undefined : String(meant));
  if (value === undefined) settle();
}

// Brings the place asked about into sight.
function settle() {
  if (V.pair) return clearOfCard();
  if (V.grown && !S.editing && !S.ended && S.step.data) V.zoomed = frame(sheet(), S.doubt());
  else if (!V.grown && !V.scrolled && !V.home && figures().length > 1 && V.at !== first()) flipTo(first());
  clearOfCard();
}

// The desk's paper slides to where it is to lie.
function slideTo(translate, atOnce) {
  const el = sheet().querySelector('.rv-pages');
  const was = el.style.translate || '0 0px';
  el.style.translate = translate;
  if (atOnce || was === (translate || '0 0px') || calm()) return;
  V.glide = el.animate([{ translate: was }, { translate: translate || '0 0px' }], { duration: 180, easing: spring() });
}

// On the desk the page slides up from under the card, as far as the places asked about need, or, where they do not all
// fit above it, the one that is meant. looking: at one answer, on the 'same' page or one just 'turned' to; else a page
// the person has moved stays where it is.
function clearOfCard(looking) {
  if (V.grown) return;
  const note = V.box.closest('.dk-main')?.querySelector('.dk-clash');
  if (note) fit(note);
  const pages = sheet()?.querySelector('.rv-pages');
  if (!pages) return;
  const places = (which = '.shown') => [...pages.querySelectorAll(`[data-big] .rv-mark${which}`)].map(rect).filter((r) => r.width);
  if (looking || !V.scrolled && !V.home) {
    V.glide?.cancel();
    const was = pages.style.translate;
    pages.style.translate = '';
    const zoom = zoomOf(pages);
    const over = (all) => Math.max(...all.map((r) => r.bottom)) + CLEAR * zoom - rect(V.bar).top;
    const above = (all) => Math.min(...all.map((r) => r.top)) - rect(V.stage).top;
    const all = places();
    const meant = places('.cur');
    const by = over(meant.length && over(all) > above(all) ? meant : all);
    // Under what says which page it is, the place meant comes out from below it.
    const lid = rect(V.pager);
    const hid = meant.filter((r) => r.left < lid.right && r.right > lid.left && r.top < lid.bottom && r.bottom > lid.top).map((r) => lid.bottom - r.top);
    const down = hid.length ? Math.max(...hid) / zoom + 8 : 0;
    // The words over the paper's top edge push it down by their height, rather than cover its first lines.
    const to = !V.unsure.hidden ? `0 ${UNDER}px` : all.length && by > 0 ? `0 ${-Math.round(by / zoom)}px` : down ? `0 ${Math.round(down)}px` : '';
    if (looking) {
      pages.style.translate = was;
      slideTo(to, looking === 'turned');
    } else pages.style.translate = to;
  }
  // An instruction's note lies over the paper, and moves to the other edge when the place asked about is under it.
  if (!note) return;
  note.classList.remove('left');
  const n = rect(note);
  note.classList.toggle('left', places().some((r) => r.left < n.right && r.right > n.left && r.top < n.bottom && r.bottom > n.top));
}

// The note ends above the card whatever its height: the reason is cut at a whole line. Rather than leave less than two
// lines of it, "For now" is left out first. What is cut or left out is still read by a screen reader.
function fit(note) {
  const reason = note.querySelector('p');
  const wins = note.querySelector('small:not(.rv-rest)');
  for (const el of [reason, wins]) el?.classList.remove('vh');
  reason.style.webkitLineClamp = '';
  if (V.bar.hidden) return;
  const limit = rect(V.bar).top - ABOVE * zoomOf(note);
  const fits = () => rect(note).bottom <= limit;
  if (fits()) return;
  const lines = Math.round(reason.offsetHeight / parseFloat(getComputedStyle(reason).lineHeight));
  for (const out of [false, true]) {
    wins?.classList.toggle('vh', out);
    for (let n = lines; n >= (out ? 1 : Math.min(2, lines)); n--) {
      reason.style.webkitLineClamp = n;
      if (fits()) return;
    }
  }
  reason.classList.add('vh');
}

// The same, for a note that has just been laid on the pile.
export const keepClear = () => { if (V) clearOfCard(); };

// What is left has changed: the count, the papers underneath and the small ones.
function progress() {
  if (!S?.steps) return;
  // Some of a group were settled elsewhere: the number in the question goes down with them.
  if (S.step?.group && !S.step.done && !S.saving && V.group && V.group !== S.step.docs.length) question();
  const n = S.left;
  const left = n ? `${n} left` : 'All done';
  if (V.left.textContent !== left) V.left.textContent = left;
  // Without a list nobody knows.
  // The last group is somebody else's: nothing is "done" while it waits.
  V.left.hidden = !S.step || Boolean(S.step.others);
  const next = S.ahead;
  const answer = V.chips.querySelector('button');
  const lain = answer && rect(answer);
  const foot = V.foot.hidden;
  // Put in by itself: the question drawn anew would take away a refusal that stands there.
  if (V.lock?.el.isConnected && V.lock.step === S.step) {
    const why = lockedWhy(S.step, S.lockedOthers);
    const line = V.q.querySelector('.rv-why');
    if (line.textContent !== why) line.textContent = why;
  }
  lay(next.map((s) => s.docs[0]), S.step && !alone(S.step) ? S.step.docs.slice(1) : []);
  keeping(() => {
    ways();
    // Gone at once, the foot would bring the answers under a finger on its way to it: it goes with the next question.
    if (foot && !V.grown) V.foot.hidden = footless();
    small(next);
  });
  // A foot that comes moves the answers from under the pointer.
  if (answer && ['top', 'left', 'width'].some((side) => rect(answer)[side] !== lain[side])) shifted();
}

// The bar has moved: until that is seen, every press is meant for what stood there before.
function shifted() {
  const mine = V;
  // Of two calls before a paint, only the later one says when.
  const call = mine.shift = {};
  mine.changed = Infinity;
  onceSeen(() => { if (mine.shift === call) mine.changed = performance.now(); });
}

// Whether there is something to go on to, and to go back to: a paper, or a question of this one's.
function ways() {
  if (!S?.steps) return;
  V.fwd.disabled = Boolean(S.step) && !S.step.done && !S.ahead.length;
  // One that is done is left by "Next".
  V.fwd.hidden = Boolean(S.step?.done && !S.ended);
  const to = S.behind;
  V.back.disabled = !to;
  // What it does is said before it is pressed.
  const filed = to && to.question === undefined && (to.takes || to.step.done === 'filed' && to.step.undo.length > 0);
  const name = to && (to.step.docs.length > 1 ? plural(to.step.docs.length, 'paper') : `“${to.step.data?.doc.title || to.step.docs[0].title || to.step.docs[0].file}”`);
  V.back.title = !to ? '' : to.question !== undefined ? 'Back to the question before' : filed ? `Take back the answer for ${name}` : `Back to ${name}`;
}

// Whether Back leads anywhere, for the desk to offer it where no pile lies.
export function canGoBack() {
  const can = Boolean(S?.ready && S.ended && S.behind);
  if (!can) {
    if (V) V.wayBack = null;
  } else if (!V.wayBack) {
    const way = V.wayBack = { at: Infinity };
    onceSeen(() => { way.at = performance.now(); });
  }
  return can;
}

// It comes where the pile lay, so it takes no press meant for what stood there.
export function goBack(e) {
  const seen = e.timeStamp - (V.wayBack?.at ?? Infinity);
  if (seen >= 350 && !(e.detail > 1 && seen < 1000)) S.back(e);
}

// The two papers under the top one: of the same question first.
function lay(next, same) {
  const docs = [...same, ...next].slice(0, ANGLES.length);
  const now = docs.map((d) => d.id).join();
  if (V.beneath === now) return;
  V.beneath = now;
  V.under.replaceChildren(...docs.map((d, i) => h('div', { 'data-doc': d.id, style: { rotate: `${ANGLES[i]}deg` } }, paperOf(d, { width: 460 }))).reverse());
}
const angleOf = (step) => parseFloat(V.under.querySelector(`[data-doc="${step.docs[0].id}"]`)?.style.rotate) || 0;

function small(next) {
  const all = S.steps.filter((s) => !s.others && (s.done !== 'gone' || s === S.step));
  let shown = all;
  if (all.length > PIPS) {
    const last = all.filter((s) => s.done && s !== S.step).sort((a, b) => b.turned - a.turned).slice(0, 1);
    const some = new Set([...last, S.step, ...next, ...all.toReversed()].filter((s) => all.includes(s)).slice(0, PIPS - 1));
    shown = all.filter((s) => some.has(s));
  }
  const rest = S.left - shown.filter((s) => !s.done).reduce((sum, s) => sum + s.docs.length, 0);
  const now = JSON.stringify([rest, shown.map((s) => [s.docs[0].id, s.docs.length, s.done, s === S.step])]);
  if (V.pips === now) return;
  V.pips = now;
  const inside = V.strip.contains(document.activeElement);
  V.strip.replaceChildren(...shown.map((s) => {
    const [doc] = s.docs;
    const done = s.done === 'filed' || s.done === 'again';
    const name = s.docs.length > 1 ? plural(s.docs.length, 'paper') : doc.title || doc.file;
    return h('button', { type: 'button', class: 'rv-pip', 'aria-label': name + (done ? ', done' : ''), 'aria-current': s === S.step && !S.ended && 'true', onclick: () => S.visit(s) },
      paperOf(doc), done && h('span', { class: 'tick' }, icon('check')));
  }), ...(rest > 0 ? [h('span', { class: 'rv-more' }, `+${rest}`)] : []));
  if (inside) V.strip.querySelector('[aria-current]')?.focus({ preventScroll: true });
}

// For somebody who may not answer: how many papers wait, and where they are.
function onlyLooked({ rows, total }, needKey) {
  const now = JSON.stringify([total, needKey, rows.slice(0, 3).map((d) => d.id)]);
  if (V.waits === now || !total) return;
  V.waits = now;
  const [top, ...next] = rows;
  const page = paperOf(top, { width: 460 });
  page.dataset.big = '';
  V.stage.replaceChildren(h('div', { class: 'rv-sheet' }, h('div', { class: 'rv-pages' }, page)));
  lay(next, []);
  V.bar.hidden = false;
  V.name.textContent = 'Waiting';
  V.left.hidden = true;
  V.bar.setAttribute('aria-label', 'Waiting');
  const [whom, why] = needKey ? ['an admin', 'An admin can add the AI key in Settings.'] : ['someone else', `Someone who may edit can settle ${total === 1 ? 'it' : 'them'}.`];
  clear(V.q).append(h('h2', { class: 'dk-q' }, `${plural(total, 'paper')} ${total === 1 ? 'waits' : 'wait'} for ${whom}`), h('p', { class: 'dk-why' }, why));
  clear(V.chips).append(inLibrary());
  layout();
}

/* ---------- what the sitting tells ---------- */

function busy(on) {
  if (on) unsay();
  drawTrying();
}

function loading() {
  loaded();
  S = sitting.now();
  if (V.bar.hidden && S.step) holding(S.step.docs[0]);
  V.fwd.setAttribute('aria-busy', 'true');
  V.slow = setTimeout(() => V.stage.append(waiting()), 400);
}

// Until the first question has been read, the card stands at its height with what the list said of the paper.
function holding(doc) {
  V.bar.hidden = false;
  V.name.textContent = doc.title || doc.file;
  put(V.q, h('h2', { class: 'dk-q' }, '\u00a0'), h('p', { class: 'dk-why rv-why' }, reasonText(doc.reason) || '\u00a0'));
  put(V.chips, h('span', { class: 'rv-hold' }));
  layout();
}

function loaded() {
  clearTimeout(V.slow);
  V.stage.querySelector(':scope > .wait')?.remove();
  V.fwd.removeAttribute('aria-busy');
}

const unsay = () => keeping(() => clear(V.wrong));

// An answer came to nothing: said under the answers, where it can be given again. False where that is out of reach.
function wrong(text, again) {
  unsay();
  const { on } = S;
  const button = text && again && h('button', { type: 'button', class: 'btn small', onclick: (e) => S.again(on, e) }, 'Try again');
  if (text) put(V.wrong, h('p', { role: 'alert' }, text), button);
  // From the page Enter would give the main answer, which need not be the one that was refused.
  if (document.activeElement === V.q || (button && onPage())) (button || V.field.querySelector('input'))?.focus({ preventScroll: true });
  if (!text) return true;
  return !outOfReach();
}

// "File it" was pressed on an empty box, or on one that holds half a date.
function needs(input) {
  const half = input.validity.badInput || Boolean(input.value);
  const none = V.chips.querySelector('[data-none]')?.textContent;
  const text = input.type === 'date' ? (half ? 'That is not a whole date yet.' : `Choose a date first${none ? `, or press ${none}` : ''}.`) : 'Type something first, or press Cancel.';
  unsay();
  put(V.wrong, h('p', { role: 'alert' }, text));
}

// Something lies over the pile, or its card waits for a paper to be looked up.
const outOfReach = () => Boolean(V.bar.closest('[inert], [hidden]'));

// Somebody's answer has filed the paper, which leaves for the folder in the message.
function filed(step, doc, picks) {
  settled(1);
  // An answer about two scans alone says what it did, and no folder.
  if (step.copy && !Object.keys(picks).length) return { undone: () => settled(-1) };
  const folderOf = folder(doc.collection);
  // The message comes with the next paper, right after this.
  if (S.step === step && !S.ended) flyTo(folderOf);
  return { text: filedAs(step.docs[0].title || step.docs[0].file, picks, doc), mark: folderOf, undone: () => settled(-1) };
}

// A picture of the paper on show leaves for to, once that is on screen.
function flyTo(to) {
  const page = V.stage.querySelector('[data-big]');
  if (!page || !to || calm() || !page.getClientRects().length) return;
  const at = rect(page);
  const copy = pictureOf(page, (c) => {
    c.classList.add('dk-fly');
    Object.assign(c.style, { left: `${at.left}px`, top: `${at.top}px`, width: `${at.width}px` });
    document.body.append(c);
  });
  requestAnimationFrame(() => { fly(copy, to); copy.remove(); });
}

// Asks before what is typed is lost, in the place of the answers. Where they are out of reach, in a dialog.
function ask(text) {
  const words = h('p', null, text);
  if (outOfReach()) return { ...askLeave(V.ctx, words), words };
  const { bar } = V;
  let done;
  const answer = new Promise((resolve) => { done = resolve; });
  const end = (go) => {
    el.remove();
    bar.classList.remove('asked');
    if (V) V.asked = null;
    if (!go && V) {
      moved();
      const input = V.field.querySelector('input');
      if (input) input.focus();
      else toQuestion();
    }
    done(go);
  };
  const keep = h('button', { type: 'button', class: 'btn primary', onclick: () => end(false) }, 'Keep editing');
  const el = h('div', { class: 'rv-leave', role: 'group', 'aria-label': 'Leave without filing?' }, h('b', null, 'Leave without filing?'), words,
    h('div', { class: 'dk-acts' }, keep, h('button', { type: 'button', class: 'btn', onclick: () => end(true) }, 'Leave')));
  V.asked = end;
  bar.classList.add('asked');
  V.answers.before(el);
  keep.focus();
  return { answer, leave: () => end(true), words };
}

// A reload, closing the tab or leaving an ended session goes past mayLeave.
function beforeUnload(e) {
  // Not once the page has been emptied for someone else.
  if (!V.ctx.me() || !V.box.isConnected || !(S?.unsaved() || S?.halfway())) return;
  e.preventDefault();
  e.returnValue = '';
}

/* ---------- going from paper to paper ---------- */

// The button: one answer back, asked again.
function back(e) {
  if (S.saving) return;
  if (S.back(e)) V.changed = performance.now();
}

// Pressed, forward turns to another paper, where what is typed waits; swiped or by the keys, first through the pages.
function forward(pressed) {
  // While a save is on its way the screen stays where it is.
  if (S.saving) return false;
  // One settled elsewhere has nothing left to stay for.
  return !pressed && S.unsent() && !S.step.told ? turn(1) : S.next();
}

// Swiped or by the arrow key. A paper that was filed is only shown: neither takes anything back.
function backward() {
  if (S.saving) return false;
  // The question of this paper answered before comes first.
  if (S.step?.at > 0 && !S.step.done && !S.unsent()) {
    change(S.step.at - 1);
    // Nothing turned, so a swiped page goes back where it was.
    return false;
  }
  return S.unsent() ? turn(-1) : S.previous();
}

// While the field holds something not sent, a turn goes through this document's pages, so the text stays.
function turn(by) {
  const el = sheet();
  if (!V.grown || !el) return false;
  const tops = [...el.querySelectorAll('.rv-page')].map((p) => p.offsetTop - 4);
  const to = by > 0 ? tops.find((t) => t > el.scrollTop + 1) : tops.findLast((t) => t < el.scrollTop - 1);
  if (to === undefined) return false;
  el.style.transform = '';
  V.scrolled = true;
  V.bound = null;
  el.scrollTo({ top: Math.max(0, to), behavior: calm() ? 'auto' : 'smooth' });
  return undefined;
}

// On a phone, where the column has no room for them.
function tell() {
  V.told.setAttribute('aria-expanded', String(V.told.getAttribute('aria-expanded') !== 'true'));
  layout();
}

/* ---------- keys and the window ---------- */

function onKey(e) {
  // On the desk only while the keyboard is in the pile. While a paper is looked up, what is still on show takes none.
  if (!S || V.search || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('.overlay, .menu') || !(V.grown || V.box.contains(e.target))) return;
  // What it holds is no answer, so no key of the pile's reaches it.
  if (e.key === 'Escape' && V.clearer.escape(e)) { e.preventDefault(); e.stopPropagation(); return; }
  if (e.target.closest?.('.rv-clearer')) return;
  const typing = e.target.matches?.('input');
  // The key and the search among collections are theirs to handle.
  if (e.target.closest?.('.rv-key, .rv-find')) return;
  const take = () => { e.preventDefault(); e.stopPropagation(); };
  // Space on a button presses it and scrolls nothing.
  if (V.grown && SCROLL_KEYS.includes(e.key) && !(e.key === ' ' && e.target.closest?.('button'))) {
    V.scrolled = true;
    V.bound = null;
  }
  // Held down, it would answer the next question too.
  if (e.key === 'Enter' && (e.repeat || e.timeStamp - V.since < 350)) take();
  else if (V.asked) {
    if (e.key === 'Escape') { take(); V.asked(false); }
  } else if (e.key === 'Escape') {
    // What is typed goes back to the desk with the pile; there the next one closes the field.
    if (!S.editing || (V.grown && !S.saving && S.unsent())) return;
    take();
    cancel();
  } else if (typing) {
    if (e.key === 'Enter') {
      take();
      if (e.target === V.lock?.input) sendPassword(e);
      else S.save(V.on, e);
    }
  } else if (S.ended || S.pos < 0) {
    // Nothing is on show.
  } else if (V.grown && V.pair?.pan(e.key)) {
    take();
  } else if (e.key === 'ArrowRight') { take(); readied(() => forward()); }
  else if (e.key === 'ArrowLeft') { take(); readied(() => backward()); }
  else if (!V.grown) {
    // The rest is the button's, or scrolls the desk.
  } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { take(); sheet()?.scrollBy({ top: e.key === 'ArrowDown' ? 120 : -120, behavior: calm() ? 'auto' : 'smooth' }); }
}

function onResize() {
  // A narrower window puts away buttons of a pair, and the keyboard goes on from the question where it was on one of
  // them. Chromium may have taken it off the hidden button by now, or not yet.
  const at = document.activeElement;
  if (V.pair && (onPage() || V.box.contains(at) && !at.getClientRects().length)) toQuestion();
  V.pair?.resize();
  if (!S || S.ended || S.pos < 0 || !sheet()) return;
  const turned = innerWidth !== V.width;
  if (turned) unsee();
  V.width = innerWidth;
  if (!V.grown) { clearOfCard(); return; }
  // A phone resizes as its toolbar or keyboard comes and goes, under a finger that is scrolling.
  if (!V.scrolled && !S.editing) settle();
  else if (turned) {
    const { place } = V;
    sheet().classList.remove('close');
    sheet().querySelector('.rv-pages')?.removeAttribute('style');
    V.zoomed = false;
    goTo(sheet(), place);
  }
}

// The on-screen keyboard covers the foot of the window, so the grown pile ends above it.
function onKeyboard() {
  const v = window.visualViewport;
  // A zoom shortens what is seen too, and pans it, neither of which is a keyboard.
  const panned = v.scale < 1.01 ? v.offsetTop : 0;
  V.box.style.setProperty('--rv-kb', Math.max(0, Math.round(innerHeight - v.height * v.scale - panned)) + 'px');
}
