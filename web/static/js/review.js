// Goes through the documents that need a look, one at a time.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { replace, waiting } from './router.js';
import { barParts, chips, endScreen, others } from './review/bar.js';
import { details } from './review/sheets.js';
import { beside, calm, doubtPage, fan, frame, gestures, goTo, mark, pagesOf, placeOf, swap } from './review/pages.js';
import { cameFrom } from './review/pile.js';
import { likeliest } from './review/answers.js';
import * as sitting from './review/sitting.js';
import { current, plural } from './review/step.js';
import { askLeave } from './settings/ui.js';

// This screen and its page; null once the person has left it.
let V = null;
// The sitting it shows.
let S = null;

const $ = (selector) => V.root.querySelector(selector);
const docsIn = (steps) => steps.reduce((n, s) => n + s.docs.length, 0);
const SCROLL_KEYS = ['ArrowUp', 'ArrowDown', 'PageUp', 'PageDown', 'Home', 'End', ' '];

export async function render(root, params, ctx) {
  if (!ctx.can('edit')) { location.replace('#/activity'); return; }
  const bg = document.querySelector('.bg');
  const mine = V = { root, ctx, bg, from: cameFrom(), on: null, slow: 0, zoomed: false, scrolled: false, width: innerWidth };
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
    if (S.loading || S.saving) { e.preventDefault(); e.stopPropagation(); }
  }, true);
  addEventListener('keydown', onKey, true);
  addEventListener('resize', onResize);
  addEventListener('beforeunload', beforeUnload);
  // Asked before a session that has ended is left.
  addEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.addEventListener('resize', onKeyboard);
  gestures($('.rv-stage'), {
    active: () => S && !S.ended && S.pos >= 0 && !S.saving,
    canBack: () => S.pos > 0 || S.unsent(),
    next: forward,
    back: backward,
    tap: (point) => { if (!S.step.key) V.zoomed = frame(sheet(), S.doubt(), barHeight(), { smooth: true, point: V.zoomed ? false : point }); },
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
  const started = sitting.open(ctx, { draw, question, progress, mark: show, field: () => V && $('#rv-input'), busy, loading, ask }, { wanted: Number(params.id), ends: true });
  S = sitting.now();
  await started;
}

export function destroy() {
  removeEventListener('keydown', onKey, true);
  removeEventListener('resize', onResize);
  removeEventListener('beforeunload', beforeUnload);
  removeEventListener('archive:unsaved', beforeUnload);
  window.visualViewport?.removeEventListener('resize', onKeyboard);
  clearTimeout(V?.slow);
  V?.bg?.classList.add('dim');
  document.body.style.removeProperty('--rv-bar');
  document.body.style.removeProperty('--rv-kb');
  S?.end();
  V = S = null;
}

export const canLeave = () => S?.leaving() ?? true;

// A reload, closing the tab or leaving an ended session goes past canLeave.
function beforeUnload(e) {
  // Not once the page has been emptied for someone else.
  if (!V.ctx.me() || !V.root.isConnected || !S.unsaved()) return;
  e.preventDefault();
  e.returnValue = '';
}

function ask(text) {
  const words = h('span', null, text);
  return { ...askLeave(V.ctx, words), words };
}

function busy(on) {
  if (on) $('.rv-bar').setAttribute('aria-busy', 'true');
  else $('.rv-bar').removeAttribute('aria-busy');
}

function loading() {
  loaded();
  $('.rv-bar .rv-skip')?.setAttribute('aria-busy', 'true');
  V.slow = setTimeout(() => $('.rv-stage').append(waiting()), 400);
}

function loaded() {
  clearTimeout(V.slow);
  $('.rv-stage > .wait')?.remove();
}

function unlisted(problem) {
  $('.rv-stage').replaceChildren(h('div', { class: 'rv-end' }, h('h2', { class: 'title-1' }, 'Review can’t be shown'), h('p', { class: 't2', role: 'alert' }, problem.message),
    h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn large', onclick: () => { clear($('.rv-stage')); S.reload(); } }, 'Try again'))));
}

function unread(step, problem) {
  const name = step.docs[0].title || step.docs[0].file;
  swap($('.rv-stage'), h('div', { class: 'rv-end' }, h('p', { role: 'alert' }, `“${name}” couldn’t be loaded. ${problem.message}`)));
  const bar = $('.rv-bar');
  bar.hidden = false;
  $('.rv-info').hidden = true;
  clear(bar).append(h('div', { class: 'rv-acts' },
    h('button', { type: 'button', class: 'btn ghost rv-skip', onclick: forward }, 'Skip'),
    h('button', { type: 'button', class: 'btn primary', 'data-main': true, onclick: () => S.reload() }, 'Try again')));
  measure();
  progress();
}

function forward() {
  // While a save is on its way the screen stays where it is.
  if (S.saving) return false;
  return S.unsent() ? turn(1) : S.next();
}

function backward() {
  if (S.saving) return false;
  return S.unsent() ? turn(-1) : S.previous();
}

// While the field holds something not sent, a turn goes through this document's pages, so the text stays.
function turn(by) {
  const el = sheet();
  const tops = [...el.querySelectorAll('.rv-page')].map((p) => p.offsetTop - 4);
  const to = by > 0 ? tops.find((t) => t > el.scrollTop + 1) : tops.findLast((t) => t < el.scrollTop - 1);
  if (to === undefined) return false;
  el.style.transform = '';
  V.scrolled = true;
  el.scrollTo({ top: Math.max(0, to), behavior: calm() ? 'auto' : 'smooth' });
}

function leave() {
  if (V.from) history.back();
  else V.ctx.navigate('#/activity');
}

function info() {
  const { step } = S;
  if (!step?.data) return;
  S.note?.close();
  details(V.ctx, step.data.doc, step.done ? '' : S.doubt().field);
}

/* ---------- the lists ---------- */

async function offer(typed) {
  const names = await S.suggest(typed);
  if (!names) return;
  const q = S.doubt();
  const { on } = S;
  const pick = (v, e) => S.answer(on, v, false, e);
  $('.rv-chips').replaceChildren(...(q.field === 'type' ? chips(names, pick, current(S.step.data.doc, q.field))
    : typed ? chips(names.slice(0, 3), pick) : others(q, pick)));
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
  const n = S.left;
  const here = S.ended ? null : S.step;
  const box = $('.rv-prog');
  // The end says how many still wait.
  box.hidden = S.ended;
  const total = docsIn(S.steps);
  // Too many for a mark each to be seen: one bar fills instead.
  const one = total > 40;
  if (!box.firstChild) {
    box.append(h('span', { class: ['rv-segs', one && 'one'], 'aria-hidden': 'true' },
      one ? h('i', { class: 'done' }) : S.steps.flatMap((s) => s.docs.map(() => h('i')))),
    h('span', { class: 'rv-left', 'aria-live': 'polite' }));
  }
  const segments = [...box.querySelectorAll('i')];
  if (one) segments[0].style.setProperty('width', `${(100 * (total - n)) / total}%`);
  else S.steps.flatMap((s) => s.docs.map(() => s)).forEach((s, i) => { segments[i].className = s.done ? 'done' : s === here ? 'here' : ''; });
  $('.rv-left').textContent = n ? `${n} left` : 'All done';
}

function draw(how) {
  const { step } = S;
  loaded();
  if (S.problem) return step ? unread(step, S.problem) : unlisted(S.problem);
  if (S.ended) return finish(how);
  const address = '#/review/' + step.docs[0].id;
  if (!step.key && location.hash !== address) replace(address);
  V.bg?.classList.add('dim');
  $('.rv-bar').hidden = false;
  $('.rv-info').hidden = step.key || !step.data;
  const content = step.key ? fan(step.docs) : step.data && pagesOf(step.data.doc, step.data.doubts);
  swap($('.rv-stage'), content, how);
  question();
  show();
  // The doubt is found once its page has a size; pages that load after that one move nothing.
  sheet().querySelectorAll('img:not(.page-soft)').forEach((img) => img.addEventListener('load', () => {
    if (!V || S.step !== step || !img.isConnected || V.scrolled) return;
    const target = img.closest('.rv-sheet').querySelector(`[data-page="${doubtPage(S.doubt())}"]`);
    if (!target || target === img.closest('.rv-page') || target.classList.contains('loading')) settle();
  }, { once: true }));
  progress();
}

function settle() {
  if (S.editing || S.ended || S.step.key || !S.step.data) return;
  V.zoomed = frame(sheet(), S.doubt(), barHeight());
}

// Shows on the page which value is meant.
function show(value) {
  const { step } = S;
  if (step.key || !step.data) return;
  const q = S.doubt();
  const meant = step.done ? step.picks[q.field] : value ?? likeliest(step.data.doc, q);
  mark(sheet(), step.done ? '' : q.field, meant == null ? undefined : String(meant));
  if (value === undefined) settle();
}

function peek(e, on) {
  const chip = S && !S.ended && !S.editing && !S.loading && !S.saving && e.target.closest?.('.rv-chips [data-value]');
  if (!chip) return;
  if (on) show(chip.dataset.value);
  else mark(sheet(), S.doubt().field, String(likeliest(S.step.data.doc, S.doubt())));
}

function question() {
  const { step, on } = S;
  const bar = $('.rv-bar');
  // Another question: from here on the page may move to its place again.
  if (V.on !== on) V.scrolled = false;
  V.on = on;
  const parts = barParts({
    step, data: step.data, edit: S.editing, previous: S.pos > 0, me: V.ctx.me(),
    on: {
      back: backward,
      skip: forward,
      undo: () => S.undo(step),
      pick: (value, e) => S.answer(on, value, false, e),
      asIs: (e) => S.asIs(on, e),
      retry: (e) => S.retry(on, e),
      key: (e) => S.key(on, e),
      open: () => V.ctx.navigate('#/doc/' + step.docs[0].id),
      // A second press meant for the question before would open this one to type in.
      edit: (e, replacing) => {
        if (!S.edit(on, replacing, e)) return;
        const q = S.doubt();
        if (q.field === 'type') offer('');
        V.zoomed = frame(sheet(), q, barHeight());
      },
      cancel: () => S.cancel(on),
      save: (e) => S.save(on, e),
      suggest: (e) => offer(e.target.value.trim()),
    },
  });
  bar.classList.toggle('editing', S.editing);
  const q = h('div', { class: 'rv-q rv-swap', tabindex: '-1', 'aria-live': 'polite' },
    parts.name, h('p', { class: 'rv-why' }, parts.why), parts.value && h('div', { class: 'rv-val' }, parts.value));
  clear(bar).append(q, h('div', { class: 'rv-chips rv-swap' }, parts.chips), h('div', { class: 'rv-acts' }, parts.actions.filter(Boolean)));
  measure();
  const input = $('#rv-input');
  if (!input) { q.focus({ preventScroll: true }); return; }
  input.addEventListener('input', () => { input.dataset.changed = ''; });
  const kept = S.kept();
  if (kept !== undefined) input.value = kept;
  input.focus();
  if (input.type === 'text') input.select();
  // With a mouse the calendar would open over the question; the field takes typing and has its own icon.
  else if (matchMedia('(pointer: coarse)').matches) try { input.showPicker(); } catch { /* some browsers only open it from a tap on the field */ }
}

function finish(how) {
  const rest = S.left;
  const filed = docsIn(S.steps.filter((s) => s.done === 'filed'));
  const going = docsIn(S.steps.filter((s) => s.done === 'again'));
  const did = [filed && `${plural(filed, 'document')} filed`, going && `${going} on the way`].filter(Boolean).join(', ');
  const where = V.from.startsWith('#/library') ? 'Library' : V.from.startsWith('#/doc') ? 'the document' : 'Activity';
  if (!rest) V.bg?.classList.remove('dim');
  $('.rv-bar').hidden = true;
  $('.rv-info').hidden = true;
  document.body.style.setProperty('--rv-bar', '0px');
  const end = endScreen({ rest, did, where, again: () => S.again(), leave });
  swap($('.rv-stage'), end, how);
  const heading = end.querySelector('h2');
  heading.focus({ preventScroll: true });
  progress();
}

/* ---------- keys and the window ---------- */

function onKey(e) {
  if (!V || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('.overlay, .menu')) return;
  const typing = e.target.matches?.('input');
  const take = () => { e.preventDefault(); e.stopPropagation(); };
  if (SCROLL_KEYS.includes(e.key)) V.scrolled = true;
  if (e.key === 'Escape') {
    take();
    if (!S.editing) leave();
    else S.cancel(V.on);
  } else if (typing) {
    if (e.key === 'Enter' && !e.repeat) { take(); S.save(V.on, e); }
  } else if (S.ended) {
    if (e.key === 'Enter' && !e.target.closest('button,a')) { take(); leave(); }
    else if (e.key === 'ArrowLeft') backward();
  } else if (S.pos < 0) {
    // Nothing is on show yet.
  } else if (e.key === 'ArrowRight') { take(); forward(); }
  else if (e.key === 'ArrowLeft') { take(); backward(); }
  else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { take(); sheet()?.scrollBy({ top: e.key === 'ArrowDown' ? 120 : -120, behavior: calm() ? 'auto' : 'smooth' }); }
  else if (e.key === 'Enter' && !e.repeat && !e.target.closest?.('button,a')) { take(); $('.rv-bar [data-main]')?.click(); }
}

function onResize() {
  if (!V || S.ended || S.pos < 0) return;
  const turned = innerWidth !== V.width;
  V.width = innerWidth;
  measure();
  // A phone resizes as its toolbar or keyboard comes and goes, under a finger that is scrolling.
  if (!V.scrolled && !$('#rv-input')) settle();
  else if (turned) {
    const place = V.place;
    sheet().querySelector('.rv-pages')?.removeAttribute('style');
    V.zoomed = false;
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
