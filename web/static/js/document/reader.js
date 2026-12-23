// The pages or the text of the document.
import { h, clear, mark } from '../dom.js';
import { stepLabel } from '../common.js';
import { draw } from '../document.js';
import { replace } from '../router.js';
import { icon } from '../icons.js';
import { sayPage, showPage } from './bar.js';
import { layer } from './keys.js';
import { pageStore } from './pages.js';
import { pictures } from './pictures.js';
import { pageScroll } from './scroll.js';
import { can, st, url } from './state.js';
import { openViewer } from './viewer.js';

// A trashed document is not being read any further: its pages are shown as they are.
export const beingRead = (d) => d.status === 'processing' && !d.in_trash;

// Read as far as it can be, and no page came of it: a locked or damaged file.
export const pageless = (d) => !beingRead(d) && !d.pages;

export function reader() {
  const d = st.doc;
  if (beingRead(d) || pageless(d) || st.mode === 'text') endPages();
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
  return pagesReader();
}

// Between the pages and their words, in the reader already on screen.
export function setMode(mode) {
  const text = mode === 'text';
  st.mode = text ? 'text' : 'page';
  const old = st.root.querySelector(text ? '.reader > .pages' : '.reader > .text-mode');
  if (!old) return;
  old.replaceWith(reader());
  startPages();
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

// The pages in one scroll. It is kept while the document has the same pages, and the reader's place with it.
function pagesReader() {
  const d = st.doc;
  const of = `${d.pages} ${d.photo}`;
  if (st.scroll?.of === of) return st.scroll.box;
  endPages();
  const mine = st;
  // Not a landmark each: a long document would have hundreds.
  const box = h('div', { class: 'pages' });
  const column = () => mine.root.querySelector('.reader');
  const bar = () => mine.ctx.barHost.querySelector('.bar');
  const width = () => box.clientWidth;
  const inset = () => ({ top: parseFloat(getComputedStyle(column()).scrollMarginTop) || 0, bottom: bar() ? innerHeight - bar().getBoundingClientRect().top + 8 : 0 });
  const scroll = pageScroll({ doc: d, inset, fit: width, room: width });
  mine.pages = pageStore(d);
  scroll.use(pictures(d, mine.pages));
  const open = () => openViewer({ page: st.page, pages: d.photo ? 1 : Math.max(1, d.pages), shown: scroll.el.querySelector(`.slot:nth-child(${st.page}) img:not(.page-soft)`), onClose: (n) => scroll.go(n, { jump: true }) });
  box.append(h('button', { type: 'button', class: 'open-full', 'aria-label': 'Full screen', onclick: open }, icon('expand')), scroll.el);
  scroll.on('tap', open);
  scroll.on('move', () => {
    if (!here()) return;
    mine.scroll.place = scroll.place;
    if (scroll.now === mine.page) return;
    mine.page = scroll.now;
    showPage();
    keepSoon();
  });
  scroll.on('still', () => {
    sayPage();
    keepSoon();
  });
  const go = (n) => () => { scroll.go(n); };
  const by = (n) => () => { scroll.next(n); };
  const keys = layer({ ArrowLeft: by(-1), k: by(-1), ArrowRight: by(1), j: by(1), Home: go(1), End: go(d.pages) });
  mine.scroll = { of, box, pages: scroll, keys };
  return box;
}

// Once the pages are on screen, and have a width.
export function startPages() {
  if (!st.scroll || st.scroll.started) return;
  st.scroll.started = true;
  const { pages } = st.scroll;
  const { page } = st;
  pages.resize();
  if (page > 1 || scrollY > 1) pages.go(page, { jump: true });
}

export function endPages() {
  if (!st?.scroll) return;
  st.scroll.keys();
  st.scroll.pages.end();
  st.pages.end();
  st.scroll = null;
}

addEventListener('resize', () => st?.scroll?.pages.resize());

// The page goes into the address, so that a reload comes back to it: once the reader stands still, as WebKit
// refuses the hundredth change in ten seconds.
const KEEP_MS = 300;
let keeping = 0;
function keepSoon() {
  clearTimeout(keeping);
  keeping = setTimeout(keepPage, KEEP_MS);
}
addEventListener('pagehide', keepPage);

// Whether the address is this document's. It is not while a way Back waits for an answer.
const here = () => location.hash.split('?')[0] === '#/doc/' + encodeURIComponent(st?.id);

// A Back that is then refused has the browser put the window where the other page was read.
addEventListener('popstate', () => {
  if (!st?.scroll) return;
  if (!here()) st.scroll.away = true;
  else if (st.scroll.away) {
    st.scroll.away = false;
    st.scroll.pages.hold(null, st.scroll.place);
  }
});

function keepPage() {
  clearTimeout(keeping);
  if (!st?.scroll || !here()) return;
  // A phone's extra history entry is on top while something is open: wait until it has gone.
  if (history.state?.overlay) { addEventListener('popstate', keepPage, { once: true }); return; }
  const [path, query] = location.hash.split('?');
  const q = new URLSearchParams(query);
  if (st.page > 1) q.set('page', st.page);
  else q.delete('page');
  const rest = q.toString();
  const hash = rest ? `${path}?${rest}` : path;
  if (hash === location.hash) return;
  try {
    replace(hash);
  } catch {
    keepSoon();
  }
}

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
