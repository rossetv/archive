// The menu that drops from a button; a bottom sheet on phones.
import { h } from './dom.js';
import { icon } from './icons.js';
import { leave, focusBack, draggable, closed } from './sheet.js';
import { cover } from './steps.js';

let menu = null;

export const menuOpen = () => menu !== null;

// Says whether there was a menu to close.
export function closeMenu() {
  if (!menu) return false;
  const { layer, el, anchor, resized } = menu;
  menu = null;
  removeEventListener('resize', resized);
  leave(el, 'menu');
  leave(layer);
  anchor.setAttribute('aria-expanded', 'false');
  focusBack(anchor);
  closed();
  return true;
}

// items: {label, hint, icon, fn, danger, checked, count} | {sep: true} | {title} | {row: name, items: choices side by side}.
// head: a node shown above the items.
export function openMenu(anchor, items, head) {
  closeMenu();
  anchor.setAttribute('aria-expanded', 'true');
  const layer = h('div', { class: 'menu-layer scrim', onclick: closeMenu });
  const button = (it, ticked) => {
    const radio = it.checked !== undefined;
    return h('button', {
      type: 'button',
      class: ['m-item', it.danger && 'danger', it.hint && 'hinted'],
      role: radio ? 'menuitemradio' : 'menuitem',
      'aria-checked': radio ? String(it.checked) : null,
      onclick: (e) => {
        const row = e.currentTarget.closest('.m-row');
        // A choice in a row keeps the menu open, to show what it did.
        if (row) tick(row, e.currentTarget);
        else closeMenu();
        if (it.fn) it.fn();
      },
    },
    radio && ticked && h('span', { class: 'ck' }, icon('check')),
    !radio && it.icon && icon(it.icon),
    h('span', null, it.label, it.hint && h('small', null, it.hint)),
    it.count != null && h('span', { class: 'c' }, it.count));
  };
  const entries = items.map((it) => {
    if (it.sep) return h('div', { class: 'm-sep' });
    if (it.title) return h('div', { class: 'm-title' }, it.title);
    if (it.row) {
      const at = it.items.findIndex((x) => x.checked);
      return h('div', { class: 'm-row', role: 'group', 'aria-label': it.row, style: `--n:${it.items.length};--at:${at}` }, it.items.map((x) => button(x, false)));
    }
    return button(it, true);
  });
  // `drop` carries the look, so that it stays while a closed menu fades; `menu` says one is open.
  const el = h('div', { class: 'menu drop glass solid sheetable pop-in', role: 'menu' }, h('div', { class: 'grabber' }), head, entries);
  el.addEventListener('keydown', (e) => {
    const bs = [...el.querySelectorAll('.m-item')];
    const i = bs.indexOf(document.activeElement);
    const across = document.activeElement.closest('.m-row');
    if (e.key === 'ArrowDown' || (across && e.key === 'ArrowRight')) { e.preventDefault(); bs[(i + 1) % bs.length].focus(); }
    else if (e.key === 'ArrowUp' || (across && e.key === 'ArrowLeft')) { e.preventDefault(); bs[(i - 1 + bs.length) % bs.length].focus(); }
    else if (e.key === 'Tab') closeMenu();
  });
  draggable(el, '.grabber,.m-head,.m-title', closeMenu);
  document.body.append(layer, el);
  const resized = () => place(el, anchor);
  menu = { layer, el, anchor, resized };
  addEventListener('resize', resized);
  cover();
  resized();
  (el.querySelector('.m-item[aria-checked="true"]') || el.querySelector('.m-item'))?.focus();
}

function tick(row, chosen) {
  const all = [...row.querySelectorAll('.m-item')];
  all.forEach((b) => b.setAttribute('aria-checked', String(b === chosen)));
  row.style.setProperty('--at', all.indexOf(chosen));
}

// Beside its button. A phone's stylesheet holds the menu at the foot of the screen instead.
function place(el, anchor) {
  const r = anchor.getBoundingClientRect();
  const left = Math.min(Math.max(12, r.right - el.offsetWidth), innerWidth - el.offsetWidth - 12);
  let top = r.bottom + 8;
  let origin = 'top right';
  if (top + el.offsetHeight > innerHeight - 12) { top = r.top - el.offsetHeight - 8; origin = 'bottom right'; }
  Object.assign(el.style, { left: left + 'px', top: Math.max(12, top) + 'px' });
  el.style.setProperty('--origin', origin);
}
