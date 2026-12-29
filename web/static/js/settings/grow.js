// A tile grows into its panel from where it stands, and shrinks back into its place. What is on both, marked with the
// same data-fly, travels between them instead of fading out here and in there.
//
// In a very large window the board and the panel are zoomed, the panel's shell excepted: what is measured on screen,
// and the shell's own place, are that much more than what is set on anything zoomed.
import { h } from '../dom.js';
import { zoomOf } from '../library/fly.js';

const OPEN_MS = 420;
const CLOSE_MS = 340;
const TOP = 76; // under the app's bar
const GAP = 24;

export const phone = matchMedia('(width < 700px)');
const reduced = matchMedia('(prefers-reduced-motion: reduce)');
const spring = () => getComputedStyle(document.documentElement).getPropertyValue('--easing-spring').trim() || 'ease-out';

const box = (el) => { const r = el.getBoundingClientRect(); return { left: r.left, top: r.top, width: r.width, height: r.height }; };
const px = (r) => ({ left: `${r.left}px`, top: `${r.top}px`, width: `${r.width}px`, height: `${r.height}px` });
// Where the panel stands, its margin for the messages included, which a flight takes over.
const stands = (el) => ({ ...px(box(el)), marginTop: '0px', maxHeight: 'none', borderRadius: getComputedStyle(el).borderRadius });
const corner = (tile) => `${parseFloat(getComputedStyle(tile).borderTopLeftRadius) * zoomOf(tile)}px`;

export function place({ width, height }, zoom = 1) {
  if (phone.matches) return { left: 0, top: 0, width: innerWidth, height: innerHeight };
  const w = Math.min(width * zoom, innerWidth - 2 * GAP);
  const room = innerHeight - TOP - GAP;
  const tall = Math.min(height * zoom, room);
  return { left: (innerWidth - w) / 2, top: TOP + Math.max(0, (room - tall) / 2), width: w, height: tall };
}

export function fit(view) {
  const zoom = zoomOf(view.face);
  const to = place(view.size(), zoom);
  Object.assign(view.shell.style, px(to));
  // The stylesheet moves the panel down from here to clear the messages.
  view.shell.style.setProperty('--panel-top', `${to.top}px`);
  // A phone's panel is as wide as the window, but nothing shows in the room the page keeps for its scrollbar.
  const width = Math.min(to.width, document.documentElement.getBoundingClientRect().width);
  Object.assign(view.face.style, { width: `${width / zoom}px`, height: `${to.height / zoom}px` });
  return to;
}

function fly(view, from, to, clip, ms, root) {
  const flights = [];
  const layer = h('div', { class: ['sb-flight', root], 'aria-hidden': 'true' });
  view.stage.append(layer);
  const seen = new Set();
  // What a panel has not shown yet neither leaves nor arrives.
  const shown = (where) => [...where.querySelectorAll('[data-fly]')].filter((x) => !x.closest('.coming'));
  const there = shown(to);
  for (const a of shown(from)) {
    const b = !seen.has(a.dataset.fly) && there.find((x) => x.dataset.fly === a.dataset.fly);
    if (!b) continue;
    seen.add(a.dataset.fly);
    const [ra, rb] = [a, b].map((x) => x.getBoundingClientRect());
    if (!ra.width || !rb.width || [ra, rb].some((r) => r.bottom < clip.top || r.top > clip.top + clip.height)) continue;
    // Tilted things measure larger than they are, so their own size decides the scale.
    const k = b.offsetWidth / a.offsetWidth || rb.width / ra.width;
    // Not rounded, or a line of words that just fits would break.
    const exact = getComputedStyle(a);
    const zoom = zoomOf(a);
    const copy = a.cloneNode(true);
    copy.classList.add('flying');
    Object.assign(copy.style, {
      zoom,
      left: `${(ra.left + ra.width / 2) / zoom - a.offsetWidth / 2}px`, top: `${(ra.top + ra.height / 2) / zoom - a.offsetHeight / 2}px`,
      width: exact.width === 'auto' ? `${a.offsetWidth}px` : exact.width, height: exact.height === 'auto' ? `${a.offsetHeight}px` : exact.height, margin: '0', right: 'auto', bottom: 'auto',
    });
    layer.append(copy);
    const own = exact.transform === 'none' ? '' : exact.transform;
    const dx = (rb.left + rb.width / 2 - ra.left - ra.width / 2) / zoom;
    const dy = (rb.top + rb.height / 2 - ra.top - ra.height / 2) / zoom;
    a.style.visibility = b.style.visibility = 'hidden';
    copy.animate([{ transform: `translate(0, 0) scale(1) ${own}` }, { transform: `translate(${dx}px, ${dy}px) scale(${k}) ${own}` }], { duration: ms, easing: spring(), fill: 'both' });
    flights.push(a, b);
  }
  return () => {
    layer.remove();
    for (const el of flights) el.style.visibility = '';
  };
}

// The tile's look, laid over the panel while the one becomes the other. In a box with the board's root, for its styles.
function ghost(tile) {
  const g = tile.cloneNode(true);
  g.classList.add('shade');
  g.classList.remove('away');
  Object.assign(g.style, { zoom: zoomOf(tile), width: `${tile.offsetWidth}px`, height: `${tile.offsetHeight}px` });
  const root = h('div', { class: 'sb-flight sboard', 'aria-hidden': 'true' }, g);
  root.inert = true;
  return { root, g };
}

// view: { stage, scrim, shell, face, size(), area }, on the stage already. tile: where it grows from.
export function grow(view, tile) {
  fit(view);
  view.tile = tile;
  if (reduced.matches) {
    tile.classList.add('away');
    view.shell.animate([{ opacity: 0 }, { opacity: 1 }], 150);
    view.land = () => {};
    return;
  }
  const from = box(tile);
  const edge = corner(tile);
  // What flies is hidden on the tile, and so in its copy.
  const land = fly(view, tile, view.face, box(view.shell), OPEN_MS, `sboard t-${view.area}`);
  const to = stands(view.shell);
  // At its last height from the start, or a field given the keyboard meanwhile is scrolled to as if there were no room.
  view.face.style.maxHeight = `${box(view.shell).height / zoomOf(view.face)}px`;
  const { root, g } = ghost(tile);
  view.shell.append(root);
  tile.classList.add('away');
  const anims = [
    view.shell.animate([{ ...px(from), marginTop: '0px', maxHeight: 'none', borderRadius: edge }, to], { duration: OPEN_MS, easing: spring() }),
    g.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 130, fill: 'forwards' }),
    view.face.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 200, delay: 90, fill: 'backwards' }),
    view.scrim.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 240 }),
  ];
  // Runs once: when it has grown, or when it is closed before that.
  view.land = () => {
    view.land = () => {};
    for (const a of anims) a.finish();
    root.remove();
    view.face.style.maxHeight = '';
    land();
  };
  anims[0].finished.then(() => view.land(), () => {});
}

// done runs once the panel is gone and the tile stands there again.
export function shrink(view, atOnce, done) {
  const { shell, scrim, face, tile } = view;
  view.land();
  const end = () => {
    shell.remove();
    scrim.remove();
    tile.classList.remove('away');
    done();
  };
  // Its margin for the messages stays while it leaves, or it would jump before it flies.
  const { marginTop, maxHeight } = getComputedStyle(shell);
  Object.assign(shell.style, { marginTop, maxHeight });
  shell.classList.add('leaving');
  shell.inert = true;
  if (atOnce || reduced.matches || !tile.isConnected) { end(); return; }
  const from = stands(shell);
  const to = box(tile);
  const edge = corner(tile);
  const land = fly(view, face, tile, box(shell), CLOSE_MS, `spanel p-${view.area}`);
  const { root, g } = ghost(tile);
  shell.append(root);
  scrim.style.pointerEvents = 'none';
  face.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 120, fill: 'forwards' });
  g.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 160, delay: 80, fill: 'both' });
  scrim.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 240, fill: 'forwards' });
  shell.animate([from, { ...px(to), marginTop: '0px', maxHeight: 'none', borderRadius: edge }], { duration: CLOSE_MS, easing: spring(), fill: 'forwards' })
    .finished.then(() => { land(); end(); }, () => {});
}
