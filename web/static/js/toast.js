// The message at the foot of the screen, one at a time.
import { h } from './dom.js';

let toastTimer;

export function dismissToast() {
  document.getElementById('toast')?.remove();
  clearTimeout(toastTimer);
}

export function toast(text, { undo, kind = '', sticky = false } = {}) {
  dismissToast();
  const el = h('div', { id: 'toast', class: ['toast glass solid', kind], role: 'status' },
    h('span', { class: 'dot' }), h('span', { class: 'msg' }, text),
    undo && h('button', { type: 'button', class: 'btn small', onclick: () => { el.remove(); undo(); } }, 'Undo'));
  document.body.appendChild(el);
  if (!sticky) toastTimer = setTimeout(() => el.remove(), undo ? 7000 : 3500);
}
