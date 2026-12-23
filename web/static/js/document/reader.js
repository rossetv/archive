// The pages or the text of the document.
import { h } from '../dom.js';
import { stepLabel } from '../common.js';
import { draw, atSection } from '../document.js';
import { replace } from '../router.js';
import { icon } from '../icons.js';
import { sayPage, showPage } from './bar.js';
import { layer } from './keys.js';
import { pageStore } from './pages.js';
import { pictures } from './pictures.js';
import { pageScroll } from './scroll.js';
import { can, st, url } from './state.js';
import { openViewer } from './viewer.js';
import { words, textStore, finder } from './words.js';

// A trashed document is not being read any further: its pages are shown as they are.
export const beingRead = (d) => d.status === 'processing' && !d.in_trash;

// Read as far as it can be, and no page came of it: a locked or damaged file.
export const pageless = (d) => !beingRead(d) && !d.pages;

export function reader() {
  const d = st.doc;
  if (beingRead(d)) {
    endPages();
    return h('div', { class: 'paper waiting' }, h('div', { class: 'passkey-wait' }, h('span', { class: 'spinner big' }), h('p', { class: 't2' }, stepLabel(d) + '…')));
  }
  // Such as a locked PDF: there is no page to ask for. It may still have text, which is then all there is to show.
  if (pageless(d)) {
    askForText();
    if (!st.textOnly) {
      endPages();
      return h('div', { class: 'paper waiting none' }, h('div', { class: 'passkey-wait' }, h('p', { class: 't2' }, 'This file has no pages to show'),
        can('download') && h('a', { class: 'btn small get', href: url('/download'), download: '' }, 'Download')));
    }
  }
  return scrolled();
}

// Between the pages and their words, in the scroll on screen.
export function setMode(mode) {
  st.mode = mode === 'text' ? 'text' : 'page';
  if (!st.scroll) return;
  show();
  keepSoon();
}

function show() {
  const own = st.scroll;
  const text = st.mode === 'text' || pageless(st.doc);
  if (own.text === text) return;
  own.text = text;
  own.box.classList.toggle('reading-words', text);
  own.pages.use(text ? words(st.doc, own.texts, st.pages, () => own.find?.at) : pictures(st.doc, st.pages));
  // Once more: a text already in can be measured only once its page has its width.
  if (text) own.pages.hold();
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

// The pages in one scroll.
function scrolled() {
  const d = st.doc;
  const mine = st;
  // Not a landmark each: a long document would have hundreds.
  const box = h('div', { class: 'pages' });
  const column = () => mine.root.querySelector('.reader');
  const bar = () => mine.ctx.barHost.querySelector('.bar');
  const width = () => box.clientWidth;
  const inset = () => ({ top: parseFloat(getComputedStyle(column()).scrollMarginTop) || 0, bottom: bar() ? innerHeight - bar().getBoundingClientRect().top + 8 : 0 });
  const line = () => {
    const { top, bottom } = inset();
    return top + (innerHeight - bottom - top) * 0.35;
  };
  const scroll = pageScroll({ doc: d, inset, fit: width, room: width });
  mine.pages = d.pages ? pageStore(d) : null;
  const open = () => openViewer({ page: st.page, pages: d.photo ? 1 : Math.max(1, d.pages), shown: scroll.el.querySelector(`.slot:nth-child(${st.page}) img:not(.page-soft)`), onClose: (n) => st === mine && st.scroll?.pages.go(n, { jump: true }) });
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
  const by = (n) => () => { scroll.next(n); };
  const home = () => { scroll.go(1, { home: true }); };
  // To the foot of the last page, which may be far below its top.
  const end = () => { scroll.go(d.pages, { fy: 1, foot: true }); };
  const keys = layer({ ArrowLeft: by(-1), k: by(-1), ArrowRight: by(1), j: by(1), Home: home, End: end });
  const texts = textStore(mine.ctx.api, url(), mine.q);
  const find = mine.q ? finder({ q: mine.q, total: Math.max(1, d.pages), scroll, texts, line }) : null;
  mine.scroll = { box, pages: scroll, keys, texts, find };
  show();
  return box;
}

// Once the pages are on screen, and have a width.
export function startPages() {
  if (!st.scroll || st.scroll.started) return;
  st.scroll.started = true;
  const { pages, find } = st.scroll;
  const { page, jump, details, spot } = st;
  st.spot = null;
  st.jump = 0;
  st.details = null;
  pages.resize();
  const read = details?.find(({ key }) => st.root.querySelector(`.doc-side > [data-key="${key}"]`));
  if (read) {
    const { n, ...to } = atSection(read.key, read.y);
    pages.go(n, { jump: true, ...to });
    return;
  }
  if (spot?.at) pages.go(spot.at.n, { jump: true, spot: spot.at });
  else if (page > 1 || scrollY > 1) pages.go(page, { jump: true });
  if (jump && st.mode === 'text') find?.land(jump);
}

// On a narrow window the details follow the pages. Whoever is reading them as the pages are built anew is kept at
// their section, so it is noted while the old ones still stand.
function noteDetails() {
  const box = st?.root.querySelector('.docframe > .reader');
  if (!box?.firstChild) return;
  const panel = box.parentElement.querySelector(':scope > .doc-side');
  const { top } = panel.getBoundingClientRect();
  st.details = null;
  // Beside the pages rather than after them, or not yet up to the line the eyes are on.
  if (scrollY <= 1 || top < box.getBoundingClientRect().bottom - 1 || top > innerHeight * 0.35) return;
  const sections = [...panel.children].filter((el) => el.dataset.key);
  const first = sections.findIndex((el) => el.getBoundingClientRect().top >= 0);
  // From the first that starts on screen: one of them may be gone once drawn anew, as word of the reading is.
  st.details = sections.slice(first).map((el) => ({ key: el.dataset.key, y: el.getBoundingClientRect().top }));
}

export function endPages() {
  noteDetails();
  if (!st?.scroll) return;
  st.scroll.keys();
  st.scroll.find?.end();
  st.scroll.texts.end();
  st.scroll.pages.end();
  st.pages?.end();
  st.scroll = null;
}

addEventListener('resize', () => st?.scroll?.pages.resize());

// The page goes into the address, and the spot on it into the entry's state, so that Back and a reload come back
// to it: once the reader stands still, as WebKit refuses the hundredth change in ten seconds.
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
  if (!st?.scroll?.started || !here()) return;
  // A phone's extra history entry is on top while something is open: wait until it has gone.
  if (history.state?.overlay) { addEventListener('popstate', keepPage, { once: true }); return; }
  const [path, query] = location.hash.split('?');
  const q = new URLSearchParams(query);
  if (st.page > 1) q.set('page', st.page);
  else q.delete('page');
  const rest = q.toString();
  const hash = rest ? `${path}?${rest}` : path;
  const { n, fy, over, pic, y } = st.scroll.pages.place;
  const spot = { id: st.id, page: st.page, mode: st.mode, at: scrollY > 1 ? { n, fy, over, pic, y } : null };
  if (hash === location.hash && JSON.stringify(spot) === JSON.stringify(history.state?.spot)) return;
  try {
    replace(hash, { spot });
  } catch {
    keepSoon();
  }
}
