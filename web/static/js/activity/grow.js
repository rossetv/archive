// A thing on the desk grows open from its own place, over the desk, and goes back to it: a panel laid over the desk,
// or, for the pile, the thing itself, which stays where it is in the document. Which is open, and history, is
// activity.js's.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { pictureOf, rect, slide, spring, still, zoomOf } from './motion.js';

const OPEN_MS = 400;
const CLOSE_MS = 280;
const BACK = 'cubic-bezier(.3, .1, .2, 1)';

const TABBED = 'a[href], button:not(:disabled), input:not(:disabled, [type=hidden]), select:not(:disabled), textarea:not(:disabled), [tabindex]';

// The rectangle a, as a cut into one that stands at b and is drawn zoom times as large.
const hole = (a, b, zoom) => `inset(${[a.top - b.top, b.right - a.right, b.bottom - a.bottom, a.left - b.left].map((n) => `${Math.max(0, n) / zoom}px`).join(' ')} round 14px)`;
const whole = (el) => `inset(0px round ${getComputedStyle(el).borderTopLeftRadius || '0px'})`;

// The picture that is in both sizes: marked with data-big, else the page or the envelope of what lies on the desk.
const pictured = (el) => (el?.matches('[data-big], .dk-pg, .dk-env') ? el : el?.querySelector('[data-big], .dk-pg, .dk-env'));
const seen = (el) => el?.isConnected && el.getClientRects().length > 0;

function trap(e, box) {
  if (e.key !== 'Tab') return;
  const all = [...box.querySelectorAll(TABBED)].filter((el) => el.tabIndex >= 0 && seen(el) && !el.closest('[inert]'));
  if (!all.length) { e.preventDefault(); return; }
  const i = all.indexOf(document.activeElement);
  // Within a date it goes from the day to the month.
  if (all[i]?.type === 'date') return;
  // Every step, as Safari by itself passes over buttons and leaves the panel.
  e.preventDefault();
  all.at(e.shiftKey ? Math.max(i, 0) - 1 : (i + 1) % all.length).focus();
}

// The second click of a double click that opened something is not a press beside it.
const scrim = (shut) => h('div', { class: 'dk-dim', onclick: (e) => { if (e.detail < 2) shut(); } });
const cross = (shut) => h('button', { type: 'button', class: 'icon-btn dk-x', 'data-f': 'close', 'aria-label': 'Close', onclick: () => shut() }, icon('close'));

// What a thing grows into. body is for the part to fill, and the cross stands beside it.
export function panel({ kind, label, shut }) {
  const dim = scrim(shut);
  const body = h('div', { class: 'dk-body' });
  const box = h('section', { class: `dk-open of-${kind}`, role: 'dialog', 'aria-modal': 'true', 'aria-label': label, tabindex: '-1' }, body, cross(shut));
  box.addEventListener('keydown', (e) => trap(e, box));
  return { layer: h('div', { class: 'dk-layer' }, dim, box), dim, box, body };
}

function uncover(view, a, page) {
  const { box, dim } = view;
  view.moves = [dim.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 240 })];
  if (a) view.moves.push(box.animate([{ clipPath: hole(a, rect(box), zoomOf(box)) }, { clipPath: whole(box) }], { duration: OPEN_MS, easing: spring() }));
  const big = page && pictured(box);
  if (big) view.moves.push(slide(big, page, OPEN_MS));
}

// Takes picture, which shows box as it was open, back to the rectangle b.
function cover(picture, at, b, dim, done) {
  const edge = whole(picture);
  dim.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 260, fill: 'forwards' });
  picture.animate(b
    ? [{ clipPath: edge, opacity: 1 }, { opacity: 1, offset: 0.6 }, { clipPath: hole(b, at, zoomOf(picture)), opacity: 0 }]
    : [{ opacity: 1 }, { opacity: 0 }], { duration: CLOSE_MS, easing: BACK, fill: 'forwards' }).finished.catch(() => {}).finally(done);
}

const stop = (view) => { for (const a of view.moves ?? []) a?.cancel(); };

// view: of panel(), on the page and filled. from: what it grows from; without it, it is simply there.
// over: it takes the place of an open one of the same size, so that only the picture moves.
export function grow(view, from, { over = false } = {}) {
  if (still.matches || !seen(from)) return;
  const page = pictured(from);
  uncover(view, over ? null : rect(from), page && rect(page));
}

export function shrink(view, to, { over = false, atOnce = false } = {}) {
  const { layer, box, dim } = view;
  stop(view);
  if (atOnce || still.matches) { layer.remove(); return; }
  const at = rect(box);
  layer.classList.add('leaving');
  layer.inert = true;
  // Gone for whoever cannot see it leave.
  layer.setAttribute('aria-hidden', 'true');
  for (const el of [box, ...layer.querySelectorAll('[id], [role]')]) { el.removeAttribute('id'); el.removeAttribute('role'); }
  cover(box, at, !over && seen(to) ? rect(to) : null, dim, () => layer.remove());
}

// The same for a thing that grows where it stands. change() gives it its other layout. It is never moved in the
// document, nor out of sight between, so a field in it keeps its text, its focus and its cursor.
export function growInPlace(box, { label, shut, still: quiet = false }, change) {
  const page = seen(box) ? pictured(box) ?? box : null;
  const a = page && rect(page);
  const dim = scrim(shut);
  const x = cross(shut);
  const keys = (e) => trap(e, box);
  box.before(dim);
  box.append(x);
  box.classList.add('dk-grown');
  for (const [name, value] of [['role', 'dialog'], ['aria-modal', 'true'], ['aria-label', label], ['tabindex', '-1']]) box.setAttribute(name, value);
  box.addEventListener('keydown', keys);
  change();
  const view = { box, dim, x, keys };
  if (!quiet && !still.matches && a) uncover(view, a, a);
  return view;
}

export function shrinkInPlace({ box, dim, x, keys, moves }, change, { atOnce = false } = {}) {
  stop({ moves });
  const at = rect(box);
  const picture = !atOnce && !still.matches && pictureOf(box, (copy) => { copy.classList.add('leaving'); box.after(copy); });
  box.removeEventListener('keydown', keys);
  for (const name of ['role', 'aria-modal', 'aria-label', 'tabindex']) box.removeAttribute(name);
  box.classList.remove('dk-grown');
  x.remove();
  change();
  if (!picture) { dim.remove(); return; }
  dim.style.pointerEvents = 'none';
  const to = pictured(box) ?? box;
  cover(picture, at, seen(to) ? rect(to) : null, dim, () => { picture.remove(); dim.remove(); });
}
