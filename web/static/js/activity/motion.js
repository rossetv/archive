// How things on the desk move: where each was, and where it is now. With reduced motion they stand there at once.
export const still = matchMedia('(prefers-reduced-motion: reduce)');

export const spring = () => getComputedStyle(document.documentElement).getPropertyValue('--easing-spring').trim() || 'ease-out';
export const rect = (el) => el.getBoundingClientRect();

// What el is drawn at. What a script measures on screen is that much more than what it sets inside.
export const zoomOf = (el) => el?.currentCSSZoom || 1;

// Lets el come from the rectangle it had, or that another thing has, to where it stands.
export function slide(el, from, ms = 420) {
  if (still.matches) return undefined;
  const to = rect(el);
  if (!to.width || !from.width) return undefined;
  const size = from.width / to.width;
  const pinned = Math.abs(size - 1) > 0.001 ? { transformOrigin: '0 0' } : {};
  const zoom = zoomOf(el);
  return el.animate([
    { ...pinned, transform: `translate(${(from.left - to.left) / zoom}px, ${(from.top - to.top) / zoom}px) scale(${size})` },
    { ...pinned, transform: 'none' },
  ], { duration: ms, easing: spring() });
}

// Runs change, and lets every thing in root named by data-k that has moved slide to its new place, a new one come
// in, and one that lies at another angle (.dk-turn, whose thing says it in data-r) turn. root is asked for again after.
export function flip(change, root = () => document.querySelector('#page .dk-desk')) {
  if (still.matches) { change(); return; }
  const things = () => [...(root()?.querySelectorAll('[data-k]') ?? [])].filter((el) => el.getClientRects().length);
  const was = new Map(things().map((el) => [el.dataset.k, [rect(el), el.dataset.r]]));
  change();
  for (const el of things()) {
    const [from, angle] = was.get(el.dataset.k) ?? [];
    if (!from) {
      // On a desk that was empty nothing is new.
      if (was.size) el.animate([{ opacity: 0, transform: 'translateY(10px)' }, { opacity: 1, transform: 'none' }], { duration: 300, easing: spring() });
      continue;
    }
    const to = rect(el);
    if (Math.abs(from.left - to.left) + Math.abs(from.top - to.top) + Math.abs(from.width - to.width) > 1) slide(el, from, 520);
    const turn = el.querySelector('.dk-turn');
    if (turn && angle !== undefined && angle !== el.dataset.r) turn.animate([{ rotate: `${angle}deg` }, { rotate: `${el.dataset.r}deg` }], { duration: 420, easing: spring() });
  }
}

// A picture of el that takes no part in the page; put lays it down.
export function pictureOf(el, put) {
  const copy = el.cloneNode(true);
  copy.inert = true;
  copy.setAttribute('aria-hidden', 'true');
  for (const n of [copy, ...copy.querySelectorAll('*')]) for (const name of ['id', 'role', 'data-k', 'data-f', 'data-key', 'data-main', 'name', 'autofocus']) n.removeAttribute(name);
  put(copy);
  // Laid outside what made el large, it is made as large itself, and placed by what was measured on screen.
  const zoom = zoomOf(el);
  // The copy is asked, as what it lies in may have no box of its own, which says 1.
  if (zoom !== zoomOf(copy)) {
    copy.style.zoom = zoom;
    for (const side of ['left', 'top', 'width']) if (copy.style[side]) copy.style[side] = `${parseFloat(copy.style[side]) / zoom}px`;
    // What bounds its lettering went by where it lay.
    const lettered = (root) => [root, ...root.querySelectorAll('*')].filter((n) => n.matches('.dk-env, .rv-page'));
    const bounded = lettered(copy);
    lettered(el).forEach((n, i) => bounded[i].style.setProperty('--cq-max', getComputedStyle(n).getPropertyValue('--cq-max')));
  }
  // A copy starts a box's scrolling over, and scrolls only where it lies.
  const copies = copy.querySelectorAll('*');
  [...el.querySelectorAll('*')].forEach((n, i) => {
    if (n.scrollTop || n.scrollLeft) Object.assign(copies[i], { scrollTop: n.scrollTop, scrollLeft: n.scrollLeft });
  });
  return copy;
}

function leave(from, frames, timing) {
  const at = rect(from);
  const copy = pictureOf(from, (picture) => {
    picture.classList.add('dk-fly');
    Object.assign(picture.style, { left: `${at.left}px`, top: `${at.top}px`, width: `${at.width}px` });
    document.body.append(picture);
  });
  return copy.animate(frames(at), timing).finished.catch(() => {}).finally(() => copy.remove());
}

// A picture of from flies to `to`, such as the mark of a message, and is gone there. Both have to be on the page.
export function fly(from, to, end = 0.2) {
  if (!from?.isConnected || !to?.isConnected || still.matches) return undefined;
  const there = rect(to);
  const zoom = zoomOf(from);
  return leave(from, (at) => {
    const size = there.width * 0.62 / at.width;
    const x = (there.left + there.width * 0.19 - at.left) / zoom;
    const y = (there.top - at.top) / zoom - 6;
    return [
      { transform: 'none', opacity: 1 },
      { transform: `translate(${x * 0.7}px, ${y * 0.62}px) scale(${0.45 + size / 2}) rotate(3deg)`, opacity: 1, offset: 0.55 },
      { transform: `translate(${x}px, ${y}px) scale(${size})`, opacity: end },
    ];
  }, { duration: 620, easing: 'cubic-bezier(.4, .1, .3, 1)' });
}

// A picture of from goes left and fades: skipped, or thrown away. To be called while it is still there.
export function away(from) {
  if (!from?.isConnected || still.matches) return undefined;
  return leave(from, () => [{ transform: 'none', opacity: 1 }, { transform: 'translate(-70px, 24px) rotate(-5deg)', opacity: 0 }], { duration: 280, easing: 'ease-out' });
}
