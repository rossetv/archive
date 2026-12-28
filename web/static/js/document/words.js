// The words of a document's pages in the one scroll, and the way through the matches of a search.
import { h, mark } from '../dom.js';
import { fail, st, url } from './state.js';

const AT_ONCE = 3;
// For the height of a page whose text has not come.
// Wider than a character is, as many lines end early.
const CHAR = 14;
const LINE = 27;
const AROUND = 60;
const SOME_TEXT = 1500;

// The text of each page, fetched as it is wanted and held until the document is left.
export function textStore(api, base, q) {
  const pages = new Map();
  const ears = new Set();
  const search = q ? `&q=${encodeURIComponent(q)}` : '';
  let queue = [];
  let running = 0;
  let over = false;

  const tell = (n) => { if (!over) ears.forEach((fn) => fn(n)); };

  // Resolves to the page, {state: 'ok' | 'failed', text, ranges, error}. A failed one is asked for again.
  function load(n) {
    let page = pages.get(n);
    if (page && page.state !== 'failed') return page.done;
    const again = Boolean(page);
    page = { state: 'waiting' };
    pages.set(n, page);
    running++;
    page.done = api.get(`${base}/text?page=${n}${search}`)
      .then(({ text, ranges }) => Object.assign(page, { state: 'ok', text, ranges }), (e) => Object.assign(page, { state: 'failed', error: e.message }))
      .then(() => {
        running--;
        tell(n);
        pump();
        return page;
      });
    if (again) tell(n);
    return page.done;
  }

  function pump() {
    while (!over && running < AT_ONCE && queue.length) {
      const n = queue.shift();
      if (!pages.has(n)) load(n);
    }
  }

  return {
    at: (n) => pages.get(n),
    load,
    // The pages needed now, the first the most. What was wanted before and not yet asked for is forgotten.
    want(ns) {
      queue = ns.filter((n) => !pages.has(n));
      pump();
    },
    listen(fn) {
      ears.add(fn);
      return () => ears.delete(fn);
    },
    end() {
      over = true;
      ears.clear();
    },
  };
}

// Fills the scroll with those texts. store knows how long each is before it comes; current() is the match stood on.
export function words(doc, texts, store, current) {
  const drawn = new Map();
  const measured = new Map();
  // However wide the paper's column is, a line of text is not.
  const most = parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--width-column'));

  function guess(n, w) {
    const chars = store?.at(n).text ?? SOME_TEXT;
    return Math.round(AROUND + Math.max(1, Math.ceil(chars / (w / CHAR))) * LINE);
  }

  function box(n, { fit }) {
    const w = Math.round(Math.min(fit, most));
    const el = drawn.get(n);
    if (texts.at(n)?.state === 'ok' && el?.isConnected && Math.abs(el.offsetWidth - w) <= 1) measured.set(n, { w, h: el.offsetHeight });
    const known = measured.get(n);
    return { w, h: known?.w === w ? known.h : guess(n, w), pad: 0 };
  }

  function body(slot, page) {
    if (page?.state === 'ok') {
      // Where text was left out of a long document, a page that lost it looks like a blank one.
      if (!page.text) return h('p', { class: 'words-none' }, doc.text_cut ? 'No text here. This document has more text than is kept.' : 'No text on this page');
      return h('div', { class: 'words' }, mark(page.text, page.ranges));
    }
    if (page?.state === 'failed') {
      const again = () => {
        // The button goes, and would take the keyboard with it.
        slot.leaf.tabIndex = -1;
        slot.leaf.focus({ preventScroll: true });
        texts.load(slot.n);
      };
      return h('p', { class: 'words-fail', role: 'alert' }, page.error + ' ', h('button', { type: 'button', class: 'btn small', onclick: again }, 'Retry'));
    }
    return h('div', { class: 'words-wait' }, h('span', { class: 'vh' }, 'Loading…'), Array.from({ length: 6 }, () => h('i')));
  }

  return {
    box,
    draw(slot) {
      const page = texts.at(slot.n);
      const state = page?.state ?? 'waiting';
      const key = `words ${state}`;
      if (slot.key === key) return;
      slot.key = key;
      slot.leaf.dataset.state = state;
      if (state === 'waiting') slot.leaf.setAttribute('aria-busy', 'true');
      else slot.leaf.removeAttribute('aria-busy');
      const el = h('div', { class: 'words-page' }, h('h2', { class: 'words-n' }, `Page ${slot.n}`), body(slot, page));
      drawn.set(slot.n, el);
      const on = current();
      if (on?.n === slot.n) el.querySelectorAll('mark')[on.i]?.classList.add('on');
      slot.face.replaceChildren(el);
    },
    want: (ns) => texts.want(ns),
    drop: () => texts.want([]),
    // A text once shown stays, so that the browser's own find and a selection keep working.
    keeps: (n) => texts.at(n)?.state === 'ok',
    listen(fn) {
      const ends = [texts.listen(fn), store?.listen((n) => { if (!n) fn(0); })];
      return () => ends.forEach((end) => end?.());
    },
    end() {},
  };
}

/* ---------- the matches of a search ---------- */

const ears = new Set();
const told = () => ears.forEach((fn) => fn());

// The open document's matches, for the bar and the page line. pages is empty until the server has named them;
// at is the match stood on, {n: page, i: which one on it}, or null.
export const matches = {
  get pages() { return st?.scroll?.find?.pages ?? []; },
  get at() { return st?.scroll?.find?.at ?? null; },
  next: () => st?.scroll?.find?.step(1),
  prev: () => st?.scroll?.find?.step(-1),
  // fn() is called as pages or at change. Returns what ends it.
  listen(fn) {
    ears.add(fn);
    return () => ears.delete(fn);
  },
};

// line(): how far down the window a match is put.
export function finder({ q, total, scroll, texts, line }) {
  const { api } = st.ctx;
  const path = url(`/matches?q=${encodeURIComponent(q)}`);
  let pages = [];
  let at = null;
  let asked = null;
  let busy = Promise.resolve();
  let over = false;

  // Resolves to nothing, or to why the pages could not be had.
  function ask() {
    asked ??= api.get(path).then((r) => {
      if (over) return;
      pages = r.pages;
      told();
    }, (e) => {
      asked = null;
      return e;
    });
    return asked;
  }

  const marksOn = (n) => scroll.el.children[n - 1].querySelectorAll('.words mark');

  // The marks on page n once its text is in, or null should it not come.
  async function marksOf(n) {
    const page = await texts.load(n);
    return page.state === 'ok' ? marksOn(n) : null;
  }

  // Returns what tells whether to leave the reader be: they have moved or done one of types, or left the text.
  // Its end() is to be called once it is done with.
  function watch(types) {
    const turns = scroll.turns;
    const events = new AbortController();
    let done = false;
    for (const type of types) addEventListener(type, () => { done = true; }, { passive: true, signal: events.signal });
    const moved = () => over || done || scroll.turns !== turns || !scroll.el.parentElement.classList.contains('reading-words');
    moved.end = () => events.abort();
    return moved;
  }

  function stand(n, i, jump) {
    scroll.el.querySelector('mark.on')?.classList.remove('on');
    at = { n, i };
    const el = marksOn(n)[i];
    el?.classList.add('on');
    told();
    // Wrapped, so that whoever comes next does not wait for the glide.
    return { arrived: scroll.go(n, el ? { el, y: line(), jump } : { jump }) };
  }

  // Returns what stand() does, or nothing where the reader is left be.
  async function walk(by, moved) {
    const failed = await ask();
    if (failed && !over) fail(failed);
    const here = at?.n ?? st.page;
    const far = (n) => (((n - here) * by) % total + total) % total;
    const order = [...new Set(at ? [...pages, here] : pages)].sort((a, b) => far(a) - far(b));
    // The page of the match stood on comes round again last.
    if (at && order[0] === here) order.push(order.shift());
    if (at) {
      const marks = await marksOf(here);
      if (moved()) return;
      if (marks?.[at.i + by]) return stand(here, at.i + by);
    }
    for (const n of order) {
      const marks = await marksOf(n);
      if (moved()) return;
      // Its place says what went wrong, and the next step goes on from it.
      if (!marks) return stand(n, -1);
      if (marks.length) return stand(n, by > 0 ? 0 : marks.length - 1);
    }
  }

  ask();

  return {
    get pages() { return pages; },
    get at() { return at; },
    // To the first match on page n, the page the search found, unless the reader has moved meanwhile.
    async land(n) {
      const moved = watch(['wheel', 'touchstart', 'mousedown', 'keydown']);
      const marks = await marksOf(n);
      if (!moved() && !at && marks?.length) stand(n, 0, true);
      moved.end();
    },
    // To the next match, or with -1 the one before, round the ends of the document. Resolves once there.
    step(by) {
      const done = busy.then(async () => {
        const moved = watch(['wheel', 'touchmove']);
        const to = moved() ? null : await walk(by, moved);
        moved.end();
        return to;
      });
      busy = done;
      return done.then((to) => to?.arrived);
    },
    end() { over = true; },
  };
}
