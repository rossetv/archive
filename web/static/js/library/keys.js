// The keys of the Library.
import { T, S, layer, putAway, selectionOn } from './state.js';
import { closePaper } from './view.js';
import { end as endPicking } from './pick.js';

export function onKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
  // A menu or sheet that this same key has just closed is still leaving.
  if (document.querySelector('.menu,.overlay,.leaving:not(.toast, .bar)')) return;
  const typing = e.target.closest?.('input,textarea,select,[contenteditable="true"]');
  if (e.key === 'Escape') {
    if (S.paper) closePaper();
    else if (selectionOn()) endPicking();
    else if (typing) return;
    else if (layer() === 'open') putAway();
    else return;
    e.preventDefault();
  } else if (!typing && ['j', 'k', 'ArrowDown', 'ArrowUp'].includes(e.key)) {
    const all = [...T.lib.querySelectorAll('[data-nav]')].filter((el) => el.offsetParent && !el.closest('[inert]'));
    const at = all.indexOf(document.activeElement);
    const next = all[at + (e.key === 'j' || e.key === 'ArrowDown' ? 1 : -1)] ?? (at < 0 ? all[0] : null);
    if (next) {
      e.preventDefault();
      moveTo(next);
    }
  }
}

export function moveTo(el) {
  T.current = Number(el.dataset.id) || null;
  // Scrolled only as far as its margins ask, clear of the bars.
  el.focus({ preventScroll: true });
  el.scrollIntoView({ block: 'nearest' });
}
