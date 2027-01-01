// The pages or the text of the document.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { stepLabel } from '../common.js';
import { draw } from '../document.js';
import { setSpot } from '../library/context.js';
import { replace } from '../router.js';
import { openReview } from '../review/pile.js';
import { sayPage, showPage } from './bar.js';
import { layer } from './keys.js';
import { pageStore } from './pages.js';
import { pictures } from './pictures.js';
import { pageScroll } from './scroll.js';
import { can, st, url } from './state.js';
import { words, textStore, finder } from './words.js';

// A trashed document is not being read any further: its pages are shown as they are. So are those of one that waits for
// someone's answer, which the server sends to whoever may see what it waits on.
export const beingRead = (d) => d.status === 'processing' && !d.in_trash && !(d.waits && d.pages);

// Read as far as it can be, and no page came of it: a locked or damaged file.
export const pageless = (d) => !beingRead(d) && !d.pages;

// What its empty sheet says and offers. A locked file's password is typed in Review, while it waits for one.
export const emptySheet = (d) => {
  const locked = d.cause === 'locked';
  return { locked, unlock: locked && d.status === 'needs' && !d.in_trash && can('edit'), download: can('download') };
};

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
      const { locked, unlock, download } = emptySheet(d);
      return h('div', { class: 'paper waiting none' }, h('div', { class: 'passkey-wait' }, locked && icon('lock', 'xl'),
        h('p', { class: 't2' }, locked ? 'This file is locked with a password' : 'This file has no pages to show'),
        unlock && h('button', { type: 'button', class: 'btn primary small', onclick: () => openReview(st.ctx.navigate, d.id) }, 'Unlock it'),
        download && h('a', { class: 'btn small get', href: url('/download'), download: '' }, 'Download')));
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
  // Where the bars stand at rest: they slide away and back as the reader scrolls, and the line read from is not to go with them.
  // On a phone the tools are at the top, and the foot is the tabs'. Not their line, which comes and goes with a question.
  const foot = () => {
    if (!matchMedia('(width < 700px)').matches) return bar() ? innerHeight - bar().offsetTop + 8 : 0;
    const tabs = document.querySelector('.tabs-row');
    // Laid out for paper there are no tabs to clear.
    return tabs?.offsetParent ? innerHeight - tabs.offsetParent.offsetTop - tabs.offsetTop + 8 : 0;
  };
  const inset = () => ({ top: parseFloat(getComputedStyle(column()).scrollMarginTop) || 0, bottom: foot() });
  const line = () => {
    const { top, bottom } = inset();
    return top + (innerHeight - bottom - top) * 0.35;
  };
  const scroll = pageScroll({ doc: d, inset, fit: width, room: width });
  mine.pages = d.pages ? pageStore(d) : null;
  box.append(scroll.el);
  scroll.on('move', () => {
    if (!here()) return;
    mine.scroll.place = scroll.place;
    const turned = scroll.now !== mine.page;
    mine.page = scroll.now;
    if (mine.scroll.started) setSpot(spotNow());
    if (!turned) return;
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
  const { page, jump, spot } = st;
  st.spot = null;
  st.jump = 0;
  pages.resize();
  if (spot?.at) pages.go(spot.at.n, { jump: true, spot: spot.at });
  else if (page > 1 || scrollY > 1) pages.go(page, { jump: true });
  if (jump && st.mode === 'text') find?.land(jump);
}

export function endPages() {
  if (!st?.scroll) return;
  st.scroll.keys();
  st.scroll.find?.end();
  st.scroll.texts.end();
  st.scroll.pages.end();
  st.pages?.end();
  st.scroll = null;
  setSpot(null);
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

function spotNow() {
  const { n, fy, over, pic, y } = st.scroll.pages.place;
  return { id: st.id, page: st.page, mode: st.mode, at: scrollY > 1 ? { n, fy, over, pic, y } : null };
}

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
  const spot = spotNow();
  if (hash === location.hash && JSON.stringify(spot) === JSON.stringify(history.state?.spot)) return;
  try {
    replace(hash, { spot });
  } catch {
    keepSoon();
  }
}
