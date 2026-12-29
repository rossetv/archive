// What comes late on Filing's panel opens and closes at the page's own pace, and what was pressed stays where
// it is on screen while it does.
import { h } from '../dom.js';
import { still, zoomOf } from '../library/fly.js';

const PACE = { duration: 240, easing: 'cubic-bezier(0.2, 0.8, 0.2, 1)' };
// A press in one of these is held by the whole of it, as its own button may be gone or drawn anew.
const WHOLE = ['sb-options', 'sb-pairs', 'sb-foot'];
const LINES = '.p-filing .sheet-of ol > li';
const COLUMNS = '.p-filing .two.filing > *';

let pressed = () => null;
function note(e) {
  if (e.type === 'keydown' && e.key !== 'Enter' && e.key !== ' ') return;
  const at = e.target.closest?.(`${COLUMNS} *`);
  const line = at?.closest(LINES);
  const whole = at && WHOLE.find((c) => at.closest(`.${c}`));
  if (line) {
    const i = [...line.parentElement.children].indexOf(line);
    pressed = () => document.querySelectorAll(LINES)[i];
  } else if (whole) pressed = () => [...document.querySelectorAll(`.p-filing .${whole}`)].find((x) => x.getClientRects().length);
  else pressed = () => at;
}
addEventListener('click', note, true);
addEventListener('keydown', note, true);

// Call before the change; what it returns puts what was pressed back where it stood.
export function holder() {
  const top = pressed()?.getBoundingClientRect().top;
  return () => {
    const now = pressed();
    if (!now?.isConnected || !now.getClientRects().length) return;
    const box = now.closest(matchMedia('(width < 900px)').matches ? '.p-filing .spage' : COLUMNS);
    if (!box) return;
    // Where the band sticks, it lies over the top of what is scrolled.
    const band = box.closest('.p-filing').querySelector('.filed-box');
    const under = band && getComputedStyle(band).position === 'sticky' && band.getClientRects().length ? band.getBoundingClientRect().bottom : -Infinity;
    const by = (now.getBoundingClientRect().top - Math.max(top, under)) / zoomOf(now);
    if (Math.abs(by) < 1) return;
    // A column with little in it has nothing to scroll by until it is given the room.
    const short = box.scrollTop + by - (box.scrollHeight - box.clientHeight);
    if (short > 0 && by > 0) box.style.paddingBottom = `${parseFloat(getComputedStyle(box).paddingBottom) + short}px`;
    box.scrollTop += by;
  };
}

// Holds at each frame until the movement is over.
function follow(hold, done) {
  let moving = true;
  const step = () => {
    hold();
    if (moving) requestAnimationFrame(step);
  };
  done.catch(() => {}).then(() => { moving = false; });
  step();
}

// put() puts something on the page, or makes el taller, which opens from the height it had. Resolves once it is
// open.
export function open(el, put) {
  const hold = holder();
  const from = el.isConnected ? el.offsetHeight : 0;
  put();
  const to = el.offsetHeight;
  if (still() || to <= from) {
    follow(hold, Promise.resolve());
    return Promise.resolve();
  }
  el.style.overflow = 'hidden';
  const start = from ? { height: `${from}px` } : { height: '0px', minHeight: '0px', paddingBlock: '0px', opacity: 0 };
  const done = el.animate([start, { height: `${to}px` }], PACE).finished;
  follow(hold, done);
  return done.catch(() => {}).then(() => { el.style.overflow = ''; });
}

// take() takes el, or what is in it, off the page; a gap of its height then closes where it stood.
export function close(el, take) {
  const hold = holder();
  const height = el.offsetHeight;
  const gap = h('div', { class: 'sb-gap', 'aria-hidden': 'true' });
  if (!still() && height) el.after(gap);
  take();
  if (!gap.isConnected) { hold(); return; }
  const done = gap.animate([{ height: `${height}px` }, { height: '0px' }], PACE).finished;
  follow(hold, done);
  done.catch(() => {}).then(() => {
    gap.remove();
    for (const box of document.querySelectorAll(`${COLUMNS}, .p-filing .spage`)) box.style.paddingBottom = '';
    hold();
  });
}
