// The messages at the foot of the screen: one Undo, one with a button, one plain, and any still running; the tray stands among them.
import { h } from './dom.js';
import { icon } from './icons.js';

const MOVE_MS = 240; // --duration-standard
const slots = new Map();
const leaving = new Map();
let stack, live, failures = 0, spoken = 0;

// One region announces every message; the boxes themselves are silent, so a running count is not read out.
// Made at mount: a screen reader may miss what a region says in the moment it appears.
export function host() {
  if (stack) return;
  stack = h('div', { class: 'toasts' });
  live = h('div', { class: 'vh', role: 'status' });
  document.body.prepend(stack, live);
  // An open sheet ends below the messages, so it has to know how tall they are.
  // Its height also changes when a sheet opens or closes over waiting messages, whose timers follow.
  // In the next frame: a layout asked for inside the callback makes WebKit report a resize loop.
  new ResizeObserver(() => requestAnimationFrame(() => {
    document.documentElement.style.setProperty('--toasts-height', `${stack.offsetHeight}px`);
    queue();
  })).observe(stack);
  addEventListener('keydown', undoKey);
}

export function announce(text, undoable) {
  const hint = undoable && matchMedia('(pointer: fine)').matches ? '. Control Z undoes it.' : '';
  live.replaceChildren(h('span', null, text + hint));
}

function undoKey(e) {
  const item = slots.get('undo');
  if (!item?.button || e.defaultPrevented || !(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey || e.key.toLowerCase() !== 'z') return;
  // A box keeps the key for its own undo, and a sheet for its own, unless the message says the box has nothing to undo.
  if (!item.from?.(e.target) && (e.target.closest?.('input,textarea,select,[contenteditable="true"]') || document.querySelector('.overlay'))) return;
  e.preventDefault();
  item.button.click();
}

// Where there is room for one message only, the stylesheet hides those behind. The one in use, else a waiting
// Undo, gives way only to a failure newer than it; without either, the newest is in front, though not over a
// plain failure still being read.
function queue() {
  const all = [...slots.values()];
  const held = all.find((i) => i.focus) || (slots.get('undo')?.button && slots.get('undo'));
  const failure = all.reduce((a, b) => (b.badAt > (a?.badAt || 0) ? b : a), null);
  const newest = all.reduce((a, b) => (b.said > a.said ? b : a), all[0]);
  const plain = slots.get('failure');
  const front = held ? (failure?.badAt > held.said ? failure : held) : plain?.badAt && !newest.badAt ? plain : newest;
  const at = document.activeElement;
  const left = all.find((i) => i !== front && i.el.contains(at));
  for (const item of all) item.el.classList.toggle('behind', item !== front);
  for (const item of all) {
    const unseen = !item.el.getClientRects().length;
    if (unseen === item.unseen) continue;
    item.unseen = unseen;
    arm(item);
  }
  // Hidden from under the keyboard, which goes on to what took its place.
  // The tray too, which a short screen hides behind a message.
  const under = left?.el || [...stack.children].find((el) => el.matches('.tray') && el.contains(at));
  if (under && !under.getClientRects().length) {
    if (left) left.focus = false;
    (front?.el.querySelector('button') || document.querySelector('.overlay .panel') || document.getElementById('page'))?.focus({ preventScroll: true });
  }
}

function arm(item) {
  clearTimeout(item.timer);
  // A message still waiting its turn has not been seen.
  if (item.sticky || item.hover || item.focus || item.busy || !item.el.getClientRects().length) return;
  // On Activity a message tells where a thing has gone from under the eye.
  item.timer = setTimeout(() => close(item), item.button || document.querySelector('#page .dk') ? 7000 : 3500);
}

function close(item) {
  if (slots.get(item.slot) !== item) return;
  slots.delete(item.slot);
  clearTimeout(item.timer);
  const { el } = item;
  if (el.contains(document.activeElement)) document.getElementById('page')?.focus({ preventScroll: true });
  el.inert = true;
  takeOut(el);
  queue();
  const gone = () => { el.remove(); leaving.delete(item.slot); };
  leaving.set(item.slot, gone);
  el.addEventListener('animationend', gone);
  setTimeout(gone, 250);
}

// Adds a box that is no message but stands among them, clear of every bar.
export function pin(el) {
  host();
  stack.append(el);
}

// Fades el where it is and lets those that stay move into their places.
export function takeOut(el) {
  const { top, left } = el.getBoundingClientRect();
  const stayers = [...stack.children].filter((other) => other !== el && !other.inert).map((other) => [other, other.getBoundingClientRect().top]);
  el.getAnimations().forEach((a) => a.cancel());
  el.classList.add('leaving');
  Object.assign(el.style, { top: `${top}px`, left: `${left}px` });
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  for (const [other, was] of stayers) {
    const by = was - other.getBoundingClientRect().top;
    if (by) other.animate([{ translate: `0 ${by}px` }, { translate: '0 0' }], { duration: MOVE_MS, easing: 'ease-out' });
  }
}

// The button stays focusable while it works, so focus is not dropped; a failure leaves it to be tried again.
// Screens report their own failures as a bad message rather than rejecting, so that counts too.
async function run(item, fn) {
  if (item.busy) return;
  const { button, version } = item;
  const spinner = h('span', { class: 'spinner', 'aria-hidden': 'true' });
  item.busy = true;
  arm(item);
  button.setAttribute('aria-disabled', 'true');
  button.setAttribute('aria-busy', 'true');
  button.prepend(spinner);
  const before = failures;
  try {
    await fn();
  } catch (e) {
    toast(e.message || 'Something went wrong', { kind: 'bad' });
  }
  item.busy = false;
  spinner.remove();
  button.removeAttribute('aria-disabled');
  button.removeAttribute('aria-busy');
  // One whose button was taken away while it worked now says how that ended, and stays to be read.
  if (failures === before && item.version === version && item.button === button) close(item);
  else arm(item);
}

function setButtons(item, undo, action) {
  const focused = item.actions.contains(document.activeElement);
  const main = undo ? { label: 'Undo', fn: undo } : action;
  item.button = main ? h('button', { type: 'button', class: 'btn small', 'aria-keyshortcuts': undo ? 'Control+Z Meta+Z' : null }, main.label) : null;
  item.button?.addEventListener('click', () => run(item, main.fn));
  item.actions.replaceChildren(...[
    item.button,
    item.dismiss && h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Dismiss', onclick: () => { item.dismiss(); close(item); } }, icon('close', 's')),
  ].filter(Boolean));
  if (!focused) return;
  // Not every browser says that a removed button has lost the focus.
  if (!item.button) item.focus = false;
  (item.button || document.getElementById('page'))?.focus({ preventScroll: true });
}

function create(slot) {
  leaving.get(slot)?.();
  const item = { slot, version: 0 };
  item.text = h('span');
  item.actions = h('span', { class: 'acts' });
  item.dot = h('span', { class: 'dot' });
  const el = h('div', null, item.dot, h('span', { class: 'msg' }, item.text), item.actions);
  el.addEventListener('pointerenter', () => { item.hover = true; arm(item); });
  el.addEventListener('pointerleave', () => { item.hover = false; arm(item); });
  el.addEventListener('focusin', () => { item.focus = true; arm(item); });
  el.addEventListener('focusout', (e) => { if (!el.contains(e.relatedTarget)) { item.focus = false; arm(item); } });
  item.el = el;
  stack.append(el);
  slots.set(slot, item);
  return item;
}

export function clearToasts() {
  for (const item of [...slots.values()]) close(item);
  live?.replaceChildren();
}

// Shows a message. undo and action.fn may return a promise; dismiss adds a close button and is told when it is used.
// mark: an element in place of the dot. undoFrom: says of a box or a sheet’s control whether Ctrl+Z pressed there is this Undo’s.
// The handle changes or closes this message only, not a later one that took its place.
export function toast(text, { kind = '', undo, undoFrom, action, sticky = false, dismiss, mark } = {}) {
  host();
  if (kind === 'bad') failures++;
  // A plain failure has a place of its own, or the success that follows would wipe it.
  const slot = undo ? 'undo' : sticky ? Symbol('running') : action ? 'action' : kind === 'bad' ? 'failure' : 'note';
  let item = slots.get(slot);
  // A button still working ignores presses, so what takes its place gets a box of its own.
  let focused = false;
  if (item?.busy) {
    focused = item.el.contains(document.activeElement);
    close(item);
    item = null;
  }
  item ||= create(slot);
  const version = ++item.version;
  Object.assign(item, { sticky, dismiss, from: undoFrom, said: ++spoken });
  const look = (k) => item.el.setAttribute('class', ['toast glass solid', typeof slot === 'symbol' ? 'running' : slot, k].filter(Boolean).join(' '));
  // When it turned into a failure, by which it is ranked against what came before.
  item.badAt = kind === 'bad' ? item.said : 0;
  look(kind);
  item.el.firstElementChild.replaceWith(mark ?? item.dot);
  item.text.textContent = text;
  setButtons(item, undo, action);
  if (focused) item.button?.focus({ preventScroll: true });
  announce(text, Boolean(undo));
  queue();
  arm(item);
  const current = () => slots.get(slot) === item && item.version === version;
  return {
    shown: current,
    update(next) {
      if (!current()) return;
      if (next.kind !== undefined) {
        item.badAt = next.kind === 'bad' && (item.badAt || ++spoken);
        look(next.kind);
        queue();
      }
      if (next.action !== undefined) { setButtons(item, null, next.action); queue(); arm(item); }
      if (next.text !== undefined && next.text !== item.text.textContent) {
        item.text.textContent = next.text;
        announce(next.text, false);
      }
    },
    close() { if (current()) close(item); },
  };
}
