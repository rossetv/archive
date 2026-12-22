// The menu that drops from a button; a bottom sheet on phones.
import { h } from './dom.js';
import { icon } from './icons.js';

let menu = null;

// Says whether there was a menu to close.
export function closeMenu() {
  if (!menu) return false;
  menu.layer.remove();
  menu.el.remove();
  menu.anchor.setAttribute('aria-expanded', 'false');
  menu.anchor.focus();
  menu = null;
  return true;
}

// items: {label, icon, fn, danger, checked, count} | {sep: true} | {title}. head: a node shown above the items.
export function openMenu(anchor, items, head) {
  closeMenu();
  anchor.setAttribute('aria-expanded', 'true');
  const layer = h('div', { class: 'menu-layer scrim', onclick: closeMenu });
  const entries = items.map((it) => {
    if (it.sep) return h('div', { class: 'm-sep' });
    if (it.title) return h('div', { class: 'm-title' }, it.title);
    const radio = it.checked !== undefined;
    return h('button', {
      type: 'button',
      class: ['m-item', it.danger && 'danger'],
      role: radio ? 'menuitemradio' : 'menuitem',
      'aria-checked': radio ? String(it.checked) : null,
      onclick: () => { closeMenu(); if (it.fn) it.fn(); },
    },
    radio && h('span', { class: 'ck' }, icon('check')),
    !radio && it.icon && icon(it.icon),
    h('span', null, it.label),
    it.count != null && h('span', { class: 'c' }, it.count));
  });
  const el = h('div', { class: 'menu glass solid sheetable pop-in', role: 'menu' }, head, entries);
  el.addEventListener('keydown', (e) => {
    const bs = [...el.querySelectorAll('.m-item')];
    const i = bs.indexOf(document.activeElement);
    if (e.key === 'ArrowDown') { e.preventDefault(); bs[(i + 1) % bs.length].focus(); }
    else if (e.key === 'ArrowUp') { e.preventDefault(); bs[(i - 1 + bs.length) % bs.length].focus(); }
    else if (e.key === 'Tab') closeMenu();
  });
  document.body.append(layer, el);
  menu = { layer, el, anchor };
  const r = anchor.getBoundingClientRect();
  const left = Math.min(Math.max(12, r.right - el.offsetWidth), innerWidth - el.offsetWidth - 12);
  let top = r.bottom + 8;
  let origin = 'top right';
  if (top + el.offsetHeight > innerHeight - 12) { top = r.top - el.offsetHeight - 8; origin = 'bottom right'; }
  Object.assign(el.style, { left: left + 'px', top: Math.max(12, top) + 'px' });
  el.style.setProperty('--origin', origin);
  (el.querySelector('.m-item[aria-checked="true"]') || el.querySelector('.m-item'))?.focus();
}
