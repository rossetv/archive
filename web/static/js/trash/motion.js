// How papers move. Each function returns a promise, settled at once where the reader asked for less motion.
import { h } from '../dom.js';
const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
const token = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
const spring = () => token('--easing-spring') || 'ease-out';

const run = (el, frames, opts) => (still() || !el?.animate ? Promise.resolve() : el.animate(frames, opts).finished.then(() => {}, () => {}));
const rectOf = (x) => (x instanceof Element ? x.getBoundingClientRect() : x);

// How many times larger an element shows than its own lengths say. Not by currentCSSZoom, which some WebKit lacks.
export function zoomOf(el) {
  let zoom = 1;
  for (let n = el; n; n = n.parentElement) zoom *= Number(getComputedStyle(n).zoom) || 1;
  return zoom;
}

// The move that puts el over the box of other. A distance measured on screen is too long inside what a large window
// has grown.
function over(el, other) {
  const a = el.getBoundingClientRect();
  const b = rectOf(other);
  const zoom = zoomOf(el);
  return { translate: `${(b.left - a.left) / zoom}px ${(b.top - a.top) / zoom}px`, scale: `${b.width / a.width || 1} ${b.height / a.height || 1}`, transformOrigin: '0 0' };
}
const IN_PLACE = { translate: '0 0', scale: '1 1', transformOrigin: '0 0' };

export const growFrom = (el, from) => (from ? run(el, [over(el, from), IN_PLACE], { duration: 380, easing: spring() }) : Promise.resolve());

let shrinking = Promise.resolve();
export const shrinkTo = (el, to) => (shrinking = to ? run(el, [IN_PLACE, over(el, to)], { duration: 260, easing: 'cubic-bezier(.3,0,.2,1)', fill: 'forwards' }) : Promise.resolve());
// Resolves once a grown paper on its way back is in its place.
export const shrunk = () => shrinking;

// Leans a folder open to take a paper, and keeps it so where the row draws its card anew meanwhile. Returns how to
// shut it again. flyer: the paper on its way in, which moves along to the new card.
function lean(fold, flyer) {
  const row = fold.parentElement;
  const card = () => (fold.isConnected ? fold : row?.querySelector(`[data-c="${fold.dataset.c}"]`));
  const open = () => {
    const art = card()?.querySelector('.art-bigfold');
    if (!art) return;
    if (!art.classList.contains('art-open')) art.classList.add('art-open');
    if (flyer && flyer.parentElement !== art) art.append(flyer);
  };
  const watch = new MutationObserver(open);
  if (row) watch.observe(row, { subtree: true, childList: true, attributes: true, attributeFilter: ['class'] });
  open();
  return () => {
    watch.disconnect();
    card()?.querySelector('.art-bigfold')?.classList.remove('art-open');
  };
}

// One paper: a picture of it flies over its folder and slides down inside, behind the folder's front.
async function fly(el, fold, delay) {
  const art = fold.querySelector('.art-bigfold');
  if (!art) return;
  // Nothing travels: the folder only shows its edge for a moment.
  if (still() || !el.animate) {
    const shut = lean(fold);
    setTimeout(shut, 900);
    return;
  }
  const sheet = el.querySelector('.td-face') || el;
  const a = sheet.getBoundingClientRect();
  const f = art.getBoundingClientRect();
  if (!a.width || !f.width) return;
  const src = (sheet.matches('img') ? sheet : sheet.querySelector('img'))?.src;
  const zoom = zoomOf(art);
  const flyer = h(src ? 'img' : 'div', {
    class: 'td-flyer', ...(src && { src, alt: '' }),
    style: { left: `${(a.left - f.left) / zoom}px`, top: `${(a.top - f.top) / zoom}px`, width: `${a.width / zoom}px`, height: `${a.height / zoom}px` },
  });
  el.style.visibility = 'hidden';
  art.append(flyer);
  const scale = (f.width * 0.78) / a.width;
  const across = f.left + f.width * 0.11 - a.left;
  const above = f.top + f.height * 0.3 - a.height * scale * 0.78 - a.top;
  const inside = f.top + f.height * 0.1 - a.top;
  // What would show under the folder is cut away.
  const cut = Math.max(0, 1 - (f.height * 0.86) / (a.height * scale)) * 100;
  const flight = flyer.animate([
    { transform: 'none', clipPath: 'inset(0 0 0% 0)', easing: 'cubic-bezier(.45,0,.2,1)' },
    { transform: `translate(${across / zoom}px, ${above / zoom}px) scale(${scale}) rotate(-2deg)`, clipPath: 'inset(0 0 0% 0)', offset: 0.62, easing: 'cubic-bezier(.4,0,.3,1)' },
    { transform: `translate(${across / zoom}px, ${inside / zoom}px) scale(${scale})`, clipPath: `inset(0 0 ${cut}% 0)` },
  ], { duration: 860, delay, fill: 'both' });
  let shut;
  const opening = setTimeout(() => { shut = lean(fold, flyer); }, delay + 250);
  await flight.finished.then(() => {}, () => {});
  clearTimeout(opening);
  shut?.();
  flyer.remove();
}

// Each picture flies home, 80ms after the one before, 14 at most.
export function goHome(pictures, folderOf) {
  return Promise.all(pictures.slice(0, 14).map((el, i) => {
    const folder = folderOf(el);
    return folder ? fly(el, folder, 80 * i) : Promise.resolve();
  }));
}

// Deleted: along the tray and out at its end.
export const drift = (els) => Promise.all(els.filter(Boolean).map((el) => run(el, [
  { translate: '0 0', opacity: 1 },
  { opacity: 1, offset: 0.375 },
  { translate: '120px 0', opacity: 0 },
], { duration: 800, easing: token('--easing-in') || 'ease-in', fill: 'forwards' })));

// From place to place: els are measured, change() redraws, and those with the same data-id move from where they were.
export async function step(els, change) {
  const before = new Map(still() ? [] : els.filter(Boolean).map((el) => [el.dataset.id, el.getBoundingClientRect()]));
  await change();
  await Promise.all([...before].map(([id, rect]) => {
    const el = document.querySelector(`.td-p[data-id="${id}"]`);
    return el ? run(el, [over(el, rect), IN_PLACE], { duration: 620, easing: spring() }) : null;
  }));
}
