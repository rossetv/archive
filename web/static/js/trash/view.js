// A paper grown: a dialog of the page's own, which the address opens and closes.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { navigate } from '../router.js';
import { menuOpen } from '../menu.js';
import { st, days, asked, may } from './state.js';
import { stepBack, turnTo } from './place.js';
import { putBack, remove, onItsWay } from './actions.js';
import { question, goes } from './ask.js';
import { placeOf } from './tray.js';
import { growFrom, shrinkTo } from './motion.js';
import * as words from './words.js';

let layer = null;
let last = null;

export const viewed = () => last;

// The papers in the order they stand: the tray's, then Claude's.
const order = () => [...days().flatMap((d) => d.papers), ...asked()].map((d) => d.id);

function turn(by) {
  const ids = order();
  const at = ids.indexOf(last);
  if (at >= 0 && ids.length > 1) turnTo(ids[(at + by + ids.length) % ids.length]);
}

function keys(e) {
  // A sheet or a menu over it has its own keys.
  if (e.defaultPrevented || document.querySelector('.overlay') || menuOpen()) return;
  if (e.key === 'Escape') stepBack();
  else if (e.key === 'ArrowLeft') turn(-1);
  else if (e.key === 'ArrowRight') turn(1);
  else return;
  e.preventDefault();
}

function content(d) {
  const busy = onItsWay(d.id) ? 'true' : null;
  const asks = d.by_claude && !d.agreed_at;
  return [
    h('div', { class: 'td-page-picture' }, showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 480)),
    h('div', { class: 'td-words' },
      h('h2', null, d.title),
      h('p', null, [d.sender?.name, d.type?.name, d.collection?.name].filter(Boolean).join(' · ')),
      asks ? question([d], { size: 'large', by: true }) : d.goes_at && goes(d),
      may('restore') && !asks && h('button', {
        type: 'button', class: 'btn primary', 'aria-busy': busy, 'aria-disabled': busy, 'data-key': 'view-put', 'data-role': 'first',
        onclick: () => putBack([d.id]),
      }, busy && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Put it back'),
      may('view') && h('button', { type: 'button', class: 'btn', 'data-key': 'view-open', onclick: () => navigate(`#/doc/${d.id}`) }, 'Open'),
      may('empty') && h('button', { type: 'button', class: 'btn ghost', 'data-key': 'view-delete', onclick: () => remove(d.id) }, 'Delete for good…')),
    h('div', { class: 'td-turn' },
      h('button', { type: 'button', class: 'btn small', 'data-key': 'view-prev', onclick: () => turn(-1) }, 'Previous'),
      h('button', { type: 'button', class: 'btn small', 'data-key': 'view-next', onclick: () => turn(1) }, 'Next'),
      h('button', { type: 'button', class: 'btn small', 'data-key': 'view-close', onclick: stepBack }, 'Close')),
  ];
}

export function showPaper(id, { from, still = false } = {}) {
  const d = st?.rows.find((r) => r.id === id);
  if (!d) return;
  const opening = !layer;
  if (opening) {
    layer = h('div', { class: 'td-view', role: 'dialog', 'aria-modal': 'true', tabindex: '-1' });
    document.body.append(layer);
    document.getElementById('app').inert = true;
    addEventListener('keydown', keys);
  }
  const at = document.activeElement;
  const key = layer.contains(at) && at.dataset.key;
  layer.setAttribute('aria-label', d.title);
  layer.replaceChildren(...content(d));
  const first = () => layer.querySelector('[data-role="first"], .td-note button, [data-key="view-open"]') || layer;
  if (opening || last !== id) {
    last = id;
    first().focus({ preventScroll: true });
  } else if (key) (layer.querySelector(`[data-key="${CSS.escape(key)}"]`) || first()).focus({ preventScroll: true });
  if (opening && !still) growFrom(layer, from);
}

export function hidePaper({ still = false } = {}) {
  if (!layer) return;
  const el = layer;
  layer = null;
  removeEventListener('keydown', keys);
  document.getElementById('app').inert = false;
  const place = placeOf(last);
  if (still) el.remove();
  else {
    el.inert = true;
    el.removeAttribute('role');
    shrinkTo(el, place).then(() => el.remove());
  }
  place?.querySelector('[data-role="name"]')?.focus({ preventScroll: true });
}
