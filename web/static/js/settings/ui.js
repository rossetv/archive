// What the settings pages share: small helpers, dialogs, the unsaved-changes bar and what a page must undo.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { busy, CHANGED } from '../api.js';
import { leave as animateOut } from '../sheet.js';
import { toast } from '../toast.js';
import { waiting } from '../router.js';
import { keepPlace } from './saved.js';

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

// Says a change that only shows. The region is put in place as a page is headed, before there is anything
// to say, or a screen reader may miss the first words; not on import, which has to work without a page.
let spoken;
const region = () => (spoken ||= document.body.appendChild(h('div', { class: 'vh', role: 'status' })));
export const say = (text) => region().replaceChildren(h('span', null, text));

export const srow = (label, control, hint, cls) => h('div', { class: ['srow', cls] },
  h('div', { class: 'head' }, h('span', null, label)),
  h('div', { class: 'control' }, control),
  hint && h('p', { class: 'hint' }, hint));

export const sgroup = (title, sub, inner, extra) => h('section', { class: 'sgroup' },
  h('div', { class: 'sgroup-h' }, h('div', null, h('div', { class: 'ttl' }, title), sub && h('div', { class: 'subt' }, sub)), extra),
  h('div', { class: 'card' }, inner));

export const head = (title, sub, action) => {
  region();
  return h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'title-1' }, title), sub && h('p', { class: 'sub' }, sub)), action);
};

export const status = (kind, text) => h('span', { class: ['status', kind === 'bad' && 'err'] }, h('span', { class: ['dot', kind] }), h('span', null, text));

export const input = (attrs) => h('input', { class: 'field compact', ...attrs });

export function select(options, value, attrs) {
  const el = h('select', { class: 'field compact auto', ...attrs },
    options.map(([v, label]) => h('option', { value: v, selected: String(v) === String(value) }, label)));
  el.value = String(value);
  return el;
}

export function toggle(on, label, onchange) {
  const b = h('button', { type: 'button', class: 'toggle', role: 'switch', 'aria-checked': String(on), 'aria-label': label });
  b.addEventListener('click', () => {
    const next = b.getAttribute('aria-checked') !== 'true';
    b.setAttribute('aria-checked', String(next));
    onchange(next);
  });
  return b;
}

export function seg(options, value, label, onpick) {
  const g = h('div', { class: 'seg', role: 'group', 'aria-label': label });
  const paint = (v) => [...g.children].forEach((b, i) => b.setAttribute('aria-pressed', String(options[i][0] === v)));
  options.forEach(([v, text]) => g.append(h('button', { type: 'button', onclick: () => { paint(v); onpick(v); } }, text)));
  paint(value);
  return g;
}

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

export function copyline(ctx, text, what) {
  const said = h('span', { class: 'vh', role: 'status' });
  const btn = h('button', { type: 'button', class: 'btn small', 'aria-label': what && `Copy ${what}` });
  const show = (done) => {
    btn.classList.toggle('copied', done);
    btn.replaceChildren(icon(done ? 'check' : 'copy', 's'), done ? 'Copied' : 'Copy');
    said.textContent = done ? 'Copied' : '';
  };
  let back;
  btn.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
      return;
    }
    clearTimeout(back);
    show(true);
    back = setTimeout(show, 1800, false);
  });
  show(false);
  return h('div', { class: 'copyline' }, h('code', null, text), btn, said);
}

// What a tab or a filter leaves is not what it now names: out of reach at once, and gone from sight if the
// next is slow. The function returned brings it back, for a page that fills what it has instead of drawing anew.
export function leaveRows(page) {
  const old = [...page.querySelectorAll(':scope > :not(.page-head, .tabs, .kinds, .wait)')];
  const mark = (on) => old.forEach((el) => { el.inert = on; el.classList.toggle('outgoing', on); });
  mark(true);
  if (!page.querySelector(':scope > .wait')) page.append(waiting());
  return () => { mark(false); page.querySelector(':scope > .wait')?.remove(); };
}

/* ---------- the keyboard's place ---------- */

const CONTROLS = 'button,input,select,textarea,a[href],summary,[tabindex="0"]';
// One that is not shown, such as a phone's closed rule's arrows, cannot take the focus.
const controls = (el) => [...el.querySelectorAll(CONTROLS)].filter((x) => !x.matches(':disabled') && x.getClientRects().length);
const nameOf = (el) => el.getAttribute('aria-label') || el.textContent;
const ROWS = 'tr,.rule,.srow';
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

export function showLink(ctx, title, desc, link, { at } = {}) {
  dialog(ctx, { title, desc, at }, (close) => ({
    body: [copyline(ctx, link.url), link.expires_at && h('p', { class: 'hint' }, `Works once. Expires ${midSentence(link.expires_at)}.`)],
    foot: [h('button', { type: 'button', class: 'btn primary', onclick: close }, 'Done')],
  }));
}

/* ---------- unsaved changes ---------- */

const REFUSED = 'Someone else changed this while you were here. Reloading shows theirs and drops yours.';
// The change may be the person's own, from the save that was given up on.
const REFUSED_AFTER_DOUBT = 'This has changed since you opened it, perhaps by your own save that got no answer. Reloading shows what Archive holds and drops what is typed here.';
const LEFT_IN_DOUBT = 'What you changed on this page may not have been saved.';

let cleanup = [];

export function destroy() {
  const fns = cleanup;
  cleanup = [];
  fns.forEach((fn) => fn());
}

export const addCleanup = (fn) => cleanup.push(fn);

// Whoever signs out, or takes this page over, takes nothing unsaved with them.
addEventListener('archive:signout', destroy);

// The visit to the page with a save bar up. Its save and the question about leaving it are its own, so that
// a save that lands late says and answers nothing on another page.
let unsaved = null;
// The addresses with a save on its way.
const onTheWay = new Set();
const warn = (e) => { if (unsaved?.dirty()) e.preventDefault(); };
// Asked before a session that has ended is left.
addEventListener('archive:unsaved', warn);

// Asked by the router before another page replaces this one.
export function canLeave() {
  const visit = unsaved;
  if (!visit?.dirty()) return true;
  const desc = visit.sending ? 'Your changes are still being saved. If that fails, they are lost.' : (visit.doubt && LEFT_IN_DOUBT) || 'What you changed on this page is not saved.';
  visit.words = h('span', null, desc);
  const question = askLeave(visit.ctx, visit.words, () => { visit.question = visit.leave = visit.words = null; });
  visit.leave = question.leave;
  visit.question = question.answer;
  return visit.question;
}

// Asks before what is not saved is left behind. answer resolves to whether to go; leave() answers yes.
export function askLeave(ctx, desc, onClose, { at, foot } = {}) {
  let go = false;
  let leave;
  const answer = new Promise((resolve) => {
    dialog(ctx, { title: 'Leave without saving?', desc, at, foot, onClose: () => { onClose?.(); resolve(go); } }, (close) => {
      leave = () => { go = true; close(); };
      return {
        body: [],
        foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Keep editing'),
          h('button', { type: 'button', class: 'btn danger', onclick: leave }, 'Leave')],
      };
    });
  });
  return { answer, leave };
}

// A floating bar that appears when something changes. onSave resolves when saved, or with false when the
// person changed their mind, or with 'told' where it says itself that it saved; the page is then drawn afresh. It is handed asking(question), to wait through
// for an answer from the person, during which nothing is being saved. state() is what a save would send, by which a
// change that has been put back is told from one that would be lost. Where what onDiscard draws is what the
// page was opened with, onReload reads theirs after a refusal.
export function savebar(ctx, onSave, onDiscard, state, onReload = onDiscard) {
  let bar = null;
  let gone = false;
  const now = () => JSON.stringify(state());
  const before = now();
  // Where the last change was made: the keyboard goes back there once the bar has gone.
  let changed = null;
  // A save that failed may have stored part of what was changed, so putting it back is then a change too.
  let tried = false;
  // Takes back what the bar says of a save that failed.
  let unsay = () => {};
  // doubt: a save got no answer, so the server may hold it.
  const visit = { ctx, dirty: () => now() !== before, sending: false, doubt: false, question: null, leave: null, words: null };
  // The bar floats over the page, so a field it would cover is scrolled above it, by the bar's place at rest.
  const clear = (el) => {
    if (!bar) return;
    const under = el.getBoundingClientRect().bottom + 8 - bar.offsetTop;
    if (under > 0) scrollBy({ top: under, behavior: 'instant' });
  };
  const uncover = () => {
    const at = document.activeElement;
    if (at?.matches('.spage :is(input, textarea, select)')) clear(at);
  };
  const watch = (method) => {
    document[method]('focusin', uncover);
    document[method]('input', uncover);
    window[method]('resize', uncover);
  };
  const remove = () => {
    if (!bar) return;
    animateOut(bar);
    bar = null;
    unsaved = null;
    removeEventListener('beforeunload', warn);
    watch('removeEventListener');
  };
  cleanup.push(() => { gone = true; remove(); });
  // Come back to while its save runs, the page may show what was there before: it takes nothing until the save ends.
  if (onTheWay.has(location.hash)) {
    const stale = document.querySelector('.spage');
    stale.inert = true;
    stale.before(h('p', { class: 'hint', role: 'status' }, 'Your earlier changes are still being saved.'));
  }
  return {
    // For a button, asked for after its press: done on focus, it would slide out from under the pointer.
    clear,
    mark() {
      changed = placeOf(document.activeElement) || changed;
      if (bar) {
        if (!tried && !visit.dirty()) remove();
        else unsay();
        return;
      }
      const save = h('button', { type: 'button', class: 'btn primary small' }, 'Save');
      const discard = h('button', { type: 'button', class: 'btn ghost small', onclick: () => { remove(); onDiscard(); } }, 'Discard');
      const said = h('span', { class: 'vh', role: 'status' });
      const msg = h('span', { class: 'msg' }, 'Unsaved changes');
      const theirs = h('button', { type: 'button', class: 'btn danger small', hidden: true }, 'Reload');
      const later = h('button', { type: 'button', class: 'btn ghost small', hidden: true }, 'Not yet');
      const tell = (text) => {
        msg.textContent = text || 'Unsaved changes';
        bar.classList.toggle('told', Boolean(text));
        if (text) say(text);
        uncover();
      };
      // A save refused as out of date is told of in the bar, until the person chooses what to do.
      const refused = (on) => {
        theirs.hidden = later.hidden = !on;
        save.hidden = discard.hidden = on;
        tell(on && (visit.doubt ? REFUSED_AFTER_DOUBT : REFUSED));
      };
      unsay = () => { if (theirs.hidden) tell(); };
      theirs.addEventListener('click', (e) => {
        const back = e.detail === 0 && changed && placeOf(changed.el);
        remove();
        onReload();
        hold(back);
      });
      later.addEventListener('click', () => { refused(false); save.focus(); });
      save.addEventListener('click', (e) => busy(save, async () => {
        // Only a press by key: focusing a field after a tap would raise a phone's keyboard.
        const back = e.detail === 0 && changed && (changed.el.isConnected ? placeOf(changed.el) : changed);
        const page = document.querySelector('.spage');
        const at = location.hash;
        const title = page.querySelector('h1').textContent;
        onTheWay.add(at);
        // What is changed or discarded now would not be in what is sent, and the save lands all the same.
        page.inert = discard.disabled = true;
        let slow;
        // Only a request slow enough to be noticed is told of.
        const sending = (on) => {
          visit.sending = on;
          clearTimeout(slow);
          if (on) {
            slow = setTimeout(() => { save.textContent = 'Saving…'; said.textContent = 'Saving'; }, 333);
          } else {
            save.textContent = 'Save';
            said.textContent = '';
          }
        };
        const asking = async (question) => {
          sending(false);
          try { return await question(); } finally { sending(true); }
        };
        let saved = false;
        let stale = false;
        let problem;
        unsay();
        sending(true);
        try {
          const answer = await onSave(asking);
          if (answer === false) return;
          saved = true;
          const left = gone;
          remove();
          // Answering the question clears it, so what was open is noted first.
          const asked = Boolean(visit.leave);
          // A question still open is moot, and its answer draws the next page.
          if (asked) visit.leave();
          else if (!left) {
            keepPlace();
            reload(ctx);
            hold(back);
          }
          // Told on another page, or as this one is left, it has to say which page it is of.
          if (answer !== 'told' || left || asked) ctx.toast(`Saved${left || asked ? `: ${title}` : ''}. Recorded in the security log.`, { kind: 'ok' });
        } catch (e) {
          sending(false);
          tried = true;
          const unanswered = e.unanswered || e.name === 'TimeoutError';
          if (unanswered) {
            visit.doubt = true;
            // An open question no longer has a save on its way.
            if (visit.words) visit.words.textContent = LEFT_IN_DOUBT;
          }
          // An open question stays in front: the refusal is told once it is answered.
          const leaving = await visit.question;
          const tellAway = (text) => ctx.toast(text, { kind: 'bad', sticky: true, dismiss: () => {} });
          // A save made of two may have stored the first: saved names that, rest what did not follow.
          const not = (why) => (e.saved ? `${e.saved}, ${e.rest} were not: ${why}` : sentence(why));
          if (unanswered) {
            const unsent = e.unsent ? ` ${sentence(e.unsent)} were not sent.` : '';
            const what = e.saved ? `${e.saved}. No answer came back for ${e.rest}, which may or may not have been saved.` : `It may or may not have been saved.${unsent}`;
            if (gone || leaving) tellAway(`No answer: ${title}. ${what}`);
            // What was typed stays. Discard shows what the server holds.
            else tell(`No answer came back. ${what} What you typed is still here; Discard shows what Archive holds.`);
          } else if (gone || leaving) {
            const why = e.stale ? (e.saved ? 'someone else changed them while you were here, so yours were dropped.' : 'someone else changed it while you were here, so yours was dropped.') : e.message;
            tellAway(`${e.saved ? 'Partly saved' : 'Not saved'}: ${title}. ${not(why)}`);
          } else if (e.stale) {
            stale = true;
            refused(true);
          } else {
            problem = e;
            tell(not(e.message));
          }
        } finally {
          sending(false);
          page.inert = discard.disabled = false;
          onTheWay.delete(at);
          // Left and come back to while it ran: read again, whatever became of the save.
          if (gone && location.hash === at) reload(ctx);
          // The page was out of reach while it ran, which took the keyboard's place with it.
          // The field to put right: the one the refusal names, else the one last typed in.
          const field = problem && (problem.field || (changed?.el.isConnected && changed.el.matches('input, textarea') && changed.el));
          if (field) field.focus();
          else if (!saved && !gone && back) find(back)?.focus();
          // The button pressed by key has gone.
          else if (stale && e.detail === 0) later.focus();
        }
      }));
      bar = h('div', { class: 'savebar glass', role: 'region', 'aria-label': 'Unsaved changes' },
        msg,
        discard,
        save,
        later,
        theirs,
        said);
      ctx.barHost.append(bar);
      unsaved = visit;
      addEventListener('beforeunload', warn);
      watch('addEventListener');
      uncover();
    },
  };
}

export const reload = (ctx) => ctx.navigate(location.hash);

export const PERM_LABELS = {
  view: 'View', download: 'Download', upload: 'Upload', edit: 'Edit details', trash: 'Move to Trash',
  restore: 'Restore from Trash', empty_trash: 'Empty the Trash', manage_settings: 'Change settings', manage_users: 'Manage people',
};

// Only what may be done is shown.
export function permBadges(perms) {
  const mine = Object.keys(PERM_LABELS).filter((p) => perms.includes(p));
  let labels = mine.map((p) => PERM_LABELS[p]);
  if (!labels.length) labels = ['Nothing'];
  else if (mine.length === Object.keys(PERM_LABELS).length) labels = ['Everything'];
  return labels.map((t) => h('span', { class: 'badge' }, t));
}
