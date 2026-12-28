// How papers move. Each function returns a promise, settled at once where the reader asked for less motion.
const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
const token = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
const spring = () => token('--easing-spring') || 'ease-out';

const run = (el, frames, opts) => (still() || !el?.animate ? Promise.resolve() : el.animate(frames, opts).finished.then(() => {}, () => {}));
const rectOf = (x) => (x instanceof Element ? x.getBoundingClientRect() : x);

// The move that puts el over the box of other.
function over(el, other) {
  const a = el.getBoundingClientRect();
  const b = rectOf(other);
  return { translate: `${b.left - a.left}px ${b.top - a.top}px`, scale: `${b.width / a.width || 1} ${b.height / a.height || 1}`, transformOrigin: '0 0' };
}
const IN_PLACE = { translate: '0 0', scale: '1 1', transformOrigin: '0 0' };

export const growFrom = (el, from) => (from ? run(el, [over(el, from), IN_PLACE], { duration: 380, easing: spring() }) : Promise.resolve());

export const shrinkTo = (el, to) => (to ? run(el, [IN_PLACE, over(el, to)], { duration: 260, easing: 'cubic-bezier(.3,0,.2,1)', fill: 'forwards' }) : Promise.resolve());

// Each picture flies over its folder and slides into it, 80ms after the one before, 14 at most.
export function goHome(pictures, folderOf) {
  return Promise.all(pictures.slice(0, 14).map((el, i) => {
    const folder = folderOf(el);
    if (!folder) return Promise.resolve();
    const a = el.getBoundingClientRect();
    const b = folder.getBoundingClientRect();
    const across = b.left + b.width / 2 - (a.left + a.width / 2);
    const above = b.top - a.top - a.height / 2;
    return run(el, [
      { translate: '0 0', scale: '1', easing: 'cubic-bezier(.45,0,.2,1)' },
      { translate: `${across}px ${above}px`, scale: '0.5', offset: 0.62, easing: 'cubic-bezier(.4,0,.3,1)' },
      { translate: `${across}px ${above + b.height / 2}px`, scale: '0.2', opacity: 0 },
    ], { duration: 860, delay: 80 * i, fill: 'forwards' });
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
