// Sheets: a centred panel on large screens, a bottom sheet on phones. Menus share how they leave,
// how they are dragged away and what closes them on a phone's Back.
import { h } from './dom.js';
import { closeMenu, menuOpen } from './menu.js';
import { attach, cover, uncover } from './steps.js';

const phone = matchMedia('(width < 700px)');
const EXIT_MS = 200; // a little over --duration-exit
const DISMISS_PX = 80;

let top = null;
const waiting = [];
// The questions that a screen asks inside itself: to a phone's Back and a held Enter they are one more sheet.
let within = { open: () => false, back: () => {} };
export function join(questions) { within = questions; }

// content: a node. Returns {close, panel}. onClose runs once however it closes.
// queue: wait for the open dialog or menu instead of replacing it, for sheets nobody asked for.
// stay: closing does not scroll the window to what opened it.
export function sheet(content, { label = '', wide = false, onClose, queue = false, stay = false } = {}) {
  const panel = h('div', {
    class: ['panel glass solid', wide && 'wide'], role: 'dialog', 'aria-modal': 'true', 'aria-label': label || null, tabindex: '-1',
  }, h('div', { class: 'grabber' }), content);
  // A stray tap or drag must not lose what was typed.
  let typed = false;
  // Nor must the second click of the double-click that opened it.
  const scrim = h('div', { class: 'scrim', onclick: (e) => { if (e.detail < 2 && !typed) close(); } });
  const box = { el: h('div', { class: 'overlay sheet-layer' }, scrim, panel), panel, onClose, queue, stay };
  function close() {
    if (box === top) { closeSheet(); return; }
    const i = waiting.indexOf(box);
    if (i < 0) return;
    waiting.splice(i, 1);
    if (onClose) onClose();
  }
  panel.addEventListener('input', (e) => {
    // Files chosen are kept, and a search is no work to lose.
    if (e.target.type === 'search' || e.target.type === 'file') return;
    typed = true;
    panel.dataset.typed = '';
  });
  panel.addEventListener('keydown', (e) => { onEnter(e, panel); trapTab(e, panel); });
  // WebKit leaves what is tabbed to behind the sticky foot. Not for a pressed button: it would move from under the press.
  panel.addEventListener('focusin', (e) => {
    if (e.target.matches('.panel-body :is(input:not([type=checkbox],[type=radio]),select,textarea,.chip:focus-visible)')) e.target.scrollIntoView({ block: 'nearest' });
  });
  draggable(panel, '.grabber,.panel-head', close, () => typed);
  // Redrawing a dialog can remove the control that has focus.
  new MutationObserver(() => {
    if (box === top && document.activeElement === document.body) panel.focus({ preventScroll: true });
  }).observe(panel, { childList: true, subtree: true });

  if (queue && (top || menuOpen() || within.open())) waiting.push(box);
  else {
    closeMenu();
    closeSheet();
    show(box);
  }
  return { close, panel };
}

function show(box) {
  box.opener = document.activeElement;
  box.shownAt = location.href;
  top = box;
  document.body.appendChild(box.el);
  cover();
  const { panel } = box;
  initialFocus(panel).focus();
  // Callers may fill the foot after the sheet is up.
  queueMicrotask(() => { if (top === box && document.activeElement === panel) initialFocus(panel).focus(); });
}

export function closeSheet() {
  if (!top) return;
  const { el, opener, onClose, stay } = top;
  top = null;
  leave(el, 'overlay');
  focusBack(opener, stay);
  if (onClose) onClose();
  closed();
}

// For a change of screen. A sheet that waited behind a menu may come up once the address has already
// changed: it was not part of the screen being left.
export function closeSheetOnMove() {
  if (!(top?.queue && top.shownAt === location.href)) closeSheet();
}

// The first field; without one the main button, or the safe one where the main button destroys.
export function initialFocus(panel) {
  const field = panel.querySelector('input:not([type=hidden],[hidden],:disabled),select:not(:disabled),textarea:not(:disabled)');
  if (field) return field;
  const safe = panel.querySelector('.panel-foot .btn.danger') ? '.panel-foot .btn:not(.danger,.primary)' : '.btn.primary';
  return panel.querySelector(safe) || panel;
}

export function onEnter(e, panel) {
  if (e.key !== 'Enter' || e.repeat || e.isComposing || e.defaultPrevented || e.target.form) return;
  if (!e.target.matches('input:not([type=checkbox],[type=radio],[type=file],[type=button],[type=submit])')) return;
  // A destructive button answers Enter only where there is no main one.
  const main = panel.querySelector('.panel-foot .btn.primary') || panel.querySelector('.panel-foot .btn.danger');
  if (!main) return;
  e.preventDefault();
  main.click();
}

function trapTab(e, panel) {
  if (e.key !== 'Tab') return;
  const f = [...panel.querySelectorAll('a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),summary,[tabindex="0"]')]
    // What a closed fold holds is not there to be tabbed to.
    .filter((x) => x.checkVisibility({ visibilityProperty: true }));
  if (!f.length) { e.preventDefault(); return; }
  const first = f[0], last = f[f.length - 1];
  if (e.shiftKey && (document.activeElement === first || document.activeElement === panel)) { e.preventDefault(); last.focus(); }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
}

// A held Enter must not go on to press whatever a dialog or menu puts under it.
addEventListener('keydown', (e) => {
  if (e.key === 'Enter' && e.repeat && (top || menuOpen() || within.open()) && e.target.tagName !== 'TEXTAREA') e.preventDefault();
}, true);

/* ---------- shared with menus ---------- */

export function focusBack(el, preventScroll = false) {
  if (el && el !== document.body && el.isConnected) el.focus({ preventScroll });
  else document.getElementById('page')?.focus({ preventScroll: true });
}

// Closed in every way that matters at once; only the picture stays while it animates out.
export function leave(el, marker) {
  // Closed while still arriving, the picture leaves from where it has got to.
  for (const n of [el, ...el.children]) {
    if (!n.getAnimations().length) continue;
    const { transform, opacity } = getComputedStyle(n);
    Object.assign(n.style, { transform, opacity });
  }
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

// Waits a turn: what closed may at once open something else.
export function closed() {
  setTimeout(() => {
    if (top || menuOpen() || within.open()) return;
    if (waiting.length) show(waiting.shift());
    else uncover();
  });
}

attach({
  open: () => top !== null || menuOpen() || within.open(),
  back: () => {
    if (closeMenu()) return;
    if (top) closeSheet();
    else within.back();
  },
});
