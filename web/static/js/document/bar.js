// The document's floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { getList, setList } from '../library/context.js';
import { draw, canLeave } from '../document.js';
import { uncovered } from '../steps.js';
import { openCloseup } from './closeup.js';
import { layer } from './keys.js';
import { beingRead, pageless, setMode } from './reader.js';
import { st, can, fail } from './state.js';
import { restore } from './actions.js';
import * as words from '../trash/words.js';
import { inTrashWords } from './callout.js';
import { matches } from './words.js';

// The step button last pressed, for the next document to give the focus back to.
let pressed = null;

const phone = matchMedia('(width < 700px)');

// The most matches the server names at once.
const WHOLE = 500;

// Whether there is anything to read: pages, or the words of a file that has none.
const readable = () => !beingRead(st.doc) && st.doc.pages > 0;
const paged = () => st.doc.pages > 1 && !st.doc.photo && !beingRead(st.doc);

// The pages or their text, at the page being read.
function view(mode) {
  setMode(mode);
  draw();
}

// Where the open document stands in the list it came from, if it is in one.
export function place() {
  const list = getList();
  const at = list ? list.ids.indexOf(Number(st.id)) : -1;
  return at < 0 ? null : { list, at };
}

// The list with what follows its last document, each document once.
async function longer(api, list) {
  // A search is paged by position, which skips one when a correction moves another: its order is asked for
  // whole, as far as the server gives it.
  const asked = new URLSearchParams(list.query);
  const whole = asked.has('q') && !asked.has('sort') && list.total <= WHOLE;
  const r = await api.get(whole ? `/api/documents/ids?${list.query}` : `/api/documents?${list.query}&cursor=${encodeURIComponent(list.cursor)}`);
  const ids = [...new Set(list.ids.concat(whole ? r.ids : r.documents.map((d) => d.id)))];
  return { ...list, ids, cursor: whole ? '' : r.next_cursor || '' };
}

// Deleted, trashed or moved out of sight since the list was made.
async function gone(api, id) {
  try {
    return (await api.get(`/api/documents/${id}`)).in_trash;
  } catch (e) {
    if (e.status === 404 || e.status === 403) return true;
    throw e;
  }
}

export async function walk(by, button) {
  const mine = st;
  const here = place();
  if (!here || mine.walking) return;
  mine.walking = true;
  if (button) mine.root.querySelector(`.along [aria-label="${button}"]`)?.setAttribute('aria-busy', 'true');
  const { api } = mine.ctx;
  let { list } = here;
  let to = here.at + by;
  try {
    for (;;) {
      if (to >= list.ids.length && list.cursor) {
        list = await longer(api, list);
      } else {
        const id = list.ids[to];
        if (id === undefined) return draw();
        const passed = await gone(api, id);
        if (st !== mine) return;
        if (!passed) return await stepTo(id, button);
        list = { ...list, ids: list.ids.filter((other) => other !== id), total: list.total - 1 };
        if (by < 0) to--;
      }
      if (st !== mine) return;
      setList(list);
    }
  } catch (e) {
    if (st === mine) fail(e);
  } finally {
    mine.walking = false;
  }
}

// Puts another document in this one's place in history, so that Back returns to the list.
async function stepTo(id, button) {
  const mine = st;
  if (!await canLeave() || st !== mine) return;
  await uncovered();
  // Going back has already put another page's address there, while this one waits for a save.
  if (st !== mine || location.hash.split('?')[0] !== `#/doc/${mine.id}`) return;
  // Asked already: the router is not to ask again.
  mine.drafts = {};
  const hash = `#/doc/${id}${mine.q ? '?q=' + encodeURIComponent(mine.q) : ''}`;
  // A step that waited for a save and then went by itself leaves the button alone, or a stray Enter takes another.
  if (button && !mine.wentAlone) pressed = { id, button };
  // Not the router's replace: it has to see a move from the page on screen, to keep that until the next draws.
  history.replaceState(history.state, '', hash);
  mine.ctx.navigate(hash);
}

// A button of the bar, its tooltip naming the key that does the same.
function tool(label, key, glyph, onclick, more) {
  return h('button', { type: 'button', class: 'tool', 'aria-label': label, title: key ? `${label} (${key})` : label, onclick, ...more }, icon(glyph, 's'));
}

async function restoreHere() {
  await restore();
  // The button has gone with the Trash, and would take the keyboard with it.
  if (document.activeElement === document.body) document.getElementById('page')?.focus({ preventScroll: true });
}

// What the pill over the bar says of a paper in the Trash, where the details are not beside the page.
function trashedPill(d) {
  if (d.trash?.by_claude && !d.trash.agreed_at) {
    return [h('span', { class: 'in-trash row-flex' }, h('span', { class: 'dot warn', 'aria-hidden': 'true' }), 'Can this one go?'),
      h('button', { type: 'button', class: 'btn primary small', onclick: toTheNote }, 'Answer')];
  }
  const soon = words.daysTo(d.trash.goes_at) <= 7;
  return [h('span', { class: ['in-trash row-flex', soon && 'td-soon'] }, icon('trash', 's'), inTrashWords(d)),
    can('restore') && h('button', { type: 'button', class: 'btn primary small', 'aria-busy': st.ringing && 'true', 'aria-disabled': st.restoring && 'true', onclick: restoreHere },
      st.ringing && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Put it back')];
}

// The note stands above the pages: it is brought back into sight and given the keyboard.
function toTheNote() {
  const note = st.root.querySelector('.td-kept .td-note button');
  note?.scrollIntoView({ block: 'center' });
  note?.focus({ preventScroll: true });
}

const numbered = () => [h('b', null, String(st.page)), h('span', { class: 'of' }, ` of ${st.doc.pages}`)];

// The page being read; pressed, it takes a number to go to.
function counter() {
  return h('form', { class: 'at row-flex', novalidate: true, onsubmit: goTyped, onfocusout: (e) => { if (!e.currentTarget.contains(e.relatedTarget)) typingPage(e.currentTarget, false); } },
    h('button', { type: 'button', class: 'tool count', 'aria-label': 'Go to a page', 'aria-describedby': 'doc-page', title: 'Go to a page', onclick: (e) => askPage(e.currentTarget.form) }, numbered()),
    h('input', { class: 'field goto', type: 'text', inputmode: 'numeric', enterkeyhint: 'go', autocomplete: 'off', 'aria-label': 'Page number', hidden: true, onkeydown: leaveTyping }),
    // A number pad on a phone has no Enter. The press must not take the focus from the box first.
    h('button', { type: 'submit', class: 'tool go', hidden: true, onmousedown: (e) => e.preventDefault() }, 'Go'),
    h('span', { class: 'vh', role: 'status', id: 'doc-page' }, `Page ${st.said} of ${st.doc.pages}`));
}

function typingPage(form, on) {
  form.querySelector('.goto').hidden = !on;
  form.querySelector('.go').hidden = !on;
  form.querySelector('.count').hidden = on;
  placeBar();
}

function askPage(form) {
  const box = form.querySelector('.goto');
  box.value = st.page;
  box.hidden = false;
  box.focus();
  box.select();
  // Only now: hiding what holds the keyboard reads as leaving the form, which puts the counter back.
  typingPage(form, true);
}

// Back to the counter, which takes the keyboard again.
function typed(form) {
  form.querySelector('.count').hidden = false;
  form.querySelector('.count').focus({ preventScroll: true });
  typingPage(form, false);
}

function goTyped(e) {
  e.preventDefault();
  const form = e.currentTarget;
  const text = form.querySelector('.goto').value.trim();
  // Not back to the counter, where Space would open the box again instead of scrolling.
  document.getElementById('page')?.focus({ preventScroll: true });
  typingPage(form, false);
  const n = /^\d+$/.test(text) ? Number(text) : 0;
  if (n) st.scroll?.pages.go(n);
}

function leaveTyping(e) {
  if (e.key !== 'Escape') return;
  e.preventDefault();
  typed(e.currentTarget.form);
}

const found = () => h('span', { class: 'found row-flex', role: 'group', 'aria-label': 'Matches' },
  h('span', { class: 'words-sought', title: st.q }, st.q),
  tool('Previous match', '', 'chevron-up', () => matches.prev()),
  tool('Next match', '', 'chevron-down', () => matches.next()));

export function drawBar() {
  const { ctx, doc: d } = st;
  st.said ??= st.page;
  const narrow = phone.matches;
  const seg = readable() && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
    ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), title: `${m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Pages'} (T)`, onclick: () => view(m) },
      m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Pages')));
  const at = paged() && counter();
  // Matches are marked, and stepped through, in the text alone.
  const sought = st.mode === 'text' && st.scroll?.find && found();
  const enlarge = readable() && st.mode !== 'text' && st.scroll && tool('Enlarge', '+', 'expand', () => openCloseup());
  // At the top of a phone the tools and the place read are two pills; elsewhere one bar holds everything.
  const next = h('div', { class: narrow ? 'bar doc' : 'bar glass dense fit doc', role: 'toolbar', 'aria-label': 'Document' },
    // Seen however far the pages are read, where no details stand beside them. A phone says it on its tabs.
    !narrow && d.in_trash && h('span', { class: 'trashed row-flex' }, trashedPill(d)),
    narrow ? [
      (seg || enlarge) && h('div', { class: 'doc-tools glass dense' }, seg, enlarge),
      (at || sought) && h('div', { class: 'doc-where glass dense' }, at, sought),
    ] : [seg, at, sought, enlarge]);
  // The bar on screen is changed, not replaced, so that it neither blinks nor drops the focus.
  let bar = ctx.barHost.querySelector('.bar.doc');
  // Across the phone's width the bar takes another shape, and is made anew.
  if (bar && bar.classList.contains('glass') === narrow) bar = null;
  if (bar) {
    const held = bar.contains(document.activeElement) && document.activeElement.ariaLabel;
    update(bar, next);
    // What the bar holds can shift along it, which replaces the control the keyboard was on, or take it away.
    if (held && document.activeElement === document.body) (bar.querySelector(`[aria-label="${held}"]`) ?? bar.querySelector('.seg [aria-pressed="true"]'))?.focus({ preventScroll: true });
  } else {
    ctx.barHost.replaceChildren(next);
    attend(next);
  }
  placeBar();
  nextBelow();
  giveBack();
}

// The counter follows the scroll; what is read out waits until the reader stands still.
export function showPage() {
  const at = st.ctx.barHost.querySelector('.at');
  if (!at) return;
  const count = at.querySelector('.count');
  const was = count.textContent.length;
  count.replaceChildren(...numbered());
  // One figure more may be one too many for a phone.
  if (count.textContent.length !== was) placeBar();
}
export function sayPage() {
  const status = st.ctx.barHost.querySelector('.at [role="status"]');
  if (!status || st.said === st.page) return;
  st.said = st.page;
  status.textContent = `Page ${st.page} of ${st.doc.pages}`;
}

// What the page does at a key, apart from moving through the pages, which belongs to the scroll.
const KEYS = {
  t: () => {
    if (!readable()) return false;
    view(st.mode === 'text' ? 'page' : 'text');
  },
  n: () => (place() ? void walk(1) : false),
  p: () => (place() ? void walk(-1) : false),
  '+': () => {
    if (!st.scroll || st.mode === 'text') return false;
    openCloseup();
  },
};

// While the bar is on screen: the keys, and on a phone the bars giving their room to the paper as it is read down.
let leave;
function attend(bar) {
  leave?.();
  // A phone, upright or on its side. The style sheet says the same.
  const tight = matchMedia('(width < 700px), (height < 500px)');
  const events = new AbortController();
  const keys = layer({ ...KEYS, '=': KEYS['+'] });
  const away = (on) => document.body.classList.toggle('bars-away', on);
  let was = scrollY;
  let turns = st.scroll?.pages.turns;
  let frame = 0;
  // A frame later, when the scroll has told whether it was the reader's doing.
  const look = () => {
    frame = 0;
    const y = scrollY;
    const scroll = st?.scroll?.pages;
    const own = !scroll || scroll.turns !== turns;
    turns = scroll?.turns;
    if (y <= 80 || y + innerHeight >= document.scrollingElement.scrollHeight - 2) {
      was = y;
      away(false);
    } else if (Math.abs(y - was) >= 6) {
      if (own) away(tight.matches && y > was);
      was = y;
    }
  };
  const listen = (on, type, fn) => on.addEventListener(type, fn, { passive: true, signal: events.signal });
  listen(window, 'scroll', () => { frame ||= requestAnimationFrame(look); });
  listen(document, 'focusin', (e) => { if (e.target.closest?.('.top, .nav, .bar')) away(false); });
  listen(tight, 'change', () => away(false));
  listen(phone, 'change', () => { if (st) drawBar(); });
  // A warning that comes or goes beside the account button changes the room left of it.
  listen(window, 'archive:me', () => placeBar());
  // The details keep an overrun of a wheel or a finger from the paper only while they scroll: set on a panel with
  // nothing to scroll, it would hold the paper still under it.
  // Said on the frame: a panel unlike the one drawn next is replaced whole, with whatever is being pressed in it.
  const fit = (side) => side.parentElement?.classList.toggle('contain', side.scrollHeight > side.clientHeight);
  // The details may turn short under a resting pointer, which the wheel would tell only after its first notch.
  const sized = new ResizeObserver((entries) => entries.forEach((e) => fit(e.target)));
  const contain = (e) => {
    const side = e.target.closest?.('.doc-side');
    if (!side) return;
    sized.observe(side);
    fit(side);
  };
  for (const type of ['pointerover', 'touchstart', 'wheel']) listen(document, type, contain);
  const gone = new MutationObserver(() => { if (!bar.isConnected) leave(); });
  gone.observe(st.ctx.barHost, { childList: true });
  leave = () => {
    leave = null;
    cancelAnimationFrame(frame);
    events.abort();
    gone.disconnect();
    sized.disconnect();
    keys();
    away(false);
  };
}

// Below the last page, the way on to the next document of the list. Out of the Tab order: it stands ahead of the
// details, and focusing it would throw the reader to the end. The arrows above the title and N do the same.
function nextBelow() {
  const after = st.root.querySelector('.after');
  const here = place();
  const more = here && !beingRead(st.doc) && (here.at < here.list.ids.length - 1 || here.list.cursor);
  if (!after || Boolean(more) === Boolean(after.firstChild)) return;
  after.replaceChildren(...(more ? [h('button', { type: 'button', class: 'btn', tabindex: '-1', onclick: () => walk(1, 'Next document') }, 'Next document', icon('chevron-right', 's'))] : []));
}

// Only the page on screen is printed, as a picture or as text, and the paper says so. A page listener, as browsers print by many routes.
let printNote;
addEventListener('beforeprint', () => {
  printNote?.remove();
  const d = st?.doc;
  st?.root.querySelectorAll('.slot').forEach((slot, i) => slot.classList.toggle('now', i + 1 === st.page));
  if (!d || d.pages < 2 || d.photo || beingRead(d)) return;
  const way = can('download') ? ' To print every page, download the original and print that.' : '';
  const what = st.mode === 'text' ? 'the text of page' : 'page';
  printNote = h('p', null, `Only ${what} ${st.page} of ${d.pages} is printed here.${way}`);
  st.root.querySelector('.reader')?.prepend(printNote);
});
addEventListener('afterprint', () => printNote?.remove());

// Another document is another screen, which starts with the focus on its page.
function giveBack() {
  if (!pressed) return;
  const { id, button } = pressed;
  pressed = null;
  if (id === Number(st.id) && [document.body, document.getElementById('page')].includes(document.activeElement)) {
    st.root.querySelector(`.along [aria-label="${button}"]`)?.focus({ preventScroll: true });
  }
}

const alike = (a, b) => a.nodeName === b.nodeName && a.className === b.className && a.ariaLabel === b.ariaLabel;

// Makes the children of one element say what another's do. A kept control keeps its handler, so no
// handler here may hold anything from the draw that made it.
function update(old, next) {
  const wanted = [...next.childNodes];
  wanted.forEach((want, i) => {
    const has = old.childNodes[i];
    if (!has) old.append(want);
    else if (has.nodeType === 3 && want.nodeType === 3) has.data = want.data;
    else if (has.nodeType === 1 && want.nodeType === 1 && alike(has, want) && has.nodeName !== 'svg') {
      for (const name of ['href', 'title', 'disabled', 'aria-disabled', 'aria-busy', 'aria-pressed']) {
        if (want.hasAttribute(name)) has.setAttribute(name, want.getAttribute(name));
        else has.removeAttribute(name);
      }
      update(has, want);
    } else if (!has.isEqualNode(want)) has.replaceWith(want);
    // Otherwise it stays: an icon drawn anew under a held press would lose the click.
  });
  while (old.childNodes.length > wanted.length) old.lastChild.remove();
}

// What a phone's top row gives up, in turn, where it does not fit: how many pages, Enlarge, the words sought,
// while a page number is typed the tools, and at last the single row.
const GIVE_WAY = ['short', 'bare', 'wordless', 'typing', 'wrapped'];

// On a wide screen the bar stays inside the reader's column, where its controls fit there.
export function placeBar() {
  if (!st) return;
  const bar = st.ctx.barHost.querySelector('.bar');
  const col = st.root.querySelector('.reader');
  if (!bar) return;
  bar.classList.remove('tight', ...GIVE_WAY);
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  // A phone's two pills are added up, not read off the row: the count's way to the corner would count as overflow.
  const needs = () => [...bar.children].reduce((sum, c, i) => sum + Math.max(c.offsetWidth, c.scrollWidth) + (i && parseFloat(getComputedStyle(bar).columnGap)), 0);
  const spills = () => (phone.matches ? needs() : bar.scrollWidth) > bar.clientWidth + 1;
  if (phone.matches) {
    for (const step of GIVE_WAY) {
      if (!spills()) break;
      bar.classList.add(step);
    }
  } else if (col) {
    const r = col.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (spills()) bar.classList.add('tight');
    // A column too narrow for its controls even so: the bar takes what width the window allows.
    if (spills()) bar.style.removeProperty('max-width');
  }
}
