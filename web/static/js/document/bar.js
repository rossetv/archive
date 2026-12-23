// The document's floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { getList, setList } from '../library/context.js';
import { draw, canLeave } from '../document.js';
import { uncovered } from '../steps.js';
import { openCloseup } from './closeup.js';
import { layer } from './keys.js';
import { beingRead, pageless, setMode } from './reader.js';
import { st, url, can, fail } from './state.js';
import { rerun, moveToTrash, restore, deleteForever } from './actions.js';
import { matches } from './words.js';

// The step button last pressed, for the next document's bar to give the focus back to.
let pressed = null;

// The most matches the server names at once.
const WHOLE = 500;

function actions() {
  const d = st.doc;
  const items = [];
  if (!d.in_trash) {
    // Where no page came of it, there is nothing to read again, whatever its status now says.
    if (can('rerun') && !pageless(d)) {
      items.push({ label: 'File again with AI', hint: 'If the title, date or sender is wrong', icon: 'sparkle', fn: () => rerun('classify', 'Filing again') },
        { label: 'Read the text again', hint: 'If words are missing or wrong', icon: 'paragraph', fn: () => rerun('text', 'Reading the text again') });
    }
    if (can('trash')) items.push(...(items.length ? [{ sep: true }] : []), { label: 'Move to Trash', icon: 'trash', danger: true, fn: moveToTrash });
  } else {
    if (can('restore')) items.push({ label: 'Restore', icon: 'restore', fn: restore });
    if (can('delete_forever')) items.push({ label: 'Delete for good…', icon: 'trash', danger: true, fn: deleteForever });
  }
  return items;
}

// Whether there is anything to read: pages, or the words of a file that has none.
const readable = () => !beingRead(st.doc) && st.doc.pages > 0;
const paged = () => st.doc.pages > 1 && !st.doc.photo && !beingRead(st.doc);

// The pages or their text, at the page being read.
function view(mode) {
  setMode(mode);
  draw();
}

// What a phone's bar has no room for, which its menu holds instead.
function barItems() {
  if (!can('download')) return [];
  return [{ label: 'Download', icon: 'download', fn: () => h('a', { href: url('/download'), download: '' }).click() }];
}

function menuItems() {
  const own = actions();
  if (!matchMedia('(width < 700px)').matches) return own;
  const moved = barItems();
  return [...moved, ...(moved.length && own.length ? [{ sep: true }] : []), ...own];
}

// Where the open document stands in the list it came from, if it is in one.
function place() {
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

async function walk(by, button) {
  const mine = st;
  const here = place();
  if (!here || mine.walking) return;
  mine.walking = true;
  if (button) mine.ctx.barHost.querySelector(`[aria-label="${button}"]`)?.setAttribute('aria-busy', 'true');
  const { api } = mine.ctx;
  let { list } = here;
  let to = here.at + by;
  try {
    for (;;) {
      if (to >= list.ids.length && list.cursor) {
        list = await longer(api, list);
      } else {
        const id = list.ids[to];
        if (id === undefined) return drawBar();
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
  if (st !== mine) return;
  // Asked already: the router is not to ask again.
  mine.drafts = {};
  const hash = `#/doc/${id}${mine.q ? '?q=' + encodeURIComponent(mine.q) : ''}`;
  // A step that waited for a save and then went by itself leaves the button alone, or a stray Enter takes another.
  if (button && !mine.wentAlone) pressed = { id, button };
  // Not the router's replace: it has to see a move from the page on screen, to keep that until the next draws.
  history.replaceState(history.state, '', hash);
  mine.ctx.navigate(hash);
}

function documents({ list, at }) {
  // A list fetched to its end is as long as it is; before that, the count the server gave.
  const total = list.cursor ? Math.max(list.total || 0, list.ids.length) : list.ids.length;
  return h('span', { class: 'docs row-flex', role: 'group', 'aria-label': 'Documents' },
    step('Previous document', 'P', 'chevron-left', -1, at <= 0),
    h('span', { class: 'count row-flex' }, icon('document', 's'), `${at + 1} of ${total}`),
    step('Next document', 'N', 'chevron-right', 1, at >= list.ids.length - 1 && !list.cursor));
}

// Not `disabled` at an end of the list: that would take the focus from the button just pressed.
function step(label, key, glyph, by, end) {
  return tool(label, key, glyph, () => walk(by, label), { 'aria-disabled': String(end) });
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

const numbered = () => [h('b', null, String(st.page)), ` of ${st.doc.pages}`];

// The page being read; pressed, it takes a number to go to.
function counter() {
  return h('form', { class: 'at row-flex', novalidate: true, onsubmit: goTyped, onfocusout: (e) => { if (!e.currentTarget.contains(e.relatedTarget)) typingPage(e.currentTarget, false); } },
    tool('Previous page', '←', 'chevron-left', () => st.scroll?.pages.next(-1), { class: 'tool turn', 'aria-disabled': String(st.page <= 1) }),
    h('button', { type: 'button', class: 'tool count', 'aria-label': 'Go to a page', 'aria-describedby': 'doc-page', title: 'Go to a page', onclick: (e) => askPage(e.currentTarget.form) }, numbered()),
    h('input', { class: 'field goto', type: 'text', inputmode: 'numeric', enterkeyhint: 'go', autocomplete: 'off', 'aria-label': 'Page number', hidden: true, onkeydown: leaveTyping }),
    // A number pad on a phone has no Enter. The press must not take the focus from the box first.
    h('button', { type: 'submit', class: 'tool go', hidden: true, onmousedown: (e) => e.preventDefault() }, 'Go'),
    tool('Next page', '→', 'chevron-right', () => st.scroll?.pages.next(1), { class: 'tool turn', 'aria-disabled': String(st.page >= st.doc.pages) }),
    h('span', { class: 'vh', role: 'status', id: 'doc-page' }, `Page ${st.said} of ${st.doc.pages}`));
}

function typingPage(form, on) {
  form.querySelector('.count').hidden = on;
  form.querySelector('.goto').hidden = !on;
  form.querySelector('.go').hidden = !on;
}

function askPage(form) {
  typingPage(form, true);
  const box = form.querySelector('.goto');
  box.value = st.page;
  box.focus();
  box.select();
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
  typed(form);
  const n = /^\d+$/.test(text) ? Number(text) : 0;
  if (n) st.scroll?.pages.go(n);
}

function leaveTyping(e) {
  if (e.key !== 'Escape') return;
  e.preventDefault();
  typed(e.currentTarget.form);
}

// Matches can be stepped to in the text alone.
function toMatch(by) {
  if (st.mode !== 'text') view('text');
  if (by > 0) matches.next();
  else matches.prev();
}

const found = () => h('span', { class: 'found row-flex', role: 'group', 'aria-label': 'Matches' },
  h('span', { class: 'words-sought', title: st.q }, st.q),
  tool('Previous match', '', 'chevron-up', () => toMatch(-1)),
  tool('Next match', '', 'chevron-down', () => toMatch(1)));

export function drawBar() {
  const { ctx, doc: d } = st;
  st.said ??= st.page;
  const here = place();
  const acts = actions().length > 0;
  const next = h('div', { class: 'bar glass dense fit doc', role: 'toolbar', 'aria-label': 'Document' },
    h('span', { class: 'way row-flex' },
      h('a', { class: 'tool', href: '#/library', 'aria-label': 'Library' }, icon('library'), h('span', { class: 'lbl' }, 'Library')),
      here && documents(here),
      // Below the reader, where the notice is on a narrow screen, nobody sees it on opening.
      d.in_trash && h('span', { class: 'in-trash row-flex' }, icon('trash', 's'), 'In Trash'),
      d.in_trash && can('restore') && h('button', { type: 'button', class: 'btn primary small in-trash-restore', 'aria-busy': st.restoring && 'true', 'aria-disabled': st.restoring && 'true', onclick: restoreHere },
        st.restoring ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : icon('restore', 's'), 'Restore'),
      can('download') && h('a', { class: 'tool get', href: url('/download'), download: '', 'aria-label': 'Download' }, icon('download', 's'), h('span', { class: 'lbl' }, 'Download')),
      (acts || barItems().length > 0) && h('button', { type: 'button', class: ['tool', !acts && 'phone-only'], 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', onclick: (e) => ctx.menu(e.currentTarget, menuItems()) }, icon('more'), h('span', { class: 'lbl' }, 'More')),
      h('span', { class: 'sep' })),
    readable() && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
      ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), title: `${m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Pages'} (T)`, onclick: () => view(m) },
        m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Pages'))),
    paged() && counter(),
    st.scroll?.find && found(),
    readable() && st.mode !== 'text' && st.scroll && tool('Enlarge', '+', 'expand', () => openCloseup()));
  // The bar on screen is changed, not replaced, so that it neither blinks nor drops the focus.
  const bar = ctx.barHost.querySelector('.bar.doc');
  if (bar) {
    const held = bar.contains(document.activeElement) && document.activeElement.ariaLabel;
    update(bar, next);
    // What the bar holds can shift along it, which replaces the control the keyboard was on.
    if (held && document.activeElement === document.body) bar.querySelector(`[aria-label="${held}"]`)?.focus({ preventScroll: true });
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
  at.querySelector('.count').replaceChildren(...numbered());
  const [before, after] = at.querySelectorAll('.turn');
  before.setAttribute('aria-disabled', String(st.page <= 1));
  after.setAttribute('aria-disabled', String(st.page >= st.doc.pages));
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
  const gone = new MutationObserver(() => { if (!bar.isConnected) leave(); });
  gone.observe(st.ctx.barHost, { childList: true });
  leave = () => {
    leave = null;
    cancelAnimationFrame(frame);
    events.abort();
    gone.disconnect();
    keys();
    away(false);
  };
}

// Below the last page, the way on to the next document of the list.
function nextBelow() {
  const after = st.root.querySelector('.after');
  const here = place();
  const more = here && !beingRead(st.doc) && (here.at < here.list.ids.length - 1 || here.list.cursor);
  if (!after || Boolean(more) === Boolean(after.firstChild)) return;
  after.replaceChildren(...(more ? [h('button', { type: 'button', class: 'btn', onclick: () => walk(1, 'Next document') }, 'Next document', icon('chevron-right', 's'))] : []));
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
    st.ctx.barHost.querySelector(`[aria-label="${button}"]`)?.focus({ preventScroll: true });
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

// The bar stays inside the reader's column on wide screens, where its controls fit there.
export function placeBar() {
  if (!st) return;
  const bar = st.ctx.barHost.querySelector('.bar');
  const col = st.root.querySelector('.reader');
  if (!bar) return;
  bar.classList.remove('tight');
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  if (col && innerWidth >= 700) {
    const r = col.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
    // A column too narrow for its controls even so: the bar takes what width the window allows.
    if (bar.scrollWidth > bar.clientWidth + 1) bar.style.removeProperty('max-width');
  }
}
