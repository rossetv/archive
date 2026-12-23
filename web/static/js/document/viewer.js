// The pages over the whole screen, to read them closely.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { sheet } from '../sheet.js';
import { pageSrc, pageWidth, sharpen, widthOf } from '../common.js';
import { st } from './state.js';

const STEP = 1.5;
const LINE = 40;
// A window too low to read a whole page in, such as a phone's on its side.
// Asked anew each time: WebKit brings a kept query up to date only after telling of the resize.
const low = () => matchMedia('(orientation: landscape) and (height < 500px)').matches;
const span = (t) => Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY);
const middle = (t) => [(t[0].clientX + t[1].clientX) / 2, (t[0].clientY + t[1].clientY) / 2];

// The address of page n for a picture css pixels wide.
const pageAddress = (n, css, atLeast) => pageSrc(st.doc.id, n, Math.max(pageWidth(css), atLeast, st.pages.at(n).width));

// Puts an image into box once it can be painted; what is there already stays until then.
function picture(box, src, alt, loaded) {
  box.dataset.want = src;
  box.querySelector('.page-wait, .page-fail')?.remove();
  const settle = (node) => {
    if (box.dataset.want !== src) return;
    box.removeAttribute('aria-busy');
    clear(box).append(node);
    if (node.nodeName === 'IMG') loaded(node);
  };
  const img = h('img', { alt, decoding: 'async' });
  box.setAttribute('aria-busy', 'true');
  box.append(h('div', { class: 'page-wait' }, h('span', { class: 'spinner big' })));
  img.onload = () => {
    // The image may be given a sharper source later, which is not a new page.
    img.onload = img.onerror = null;
    img.decode().catch(() => {}).then(() => settle(img));
  };
  img.onerror = () => settle(h('div', { class: 'page-fail', role: 'alert' },
    h('p', null, 'This page couldn’t be shown.'),
    h('button', { type: 'button', class: 'btn small', onclick: () => picture(box, src, alt, loaded) }, 'Try again')));
  img.src = src;
}

// A quick sideways flick of one finger: 1 for the next page, -1 for the one before.
function onSwipe(el, go) {
  let from = null;
  el.addEventListener('touchstart', (e) => { from = e.touches.length === 1 ? e.touches[0] : null; }, { passive: true });
  el.addEventListener('touchend', (e) => {
    if (!from || e.touches.length) return;
    const dx = e.changedTouches[0].clientX - from.clientX;
    const dy = e.changedTouches[0].clientY - from.clientY;
    from = null;
    // On a page zoomed by the browser the same flick pans.
    if (Math.abs(dx) > 50 && Math.abs(dx) > 2 * Math.abs(dy) && (window.visualViewport?.scale ?? 1) < 1.05) go(dx < 0 ? 1 : -1);
  }, { passive: true });
}

// onClose is told the page that was being read. shown is the picture on the document page, if it has one.
export function openViewer({ page, pages, shown, onClose }) {
  let n = page;
  // Height over width of the last page seen, which one not yet seen most likely shares.
  let shape = shown?.naturalHeight / shown?.naturalWidth || 0;
  let zoom = 1;
  let img = null;
  const box = h('div', { class: ['viewer-page', st.doc.photo && 'photo'] });
  const stage = h('div', { class: 'viewer-stage', tabindex: '0' }, box);
  const count = h('span', { class: 'count', role: 'status' });
  const tool = (label, content, fn) => h('button', { type: 'button', class: 'tool', 'aria-label': label, onclick: fn }, content);
  // A button switched off drops the focus, and the keys with it.
  const enable = (button, on) => {
    if (!on && document.activeElement === button) stage.focus({ preventScroll: true });
    button.disabled = !on;
  };
  const prev = tool('Previous page', icon('chevron-left'), () => go(n - 1));
  const next = tool('Next page', icon('chevron-right'), () => go(n + 1));
  const out = tool('Zoom out', '−', () => step(1 / STEP));
  const inn = tool('Zoom in', icon('plus'), () => step(STEP));
  const level = tool('', '', () => zoomTo(1));
  level.classList.add('zoom');
  const say = (ratio) => {
    level.textContent = `${Math.round(ratio * 100)}%`;
    level.setAttribute('aria-label', `${level.textContent}, fit the page`);
  };
  const close = tool('Close', icon('close'), () => view.close());
  close.classList.add('viewer-close', 'glass', 'dense');
  const content = h('div', { class: 'viewer' }, stage, h('div', { class: 'bar glass dense fit' },
    pages > 1 && [prev, count, next, h('span', { class: 'sep' })], out, level, inn), close);
  const view = sheet(content, { label: 'Full screen', onClose: () => { removeEventListener('resize', resized); onClose(n); } });
  view.panel.classList.add('viewer-panel');

  // The width at which the whole page is on screen. A receipt would be a thin strip there, and so would
  // any page in a low window: those are shown by a comfortable reading width and scrolled.
  const widest = (ratio, own) => {
    if (2 * ratio > 5) return Math.min(stage.clientWidth, own, 640);
    return Math.min(stage.clientWidth, low() ? 700 : ratio ? stage.clientHeight / ratio : Infinity);
  };
  const whole = () => widest(img.naturalHeight / img.naturalWidth, img.naturalWidth);
  const most = () => Math.max(4, 2 * stage.clientWidth / whole());

  // How far out it goes: in a low window, where it opens wider than that, to the whole page.
  const least = () => (low() ? Math.min(1, stage.clientHeight * img.naturalWidth / img.naturalHeight / whole()) : 1);
  // The zoom on screen. The one chosen is kept, so that a screen turned and turned back shows the same.
  const zoomed = () => (img ? Math.max(zoom, least()) : zoom);

  function fit() {
    if (!img?.isConnected) return;
    img.style.width = whole() * zoomed() + 'px';
    say(zoomed());
    enable(out, zoomed() > least());
    enable(inn, zoomed() < most());
    stage.classList.toggle('scrolls', stage.scrollHeight > stage.clientHeight || stage.scrollWidth > stage.clientWidth);
    // Zoomed, the sharpest there is, so that a pinch does not fetch each step on its way.
    sharpen(img, img.clientWidth, fit, zoomed() > 1 ? 2400 : undefined);
  }

  function step(by) {
    if (!img?.isConnected) return;
    const from = zoomed();
    const to = from * by;
    // The size the page opens at is a stop on the way.
    zoomTo((from - 1) * (to - 1) < 0 || Math.abs(to - 1) < 0.01 ? 1 : to);
  }

  // How far into the picture the stage's top left corner is, as fractions, which a turned screen keeps.
  let place = [0, 0];
  stage.addEventListener('scroll', () => {
    // A screen with the whole page on it has no place of its own to remember.
    if (img && (stage.scrollHeight > stage.clientHeight || stage.scrollWidth > stage.clientWidth)) {
      place = [stage.scrollLeft / img.offsetWidth, stage.scrollTop / img.offsetHeight];
    }
  });
  function resized() {
    const [x, y] = place;
    fit();
    if (!img?.isConnected) return;
    stage.scrollLeft = x * img.offsetWidth;
    stage.scrollTop = y * img.offsetHeight;
  }

  // Zooms about a point of the screen, so that what is under it stays there.
  function zoomTo(to, x, y) {
    if (!img?.isConnected) return;
    const s = stage.getBoundingClientRect();
    const at = [x ?? s.left + s.width / 2, y ?? s.top + s.height / 2];
    const was = img.getBoundingClientRect();
    const rx = (at[0] - was.left) / was.width;
    const ry = (at[1] - was.top) / was.height;
    zoom = Math.min(Math.max(to, least()), most());
    fit();
    const now = img.getBoundingClientRect();
    stage.scrollLeft += now.left + rx * now.width - at[0];
    stage.scrollTop += now.top + ry * now.height - at[1];
  }

  function go(to) {
    if (to < 1 || to > pages) return;
    n = to;
    zoom = 1;
    img = null;
    count.textContent = `${n} of ${pages}`;
    say(1);
    enable(prev, n > 1);
    enable(next, n < pages);
    enable(out, false);
    enable(inn, false);
    stage.classList.remove('scrolls');
    // No narrower than the document page asks, which would want this page next.
    picture(box, pageAddress(n, widest(st.pages.at(n).ratio ?? shape, stage.clientWidth), widthOf(shown)), `Page ${n} of ${pages}`, (loaded) => {
      img = loaded;
      shape = img.naturalHeight / img.naturalWidth;
      fit();
      stage.scrollTo(0, 0);
      place = [0, 0];
    });
  }

  // A mouse drags the zoomed page; fingers and trackpads scroll it themselves.
  let drag = null;
  let dragged = false;
  const drop = () => { drag = null; stage.classList.remove('dragging'); };
  stage.addEventListener('pointerdown', (e) => {
    dragged = false;
    // Past the client size is a scrollbar.
    if (!stage.classList.contains('scrolls') || e.pointerType !== 'mouse' || e.button !== 0
      || (e.target === stage && (e.offsetX >= stage.clientWidth || e.offsetY >= stage.clientHeight))) return;
    // Or the browser drags the picture away, or selects it.
    e.preventDefault();
    stage.focus({ preventScroll: true });
    stage.setPointerCapture(e.pointerId);
    drag = { x: e.clientX, y: e.clientY, left: stage.scrollLeft, top: stage.scrollTop };
    stage.classList.add('dragging');
  });
  stage.addEventListener('pointermove', (e) => {
    if (!drag) return;
    dragged ||= Math.hypot(e.clientX - drag.x, e.clientY - drag.y) > 4;
    stage.scrollLeft = drag.left + drag.x - e.clientX;
    stage.scrollTop = drag.top + drag.y - e.clientY;
  });
  stage.addEventListener('lostpointercapture', drop);
  stage.addEventListener('dblclick', (e) => {
    if (img && !dragged) zoomTo(zoomed() === 1 ? Math.max(2.5, stage.clientWidth / whole()) : 1, e.clientX, e.clientY);
  });
  stage.addEventListener('wheel', (e) => {
    // A trackpad's pinch arrives as a wheel with Ctrl held.
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    zoomTo(zoomed() * Math.exp(-e.deltaY / 100), e.clientX, e.clientY);
  }, { passive: false });

  let pinch = null;
  stage.addEventListener('touchstart', (e) => { if (e.touches.length === 2) pinch = { span: span(e.touches), zoom: zoomed() }; }, { passive: true });
  stage.addEventListener('touchmove', (e) => {
    if (!pinch || e.touches.length !== 2) return;
    e.preventDefault();
    zoomTo(pinch.zoom * span(e.touches) / pinch.span, ...middle(e.touches));
  }, { passive: false });
  stage.addEventListener('touchend', (e) => { if (e.touches.length < 2) pinch = null; }, { passive: true });
  onSwipe(stage, (by) => { if (zoomed() <= 1) go(n + by); });

  // How far a key moves the page. Space on a button presses it instead.
  function moved(e) {
    const screen = stage.clientHeight * 0.9;
    if (e.key === ' ') return !e.target.closest('button') && [0, e.shiftKey ? -screen : screen];
    return {
      ArrowUp: [0, -LINE], ArrowDown: [0, LINE], ArrowLeft: [-LINE, 0], ArrowRight: [LINE, 0],
      PageUp: [0, -screen], PageDown: [0, screen], Home: [0, -stage.scrollHeight], End: [0, stage.scrollHeight],
    }[e.key];
  }

  view.panel.addEventListener('keydown', (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === '+' || e.key === '=') step(STEP);
    else if (e.key === '-') step(1 / STEP);
    else if (e.key === '0') zoomTo(1);
    // Zoomed in, the arrows pan.
    else if (zoomed() <= 1 && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) go(n + (e.key === 'ArrowLeft' ? -1 : 1));
    else {
      // With the focus on it the stage scrolls itself.
      const by = e.target !== stage && moved(e);
      if (!by) return;
      stage.scrollBy(...by);
    }
    e.preventDefault();
  });
  addEventListener('resize', resized);
  stage.focus();
  go(n);
}
