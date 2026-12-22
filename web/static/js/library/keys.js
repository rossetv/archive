// Moving through the list with the keyboard.
import { WIDE, S, T, M, selectionOn } from './state.js';
import { drawPreview } from './preview.js';
import { pick, endSelecting } from './select.js';
import { load } from './data.js';
import { docQuery } from './list.js';

export function onKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
  const t = e.target;
  const typing = t.closest && t.closest('input,textarea,select,[contenteditable="true"]');
  // A menu or sheet that this same key has just closed is still leaving.
  if (document.querySelector('.menu,.overlay,.leaving:not(.toast)')) return;
  const rows = [...T.main.querySelectorAll('.entry')];
  if (typing) {
    if (t.id !== 'q' || e.isComposing) return;
    if (e.key === 'ArrowDown' && rows[0]) { e.preventDefault(); moveTo(rows[0]); }
    if (e.key === 'Enter') { e.preventDefault(); enter(t); }
    return;
  }
  const focused = document.activeElement?.closest('.entry');
  const at = focused ? rows.indexOf(focused) : rows.findIndex((r) => Number(r.dataset.id) === T.current);
  const toggles = e.key.toLowerCase() === 'x' || (selectionOn() && (e.key === 'Enter' || e.key === ' ') && t === focused);
  if (e.key === 'Escape') {
    if (selectionOn()) endSelecting();
  } else if (toggles && at >= 0 && M.ctx.can('edit')) {
    e.preventDefault();
    pick(Number(rows[at].dataset.id), e.shiftKey);
    rows[at].focus();
  } else {
    const next = neighbour(rows, at, e.key, focused);
    if (next === undefined) return;
    e.preventDefault();
    if (next) moveTo(next);
  }
}

// The row a key leads to: null where there is none, undefined for a key that does not move.
function neighbour(rows, at, key, focused) {
  const step = { j: 1, k: -1, ArrowDown: 1, ArrowUp: -1 }[key];
  const sideways = focused && S.view === 'grid' && { ArrowRight: 1, ArrowLeft: -1 }[key];
  if (sideways) return rows[at + sideways] || null;
  if (!step) return undefined;
  if (at < 0) return rows[0] || null;
  if (key === 'j' || key === 'k') return rows[at + step] || null;
  // Up and down go by where the rows are, so that they follow the columns of a grid.
  const from = rows[at].getBoundingClientRect();
  let best = null;
  let score = [Infinity, Infinity];
  for (const r of rows) {
    const b = r.getBoundingClientRect();
    const down = (b.top - from.top) * step;
    if (down < 1) continue;
    const s = [Math.round(down), Math.abs(b.left - from.left)];
    if (s[0] < score[0] || (s[0] === score[0] && s[1] < score[1])) { best = r; score = s; }
  }
  return best;
}

// Where Enter is a keyboard's Search key, it shows the results and puts the keyboard away. With a mouse or
// trackpad it opens the best match of what is typed, which the list may not show yet.
async function enter(box) {
  const open = matchMedia('(hover: hover) and (pointer: fine)').matches;
  const q = box.value.trim();
  if (!open) box.blur();
  if (!q) return;
  clearTimeout(M.timers.search);
  const lib = T.lib;
  if (q !== S.q) { S.q = q; T.current = null; }
  if (!await load()) return;
  if (!open || T.lib !== lib || S.q !== q || !T.docs.length) return;
  if (selectionOn()) moveTo(T.main.querySelector('.entry'));
  else M.ctx.navigate(`#/doc/${T.docs[0].id}${docQuery(T.docs[0])}`);
}

function moveTo(row) {
  T.current = Number(row.dataset.id);
  T.main.querySelectorAll('.entry').forEach((r) => r.classList.toggle('current', r === row));
  row.focus();
  row.scrollIntoView({ block: 'nearest' });
  if (innerWidth >= WIDE) drawPreview();
}
