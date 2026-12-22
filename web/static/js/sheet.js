// Sheets: a centred panel on large screens, a bottom sheet on phones.
import { h } from './dom.js';

let top = null;

// content: a node. Returns {close, panel}. onClose runs once however it closes.
export function sheet(content, { label = '', wide = false, onClose } = {}) {
  closeSheet();
  const opener = document.activeElement;
  const close = () => closeSheet();
  const panel = h('div', {
    class: ['panel glass solid', wide && 'wide'], role: 'dialog', 'aria-modal': 'true', 'aria-label': label || null, tabindex: '-1',
  }, h('div', { class: 'grabber' }), content);
  const el = h('div', { class: 'overlay' }, h('div', { class: 'scrim', onclick: close }), panel);
  panel.addEventListener('keydown', (e) => {
    if (e.key !== 'Tab') return;
    const f = [...panel.querySelectorAll('a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex="0"]')];
    if (!f.length) { e.preventDefault(); return; }
    const first = f[0], last = f[f.length - 1];
    if (e.shiftKey && (document.activeElement === first || document.activeElement === panel)) { e.preventDefault(); last.focus(); }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
  });
  document.body.appendChild(el);
  top = { el, opener, onClose };
  (panel.querySelector('input,select,textarea,.btn.primary') || panel).focus();
  return { close, panel };
}

export function closeSheet() {
  if (!top) return;
  const { el, opener, onClose } = top;
  top = null;
  el.remove();
  if (opener && opener.isConnected) opener.focus();
  if (onClose) onClose();
}
