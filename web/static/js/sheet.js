// Sheets: a centred panel on large screens, a bottom sheet on phones. Menus share how they leave,
// how they are dragged away and the history entry that lets a phone's Back close them.
import { h } from './dom.js';
import { closeMenu, menuOpen } from './menu.js';

const phone = matchMedia('(width < 700px)');
const EXIT_MS = 200; // a little over --duration-exit
const DISMISS_PX = 80;

let top = null;
const waiting = [];

// content: a node. Returns {close, panel}. onClose runs once however it closes.
// queue: wait for the open dialog or menu instead of replacing it, for sheets nobody asked for.
export function sheet(content, { label = '', wide = false, onClose, queue = false } = {}) {
  const panel = h('div', {
    class: ['panel glass solid', wide && 'wide'], role: 'dialog', 'aria-modal': 'true', 'aria-label': label || null, tabindex: '-1',
  }, h('div', { class: 'grabber' }), content);
  // A stray tap or drag must not lose what was typed.
  let typed = false;
  const scrim = h('div', { class: 'scrim', onclick: () => { if (!typed) close(); } });
  const box = { el: h('div', { class: 'overlay sheet-layer' }, scrim, panel), panel, onClose };
  function close() {
    if (box === top) { closeSheet(); return; }
    const i = waiting.indexOf(box);
    if (i < 0) return;
    waiting.splice(i, 1);
    if (onClose) onClose();
  }
  panel.addEventListener('input', (e) => { if (e.target.type !== 'search') typed = true; });
  panel.addEventListener('keydown', (e) => { onEnter(e, panel); trapTab(e, panel); });
  // WebKit leaves a field tabbed to behind the sticky foot. Not for buttons: a press would move from under itself.
  panel.addEventListener('focusin', (e) => {
    if (e.target.matches('.panel-body :is(input:not([type=checkbox],[type=radio]),select,textarea)')) e.target.scrollIntoView({ block: 'nearest' });
  });
  draggable(panel, '.grabber,.panel-head', close, () => typed);
  // Redrawing a dialog can remove the control that has focus.
  new MutationObserver(() => {
    if (box === top && document.activeElement === document.body) panel.focus({ preventScroll: true });
  }).observe(panel, { childList: true, subtree: true });

  if (queue && (top || menuOpen())) waiting.push(box);
  else {
    closeMenu();
    closeSheet();
    show(box);
  }
  return { close, panel };
}

function show(box) {
  box.opener = document.activeElement;
  top = box;
  document.body.appendChild(box.el);
  opened();
  const { panel } = box;
  initialFocus(panel).focus();
  // Callers may fill the foot after the sheet is up.
  queueMicrotask(() => { if (top === box && document.activeElement === panel) initialFocus(panel).focus(); });
}

export function closeSheet() {
  if (!top) return;
  const { el, opener, onClose } = top;
  top = null;
  leave(el, 'overlay');
  focusBack(opener);
  if (onClose) onClose();
  closed();
}

// The first field; without one the main button, or the safe one where the main button destroys.
function initialFocus(panel) {
  const field = panel.querySelector('input:not([type=hidden],[hidden],:disabled),select:not(:disabled),textarea:not(:disabled)');
  if (field) return field;
  const safe = panel.querySelector('.panel-foot .btn.danger') ? '.panel-foot .btn:not(.danger,.primary)' : '.btn.primary';
  return panel.querySelector(safe) || panel;
}

function onEnter(e, panel) {
  if (e.key !== 'Enter' || e.repeat || e.isComposing || e.defaultPrevented || e.target.form) return;
  if (!e.target.matches('input:not([type=checkbox],[type=radio],[type=file],[type=button],[type=submit])')) return;
  const main = panel.querySelector('.panel-foot .btn:is(.primary,.danger)');
  if (!main) return;
  e.preventDefault();
  main.click();
}

function trapTab(e, panel) {
  if (e.key !== 'Tab') return;
  const f = [...panel.querySelectorAll('a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex="0"]')];
  if (!f.length) { e.preventDefault(); return; }
  const first = f[0], last = f[f.length - 1];
  if (e.shiftKey && (document.activeElement === first || document.activeElement === panel)) { e.preventDefault(); last.focus(); }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
}

// A held Enter must not go on to press whatever a dialog or menu puts under it.
addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && e.repeat && (top || menuOpen()) && e.target.tagName !== 'TEXTAREA') e.preventDefault();
}, true);

/* ---------- shared with menus ---------- */

export function focusBack(el) {
  if (el && el !== document.body && el.isConnected) el.focus();
  else document.getElementById('page')?.focus({ preventScroll: true });
}

// Closed in every way that matters at once; only the picture stays while it animates out.
export function leave(el, marker) {
  if (marker) el.classList.remove(marker);
  el.classList.add('leaving');
  el.inert = true;
  el.querySelectorAll('[id],[role]').forEach((n) => { n.removeAttribute('id'); n.removeAttribute('role'); });
  setTimeout(() => el.remove(), EXIT_MS);
}

// On phones el follows a pointer that takes it by one of the handles, and is dismissed past a point.
export function draggable(el, handles, dismiss, keep = () => false) {
  el.addEventListener('pointerdown', (e) => {
    if (!phone.matches || !e.isPrimary || e.button !== 0) return;
    if (!e.target.closest(handles) || e.target.closest('button,a,input,select,textarea')) return;
    const from = e.clientY;
    let by = 0;
    const move = (ev) => {
      by = Math.max(0, ev.clientY - from);
      el.style.translate = `0 ${by}px`;
    };
    const end = (ev) => {
      el.removeEventListener('pointermove', move);
      el.removeEventListener('pointerup', end);
      el.removeEventListener('pointercancel', end);
      el.classList.remove('dragging');
      if (ev.type === 'pointerup' && by > DISMISS_PX && !keep()) dismiss();
      else el.style.translate = '';
    };
    el.setPointerCapture(e.pointerId);
    el.classList.add('dragging');
    el.addEventListener('pointermove', move);
    el.addEventListener('pointerup', end);
    el.addEventListener('pointercancel', end);
  });
}

/* ---------- Back on phones ---------- */

// One extra history entry, of the same address, sits on top while something is open.
let entry = null; // that address
let seen = ''; // the latest address the router has been told about
let goingBack = false;
let target = null; // where the app went while the extra entry was on top, with its history state
let unheard = 0; // hash changes of our own making, which the router must not see

export function opened() {
  if (entry || goingBack || !phone.matches) return;
  history.scrollRestoration = 'manual';
  // The copy keeps the router's place in history.
  history.pushState({ ...history.state, overlay: true }, '');
  entry = seen = location.href;
}

// Waits a turn: what closed may at once open something else or navigate.
export function closed() {
  setTimeout(settle);
}

function settle() {
  if (top || menuOpen()) return;
  if (waiting.length) { show(waiting.shift()); return; }
  if (!entry || goingBack) return;
  if (!history.state?.overlay) {
    // The router hears of a new address a moment after it is set.
    if (location.href !== seen) return;
    if (location.href !== entry) target = { url: location.href, state: history.state };
  }
  goingBack = true;
  history.back();
}

// A reload keeps the state of an entry whose dialog is gone.
if (history.state?.overlay) history.replaceState({ ...history.state, overlay: false }, '');

addEventListener('popstate', () => {
  if (goingBack) {
    goingBack = false;
    entry = null;
    if (target) {
      // The app navigated from on top of the extra entry: put the new address in its place.
      const { url, state } = target;
      target = null;
      unheard = 2;
      // WebKit hands the entry's state on to the address that replaces it.
      history.replaceState(null, '');
      location.replace(url);
      history.replaceState(state, '');
    }
    history.scrollRestoration = 'auto';
    if (top || menuOpen()) opened();
    return;
  }
  if (!entry) {
    if (history.state?.overlay) history.back();
    return;
  }
  // Another address means a link or navigate(), not Back.
  if (location.href !== entry || history.state?.overlay) return;
  entry = null;
  history.scrollRestoration = 'auto';
  if (!closeMenu()) closeSheet();
  if (top || menuOpen()) opened();
});

// Registered before the router's listener, so it can keep our own changes from it.
addEventListener('hashchange', (e) => {
  if (unheard) {
    unheard--;
    e.stopImmediatePropagation();
    return;
  }
  seen = location.href;
  if (entry) closed();
});
