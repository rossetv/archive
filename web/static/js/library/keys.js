// Moving through the list with the keyboard.
import { WIDE, T, M } from './state.js';
import { drawPreview } from './preview.js';
import { pick } from './select.js';

export function onKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  const t = e.target;
  const typing = t.closest && t.closest('input,textarea,select,[contenteditable="true"]');
  if (document.querySelector('.menu,.overlay')) return;
  const rows = [...T.main.querySelectorAll('.entry')];
  if (typing) {
    if (t.id === 'q' && e.key === 'ArrowDown' && rows[0]) { e.preventDefault(); moveTo(rows[0]); }
    return;
  }
  const at = rows.findIndex((r) => r === document.activeElement || Number(r.dataset.id) === T.current);
  if (['ArrowDown', 'j', 'ArrowUp', 'k'].includes(e.key)) {
    e.preventDefault();
    const step = e.key === 'ArrowDown' || e.key === 'j' ? 1 : -1;
    const next = rows[Math.max(0, Math.min(rows.length - 1, at + step))];
    if (next) moveTo(next);
  } else if (e.key === 'x' && at >= 0 && M.ctx.can('edit')) {
    const id = Number(rows[at].dataset.id);
    pick(id);
    T.main.querySelector(`.entry[data-id="${id}"]`)?.focus();
  }
}

function moveTo(row) {
  T.current = Number(row.dataset.id);
  T.main.querySelectorAll('.entry').forEach((r) => r.classList.toggle('current', r === row));
  row.focus();
  row.scrollIntoView({ block: 'nearest' });
  if (innerWidth >= WIDE) drawPreview();
}
