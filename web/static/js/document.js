// A document: its pages and text on the left, its details, note, tags and history on the right.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { loadStyles } from './shell.js';
import { st, setState, url, settle } from './document/state.js';
import { LEFT_IN_DOUBT } from './review/pile.js';
import { reader, strip } from './document/reader.js';
import { callout } from './document/callout.js';
import { head, details, tags, note, historyList } from './document/side.js';
import { drawBar, placeBar } from './document/bar.js';
import { askLeave } from './settings/ui.js';

export async function render(root, params, ctx) {
  const query = new URLSearchParams(location.hash.split('?')[1] || '');
  const q = query.get('q') || '';
  const page = Math.max(1, parseInt(query.get('page'), 10) || 1);
  setState({ root, ctx, id: params.id, doc: null, mode: q ? 'text' : 'page', page, jump: q ? page : 0, q, editing: null, addingTag: false, drafts: {}, queue: Promise.resolve(), pending: 0, writes: 0, pill: null, shown: '', since: 0, timer: null, observer: null });
  const mine = st;
  addEventListener('resize', placeBar);
  document.addEventListener('visibilitychange', onVisibility);
  addEventListener('beforeunload', beforeUnload);
  // Asked before a session that has ended is left.
  addEventListener('archive:unsaved', beforeUnload);
  addEventListener('archive:uploaded', reread);
  await Promise.all(['document', 'doc-side'].map(loadStyles));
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
  if (st.observer) st.observer.disconnect();
  clear(st.ctx.barHost);
  document.title = 'Archive';
  setState(null);
}

// How long leaving waits for a save before asking.
const PATIENCE = 3000;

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
  for (const el of mine.root.querySelectorAll('.doc-side input')) if (!el.dataset.done) el.commit?.();
  // Only what was typed or picked is worth waiting for, and not for ever.
  if (Object.values(mine.drafts).some((d) => !d.failed)) await Promise.race([mine.queue, new Promise((done) => setTimeout(done, PATIENCE))]);
  const left = Object.values(mine.drafts);
  if (st !== mine || !left.length) return true;
  const words = h('span', null, lossOf(Object.entries(mine.drafts)));
  const question = askLeave(mine.ctx, words);
  let asking = true;
  // The save may still end while the question is up: with nothing left to lose it goes, else it says what failed.
  mine.queue.then(() => {
    if (!asking) return;
    const still = Object.entries(mine.drafts);
    if (still.length) {
      words.textContent = lossOf(still);
      return;
    }
    question.leave();
    // Closing puts the focus back on what asked to leave, where an Enter meant for Keep editing would step again.
    mine.wentAlone = true;
    document.getElementById('page').focus({ preventScroll: true });
  });
  return question.answer.finally(() => { asking = false; });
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
const unsent = () => [...st.root.querySelectorAll('.doc-side :is(input, textarea)')].filter((el) => !el.dataset.done && el.value !== el.defaultValue.replace(/\r\n?/g, '\n'));

// A reload, closing the tab or leaving an ended session goes past canLeave.
function beforeUnload(e) {
  // Not once signed out, when nothing can be saved, nor once the page has been emptied for someone else.
  if (!st.ctx.me() || !st.root.isConnected || !(st.pending || Object.keys(st.drafts).length || unsent().length)) return;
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
    st.page = Math.min(st.page, Math.max(1, doc.pages));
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
  // What was typed and not saved goes with the page, so the person's own words are said back.
  const unsure = Object.values(st.drafts).some((d) => d.doubt);
  const lost = [...Object.entries(st.drafts).filter(([key]) => key !== 'collection' && !key.startsWith('untag:')).map(([, d]) => d.value), ...unsent().map((el) => el.value)]
    .filter(Boolean);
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
  return el?.matches('.doc-side :is(input, textarea, select)') && !el.dataset.done ? el : null;
}

// What tells one control of the panel from another across two draws: its words, and the keys above it.
function placeOf(el) {
  const keys = [];
  for (let n = el; n; n = n.parentElement) if (n.dataset.key !== undefined) keys.push(n.dataset.key);
  return JSON.stringify([el.ariaLabel || el.textContent, ...keys]);
}

export function draw() {
  const { root, doc } = st;
  const y = scrollY;
  const side = h('aside', { class: 'doc-side', 'aria-label': 'Details' }, callout(), head(), details(), tags(), note(), historyList());
  let frame = root.querySelector('.docframe');
  const field = typing();
  const held = frame?.lastChild.contains(document.activeElement) ? document.activeElement : null;
  const place = held && placeOf(held);
  let putBack;
  // A picker stays whole: its field fills the suggestions that sit beside it.
  if (frame) {
    putBack = holdPanel(frame.lastChild);
    sync(frame.lastChild, side, field?.closest('.picker') || field);
    // A control that was drawn anew hands the keyboard to the one in its place.
    if (held && !held.isConnected && document.activeElement === document.body) {
      [...frame.lastChild.querySelectorAll(held.nodeName)].find((el) => placeOf(el) === place)?.focus({ preventScroll: true });
    }
  } else {
    frame = h('div', { class: 'docframe' }, h('div', { class: 'reader' }), side);
    clear(root).append(frame);
    st.shown = '';
  }
  // Not the page: turning changes the sheet in place, and drawing it again would send the strip to its start.
  const shown = JSON.stringify([st.mode, doc.status, doc.step, doc.pages, doc.photo, doc.in_trash]);
  if (shown !== st.shown) {
    st.shown = shown;
    if (st.observer) st.observer.disconnect();
    clear(frame.firstChild).append(...[reader(), strip()].filter(Boolean));
  }
  drawBar();
  document.title = (doc.title || doc.file) + ' · Archive';
  scrollTo(0, y);
  // After the title has been given its height.
  if (putBack) queueMicrotask(() => putBack(frame.lastChild));
}

// Notes where the panel is being read, and returns what puts it back there once it has been drawn again.
function holdPanel(panel) {
  const top = panel.scrollTop;
  const edge = panel.getBoundingClientRect().top;
  const sections = [...panel.children];
  const read = sections.find((el) => el.getBoundingClientRect().top >= Math.max(0, edge)) || sections.at(-1);
  const at = read?.getBoundingClientRect().top;
  return (now) => {
    now.scrollTop = top;
    // At the panel's start, what appears above is there to be seen.
    if (!top && edge >= 0) return;
    const same = [...now.children].find((el) => el.dataset.key === read?.dataset.key);
    if (!same) return;
    const moved = same.getBoundingClientRect().top - at;
    if (top) now.scrollTop += moved;
    else scrollBy(0, moved);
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
