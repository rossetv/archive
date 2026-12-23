// A document: its pages in one scroll, with its details, note, tags and history beside them or, on a narrow window,
// in a sheet, under a head that stands above them.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { loadStyles } from './shell.js';
import { st, setState, url, settle } from './document/state.js';
import { LEFT_IN_DOUBT, askOn, patiently } from './review/pile.js';
import { reader, setMode, startPages, endPages, beingRead, pageless } from './document/reader.js';
import { callout, halfAnswered } from './document/callout.js';
import { along, head, details, tags, note, actions, historyList, fitBoxes } from './document/side.js';
import { drawBar, placeBar } from './document/bar.js';
import { mountLine } from './document/line.js';
import { mountCloseup } from './document/closeup.js';
import { mountMarks } from './document/marks.js';
import { mountHead } from './document/head.js';
import { ownScroll } from './steps.js';
import { askLeave } from './settings/ui.js';

// Where the details stand beside the paper. The style sheet says the same.
const wide = matchMedia('(width >= 1060px) and (height >= 500px)');
const PARTS = [mountLine, mountCloseup, mountMarks, mountHead];
// Where a value of the document can be typed.
const FIELDS = ':is(.doc-side, .doc-top, .doc-sheet)';
// The page, and the sheet of its details, which stands outside it.
const fields = (mine, selector) => [mine.root, mine.sheet?.panel].flatMap((el) => (el ? [...el.querySelectorAll(`${FIELDS} ${selector}`)] : []));

export async function render(root, params, ctx) {
  const query = new URLSearchParams(location.hash.split('?')[1] || '');
  const q = query.get('q') || '';
  const page = Math.max(1, parseInt(query.get('page'), 10) || 1);
  // Where the reader stood when they left this entry of the history, or reloaded it.
  const left = history.state?.spot;
  const spot = left?.id === params.id && left.page === page ? left : null;
  setState({ root, ctx, id: params.id, doc: null, spot, mode: spot?.mode ?? (q ? 'text' : 'page'), page, jump: q && !spot ? page : 0, q, editing: null, addingTag: false, drafts: {}, queue: Promise.resolve(), pending: 0, writes: 0, pill: null, shown: '', since: 0, timer: null });
  const mine = st;
  // Where the reader was is in the address: the browser is not to move them as well.
  ownScroll(true);
  addEventListener('resize', placeBar);
  document.addEventListener('visibilitychange', onVisibility);
  addEventListener('beforeunload', beforeUnload);
  // Asked before a session that has ended is left.
  addEventListener('archive:unsaved', beforeUnload);
  addEventListener('archive:uploaded', reread);
  await Promise.all(['document', 'scroll', 'doc-side', 'words', 'line', 'closeup', 'marks', 'bar'].map(loadStyles));
  if (st === mine) await (mine.reading = load());
}

export function destroy() {
  if (!st) return;
  removeEventListener('resize', placeBar);
  document.removeEventListener('visibilitychange', onVisibility);
  removeEventListener('beforeunload', beforeUnload);
  removeEventListener('archive:unsaved', beforeUnload);
  removeEventListener('archive:uploaded', reread);
  clearTimeout(st.timer);
  st.waiting?.();
  endParts();
  endPages();
  clear(st.ctx.barHost);
  ownScroll(false);
  document.title = 'Archive';
  setState(null);
}

export function canLeave() {
  const mine = st;
  // A second click while the first is still being answered gets the same answer, not a second question.
  mine.leaving ||= mayLeave(mine).finally(() => { mine.leaving = null; });
  return mine.leaving;
}

async function mayLeave(mine) {
  const field = typing();
  field?.commit?.();
  field?.blur();
  // A box the keyboard has left hands its value over a moment later, which would be too late.
  for (const el of fields(mine, 'input')) if (!el.dataset.done) el.commit?.();
  // A typed answer is saved with no draft of its own.
  const answering = () => mine.confirming && mine.ask?.hand.size;
  // Only what was typed or picked is worth waiting for, and not for ever.
  if (Object.values(mine.drafts).some((d) => !d.failed) || answering()) await patiently(mine.queue);
  const said = () => {
    const left = Object.entries(mine.drafts);
    if (left.length) return lossOf(left);
    if (answering()) return 'Your answer is still being saved. If that fails, it is lost.';
    return st === mine && halfAnswered() ? 'What you typed is not saved. If you leave, it is lost.' : '';
  };
  if (st !== mine || !said()) return true;
  const words = h('span', null, said());
  // The save may still end while the question is up.
  return askOn(askLeave(mine.ctx, words), words, mine.queue, said, () => {
    // Closing puts the focus back on what asked to leave, where an Enter meant for Keep editing would step again.
    mine.wentAlone = true;
    document.getElementById('page').focus({ preventScroll: true });
  });
}

// The question, in words that name what would be lost.
function lossOf(drafts) {
  if (drafts.some(([, d]) => d.doubt)) return LEFT_IN_DOUBT;
  const failed = drafts.filter(([, d]) => d.failed);
  const lost = failed.length ? failed : drafts;
  const names = [...new Set(lost.map(([key]) => (/^(un)?tag:/.test(key) ? 'tags' : key)))];
  const one = lost.length === 1;
  const what = `Your ${one ? 'change' : 'changes'} to the ${new Intl.ListFormat('en-GB').format(names)}`;
  if (failed.length) return `${what} ${one ? 'was' : 'were'} not saved. If you leave, ${one ? 'it is' : 'they are'} lost.`;
  return `${what} ${one ? 'is' : 'are'} still being saved. If that fails, ${one ? 'it is' : 'they are'} lost.`;
}

// Typed into a box and not handed over yet. A box writes every line ending its own way.
const unsent = () => fields(st, ':is(input, textarea)').filter((el) => !el.dataset.done && el.value !== el.defaultValue.replace(/\r\n?/g, '\n'));

// A reload, closing the tab or leaving an ended session goes past canLeave.
function beforeUnload(e) {
  // Not once signed out, when nothing can be saved, nor once the page has been emptied for someone else.
  if (!st.ctx.me() || !st.root.isConnected || !(st.pending || Object.keys(st.drafts).length || unsent().length || halfAnswered())) return;
  e.preventDefault();
  e.returnValue = '';
}

function onVisibility() {
  if (document.hidden) clearTimeout(st.timer);
  else if (st.doc) load();
}

// Something changed elsewhere in the app, such as by an Undo on a message. Read after any save on its way, whose
// answer would otherwise have this one thrown away.
function reread() {
  const mine = st;
  // A first read on its way may answer with what was there before; one not yet asked for will see it anyway.
  mine.queue.then(() => mine.reading).then(() => { if (st === mine && mine.reading) load(); });
}

export async function load() {
  const mine = st;
  clearTimeout(mine.timer);
  const { writes } = mine;
  let doc;
  try {
    doc = await mine.ctx.api.get(url());
  } catch (e) {
    if (st !== mine) return;
    const gone = e.status === 404 || e.status === 403;
    if (mine.doc && !gone) return poll();
    return missing(gone ? null : e.message);
  }
  if (st !== mine) return;
  // A reply that crossed a save may be older than what the save brought back.
  if (mine.writes === writes && !mine.pending && (mine.unsure || JSON.stringify(doc) !== JSON.stringify(mine.doc))) {
    settle(mine, doc);
    st.doc = doc;
    // One being read again may have no count for a moment, which is no reason to forget the page.
    if (doc.pages) [st.page, st.jump] = [st.page, st.jump].map((n) => Math.min(n, doc.pages));
    draw();
  }
  poll();
}

function poll() {
  clearTimeout(st.timer);
  if (st.doc.status !== 'processing' || st.doc.in_trash) { st.since = 0; return; }
  st.since ||= Date.now();
  if (!document.hidden) st.timer = setTimeout(load, Date.now() - st.since < 60_000 ? 3000 : 30_000);
}

function missing(problem) {
  endParts();
  endPages();
  // What was typed and not saved goes with the page, so the person's own words are said back.
  const unsure = Object.values(st.drafts).some((d) => d.doubt);
  const lost = [...Object.entries(st.drafts).filter(([key]) => key !== 'collection' && !key.startsWith('untag:')).map(([, d]) => d.value), ...unsent().map((el) => el.value)]
    .filter(Boolean);
  st.sheet?.close();
  clear(st.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('document', 'xl'),
    h('h2', null, problem ? 'This document can’t be shown' : 'This document isn’t here'),
    h('p', null, problem || 'It may have moved to a collection you can’t see, or been deleted.'),
    lost.length > 0 && h('p', { role: 'alert' }, `${unsure ? 'What you typed may not have been saved' : 'What you typed was not saved'}: ${lost.map((text) => `“${text}”`).join(', ')}`),
    h('div', { class: 'actions' }, h('a', { class: 'btn', href: '#/library' }, 'Back to Library')))));
  clear(st.ctx.barHost);
}

// The field being typed in, unless it has already handed its value over.
function typing() {
  const el = document.activeElement;
  return el?.matches(`${FIELDS} :is(input, textarea, select)`) && !el.dataset.done ? el : null;
}

// What tells one control of the panel from another across two draws: its words, and the keys above it.
function placeOf(el) {
  const keys = [];
  for (let n = el; n; n = n.parentElement) if (n.dataset.key !== undefined) keys.push(n.dataset.key);
  return JSON.stringify([el.ariaLabel || el.textContent, ...keys]);
}

// The pages or whatever stands for them. They are built anew only for another file, or one being read: a change to
// the details, a move to the bin or a look at the text keeps them, and the reader's place with them.
function drawReader(box) {
  const d = st.doc;
  const read = beingRead(d);
  const of = JSON.stringify([d.file_info, d.pages, d.photo, read, read && d.step, pageless(d) && d.actions.includes('download'), st.textOnly]);
  if (of !== st.shown) {
    st.shown = of;
    st.mounted = st.mode;
    endPages();
    clear(box).append(reader(), h('div', { class: 'after' }));
  } else if (st.mode !== st.mounted) {
    st.mounted = st.mode;
    setMode(st.mode);
  }
}

// The line, the close-up, the marks and the head of a narrow window are mounted for one scroll, or for none.
function mountParts(els) {
  const scroll = st.scroll?.pages ?? null;
  if (st.parts?.scroll === scroll) return false;
  endParts();
  const drawn = new Set();
  const context = {
    st, scroll, pages: scroll ? st.pages : null, wide, els,
    // Has fn run at every later draw, where what it changes above the pages moves nothing.
    onDraw(fn) {
      drawn.add(fn);
      return () => drawn.delete(fn);
    },
  };
  st.parts = { scroll, drawn, ends: PARTS.map((mount) => mount(context)) };
  return true;
}

function endParts() {
  st.parts?.ends.forEach((end) => end());
  st.parts = null;
}

export function draw() {
  const { root, doc } = st;
  // On a narrow window the head stands above the paper and the rest is in a sheet: nothing is built twice.
  const side = h('aside', { class: 'doc-side', 'aria-label': 'Details' }, wide.matches && [along(), head(), callout(), details(), tags(), note(), actions(), historyList()]);
  let frame = root.querySelector('.docframe');
  const fresh = !frame;
  if (fresh) {
    frame = h('div', { class: 'docframe one' }, h('div', { class: 'doc-gutter' }), h('div', { class: 'doc-top' }), h('div', { class: 'reader' }), side);
    clear(root).append(frame, h('div', { class: 'doc-closeup' }));
    st.shown = '';
  }
  const panel = () => frame.querySelector(':scope > .doc-side');
  drawReader(frame.querySelector(':scope > .reader'));
  const mounted = mountParts({ line: frame.firstChild, head: frame.querySelector(':scope > .doc-top'), closeup: root.querySelector('.doc-closeup') });
  // Only pages on screen have a place to keep.
  const scroll = st.scroll?.started ? st.scroll.pages : null;
  const change = () => {
    // A picker stays whole: its field fills the suggestions that sit beside it.
    if (!fresh) {
      const putBack = holdPanel(panel(), !st.scroll);
      putBack(refresh(panel(), side));
    }
    drawBar();
    document.title = (doc.title || doc.file) + ' · Archive';
    if (!mounted) st.parts.drawn.forEach((fn) => fn());
  };
  if (scroll) scroll.hold(change, fresh ? undefined : inPanel(panel(), scroll));
  else change();
  // The boxes of a page drawn for the first time, too, before anyone is put at what is below them.
  fitBoxes(panel());
  startPages();
}

// Brings what a box holds up to next, keeping the keyboard and whatever is being typed in it, and returns the box,
// which may be next itself by then.
export function refresh(box, next) {
  const field = typing();
  const held = box.contains(document.activeElement) ? document.activeElement : null;
  const place = held && placeOf(held);
  sync(box, next, field?.closest('.picker') || field);
  const now = box.isConnected ? box : next;
  // A control that was drawn anew hands the keyboard to the one in its place.
  if (held && !held.isConnected && document.activeElement === document.body) {
    [...now.querySelectorAll(held.nodeName)].find((el) => placeOf(el) === place)?.focus({ preventScroll: true });
  }
  fitBoxes(now);
  return now;
}

// The first section of the panel that starts on screen.
function sectionRead(panel) {
  const edge = Math.max(0, panel.getBoundingClientRect().top);
  const sections = [...panel.children];
  return sections.find((el) => el.getBoundingClientRect().top >= edge) || sections.at(-1);
}

// A section of the details as a place for the scroll to keep, y down the window: found anew each time, as a redraw
// replaces it.
export function atSection(key, y) {
  const { root } = st;
  return {
    n: Math.max(1, st.doc.pages),
    y,
    el() {
      const now = root.querySelector(`.doc-side > [data-key="${key}"]`);
      // A section that has gone leaves the reader at the foot of the last page.
      if (!now) this.fy ??= 1;
      return now;
    },
  };
}

// On a narrow window the details follow the pages: whoever reads them there is kept at their section, not at a page.
function inPanel(panel, scroll) {
  if (wide.matches || scroll.el.getBoundingClientRect().bottom > innerHeight * 0.35) return undefined;
  const read = sectionRead(panel);
  const { key } = read?.dataset ?? {};
  // At the panel's start, what appears above is there to be seen.
  if (!key || panel.getBoundingClientRect().top >= 0) return undefined;
  let y = read.getBoundingClientRect().top;
  // Within a pixel it has not moved: noted afresh each time, the rounding of the scroll would add up.
  if (st.read?.key === key && Math.abs(st.read.y - y) <= 1) y = st.read.y;
  st.read = { key, y };
  return atSection(key, y);
}

// Notes where the panel is being read, and returns what puts it back there once it has been drawn again. The window
// too, only where there are no pages, whose scroll is otherwise the one thing that moves it.
function holdPanel(panel, windowToo) {
  const top = panel.scrollTop;
  const edge = panel.getBoundingClientRect().top;
  const read = sectionRead(panel);
  const at = read?.getBoundingClientRect().top;
  return (now) => {
    now.scrollTop = top;
    // At the panel's start, what appears above is there to be seen.
    if (!top && edge >= 0) return;
    const same = [...now.children].find((el) => el.dataset.key === read?.dataset.key);
    if (!same) return;
    const moved = same.getBoundingClientRect().top - at;
    if (top) now.scrollTop += moved;
    else if (windowToo) scrollBy(0, moved);
  };
}

const like = (a, b) => a.nodeName === b.nodeName && a.dataset?.key === b.dataset?.key;

// Brings old up to next, leaving alone what has not changed, so that a click in progress still lands, and
// never touching keep, so that typing goes on.
function sync(old, next, keep) {
  if (old === keep) {
    // What is typed stays, but what counts as saved moves on, or a save that ends under the cursor would
    // leave the box looking unsent.
    if (old.matches('textarea') && old.defaultValue !== next.defaultValue) old.defaultValue = next.defaultValue;
    return;
  }
  // A box holding something that is no date has no value another could take over.
  if (old.dataset?.held) return;
  const a = [...old.childNodes];
  const b = [...next.childNodes];
  const paired = old.nodeName === next.nodeName && a.length === b.length && a.every((n, i) => like(n, b[i]));
  if (old.contains(keep)) {
    if (paired) { a.forEach((n, i) => sync(n, b[i], keep)); return; }
    const mine = a.find((n) => n.contains(keep));
    const theirs = b.find((n) => like(mine, n));
    if (!theirs) return;
    const at = b.indexOf(theirs);
    a.filter((n) => n !== mine).forEach((n) => n.remove());
    mine.before(...b.slice(0, at));
    mine.after(...b.slice(at + 1));
    sync(mine, theirs, keep);
  } else if (paired && a.length && !old.matches('input, textarea, select') && old.cloneNode(false).isEqualNode(next.cloneNode(false))) {
    a.forEach((n, i) => sync(n, b[i], keep));
  } else if (!old.isEqualNode(next) || old.value !== next.value) old.replaceWith(next);
}
