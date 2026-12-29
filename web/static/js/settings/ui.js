// What Settings’ modules share, and some other screens use too: small helpers, dialogs and what a panel must undo.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { busy, CHANGED } from '../api.js';
import { toast } from '../toast.js';
import { waiting } from '../router.js';

/* ---------- small helpers ---------- */

const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' });
const DAY_YEAR = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
const CLOCK = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });

function parse(iso) {
  const d = iso ? new Date(iso) : null;
  return d && !Number.isNaN(d.getTime()) ? d : null;
}
export const date = (iso) => { const d = parse(iso); return d ? DAY_YEAR.format(d) : ''; };
export const dateTime = (iso) => { const d = parse(iso); return d ? `${DAY_YEAR.format(d)}, ${CLOCK.format(d)}` : ''; };
export function when(iso) {
  const d = parse(iso);
  if (!d) return '';
  const now = new Date();
  if (d.toDateString() === now.toDateString()) return `Today ${CLOCK.format(d)}`;
  return `${(d.getFullYear() === now.getFullYear() ? DAY : DAY_YEAR).format(d)}, ${CLOCK.format(d)}`;
}
export const midSentence = (iso) => when(iso).replace('Today', 'today');
export const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

// Says a change that only shows. The region is made at the first call, not on import, which has to work without
// a page; call it with nothing early, or a screen reader may miss the first words.
let spoken;
const region = () => (spoken ||= document.body.appendChild(h('div', { class: 'vh', role: 'status' })));
export const say = (text) => region().replaceChildren(h('span', null, text));

// A labelled tick box; get() says whether it is ticked.
export function checkbox(label, sub, on, onchange) {
  const box = h('button', { type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(on) }, icon('check', 's'));
  box.addEventListener('click', () => {
    box.setAttribute('aria-checked', String(box.getAttribute('aria-checked') !== 'true'));
    // A dialog counts a tick as something typed.
    box.dispatchEvent(new Event('input', { bubbles: true }));
    if (onchange) onchange();
  });
  return { el: h('label', { class: 'checkline' }, box, h('span', null, label, sub && h('small', null, sub))), get: () => box.getAttribute('aria-checked') === 'true' };
}

// A server's reason starts in lower case, and is shown as a sentence. One that starts with an address, a name in quotes
// or a code keeps it as it is.
export const sentence = (text) => text.replace(/^[a-z](?=[a-z’']*(?:[,.:;!?]?\s|[,.:;!?]?$))/, (c) => c.toUpperCase());
export const notice = (text) => h('p', { class: 'alert', role: 'alert' }, sentence(text));

export function failed(e, retry) {
  return h('div', { class: 'empty' }, icon('warning', 'xl'), h('h2', null, 'This page didn’t load'), h('p', null, e.message || 'Something went wrong.'),
    retry && h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: () => { holdHere(); retry(); } }, 'Try again')));
}

// What a tab or a filter leaves is not what it now names: out of reach at once, and gone from sight if the
// next is slow. The function returned brings it back, for a page that fills what it has instead of drawing anew.
export function leaveRows(page) {
  const old = [...page.querySelectorAll(':scope > :not(.kinds, .wait)')];
  const mark = (on) => old.forEach((el) => { el.inert = on; el.classList.toggle('outgoing', on); });
  mark(true);
  if (!page.querySelector(':scope > .wait')) page.append(waiting());
  return () => { mark(false); page.querySelector(':scope > .wait')?.remove(); };
}

/* ---------- the keyboard's place ---------- */

const CONTROLS = 'button,input,select,textarea,a[href],summary,[tabindex="0"]';
// One that is not shown, such as one in a closed fold, cannot take the focus.
const controls = (el) => [...el.querySelectorAll(CONTROLS)].filter((x) => !x.matches(':disabled') && x.checkVisibility({ visibilityProperty: true }));
const nameOf = (el) => el.getAttribute('aria-label') || el.textContent;
const ROWS = 'tr,.rule';
// What tells a row from the others after it has been drawn anew.
const rowOf = (row) => row && (row.dataset.row || row.querySelector('.head,.body,input')?.value || row.querySelector('.head,.body,td')?.textContent);

function placeOf(el) {
  const page = el?.closest?.('.spage');
  if (!page) return null;
  return { el, name: nameOf(el), row: rowOf(el.closest(ROWS)), at: controls(page).indexOf(el) };
}

// The same control, else the same row's, else the nearest one of that name, else whatever stands there now.
function find({ el, name, row, at }) {
  if (el.isConnected && !el.matches(':disabled')) return el;
  const page = document.querySelector('.spage');
  if (!page) return null;
  const all = controls(page);
  const near = (list) => list.sort((a, b) => Math.abs(all.indexOf(a) - at) - Math.abs(all.indexOf(b) - at))[0];
  const same = row && [...page.querySelectorAll(ROWS)].find((r) => rowOf(r) === row);
  if (same) {
    const mine = controls(same);
    if (mine.length) return mine.find((x) => nameOf(x) === name) || mine.find((x) => !x.matches('.check')) || mine[0];
  }
  return near(all.filter((x) => nameOf(x) === name)) || all[Math.min(at, all.length - 1)];
}

let letGo = () => {};

// Holds the keyboard at `place` while the page is drawn anew under it, until the person moves on.
function hold(place) {
  letGo();
  if (!place) return;
  const root = document.getElementById('page');
  const put = () => {
    const at = document.activeElement;
    // An inert control still has the focus until the browser next draws, with no change of the page to say when.
    if (!at || at === document.body || at === root || at.closest('[inert]')) find(place)?.focus();
  };
  const watch = new MutationObserver(put);
  const moved = ['pointerdown', 'keydown', 'hashchange'];
  letGo = () => {
    watch.disconnect();
    moved.forEach((type) => removeEventListener(type, letGo, true));
  };
  watch.observe(root, { childList: true, subtree: true });
  moved.forEach((type) => addEventListener(type, letGo, true));
  put();
}

// Call before redrawing what holds the focused control.
export const holdHere = () => hold(placeOf(document.activeElement));

/* ---------- dialogs ---------- */

// build(close) returns {body, foot}; the dialog is a sheet over the page.
// at, foot: where it stands in a panel of Settings (panel.js), which asks inside itself.
export function dialog(ctx, { title, desc, wide, onClose, at, foot }, build) {
  let handle;
  const place = placeOf(document.activeElement);
  // A button that dismisses passes its click; code that closes on an answer passes nothing.
  const close = (click) => {
    if (!click && !handle.panel.closest('.leaving')) handle.panel.dataset.answered = '';
    handle.close();
  };
  const { body, foot: acts } = build(close);
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, title), h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close'))),
    desc ? h('p', { class: 'desc' }, desc) : '',
    h('div', { class: 'panel-body' }, body),
    acts ? h('div', { class: 'panel-foot' }, acts) : '');
  handle = ctx.sheet(content, { label: title, wide, at, foot, onClose: () => { onClose?.(); queueMicrotask(() => hold(place)); } });
  return handle;
}

// What is said of a save given up on unanswered, which the server may yet have made.
const DOUBT = 'No answer came back, so it may or may not have been saved.';
const CHANGED_AFTER_DOUBT = 'Not saved: this has changed since you opened it, perhaps by your own save that got no answer. What you typed stays here until you reload.';

// A save button that runs fn, shows its error in the dialog and closes on success. fn resolves with true when it
// has said so itself. Where fn makes something new, under a name that has to be free, creates returns that name.
export function submitter(label, fn, { danger, creates, reload = () => location.reload() } = {}) {
  const note = h('div', { class: 'dlg-note' });
  const btn = h('button', { type: 'button', class: ['btn', danger ? 'danger' : 'primary'] }, label);
  // A press got no answer, so the server may hold it.
  let doubt = false;
  // The names sent that way, folded as the server compares them.
  const lost = new Set();
  btn.addEventListener('click', () => busy(btn, async () => {
    note.replaceChildren();
    const panel = btn.closest('.asked, .panel');
    // Dismissed while the request was on its way: how it ended is still to be told.
    const dismissed = () => panel.closest('.leaving') && !('answered' in panel.dataset);
    const name = creates?.().toLowerCase();
    const tell = (kind, lead, why) => toast(`${lead}: ${panel.getAttribute('aria-label').replace(/\?$/, '')}. ${why ? sentence(why) : ''}`.trim(), { kind, ...(why && { sticky: true, dismiss: () => {} }) });
    try {
      const said = await fn();
      if (!said && dismissed()) tell('ok', 'Done');
    } catch (e) {
      doubt ||= !!e.unanswered;
      if (e.unanswered) lost.add(name);
      // advice says what to do about the doubt, where there is something.
      const own = creates && lost.has(name) && e.status === 409 && !e.stale && `${e.message}, perhaps made by your own press that got no answer. Close this and look at the list to see.`;
      const why = (e.stale && (doubt ? CHANGED_AFTER_DOUBT : CHANGED)) || (e.unanswered && [DOUBT, e.advice].filter(Boolean).join(' ')) || own || e.message;
      if (dismissed()) { tell('bad', e.unanswered ? 'No answer' : 'Not done', why); return; }
      note.append(notice(why));
      if (e.stale) note.append(h('button', { type: 'button', class: 'btn small', onclick: reload }, 'Reload'));
      // Centred, so that buttons pinned to the foot of a sheet do not cover it.
      note.scrollIntoView({ block: 'center' });
    }
  }));
  return { note, btn };
}

export function confirmDialog(ctx, { title, desc, label, danger = true, extra, keep = 'Cancel', at }, fn) {
  dialog(ctx, { title, desc, at }, (close) => {
    const { note, btn } = submitter(label, async () => { const said = await fn(btn); close(); return said; }, { danger });
    return { body: [extra, note], foot: [h('button', { type: 'button', class: 'btn', onclick: close }, keep), btn] };
  });
}

/* ---------- leaving ---------- */

let cleanup = [];

export function destroy() {
  const fns = cleanup;
  cleanup = [];
  fns.forEach((fn) => fn());
}

export const addCleanup = (fn) => cleanup.push(fn);

// Whoever signs out, or takes this page over, takes nothing unsaved with them.
addEventListener('archive:signout', destroy);

// Asks before what is not saved is left behind. answer resolves to whether to go; leave() answers yes.
export function askLeave(ctx, desc, onClose, { at, foot } = {}) {
  let go = false;
  let leave;
  let stay;
  const answer = new Promise((resolve) => {
    dialog(ctx, { title: 'Leave without saving?', desc, at, foot, onClose: () => { onClose?.(); resolve(go); } }, (close) => {
      leave = () => { go = true; close(); };
      stay = close;
      return {
        body: [],
        foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Keep editing'),
          h('button', { type: 'button', class: 'btn danger', onclick: leave }, 'Leave')],
      };
    });
  });
  return { answer, leave, stay };
}

export const PERM_LABELS = {
  view: 'View', download: 'Download', upload: 'Upload', edit: 'Edit details', trash: 'Move to Trash',
  restore: 'Put back from Trash', empty_trash: 'Empty the Trash', manage_settings: 'Change settings', manage_users: 'Manage people',
};

