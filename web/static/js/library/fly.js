// The Library's motion. With reduced motion asked for, each ends at once.

// What el is drawn at. What a script measures on screen is that much more than what it sets inside.
// Where the browser does not say it, it is its own zoom and each ancestor's. Ask once for all that share a parent.
export function zoomOf(el) {
  if (!el || el.currentCSSZoom !== undefined) return el?.currentCSSZoom || 1;
  let zoom = 1;
  for (let at = el; at; at = at.parentElement) zoom *= Number(getComputedStyle(at).zoom) || 1;
  return zoom;
}

// Lengths in ms and curves; a name of a token is read from the stylesheet as it is used.
export const MOTION = {
  // A folder, face or pile opens: each paper comes from its middle, `each` after the one before, `most` at most.
  open: { ms: 420, each: 16, most: 14, ease: '--easing-spring' },
  away: { ms: 320, ease: 'cubic-bezier(.4,0,.4,1)' },
  grow: { ms: 380, ease: '--easing-spring' },
  back: { ms: 260, ease: 'cubic-bezier(.3,0,.2,1)' },
  // Its place out of sight as a paper closes: it sinks and fades.
  sink: { ms: 260, by: 30, ease: 'cubic-bezier(.3,0,.2,1)' },
  beside: { ground: 240, words: 320 },
  turn: { ms: 240, by: 60, ease: '--easing-spring' },
  // The next page of the paper on show rises over the one before.
  leaf: { ms: 220, by: 24 },
  rise: { ms: 380, by: 24, ease: '--easing-spring' },
  // A copy goes in an arc: a question answered, papers moved.
  send: { ms: 480, ease: 'cubic-bezier(.3,.1,.3,1)' },
  arrive: { ms: 900, ease: 'cubic-bezier(.3,.1,.3,1)' },
  filed: { ms: 650, ease: 'cubic-bezier(.3,.1,.3,1)' },
  found: { ms: 200, ease: 'ease' },
};

export const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

const curve = (ease) => (ease.startsWith('--') ? getComputedStyle(document.documentElement).getPropertyValue(ease).trim() || 'ease-out' : ease);
const rectOf = (x) => (x?.getBoundingClientRect ? x.getBoundingClientRect() : x);

function run(el, frames, { ms, ease }, more) {
  if (still() || !el?.animate) return Promise.resolve();
  return el.animate(frames, { duration: ms, easing: curve(ease), ...more }).finished.then(() => {}, () => {});
}

// What moves el's middle to the middle of rect, and what scales it to rect's width.
function toward(el, rect, zoom = zoomOf(el)) {
  const box = el.getBoundingClientRect();
  return {
    translate: `${(rect.left + rect.width / 2 - box.left - box.width / 2) / zoom}px ${(rect.top + rect.height / 2 - box.top - box.height / 2) / zoom}px`,
    scale: String(rect.width / (box.width || 1)),
  };
}

const HOME = { translate: '0 0', scale: '1' };

// Each of els comes out from the middle of `from`, small to full size.
export function fly(els, from) {
  const rect = rectOf(from);
  if (!rect || still()) return Promise.resolve();
  const { ms, each, most, ease } = MOTION.open;
  const zoom = zoomOf(els[0]);
  return Promise.all([...els].map((el, i) => {
    const { translate } = toward(el, rect, zoom);
    return run(el, [{ translate, scale: '.2', opacity: 0 }, { opacity: 1, offset: 0.25 }, { ...HOME, opacity: 1 }], { ms, ease }, { delay: Math.min(i, most) * each, fill: 'backwards' });
  })).then(() => {});
}

// A copy of el goes to `to` and is gone.
export function send(el, to, motion = MOTION.send) {
  const rect = rectOf(to);
  if (!el || !rect || still()) return Promise.resolve();
  const box = el.getBoundingClientRect();
  const copy = el.cloneNode(true);
  copy.removeAttribute('id');
  copy.removeAttribute('data-id');
  copy.removeAttribute('data-nav');
  copy.inert = true;
  copy.setAttribute('aria-hidden', 'true');
  Object.assign(copy.style, { position: 'fixed', top: `${box.top}px`, left: `${box.left}px`, width: `${box.width}px`, height: `${box.height}px`, margin: '0', zIndex: '1000', pointerEvents: 'none', transformOrigin: '50% 50%' });
  document.body.append(copy);
  // Half as wide as where it goes, so that it ends inside it.
  const end = toward(copy, rect);
  end.scale = String(Number(end.scale) / 2);
  // Raised half way, which makes it an arc.
  const [x, y] = end.translate.split(' ').map(parseFloat);
  const half = { translate: `${x / 2}px ${y / 2 - Math.min(120, Math.abs(x) / 3)}px`, scale: String((1 + Number(end.scale)) / 2) };
  return run(copy, [{ ...HOME, opacity: 1 }, { ...half, opacity: 1 }, { ...end, opacity: 1, offset: 0.92 }, { ...end, opacity: 0 }], motion, { fill: 'forwards' }).finally(() => copy.remove());
}

// el grows from the place `from` to its own.
export function grow(el, from) {
  const rect = rectOf(from);
  if (!rect || still()) return Promise.resolve();
  return run(el, [toward(el, rect), HOME], MOTION.grow, { fill: 'backwards' });
}

// el goes back to the place `to`, and stays there until whoever asked takes it away.
export function shrink(el, to) {
  const rect = rectOf(to);
  if (!el || !rect || still()) return Promise.resolve();
  return run(el, [HOME, toward(el, rect)], MOTION.back, { fill: 'forwards' });
}
