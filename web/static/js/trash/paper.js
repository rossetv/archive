// A paper: its first page, which can be pressed, picked and put back. A pile is the top paper of one day's.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { showFirstPage, thumb, pageSrc, pageWidth } from '../common.js';
import { st, kept, may, redraw } from './state.js';
import { grow, layOut } from './place.js';
import { putBack, onItsWay } from './actions.js';
import { zoomOf } from './motion.js';
import * as words from './words.js';

// A paper drawn again keeps the picture it has. One wider than a small thumbnail asks for its page instead.
function picture(d, width) {
  const shown = width * zoomOf(document.querySelector('.td-page'));
  const wide = shown > 120;
  let el = st.pictures.get(d.id);
  if (!el) st.pictures.set(d.id, el = thumb({ photo: d.photo, type: d.type }));
  if (wide && !el.dataset.wide) {
    el.dataset.wide = 'yes';
    const img = h('img', { alt: '', decoding: 'async', loading: 'lazy' });
    img.onload = () => {
      el.querySelectorAll('img').forEach((other) => other !== img && other.remove());
      el.classList.add('has-image');
      el.classList.toggle('wide-page', img.naturalWidth > img.naturalHeight);
    };
    img.onerror = () => {
      img.remove();
      showFirstPage(el, d, 240);
    };
    img.src = pageSrc(d.id, 1, pageWidth(shown));
    el.append(img);
  } else if (!wide && !el.dataset.wide && !el.dataset.width) showFirstPage(el, d, 240);
  return el;
}

export function toggleAll(ids) {
  const all = ids.every((id) => kept.picked.has(id));
  ids.forEach((id) => (all ? kept.picked.delete(id) : kept.picked.add(id)));
  if (kept.picked.size) kept.picking = true;
  redraw();
}

let release = () => {};

// A paper slides under a pointer that stands still after a press: no button from pointing until it has moved.
function holdButtons(press) {
  release();
  const page = press.target.closest('.td-page');
  const moved = (e) => {
    if (Math.abs(e.clientX - press.clientX) >= 2 || Math.abs(e.clientY - press.clientY) >= 2) release();
  };
  release = () => {
    page?.classList.remove('td-unmoved');
    removeEventListener('pointermove', moved, true);
  };
  page?.classList.add('td-unmoved');
  addEventListener('pointermove', moved, true);
}

// A put back that failed leaves its paper where the pointer is.
export const releaseButtons = () => release();

// el: a paper drawn before, to be brought up to date. width: how wide it stands, where that is known.
// pile: { ids, left, day, top } for a paper of a day closed up into a pile. flat: without its Put back, and with its
// tick only while papers are being picked, as under Claude’s question.
export function paper(d, { flat = false, el = h('div'), width = 0, pile = null } = {}) {
  const ids = pile ? pile.ids : [d.id];
  const picked = ids.every((id) => kept.picked.has(id));
  const busy = ids.some(onItsWay);
  const restore = may('restore');
  const picking = restore && kept.picking;
  const pic = picture(d, width);
  const signature = JSON.stringify([d, pile, picked, busy, restore, picking, flat]);

  if (el.dataset.signature !== signature) {
    el.dataset.signature = signature;
    const name = pile ? words.pileName(ids.length, pile.left) : words.paperName(d);
    el.className = ['td-p', picked && 'td-on', pile && 'td-pile', picking && 'td-picking', busy && 'td-busy'].filter(Boolean).join(' ');
    el.dataset.id = d.id;
    if (busy) el.setAttribute('aria-busy', 'true');
    else el.removeAttribute('aria-busy');
    if (pile) el.dataset.pile = pile.day;
    else delete el.dataset.pile;
    // The papers under the top of a pile repeat it.
    if (pile && !pile.top) el.setAttribute('aria-hidden', 'true');
    else el.removeAttribute('aria-hidden');

    const press = (e) => {
      if (may('restore') && (kept.picking || e.metaKey || e.ctrlKey || e.shiftKey)) toggleAll(ids);
      else if (pile) layOut(pile.day);
      else grow(d.id, e.currentTarget);
    };
    const tab = el.querySelector('button')?.tabIndex ?? 0;
    const turn = h('div', { class: 'td-turn' },
      h('button', { type: 'button', class: 'td-face', 'aria-label': name, title: pile ? null : d.title, 'data-role': 'name', 'data-key': `name-${d.id}`, onclick: press }),
      restore && (!flat || picking) && h('button', {
        type: 'button', class: 'check td-ck', role: 'checkbox', 'aria-checked': String(picked),
        'aria-label': `Select ${pile ? name : d.title}`, 'data-key': `tick-${d.id}`, onclick: () => toggleAll(ids),
      }, icon('check', 's')),
      !flat && restore && h('button', {
        type: 'button', class: 'td-back', 'aria-label': `Put back ${d.title}`, 'aria-busy': busy ? 'true' : null,
        'aria-disabled': busy ? 'true' : null, 'data-key': `put-${d.id}`, onclick: (e) => {
          if (e.pointerType === 'mouse') holdButtons(e);
          putBack([d.id]);
        },
      }, busy && h('span', { class: 'spinner td-ring', 'aria-hidden': 'true' }), h('span', null, 'Put back')));
    // Drawn anew, such as when its pile opens out, a paper keeps the focus it had.
    const held = el.contains(document.activeElement) && document.activeElement.dataset.key;
    el.replaceChildren(turn);
    turn.querySelectorAll('button').forEach((b) => { b.tabIndex = tab; });
    if (held) turn.querySelector(`[data-key="${held}"]`)?.focus({ preventScroll: true });
    // The ring waits a moment, so that a quick answer shows none.
    if (busy) setTimeout(() => el.getAttribute('aria-busy') && el.classList.add('td-sending'), 150);
  }
  // Another view may have borrowed the picture.
  const face = el.querySelector('.td-face');
  if (pic.parentNode !== face) face.prepend(pic);
  return el;
}
