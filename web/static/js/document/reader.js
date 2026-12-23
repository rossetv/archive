// The pages or the text of the document.
import { h, clear, mark } from '../dom.js';
import { fadeOver, pageSrc, pageWidth, sharpen, standIn, stepLabel, thumb } from '../common.js';
import { draw } from '../document.js';
import { replace } from '../router.js';
import { icon } from '../icons.js';
import { drawBar } from './bar.js';
import { openViewer } from './viewer.js';
import { can, st, url } from './state.js';

// A trashed document is not being read any further: its pages are shown as they are.
export const beingRead = (d) => d.status === 'processing' && !d.in_trash;

// Read as far as it can be, and no page came of it: a locked or damaged file.
export const pageless = (d) => !beingRead(d) && !d.pages;

export function reader() {
  const d = st.doc;
  if (beingRead(d)) {
    return h('div', { class: 'paper waiting' }, h('div', { class: 'passkey-wait' }, h('span', { class: 'spinner big' }), h('p', { class: 't2' }, stepLabel(d) + '…')));
  }
  // Such as a locked PDF: there is no page to ask for. It may still have text, which is then all there is to show.
  if (pageless(d)) askForText();
  if (pageless(d) && !st.textOnly) {
    return h('div', { class: 'paper waiting none' }, h('div', { class: 'passkey-wait' }, h('p', { class: 't2' }, 'This file has no pages to show'),
      can('download') && h('a', { class: 'btn small get', href: url('/download'), download: '' }, 'Download')));
  }
  if (st.mode === 'text') return textReader();
  const box = h('div');
  const frame = d.photo ? h('div', { class: 'photo-stage' }, box) : h('article', { class: 'paper scan', 'aria-label': pageLabel() }, box);
  const first = d.photo ? 1 : st.page;
  st.sheet = frame;
  // What was on screen before goes back at once; otherwise the sheet's width is asked for once it has one.
  if (st.img?.getAttribute('src').startsWith(pageSrc(d.id, first, ''))) show(frame, box, first);
  // A frame later: a picture put in at once would resize the box within its own observer, which WebKit reports.
  new ResizeObserver(() => requestAnimationFrame(() => fit(frame, box))).observe(box);
  const full = () => openViewer({ page: st.page, pages: d.photo ? 1 : Math.max(1, d.pages), shown: st.img, onClose: turn });
  frame.append(h('button', { type: 'button', class: 'open-full', 'aria-label': 'Full screen', onclick: full }, icon('expand')));
  box.addEventListener('click', (e) => { if (e.target.tagName === 'IMG') full(); });
  if (!d.photo) onSwipe(frame, (by) => turn(st.page + by));
  return frame;
}

function askForText() {
  const mine = st;
  if (mine.textOnly !== undefined) return;
  mine.textOnly = false;
  mine.ctx.api.get(url('/text?page=1')).then((t) => {
    if (st !== mine || !t.text.trim()) return;
    Object.assign(mine, { textOnly: true, mode: 'text', shown: '' });
    draw();
  }, () => {});
}

const pageLabel = () => `Page ${st.page} of ${st.doc.pages}`;

// A photo takes at most this much of its stage.
const room = (box) => box.clientWidth * (st.doc.photo ? 0.86 : 1);

// The address of page n for a picture css pixels wide. A page once had wider is asked for the same way,
// so that the browser has it already.
export function pageAddress(n, css, atLeast = 0) {
  st.widths ??= new Map();
  const width = Math.max(pageWidth(css), atLeast, st.widths.get(n) ?? 0);
  st.widths.set(n, width);
  return pageSrc(st.doc.id, n, width);
}

// Runs as the sheet first has a width, and as that changes.
function fit(frame, box) {
  if (!st?.doc || !box.clientWidth) return;
  const n = st.doc.photo ? 1 : st.page;
  if (!box.dataset.want) show(frame, box, n);
  else {
    // Not the stand-in under it, which comes in no other width.
    const img = box.querySelector(':scope > img:not(.page-soft)');
    if (img) sharpen(img, room(box), () => fit(frame, box));
  }
}

// Height over width of each page seen, so that it is asked for at its own shape the next time.
export const keepShape = (state, n, img) => (state.shapes ??= new Map()).set(n, img.naturalHeight / img.naturalWidth);

// A window moved to a screen of another density keeps its size, which no observer of sizes sees.
addEventListener('resize', () => {
  const box = st?.root.querySelector('.paper.scan > div, .photo-stage > div');
  if (box) fit(box.parentNode, box);
});

// frame is the page on screen, box the part of it the image goes in.
function show(frame, box, n) {
  const mine = st;
  const had = mine.img?.getAttribute('src').startsWith(pageSrc(mine.doc.id, n, '')) ? mine.img : null;
  const src = had ? had.getAttribute('src') : pageAddress(n, room(box));
  // The first page's stand-in is not to lie under another.
  if (n !== 1) box.querySelector('.page-soft')?.remove();
  const soft = n === 1 && !had && !box.querySelector('img') && standIn(mine.doc.id);
  if (soft) box.append(soft);
  picture(frame, box, src, `Page ${n} of ${mine.doc.pages}`, had, (img) => {
    mine.img = img;
    keepShape(mine, n, img);
    // The window may have grown while it was coming.
    if (st === mine && box.isConnected) fit(frame, box);
  });
}

// Puts an image into box once it can be painted; what is there already stays until then. A redraw
// passes the image it had, so that the same page does not blink.
export function picture(frame, box, src, alt, had, loaded) {
  box.dataset.want = src;
  box.querySelector('.page-wait, .page-fail')?.remove();
  const settle = (ok, node) => {
    if (box.dataset.want !== src) return;
    frame.removeAttribute('aria-busy');
    frame.classList.toggle('ready', ok);
    const soft = box.querySelector('.page-soft');
    if (ok && soft && fadeOver(soft, node)) {
      box.querySelector('.page-wait')?.remove();
      box.append(node);
    } else clear(box).append(node);
    if (ok) {
      // A receipt's photo: shown by width and scrolled, not squeezed to the screen's height.
      node.classList.toggle('tall', 2 * node.naturalHeight > 5 * node.naturalWidth);
      loaded?.(node);
    }
    frame.dispatchEvent(new Event('settled'));
  };
  if (had?.getAttribute('src') === src) { settle(true, had); return; }
  const img = h('img', { alt, decoding: 'async' });
  frame.setAttribute('aria-busy', 'true');
  box.append(h('div', { class: 'page-wait' }, h('span', { class: 'spinner big' })));
  img.onload = () => {
    // The image may be given a sharper source later, which is not a new page.
    img.onload = img.onerror = null;
    img.decode().catch(() => {}).then(() => settle(true, img));
  };
  img.onerror = () => settle(false, h('div', { class: 'page-fail', role: 'alert' },
    h('p', null, 'This page couldn’t be shown.'),
    h('button', { type: 'button', class: 'btn small', onclick: () => picture(frame, box, src, alt, null, loaded) }, 'Retry')));
  img.src = src;
}

// A quick sideways flick of one finger: 1 for the next page, -1 for the one before.
export function onSwipe(el, go) {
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

export function turn(n) {
  if (!st?.doc) return;
  const page = Math.min(Math.max(n, 1), Math.max(1, st.doc.pages));
  if (page === st.page) return;
  st.page = page;
  keepPage();
  const sheet = st.root.querySelector('.paper.scan');
  if (!sheet) return;
  sheet.setAttribute('aria-label', pageLabel());
  show(sheet, sheet.firstElementChild, page);
  const pages = st.root.querySelector('.pager-strip');
  if (pages) {
    pages.querySelectorAll('button').forEach((b, i) => b.setAttribute('aria-current', String(i + 1 === page)));
    centre(pages, matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth');
  }
  drawBar();
  const column = st.root.querySelector('.reader');
  if (column.getBoundingClientRect().top < parseFloat(getComputedStyle(column).scrollMarginTop)) column.scrollIntoView({ behavior: 'instant' });
}

// The page goes into the address, so that a reload comes back to it.
function keepPage() {
  // A phone's extra history entry is on top while something is open: wait until it has gone.
  if (history.state?.overlay) { addEventListener('popstate', keepPage, { once: true }); return; }
  if (!st) return;
  const [path, query] = location.hash.split('?');
  if (path !== '#/doc/' + encodeURIComponent(st.id)) return;
  const q = new URLSearchParams(query);
  if (st.page > 1) q.set('page', st.page);
  else q.delete('page');
  const rest = q.toString();
  replace(rest ? `${path}?${rest}` : path);
}

const KEYS = { ArrowLeft: -1, k: -1, ArrowRight: 1, j: 1 };

addEventListener('keydown', (e) => {
  const by = KEYS[e.key];
  if (!by || e.defaultPrevented || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return;
  if (!st?.doc || st.mode !== 'page' || beingRead(st.doc)) return;
  if (e.target.closest?.('input,textarea,select,[contenteditable="true"]') || document.querySelector('.menu,.overlay')) return;
  e.preventDefault();
  turn(st.page + by);
});

// Each page's text is fetched when it scrolls into view.
function textReader() {
  const d = st.doc;
  const blocks = Array.from({ length: Math.max(1, d.pages) }, (_, i) => {
    const body = h('span', { class: 'text-body t2' }, 'Loading…');
    return { n: i + 1, body, el: h('div', { class: 'text-page loading' }, h('span', { class: 'pb' }, `Page ${i + 1}`), body) };
  });
  const load = async (b) => {
    const mine = st;
    try {
      const t = await st.ctx.api.get(url(`/text?page=${b.n}${st.q ? '&q=' + encodeURIComponent(st.q) : ''}`));
      if (st !== mine) return;
      b.body.className = 'text-body';
      // Where text was left out of a long document, a page that lost it looks like a blank one.
      clear(b.body).append(...(t.text ? mark(t.text, t.ranges) : [h('span', { class: 't3' }, d.text_cut ? 'No text here. This document has more text than is kept.' : 'No text on this page')]));
    } catch (e) {
      if (st === mine) {
        const again = () => { b.body.textContent = 'Loading…'; load(b); };
        b.body.className = 'text-body t2';
        clear(b.body).append(e.message + ' ', h('button', { type: 'button', class: 'btn small', onclick: again }, 'Retry'));
      }
    }
    b.el.classList.remove('loading');
  };
  const target = st.jump ? blocks[st.jump - 1] : null;
  const later = target ? blocks.slice(st.jump) : blocks;
  if ('IntersectionObserver' in window) {
    st.observer = new IntersectionObserver((entries) => {
      for (const e of entries) {
        if (!e.isIntersecting) continue;
        st.observer.unobserve(e.target);
        load(blocks.find((b) => b.el === e.target));
      }
    }, { rootMargin: '400px' });
  }
  const whenSeen = (list) => list.forEach((b) => (st.observer ? st.observer.observe(b.el) : load(b)));
  whenSeen(later);
  if (target) jump(target, blocks.slice(0, st.jump), load, whenSeen);
  return h('article', { class: 'paper text-mode', 'aria-label': 'Text of the document' }, blocks.map((b) => b.el));
}

// The pages above the wanted one have their full height only once they are loaded, so they are fetched in
// order, a few at a time, before going there. Someone who scrolls meanwhile is left where they are.
async function jump(target, above, load, whenSeen) {
  const mine = st;
  const moved = new AbortController();
  for (const type of ['wheel', 'touchstart', 'mousedown', 'keydown']) addEventListener(type, () => { mine.jump = 0; moved.abort(); }, { passive: true, signal: moved.signal });
  let n = 0;
  while (n < above.length && mine.jump) {
    await Promise.all(above.slice(n, n += 4).map(load));
    // Left, or drawn again: the new reader starts its own.
    if (st !== mine || !target.el.isConnected) return moved.abort();
  }
  moved.abort();
  if (!mine.jump) return whenSeen(above.slice(n));
  mine.jump = 0;
  // The first page is on screen as it is: only a match there is a reason to move.
  const to = target.el.querySelector('mark') || (target.n > 1 && target.el);
  if (!to) return;
  const bars = parseFloat(getComputedStyle(to).scrollMarginTop) || 0;
  const r = to.getBoundingClientRect();
  // A search leaves a match that is on screen where it is; a switch from the pages starts at the page read.
  if (!mine.q || r.top < bars || r.bottom > innerHeight - bars) to.scrollIntoView({ block: 'start', behavior: 'instant' });
}

export function strip() {
  const d = st.doc;
  if (st.mode !== 'page' || d.pages < 2 || d.photo || beingRead(d)) return null;
  const pages = h('div', { class: 'pager-strip', role: 'group', 'aria-label': 'Pages' },
    Array.from({ length: d.pages }, (_, i) => h('button', {
      type: 'button', 'aria-current': String(st.page === i + 1), 'aria-label': `Page ${i + 1}`,
      onclick: () => turn(i + 1),
    }, thumb(d), h('div', { class: 'pn' }, i + 1))));
  // The page itself goes first.
  const start = () => {
    centre(pages, 'instant');
    showPages(pages, d.id);
  };
  if (st.sheet.classList.contains('ready')) queueMicrotask(start);
  else st.sheet.addEventListener('settled', start, { once: true });
  return pages;
}

// Brings the marked page to the middle of the strip, without moving the window.
function centre(pages, behavior) {
  const strip = pages.getBoundingClientRect();
  const marked = pages.querySelector('[aria-current="true"]').getBoundingClientRect();
  pages.scrollBy({ left: marked.left + marked.width / 2 - strip.left - strip.width / 2, behavior });
}

// Each page's picture is asked for once its button is in sight, and lies over the drawing when it has come.
function showPages(pages, id) {
  const buttons = [...pages.children];
  const seen = new IntersectionObserver((entries) => {
    for (const { isIntersecting, target } of entries) {
      if (!isIntersecting) continue;
      seen.unobserve(target);
      const img = h('img', { alt: '', decoding: 'async', fetchpriority: 'low' });
      img.onload = () => img.parentNode.classList.add('has-page');
      img.onerror = () => img.remove();
      img.src = pageSrc(id, buttons.indexOf(target) + 1, 480);
      target.firstElementChild.append(img);
    }
  });
  buttons.forEach((b) => seen.observe(b));
}
