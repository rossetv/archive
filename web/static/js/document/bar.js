// The document's floating bar.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { getList, setList } from '../library/context.js';
import { draw, canLeave } from '../document.js';
import { uncovered } from '../steps.js';
import { beingRead, pageless, setMode } from './reader.js';
import { st, url, can, fail } from './state.js';
import { rerun, moveToTrash, restore, deleteForever } from './actions.js';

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

// The pages or their text, at the page being read.
function view(mode) {
  setMode(mode);
  draw();
}

// What a phone's bar has no room for, which its menu holds instead.
function barItems() {
  const d = st.doc;
  const items = [];
  if (!beingRead(d) && d.pages > 0) {
    const text = st.mode === 'text';
    items.push({ label: text ? `Show ${d.photo ? 'photo' : 'page'}` : 'Show text', icon: text ? 'document' : 'paragraph', fn: () => view(text ? 'page' : 'text') });
  }
  if (can('download')) items.push({ label: 'Download', icon: 'download', fn: () => h('a', { href: url('/download'), download: '' }).click() });
  return items;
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
  mine.ctx.barHost.querySelector(`[aria-label="${button}"]`)?.setAttribute('aria-busy', 'true');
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
  if (!mine.wentAlone) pressed = { id, button };
  // Not the router's replace: it has to see a move from the page on screen, to keep that until the next draws.
  history.replaceState(history.state, '', hash);
  mine.ctx.navigate(hash);
}

function documents({ list, at }) {
  // A list fetched to its end is as long as it is; before that, the count the server gave.
  const total = list.cursor ? Math.max(list.total || 0, list.ids.length) : list.ids.length;
  return h('span', { class: 'docs row-flex', role: 'group', 'aria-label': 'Documents' },
    step('Previous document', 'chevron-left', -1, at <= 0),
    h('span', { class: 'count row-flex' }, icon('document', 's'), `${at + 1} of ${total}`),
    step('Next document', 'chevron-right', 1, at >= list.ids.length - 1 && !list.cursor));
}

// Not `disabled` at an end of the list: that would take the focus from the button just pressed.
function step(label, glyph, by, end) {
  return h('button', { type: 'button', class: 'tool', 'aria-label': label, 'aria-disabled': String(end), onclick: () => walk(by, label) }, icon(glyph, 's'));
}

async function restoreHere() {
  await restore();
  // The button has gone with the Trash, and would take the keyboard with it.
  if (document.activeElement === document.body) document.getElementById('page')?.focus({ preventScroll: true });
}

export function drawBar() {
  const { ctx, doc: d } = st;
  st.said ??= st.page;
  const paged = d.pages > 1 && !d.photo && !beingRead(d);
  const here = place();
  const acts = actions().length > 0;
  const next = h('div', { class: 'bar glass dense fit doc', role: 'toolbar', 'aria-label': 'Document' },
    h('a', { class: 'tool', href: '#/library', 'aria-label': 'Library' }, icon('library'), h('span', { class: 'lbl' }, 'Library')), h('span', { class: 'sep' }),
    (here || paged) && h('span', { class: 'walk' },
      here && documents(here), here && h('span', { class: 'sep' }),
      paged && h('span', { class: 'at row-flex' },
        h('span', { class: 'count', 'aria-hidden': 'true' }, `${st.page} of ${d.pages}`),
        h('span', { class: 'vh', role: 'status' }, `Page ${st.said} of ${d.pages}`)),
      paged && h('span', { class: 'sep' })),
    // Below the reader, where the notice is on a narrow screen, nobody sees it on opening.
    d.in_trash && h('span', { class: 'in-trash row-flex' }, icon('trash', 's'), 'In Trash'),
    d.in_trash && can('restore') && h('button', { type: 'button', class: 'btn primary small in-trash-restore', 'aria-busy': st.restoring && 'true', 'aria-disabled': st.restoring && 'true', onclick: restoreHere },
      st.restoring ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : icon('restore', 's'), 'Restore'),
    !beingRead(d) && d.pages > 0 && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
      ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), onclick: () => view(m) },
        m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Page'))),
    h('span', { class: 'sep' }),
    can('download') && h('a', { class: 'tool get', href: url('/download'), download: '', 'aria-label': 'Download' }, icon('download', 's'), h('span', { class: 'lbl' }, 'Download')),
    (acts || barItems().length > 0) && h('button', { type: 'button', class: ['tool', !acts && 'phone-only'], 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', onclick: (e) => ctx.menu(e.currentTarget, menuItems()) }, icon('more'), h('span', { class: 'lbl' }, 'More')));
  // The bar on screen is changed, not replaced, so that it neither blinks nor drops the focus.
  const bar = ctx.barHost.querySelector('.bar.doc');
  if (bar) {
    const held = bar.contains(document.activeElement) && document.activeElement.ariaLabel;
    update(bar, next);
    // What the bar holds can shift along it, which replaces the control the keyboard was on.
    if (held && document.activeElement === document.body) bar.querySelector(`[aria-label="${held}"]`)?.focus({ preventScroll: true });
  } else ctx.barHost.replaceChildren(next);
  placeBar();
  nextBelow();
  giveBack();
}

// The counter follows the scroll; what is read out waits until the reader stands still.
export function showPage() {
  const count = st.ctx.barHost.querySelector('.at .count');
  if (count) count.textContent = `${st.page} of ${st.doc.pages}`;
}
export function sayPage() {
  const status = st.ctx.barHost.querySelector('.at [role="status"]');
  if (!status || st.said === st.page) return;
  st.said = st.page;
  status.textContent = `Page ${st.page} of ${st.doc.pages}`;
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
      for (const name of ['href', 'disabled', 'aria-disabled', 'aria-busy', 'aria-pressed']) {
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
