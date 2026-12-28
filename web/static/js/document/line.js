// The page line beside the paper, and on a narrow window the handle at its edge.
import { h } from '../dom.js';
import { matches } from './words.js';
import { asked } from './marks.js';

// Numbers this far apart can be read, and one this near the current page's gives way to it.
const APART = 24;
const NEAR = 17;
const STEPS = [1, 5, 10, 25, 50, 100, 250, 500, 1000];
const DRAG = 4;
const LINGER_MS = 1200;

const clamp = (v, low, high) => Math.min(high, Math.max(low, v));

export function mountLine({ st, scroll, pages, wide, els }) {
  const total = st.doc?.pages ?? 0;
  if (!scroll || total < 2 || st.doc.photo) return () => {};
  let end = null;
  const build = () => {
    end?.();
    end = null;
    if (wide.matches) end = rail({ scroll, pages, total, box: els.line });
    // A few pages are quickly scrolled through.
    else if (total > 3) end = handle({ scroll, total, box: els.line });
  };
  build();
  wide.addEventListener('change', build);
  return () => {
    wide.removeEventListener('change', build);
    end?.();
  };
}

// Where a place on a length stands for, as a page and how far down it that is.
function pageAt(part, total) {
  const at = clamp(part, 0, 1) * total;
  const n = Math.min(total, Math.floor(at) + 1);
  return { n, fy: at - (n - 1) };
}

// Every page has the same stretch of the line, so that a press on a page's stretch lights that stretch's start.
function rail({ scroll, pages, total, box }) {
  const marks = h('div');
  const bar = h('div', { class: 'line-bar' }, marks);
  const numbers = h('div');
  const lit = h('div', { class: 'line-lit' });
  const current = h('div', { class: 'line-now tabular', 'aria-hidden': 'true' });
  const picture = h('img', { alt: '' });
  const paper = h('div', { class: 'line-paper' });
  const label = h('span', { class: 'tabular' });
  const peek = h('div', { class: 'line-peek', hidden: true }, paper, label);
  const el = h('div', { class: 'line', role: 'slider', tabindex: '0', 'aria-label': 'Page', 'aria-orientation': 'vertical', 'aria-valuemin': '1', 'aria-valuemax': String(total), style: { '--n': total } }, bar, numbers, lit, current, peek);
  const about = h('span', { id: 'line-about', hidden: true });
  box.append(el, about);

  const events = new AbortController();
  let high = 0;
  let shown = 0;
  let hovered = 0;
  let down = null;
  let matched = new Set();
  let questioned = new Set();

  function say(n = scroll.now) {
    el.setAttribute('aria-valuenow', n);
    el.setAttribute('aria-valuetext', `Page ${n} of ${total}${matched.has(n) ? ', has a match' : ''}${questioned.has(n) ? ', has a question' : ''}`);
  }

  function paint() {
    if (!high) return;
    const { from, to } = scroll.seen;
    const size = Math.max(8, ((to - from) / total) * high);
    lit.style.height = `${size}px`;
    lit.style.transform = `translateY(${Math.min((from / total) * high, high - size)}px)`;
    const n = scroll.now;
    if (n === shown) return;
    shown = n;
    current.textContent = n;
    current.style.transform = `translateY(${((n - 0.5) / total) * high}px)`;
    for (const one of numbers.children) one.style.opacity = Math.abs(one.textContent - n) * (high / total) < NEAR ? '0' : '';
  }

  function layOut() {
    high = el.clientHeight;
    if (!high) return;
    const step = STEPS.find((s) => (s * high) / total >= APART) ?? total;
    const list = [1];
    for (let n = step === 1 ? 2 : step; n < total; n += step) if (total - n >= step * 0.6) list.push(n);
    list.push(total);
    numbers.replaceChildren(...list.map((n) => h('span', { class: 'line-n tabular', style: { top: `${((n - 0.5) / total) * 100}%` } }, String(n))));
    bar.classList.toggle('dense', high / total < 6);
    shown = 0;
    paint();
  }

  function mark() {
    matched = new Set(matches.pages);
    questioned = new Set(asked.pages);
    const all = [...new Set([...matched, ...questioned])];
    marks.replaceChildren(...all.map((n) => h('i', { class: 'line-mark', style: { top: `${((n - 1) / total) * 100}%` } })));
    const list = (set) => `${set.size === 1 ? 'page' : 'pages'} ${new Intl.ListFormat('en-GB').format([...set].sort((a, b) => a - b).map(String))}`;
    about.textContent = [matched.size && `Matches on ${list(matched)}`, questioned.size && `Open questions on ${list(questioned)}`].filter(Boolean).join('. ');
    if (about.textContent) el.setAttribute('aria-describedby', about.id);
    else el.removeAttribute('aria-describedby');
    say();
  }

  function glance(n) {
    hovered = n;
    peek.hidden = false;
    const src = pages.peek(n);
    // A very tall page shows its top.
    paper.style.aspectRatio = String(1 / Math.min(pages.at(n).ratio ?? pages.guess(), 1.6));
    if (!src) paper.replaceChildren();
    else {
      if (picture.getAttribute('src') !== src) picture.src = src;
      paper.replaceChildren(picture);
    }
    label.textContent = `Page ${n}`;
    const top = el.getBoundingClientRect().top;
    const half = peek.offsetHeight / 2;
    const header = parseFloat(getComputedStyle(scroll.el.closest('.reader')).scrollMarginTop) || 0;
    const fade = document.querySelector('.fade-bottom')?.getBoundingClientRect().top ?? innerHeight;
    // In a window too short for both, the header's limit wins.
    const at = Math.min(((n - 0.5) / total) * high, fade - half - top);
    peek.style.top = `${Math.max(at, header + half + 8 - top)}px`;
  }
  function away() {
    hovered = 0;
    peek.hidden = true;
  }

  const under = (e) => {
    const r = el.getBoundingClientRect();
    return pageAt((e.clientY - r.top) / r.height, total);
  };
  function release() {
    if (down?.to) scroll.go(down.to.n, { jump: true, fy: down.to.fy });
    down = null;
    el.classList.remove('held');
  }

  const listen = (type, fn) => el.addEventListener(type, fn, { signal: events.signal });
  listen('pointerdown', (e) => {
    if (e.button) return;
    e.preventDefault();
    // Or the arrows and Space would go on to the line, or to the button last used, instead of scrolling the paper.
    document.getElementById('page')?.focus({ preventScroll: true });
    el.setPointerCapture(e.pointerId);
    down = { y: e.clientY, to: null };
    el.classList.add('held');
  });
  listen('pointermove', (e) => {
    const { n, fy } = under(e);
    if (!down) {
      if (e.pointerType === 'mouse') glance(n);
      return;
    }
    if (!down.to && Math.abs(e.clientY - down.y) < DRAG) return;
    down.to = { n, fy };
    away();
    scroll.go(n, { jump: true, fy, passing: true });
  });
  listen('pointerup', (e) => {
    if (down && !down.to) scroll.go(under(e).n);
    release();
  });
  listen('pointercancel', release);
  listen('pointerleave', away);
  listen('focus', () => say());
  listen('keydown', (e) => {
    const to = { ArrowUp: scroll.now - 1, ArrowLeft: scroll.now - 1, ArrowDown: scroll.now + 1, ArrowRight: scroll.now + 1, PageUp: scroll.now - 10, PageDown: scroll.now + 10, Home: 1, End: total }[e.key];
    if (to === undefined || e.ctrlKey || e.metaKey || e.altKey || e.shiftKey) return;
    e.preventDefault();
    const n = clamp(to, 1, total);
    scroll.go(n);
    say(n);
  });

  const sized = new ResizeObserver(layOut);
  sized.observe(el);
  const ends = [
    scroll.on('move', paint),
    // Said once the page rests, not all the way there.
    scroll.on('still', () => say()),
    matches.listen(mark),
    asked.listen(mark),
    pages.listen((n) => { if (hovered && (!n || n === hovered)) glance(hovered); }),
  ];
  mark();

  return () => {
    events.abort();
    sized.disconnect();
    ends.forEach((stop) => stop());
    el.remove();
    about.remove();
  };
}

// The same job under a thumb. The browser's own scroll serves the keyboard and a screen reader.
function handle({ scroll, total, box }) {
  const number = h('span', { class: 'tabular' });
  const el = h('div', { class: 'line-handle', 'aria-hidden': 'true' }, h('div', { class: 'line-grip glass solid' }, number));
  box.append(el);

  const events = new AbortController();
  let turns = scroll.turns;
  let held = null;
  let hiding = 0;

  // The room between the bars the handle runs in.
  function lane() {
    const top = (parseFloat(getComputedStyle(scroll.el.closest('.reader')).scrollMarginTop) || 0) + 8;
    // On a phone the foot is the navigation's, which slides out of the window as one reads down.
    const under = document.querySelector(matchMedia('(width < 700px)').matches ? '.nav' : '.bar.doc');
    const foot = Math.min(innerHeight, under?.getBoundingClientRect().top ?? innerHeight);
    return { top, size: Math.max(1, foot - 8 - el.offsetHeight - top) };
  }
  const put = ({ top, size }, part) => { el.style.transform = `translateY(${top + part * size}px)`; };

  // As a scroll bar: at the top with the first page in view, at the foot with the last.
  function follow() {
    // A write restyles the whole page: not for a number that has not changed.
    if (number.textContent !== String(scroll.now)) number.textContent = scroll.now;
    if (held) return;
    const { from, to } = scroll.seen;
    const room = total - (to - from);
    put(lane(), room > 0 ? clamp(from / room, 0, 1) : 0);
  }
  function show() {
    el.classList.toggle('on', true);
    clearTimeout(hiding);
    if (!held) hiding = setTimeout(() => el.classList.remove('on'), LINGER_MS);
  }
  function release() {
    if (!held) return;
    const { to } = held;
    held = null;
    if (to) scroll.go(to.n, { jump: true, fy: to.fy });
    el.classList.remove('held');
    follow();
    show();
  }

  const listen = (on, type, fn, options) => on.addEventListener(type, fn, { signal: events.signal, ...options });
  listen(window, 'scroll', () => {
    // Only the reader's scrolling brings it out, not the page putting itself right.
    if (scroll.turns === turns) return;
    turns = scroll.turns;
    follow();
    show();
  }, { passive: true });
  // Or the drag may be taken for the browser's swipe from the edge, or select text.
  listen(el, 'touchstart', (e) => e.preventDefault(), { passive: false });
  listen(el, 'pointerdown', (e) => {
    if (e.button) return;
    e.preventDefault();
    el.setPointerCapture(e.pointerId);
    const { from, to } = scroll.seen;
    held = { ...lane(), grip: e.clientY - el.getBoundingClientRect().top, room: total - (to - from) };
    el.classList.add('held');
    show();
  });
  listen(el, 'pointermove', (e) => {
    if (!held) return;
    const part = clamp((e.clientY - held.grip - held.top) / held.size, 0, 1);
    put(held, part);
    const { n, fy } = pageAt((part * held.room) / total, total);
    held.to = part < 1 ? { n, fy } : { n: total, fy: 0 };
    scroll.go(held.to.n, { jump: true, fy: held.to.fy, passing: true });
  });
  listen(el, 'pointerup', release);
  listen(el, 'pointercancel', release);

  const unmove = scroll.on('move', () => { if (el.classList.contains('on')) follow(); });

  return () => {
    events.abort();
    unmove();
    clearTimeout(hiding);
    el.remove();
  };
}
