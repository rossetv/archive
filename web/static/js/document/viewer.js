// The pages over the whole screen, to read them closely.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { sheet } from '../sheet.js';
import { picture, onSwipe, pageAddress, keepShape } from './reader.js';
import { sharpen, widthOf } from '../common.js';
import { st } from './state.js';

const STEP = 1.5;
// A window too low to read a whole page in, such as a phone's on its side.
// Asked anew each time: WebKit brings a kept query up to date only after telling of the resize.
const low = () => matchMedia('(orientation: landscape) and (height < 500px)').matches;
const span = (t) => Math.hypot(t[0].clientX - t[1].clientX, t[0].clientY - t[1].clientY);
const middle = (t) => [(t[0].clientX + t[1].clientX) / 2, (t[0].clientY + t[1].clientY) / 2];

// onClose is told the page that was being read. shown is the picture on the document page, if it has one.
export function openViewer({ page, pages, shown, onClose }) {
  let n = page;
  // Height over width of the last page seen, which one not yet seen most likely shares.
  let shape = shown?.naturalHeight / shown?.naturalWidth || 0;
  let zoom = 1;
  let img = null;
  const box = h('div', { class: 'viewer-page' });
  const stage = h('div', { class: 'viewer-stage', tabindex: '0' }, box);
  const count = h('span', { class: 'count', role: 'status' });
  const tool = (label, content, fn) => h('button', { type: 'button', class: 'tool', 'aria-label': label, onclick: fn }, content);
  const prev = tool('Previous page', icon('chevron-left'), () => go(n - 1));
  const next = tool('Next page', icon('chevron-right'), () => go(n + 1));
  const out = tool('Zoom out', '−', () => zoomTo(zoom / STEP));
  const inn = tool('Zoom in', icon('plus'), () => zoomTo(zoom * STEP));
  const content = h('div', { class: 'viewer' }, stage, h('div', { class: 'viewer-bar glass solid' },
    pages > 1 && [prev, count, next], out, inn, tool('Close', icon('close'), () => view.close())));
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

  function fit() {
    if (!img?.isConnected) return;
    img.style.width = whole() * zoom + 'px';
    out.disabled = zoom <= 1;
    inn.disabled = zoom >= most();
    stage.classList.toggle('zoomed', zoom > 1);
    // Zoomed, the sharpest there is, so that a pinch does not fetch each step on its way.
    sharpen(img, img.clientWidth, fit, zoom > 1 ? 2400 : undefined);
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
    zoom = Math.min(Math.max(to, 1), most());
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
    prev.disabled = n <= 1;
    next.disabled = n >= pages;
    out.disabled = inn.disabled = true;
    stage.classList.remove('zoomed');
    // No narrower than the document page asks, which would want this page next.
    picture(box, box, pageAddress(n, widest(st.shapes?.get(n) ?? shape, stage.clientWidth), widthOf(shown)), `Page ${n} of ${pages}`, null, (loaded) => {
      img = loaded;
      shape = img.naturalHeight / img.naturalWidth;
      keepShape(st, n, img);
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
    if (zoom <= 1 || e.pointerType !== 'mouse' || e.button !== 0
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
    if (img && !dragged) zoomTo(zoom > 1 ? 1 : Math.max(2.5, stage.clientWidth / whole()), e.clientX, e.clientY);
  });
  stage.addEventListener('wheel', (e) => {
    // A trackpad's pinch arrives as a wheel with Ctrl held.
    if (!e.ctrlKey && !e.metaKey) return;
    e.preventDefault();
    zoomTo(zoom * Math.exp(-e.deltaY / 100), e.clientX, e.clientY);
  }, { passive: false });

  let pinch = null;
  stage.addEventListener('touchstart', (e) => { if (e.touches.length === 2) pinch = { span: span(e.touches), zoom }; }, { passive: true });
  stage.addEventListener('touchmove', (e) => {
    if (!pinch || e.touches.length !== 2) return;
    e.preventDefault();
    zoomTo(pinch.zoom * span(e.touches) / pinch.span, ...middle(e.touches));
  }, { passive: false });
  stage.addEventListener('touchend', (e) => { if (e.touches.length < 2) pinch = null; }, { passive: true });
  onSwipe(stage, (by) => { if (zoom === 1) go(n + by); });

  view.panel.addEventListener('keydown', (e) => {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === '+' || e.key === '=') zoomTo(zoom * STEP);
    else if (e.key === '-') zoomTo(zoom / STEP);
    else if (e.key === '0') zoomTo(1);
    // Zoomed in, the arrows pan.
    else if (zoom === 1 && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) go(n + (e.key === 'ArrowLeft' ? -1 : 1));
    else return;
    e.preventDefault();
  });
  addEventListener('resize', resized);
  stage.focus();
  go(n);
}
