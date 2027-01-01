// Picking several papers and acting on all of them at once. An action only reaches the picked papers that are part
// of what is open; the other picks are remembered and said so.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { face, folder } from '../art.js';
import { closeMenu } from '../menu.js';
import { attributes, accountText, dateText } from '../attributes.js';
import { sameName, showFirstPage, thisCentury } from '../common.js';
import {
  BULK_CAP, fmtN, pageOf, put, title, S, T, M, selectionOn, filterParams, layer, piled, open, plain,
  CORE, attr, lower, some, oneOf, findWords, readAmount,
} from './state.js';
import { load, recount, behind } from './data.js';
import { drawBand, searchOverPicking } from './band.js';
import { send } from './fly.js';
import { closeDocs } from './meaning.js';
import { moveTo } from './keys.js';
import { reveal } from './spread.js';
import { nameParts } from './more.js';
import { listen } from './drop.js';

const papers = (n) => pageOf(n, 'paper', 'papers');
const phone = () => matchMedia('(width < 700px)').matches;
const capital = (word) => word.charAt(0).toUpperCase() + word.slice(1);

let anchor = null; // the last paper picked by itself, where a range starts
let busy = false;
let healing = false; // whether the ids of what lies in piles are being asked for
let noIds = false; // the server cannot list every match
let el = null;
let parts = null;
let shut = false; // whether More has closed because its papers went, and left the keyboard nowhere
let later = []; // rows of a phone's menu opened while something was awaited, which work once it has come
let jump = null; // the way to the bar, which stands after the whole page
let from = null; // where the keyboard was when it came to that
let watcher = null;
const seen = new Map(); // picked papers as last loaded, by id: their pictures, titles and names
const asked = new Map(); // those in the hand that no list had, as the server gave them once: only for their pictures
const inPile = new Map(); // the ids of a pile picked, by its key, under the filters in `inPileFor`
let inPileFor = '';

export const picking = () => selectionOn();

const joined = (a, b) => [...new Map([...a, ...b].map((d) => [d.id, d])).values()];
// The papers in the order they stand on the page. Some have left it, so this is not read from the page.
const shown = () => (piled() ? T.piles?.one_offs || [] : joined(T.docs, closeDocs()));
const shownIds = () => shown().map((d) => d.id);
// The ids of every match of one query, fetched to pick them all, or because picks lie outside what is loaded.
const matched = () => (T.matched && T.matched.lib === T.lib && T.matched.query === String(filterParams()) ? T.matched : null);

// The ids held answer another query, or are from before a change: nothing is acted on until load() asks again.
export const awaitingIds = () => Boolean(T.matched && (T.matched.old || !matched()));
const waiting = () => busy || healing || awaitingIds();

function sendable() {
  const here = new Set([...T.docs.map((d) => d.id), ...shownIds(), ...(matched()?.ids || [])]);
  return [...T.picked].filter((id) => here.has(id));
}

/* ---------- what is picked ---------- */

// Nothing is picked, and so nothing can be done to a paper, until a kept list has been confirmed.
function add(ids) {
  if (T.unchecked) return;
  for (const id of ids) {
    if (T.picked.has(id)) continue;
    if (T.picked.size >= BULK_CAP) return M.ctx.toast(`Up to ${BULK_CAP} papers at a time`);
    T.picked.add(id);
  }
}

function redraw() {
  drawPicked();
  drawBand();
}

export function start() {
  if (!M.ctx.can('edit') || T.unchecked) return;
  // A phone's Select hides as picking starts, and would leave the keyboard nowhere.
  const hides = document.activeElement?.matches('.l-pick-select:focus-visible');
  // A search still holding the keyboard would keep the bar out of sight.
  T.input?.blur();
  T.selecting = true;
  redraw();
  if (hides) {
    from = T.orderButton;
    jump.focus({ preventScroll: true });
  }
}

const toBar = () => [parts.all, ...parts.tools, parts.cross].find((b) => b.checkVisibility({ visibilityProperty: true }))?.focus({ preventScroll: true });

// From a picked paper Tab goes to the way to the bar first, and from there on as it would have.
export function tab(e) {
  if (!selectionOn() || !el || el.inert) return;
  const at = document.activeElement;
  if (at === jump) {
    // Shift goes back to where it came from; Tab goes on past a paper, and to the button beside a Select that hid.
    const stay = e.shiftKey || from === T.orderButton;
    from?.focus({ preventScroll: true });
    if (stay && document.activeElement === from) e.preventDefault();
  } else if (!e.shiftKey && at?.matches('.l-card.picked')) {
    e.preventDefault();
    from = at;
    jump.focus({ preventScroll: true });
  }
}

export function pick(id, range = false) {
  if (!M.ctx.can('edit') || T.unchecked) return;
  const ids = shownIds();
  const from = ids.indexOf(anchor);
  const to = ids.indexOf(id);
  if (range && T.picked.size && from >= 0 && to >= 0) add(ids.slice(Math.min(from, to), Math.max(from, to) + 1));
  else {
    if (T.picked.has(id)) T.picked.delete(id);
    else add([id]);
    anchor = id;
  }
  if (!T.picked.size) T.selecting = false;
  redraw();
}

// A pile is picked whole, its ids from the server; pressed when all of it is picked, or as much as fits, it is put back.
export async function pickPile(pile) {
  if (!M.ctx.can('edit') || T.unchecked) return;
  const lib = T.lib;
  const query = String(filterParams());
  if (inPileFor !== query) { inPile.clear(); inPileFor = query; }
  let ids = inPile.get(pile.key);
  if (ids?.every((id) => T.picked.has(id)) || (T.picked.size >= BULK_CAP && ids?.some((id) => T.picked.has(id)))) {
    for (const id of ids) T.picked.delete(id);
    if (!T.picked.size) T.selecting = false;
    return redraw();
  }
  const params = filterParams();
  params.append('pile', pile.key);
  try {
    ids = (await M.ctx.api.get('/api/documents/ids?' + params)).ids;
  } catch (e) {
    return M.ctx.toast(e.message, { kind: 'bad' });
  }
  if (T.lib !== lib || String(filterParams()) !== query) return;
  inPile.set(pile.key, ids);
  // They are part of what is open, though no list has them.
  const have = matched();
  T.matched = { lib, query, sort: S.sort, ids: [...new Set([...(have?.ids || []), ...ids])], total: have?.total ?? T.matches };
  T.selecting = true;
  add(ids);
  redraw();
}

// A paper the keyboard is sent to. shown: the keys brought it there, so it is scrolled clear of the bars.
function toPaper(id, shown) {
  const card = id && reveal(id);
  if (shown && card) moveTo(card);
  else card?.focus({ preventScroll: true });
  return Boolean(card);
}

// What had the focus on the bar is gone: the bar takes it back where it stays, else the paper now at that place or
// the last, else the heading.
function keepKeyboard(at, shown) {
  const now = document.activeElement;
  // A bar on its way out may still hold it.
  if (now !== document.body && !(el?.inert && el.contains(now))) return;
  if (el?.isConnected && !el.inert) return toBar();
  const ids = shownIds();
  if (!toPaper(ids[Math.min(at, ids.length - 1)], shown)) (T.openEl?.querySelector('h1') || T.selectBtn)?.focus({ preventScroll: true });
}

export function end() {
  if (!selectionOn()) return;
  const inBar = el?.contains(document.activeElement);
  const onCard = document.activeElement?.closest?.('[data-id]');
  T.picked.clear();
  T.selecting = false;
  anchor = null;
  redraw();
  // Not the search box: that would raise the phone's keyboard.
  if (!onCard) {
    if (T.selectBtn?.offsetWidth) T.selectBtn.focus({ preventScroll: true });
    else if (inBar) cards()[0]?.focus({ preventScroll: true });
  }
}

function showHidden() {
  // The button goes with the filters, and must not take the focus with it.
  parts.cross.focus({ preventScroll: true });
  open({});
}

function dropHidden() {
  const held = el.contains(document.activeElement);
  T.picked = new Set(sendable());
  if (!T.picked.size) T.selecting = false;
  redraw();
  if (held) keepKeyboard(0);
}

// sort: the list's own order, so that "first 500" are the ones on top.
async function fetchMatched(sort) {
  const query = String(filterParams());
  const lib = T.lib;
  const params = filterParams();
  if (sort) params.set('sort', sort);
  const r = await M.ctx.api.get('/api/documents/ids?' + params);
  return { lib, query, sort, ids: r.ids, total: r.total };
}

// For a list about to be drawn with these rows: asks again which papers match, if a pick is on none of them.
export async function matchTicked(docs) {
  const here = new Set(docs.map((d) => d.id));
  if (noIds || [...T.picked].every((id) => here.has(id))) return null;
  // The order the picks were made under, so that a new sort does not change which are the first ones.
  const under = T.matched ? T.matched.sort : new URLSearchParams(T.query || '').get('sort');
  // The server has no best match without a search.
  const sort = under === 'best' && !S.q ? null : under;
  try {
    const found = await fetchMatched(sort);
    // Only the first ones are given: newer documents push picks past them, and the other end still has those.
    const other = { newest: 'oldest', oldest: 'newest' }[sort || (S.q ? '' : 'newest')];
    if (other && found.total > found.ids.length && [...T.picked].some((id) => !here.has(id) && !found.ids.includes(id))) {
      found.ids = found.ids.concat((await fetchMatched(other)).ids);
    }
    return found;
  } catch (e) {
    if (e.status === 404) noIds = true;
    else M.ctx.toast(e.message, { kind: 'bad' });
    return null;
  }
}

// What lies in piles comes with no list, so the picks outside the one-offs are asked for here.
export async function heal() {
  const lib = T.lib;
  const one = T.piles?.one_offs || [];
  if (healing || T.matched || T.busy || T.unchecked || !piled() || !T.piles || noIds) return;
  const here = new Set(one.map((d) => d.id));
  if ([...T.picked].every((id) => here.has(id))) return;
  healing = true;
  const found = await matchTicked(one);
  healing = false;
  if (T.lib !== lib || !found || found.query !== String(filterParams())) return;
  T.matched = found;
  redraw();
}

// After a change the ids fetched before may name papers that have left.
function forgetMatched() {
  recount();
  if (!T.matched) return;
  T.matched.old = true;
  drawPicked();
}

/* ---------- the bar ---------- */

// All is every match of the words and filters, and what is shown as close in meaning.
const total = () => ((piled() || T.next) && !noIds ? T.matches + closeDocs().length : shownIds().length);

async function pickAll() {
  if (T.unchecked) return;
  const lib = T.lib;
  const listed = T.docs;
  if ((piled() || T.next) && !noIds) {
    try {
      const all = await fetchMatched(S.sort);
      // Ids for filters that have changed since would leave the actions waiting.
      if (T.lib !== lib || all.query !== String(filterParams())) return;
      T.matched = all;
      T.picked = new Set([...all.ids, ...closeDocs().map((d) => d.id)].slice(0, BULK_CAP));
      // The list was loaded again meanwhile, so the ids are asked again too. One that lacks what has come since it was
      // opened is laid out anew, so that no paper is picked that it does not have. As many may have gone as have come,
      // so the rows themselves are held against the ids as far as the last one drawn.
      const drawn = new Set(T.docs.map((d) => d.id));
      const missed = all.ids.slice(0, all.ids.findLastIndex((id) => drawn.has(id)) + 1).some((id) => !drawn.has(id));
      if (T.docs !== listed || all.total !== T.matches || behind() || missed) { forgetMatched(); load(); }
      return redraw();
    } catch (e) {
      if (e.status !== 404) return M.ctx.toast(e.message, { kind: 'bad' });
      noIds = true;
    }
  }
  add(shownIds());
  redraw();
}

const allLabel = () => (total() > BULK_CAP ? `First ${fmtN(BULK_CAP)} of ${fmtN(total())}` : `All ${fmtN(total())}`);

function tool(ic, label, fn, menu = true) {
  const b = h('button', { type: 'button', class: 'tool', 'aria-label': label, 'aria-haspopup': menu ? 'menu' : null,
    onclick: (e) => { if (!waiting() && b.getAttribute('aria-disabled') !== 'true') fn(e.currentTarget); } },
  icon(ic, 's'), h('span', { class: 'lbl' }, label));
  parts.tools.push(b);
  return b;
}

// The attributes whose values can be set, added or taken off several papers, but for Tags, which has its own place,
// and the note, which each paper has for itself.
const bulkable = () => attributes(M.ctx).filter((a) => a.builtin !== 'tag' && a.builtin !== 'note');
const collections = () => M.ctx.me().collections || [];

function build() {
  parts = { tools: [] };
  parts.hand = h('span', { class: 'l-pick-hand', 'aria-hidden': 'true' });
  parts.num = h('span', { class: 'l-pick-count' });
  parts.all = h('button', { type: 'button', class: 'tool l-pick-all', onclick: () => { if (!waiting()) pickAll(); } });
  parts.hidden = h('span');
  parts.show = h('button', { type: 'button', class: 'btn ghost small', onclick: showHidden }, 'Show');
  parts.note = h('div', { class: 'l-pick-note' }, parts.hidden, parts.show,
    h('button', { type: 'button', class: 'btn ghost small', onclick: dropHidden }, 'Drop'));
  parts.cross = h('button', { type: 'button', class: 'icon-btn l-pick-cross', 'aria-label': 'Stop selecting', onclick: end }, icon('close', 's'));
  const more = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'More', 'aria-haspopup': 'menu',
    onclick: (e) => { if (phone() || (!waiting() && more.getAttribute('aria-disabled') !== 'true')) moreMenu(e.currentTarget); } }, icon('more', 's'));
  parts.tools.push(more);
  parts.more = more;
  const tools = [
    attr('tag') && tool('tag', 'Tag', tagMenu),
    collections().length > 1 && tool('folder', 'Move', moveMenu),
    attr('person') && tool('user', 'For', forMenu),
    M.ctx.can('trash') && tool('trash', 'Trash', trash, false),
  ].filter(Boolean);
  return h('div', { class: 'l-pick bar glass solid fit', role: 'toolbar', 'aria-label': 'Picked papers' },
    parts.note,
    h('div', { class: 'l-pick-row' }, parts.hand, parts.num, parts.all, h('span', { class: 'sep' }), tools, more, parts.cross));
}

// The last four picked, as a small hand.
function drawHand() {
  const last = [...T.picked].slice(-4);
  // A paper unlocked or read since is drawn anew.
  const paper = (id) => seen.get(id) || asked.get(id) || { id };
  const held = JSON.stringify(last.map((id) => [id, paper(id).status === 'processing', paper(id).cause === 'locked']));
  if (parts.held === held) return;
  parts.held = held;
  put(parts.hand, last.map((id) => {
    const page = h('span');
    showFirstPage(page, paper(id), 240);
    return page;
  }));
  // One that no list had may be locked. Should the answer not come, it stays as it is.
  for (const id of last) {
    if (seen.has(id) || asked.has(id)) continue;
    asked.set(id, null);
    M.ctx.api.get(`/api/documents/${id}`, { ask: false }).then((d) => {
      if (!T.picked.has(id)) return;
      asked.set(id, d);
      drawHand();
    }, () => {});
  }
}

function cards() {
  return [...(T.openEl?.querySelectorAll('[data-id]') || [])].filter((c) => !c.closest('[inert]'));
}

function markCard(c) {
  const on = T.picked.has(Number(c.dataset.id));
  c.classList.toggle('picked', on);
  const box = c.querySelector('[role="checkbox"]');
  box?.setAttribute('aria-checked', String(on));
  box?.classList.toggle('l-pick-box', selectionOn());
}

// A pile is picked when all its papers are.
function markPiles(root) {
  const whole = matched();
  const all = whole && whole.total <= whole.ids.length && whole.ids.length > 0 && whole.ids.every((id) => T.picked.has(id));
  for (const pile of root.querySelectorAll('[data-key]')) {
    const ids = inPileFor === String(filterParams()) && inPile.get(pile.dataset.key);
    pile.classList.toggle('picked', Boolean(T.picked.size && (all || (ids && ids.length && ids.every((id) => T.picked.has(id))))));
  }
}

function mark(root) {
  if (root.matches?.('[data-id]')) markCard(root);
  root.querySelectorAll('[data-id]').forEach(markCard);
  markPiles(root);
}

// Papers drawn later, as a block far down comes near, are marked as they come.
function watch() {
  if (!T.openEl) return;
  if (!selectionOn()) { watcher?.disconnect(); watcher = null; return; }
  if (watcher?.on === T.openEl) return;
  watcher?.disconnect();
  watcher = new MutationObserver((changes) => {
    let papers = false;
    for (const c of changes) {
      for (const n of [...c.addedNodes, ...c.removedNodes]) {
        if (n.nodeType !== 1 || !(n.matches('[data-id]') || n.querySelector('[data-id]'))) continue;
        papers = true;
        if (n.isConnected) mark(n);
      }
    }
    // What comes close in meaning is drawn on its own, and changes what an action reaches.
    if (papers) drawPicked();
  });
  watcher.on = T.openEl;
  watcher.observe(T.openEl, { childList: true, subtree: true });
}

// The bar goes out of reach at once, and fades where it is.
function dismiss() {
  const old = el;
  if (!old || old.inert) return;
  old.inert = true;
  old.classList.add('leaving');
  jump.remove();
  const gone = () => old.remove();
  old.addEventListener('animationend', gone);
  setTimeout(gone, 250);
}

// The bar is kept and updated, so that it neither blinks nor drops the focus.
export function drawPicked() {
  if (!T.lib) return;
  // The desk has nothing picked on it.
  if (selectionOn() && layer() === 'desk') {
    T.picked.clear();
    T.selecting = false;
    drawBand();
  }
  watch();
  if (T.openEl) mark(T.openEl);
  const n = T.picked.size;
  const count = n ? `${fmtN(n)} picked` : '';
  if (T.said && T.said.textContent !== count && (count || T.said.textContent.endsWith(' picked'))) T.said.textContent = count;
  if (!selectionOn()) {
    seen.clear();
    asked.clear();
    inPile.clear();
    shut ||= shutMore();
    return dismiss();
  }
  for (const d of joined(T.docs, shown())) if (T.picked.has(d.id)) seen.set(d.id, d);
  if (!el || el.inert || !T.barHost.contains(el)) {
    el?.remove();
    el = build();
    jump?.remove();
    jump = h('button', { type: 'button', class: 'btn primary l-pick-jump', tabindex: '-1', onclick: toBar }, 'To the picking bar');
    T.barHost.append(jump, el);
  }
  heal();
  const can = sendable().length;
  drawHand();
  parts.num.textContent = `${fmtN(n)} picked`;
  parts.all.textContent = allLabel();
  parts.all.hidden = !total() || [...new Set([...(matched()?.ids || []), ...shownIds()])].filter((id) => T.picked.has(id)).length >= Math.min(total(), BULK_CAP);
  parts.note.hidden = healing || n === can;
  parts.hidden.textContent = `${fmtN(n - can)} not shown here`;
  parts.show.hidden = plain();
  for (const b of parts.tools) {
    b.setAttribute('aria-disabled', String((waiting() || !can) && !(phone() && b === parts.more)));
    b.setAttribute('aria-busy', String(busy));
  }
  parts.all.setAttribute('aria-disabled', String(waiting()));
  if (waiting()) return;
  if (!can) shutMore();
  for (const row of later) row.disabled = false;
  later = [];
}

// Closes a phone's More whose rows still wait, as nothing is left for them to act on. Says whether it stood open.
function shutMore() {
  const open = Boolean(later[0]?.closest('.menu'));
  later = [];
  if (open) closeMenu();
  return open;
}

/* ---------- acting on them ---------- */

// undo: whether the message offers Undo (a re-run cannot be taken back; a trash only by someone who may restore).
// message is told how many changed and which ids did not. already says, of as many papers and their ids, that they
// are so as they stand. refused takes the words of a change the server turns down, which answers false; else they
// are a message.
async function bulk(body, message, { undo = true, already, refused } = {}) {
  const ids = sendable();
  if (waiting() || !ids.length) return false;
  const lib = T.lib;
  // Where the keyboard goes back to, should the bar go with what it acted on.
  const held = el.contains(document.activeElement);
  const keyed = held && document.activeElement.matches(':focus-visible');
  const at = Math.max(0, shownIds().findIndex((id) => ids.includes(id)));
  busy = true;
  shut = false;
  drawPicked();
  try {
    let r;
    try {
      r = await M.ctx.api.post('/api/bulk', { ids, ...body });
    } catch (e) {
      if (!refused || e.status !== 400) throw e;
      refused(e.message);
      return false;
    }
    const reasons = {};
    for (const s of r.skipped || []) reasons[s.why] = (reasons[s.why] || 0) + 1;
    const why = Object.entries(reasons).map(([w, n]) => `${fmtN(n)} ${n === 1 ? 'is' : 'are'} ${w}`).join(', ');
    if (!r.count) M.ctx.toast(why || already?.(ids.length, ids) || 'Nothing to change');
    else {
      const rest = ids.length - r.count;
      const left = new Set((r.skipped || []).map((s) => s.id));
      M.ctx.toast(message(r.count, ids.filter((id) => !left.has(id))) + (why ? `; ${why}` : rest > 0 ? ` (${fmtN(rest)} unchanged)` : ''), {
        undo: undo && r.undoable !== false ? async () => {
          try {
            const u = await M.ctx.api.post(`/api/bulk/${r.batch}/undo`);
            const skipped = u.skipped?.length;
            const done = skipped ? `${u.count ? `${fmtN(u.count)} undone` : 'Nothing undone'}, ${fmtN(skipped)} had changed since`
              : u.count ? `Undone for ${papers(u.count)}` : 'Nothing left to undo';
            M.ctx.toast(done, { kind: u.count ? 'ok' : '' });
            forgetMatched();
            M.ctx.refreshMe();
            // Its button goes with the press: the keyboard goes to the first of what came back.
            const pressed = document.activeElement?.closest('.toast');
            const shown = pressed?.querySelector(':focus-visible');
            if (T.lib) await load();
            if (pressed && T.lib) toPaper(shownIds().find((id) => ids.includes(id)), shown);
          } catch (e) { failed(e); }
        } : undefined,
      });
    }
    M.ctx.refreshMe();
    if (T.lib !== lib) return;
    if (body.op === 'trash') for (const id of ids) T.picked.delete(id);
    if (!T.picked.size) T.selecting = false;
    forgetMatched();
    drawBand();
    await load();
    if ((held || shut) && T.lib === lib) keepKeyboard(at, keyed);
  } catch (e) {
    await failed(e);
  } finally {
    busy = false;
    drawPicked();
  }
}

// Says why a change did not go through. One whose answer was lost may have been made, so the list is asked again.
function failed(e) {
  M.ctx.toast(e.unanswered ? 'No answer came back, so it may or may not have been saved.' : e.message, { kind: 'bad' });
  if (!e.unanswered || !T.lib) return;
  forgetMatched();
  M.ctx.refreshMe();
  return load();
}

// The day what is thrown away now goes for good, where the server says how long it is kept.
function until() {
  const days = M.ctx.me().trash_days;
  if (!days) return '';
  const day = new Date();
  day.setDate(day.getDate() + days);
  return ` until ${day.toLocaleDateString('en-GB', { day: 'numeric', month: 'long' })}`;
}

// Who a message is about, with its verb: one paper by its title, where it is the only one that changed.
function subject(n, ids) {
  const one = n === 1 && ids.length === 1 && seen.get(ids[0]);
  return one ? `“${title(one)}” is` : `${papers(n)} ${n === 1 ? 'is' : 'are'}`;
}

function trash() {
  bulk({ op: 'trash' }, (n, ids) => `${subject(n, ids)} in the Trash${until()}`, { undo: M.ctx.can('restore') });
}

function rerun(what, said) {
  bulk({ op: 'rerun', what }, (n) => said(papers(n)), { undo: false });
}

/* ---------- menus ---------- */

// Above its button, left edge on its left; a phone's stylesheet holds it at the foot.
function raise(anchorEl) {
  const menu = [...document.querySelectorAll('.menu')].at(-1);
  if (!menu) return;
  menu.classList.add('l-pick-menu');
  if (matchMedia('(width < 700px)').matches) return;
  const r = anchorEl.getBoundingClientRect();
  Object.assign(menu.style, {
    left: `${Math.max(12, Math.min(r.left, innerWidth - menu.offsetWidth - 12))}px`,
    top: `${Math.max(12, r.top - menu.offsetHeight - 14)}px`,
  });
  menu.style.setProperty('--origin', 'bottom left');
}

function openAt(anchorEl, items, head) {
  M.ctx.menu(anchorEl, items, head);
  raise(anchorEl);
}

// A field and the values under it, in the place the menu stood. Values are read from the server, the commonest first.
// rows: values already known, instead. top: how many while nothing is typed.
// create: offers the typed name as a new value. none: offers leaving the field empty.
// An account is picked and made by an ID, which choose gets in place of the value's own id, and after it
// whether the account was only picked: the ID not typed.
function finder(anchorEl, { a, heading, hint, rows, top = 7, counts = true, create, none, choose, picture }) {
  const input = h('input', { class: 'field compact', type: 'search', autocomplete: 'off', placeholder: hint, 'aria-label': hint });
  const out = h('div', { class: 'l-pick-results' }, h('p', { class: 'm-title' }, 'Loading…'));
  const head = h('div', { class: 'l-pick-finder' }, heading && h('div', { class: 'm-title' }, heading),
    h('div', { class: 'm-new' }, input), out,
    none && [h('div', { class: 'm-sep' }), h('button', { type: 'button', role: 'menuitem', class: 'm-item', onclick: () => { closeMenu(); none.fn(); } }, icon('close', 's'), h('span', null, none.label))]);
  let timer;
  let latest = 0;
  let drawn = null; // the text the rows stand for
  let sure = false; // whether the first of them is just what was typed, or all there is to choose
  let enter = 0; // the Enter that may still choose: typing or another Enter ends it
  const hit = (lead, label, count, fn) => h('button', { type: 'button', role: 'menuitem', class: 'm-item', onclick: () => { closeMenu(); fn(); } },
    lead, h('span', null, label), counts && count != null && h('span', { class: 'c' }, fmtN(count)));
  const account = a.kind === 'id';
  // An ID as it is matched: spaces, dashes, dots and capitals make no difference.
  const bare = (id) => id.replace(/[\s.\p{Pd}]/gu, '').toUpperCase();
  const fill = async () => {
    const mine = ++latest;
    const typed = input.value.trim();
    let values = rows;
    try {
      values ||= (await M.ctx.api.get(`/api/values/${a.key}?q=${encodeURIComponent(typed)}`)).values || [];
    } catch (err) {
      if (mine !== latest) return;
      drawn = null;
      return put(out, h('p', { class: 'm-title' }, err.message));
    }
    if (mine !== latest || !head.isConnected) return;
    if (account) values = values.filter((v) => v.ids?.length);
    if (rows) values = values.filter((v) => v.name.toLowerCase().includes(typed.toLowerCase()));
    const exact = (v) => (account ? v.ids.some((id) => bare(id) === bare(typed)) : sameName(v.name, typed));
    const fresh = create && (account ? bare(typed) : typed) && !values.some(exact);
    // What was typed stands first, where Enter looks for it.
    values = [...values].sort((x, y) => (typed ? exact(y) - exact(x) : 0) || y.count - x.count);
    if (!typed && top) values = values.slice(0, top);
    const row = (v) => {
      if (!account) return hit(picture?.(v), v.name, v.count, () => choose(v.id, v.name));
      const of = v.own || v.of;
      // The ID that was typed, else the one that was searched for.
      const want = bare(typed);
      const id = v.ids.find((x) => bare(x) === want) || (want && v.ids.find((x) => bare(x).includes(want))) || v.ids[0];
      return hit(null, nameParts({ of, id, name: id }), v.count, () => choose(id, accountText({ of, id }), bare(id) !== want));
    };
    put(out, values.map(row),
      fresh && hit(icon('plus', 's'), `Add “${typed}”`, null, () => create(typed)),
      !values.length && !fresh && h('p', { class: 'm-title' }, typed ? 'Nothing matches.' : 'Nothing yet.'));
    drawn = typed;
    sure = Boolean(typed) && (values.length ? exact(values[0]) || (values.length === 1 && !fresh) : Boolean(fresh));
    raise(anchorEl);
  };
  // Enter takes at once only what was typed, or what is offered where that is one thing. A row that merely holds the
  // words, beside others or the adding of them, gets the keyboard, for a second Enter.
  const takeFirst = async () => {
    const typed = input.value.trim();
    if (!typed) return;
    clearTimeout(timer);
    const mine = ++enter;
    if (drawn !== typed) await fill();
    // A menu that has closed stays a moment while it fades.
    if (mine !== enter || drawn !== typed || !head.isConnected || head.closest('.leaving')) return;
    const first = out.querySelector('button');
    if (sure) first?.click();
    else first?.focus();
  };
  input.addEventListener('input', () => { enter++; clearTimeout(timer); timer = setTimeout(fill, 150); });
  input.addEventListener('keydown', (e) => {
    // Tab stays in the menu, and so do the arrows in the field until the values have come.
    if (e.key === 'Tab' || (e.key.startsWith('Arrow') && !head.parentElement.querySelector('.m-item'))) e.stopPropagation();
    if (e.key === 'Enter') {
      e.preventDefault();
      // A key held down is one press.
      if (!e.repeat) takeFirst();
    }
  });
  // Typing on from a row goes into the field, where a space would else press the row.
  out.addEventListener('keydown', (e) => {
    if (!e.ctrlKey && !e.metaKey && (e.key.length === 1 || e.key === 'Backspace')) input.focus();
  });
  openAt(anchorEl, [], head);
  // A touch screen keeps the keyboard down until the field is pressed.
  if (!matchMedia('(pointer: coarse)').matches) input.focus();
  fill();
}

const OPS = { tag: ['add_tag', 'remove_tag'], person: ['add_people', 'remove_people'] };

// What a paper can name several of: one is added to the picked papers or taken off them in the same way.
function several(a) {
  const [addOp, removeOp] = OPS[a.builtin] || ['add_value', 'remove_value'];
  const attribute = OPS[a.builtin] ? undefined : a.key;
  const label = capital(oneOf(a));
  const said = (name) => ({
    tag: (c) => `Tagged ${papers(c)} “${name}”`,
    person: (c) => `${papers(c)} now also for ${name}`,
  }[a.builtin] || ((c) => `${label} “${name}” added to ${papers(c)}`));
  const gone = (name) => ({
    tag: (c) => `Tag “${name}” removed from ${papers(c)}`,
    person: (c) => `${name} taken off ${papers(c)}`,
  }[a.builtin] || ((c) => `${label} “${name}” removed from ${papers(c)}`));
  const has = (name) => ({
    tag: (c, ids) => `${subject(c, ids)} already tagged “${name}”`,
    person: (c, ids) => `${subject(c, ids)} already for ${name}`,
  }[a.builtin] || ((c) => `${label} “${name}” is already on ${papers(c)}`));
  const lacks = (name) => ({
    tag: (c, ids) => `${subject(c, ids)} not tagged “${name}”`,
    person: (c, ids) => `${subject(c, ids)} not for ${name}`,
  }[a.builtin] || ((c) => `${label} “${name}” is not on ${papers(c)}`));
  return {
    add: (id, name) => bulk({ op: addOp, attribute, value: { id } }, said(name), { already: has(name) }),
    create: (name) => bulk({ op: addOp, attribute, value: { name } }, said(name), { already: has(name) }),
    remove: (id, name) => bulk({ op: removeOp, attribute, value: { id } }, gone(name), { already: lacks(name) }),
  };
}

function tagMenu(at) {
  const a = attr('tag');
  const { add: give, create } = several(a);
  finder(at, { a, hint: `Find or add ${some(oneOf(a))}`, top: 8, counts: false, choose: give, create });
}

function addSeveral(at, a, n) {
  const { add: give, create } = several(a);
  finder(at, { a, heading: `Add ${some(oneOf(a))} to ${papers(n)}`, hint: `Find or add ${some(oneOf(a))}`, choose: give, create });
}

// The values the picked papers name, where all of them are loaded; else all there are.
function named(field, ids) {
  if (!ids.every((id) => seen.has(id))) return null;
  const tally = new Map();
  for (const v of ids.flatMap((id) => seen.get(id)[field] || [])) tally.set(v.id, { id: v.id, name: v.name, count: (tally.get(v.id)?.count || 0) + 1 });
  return [...tally.values()];
}

function removeSeveral(at, a, n) {
  const { remove } = several(a);
  const person = a.builtin === 'person';
  const field = a.builtin === 'tag' ? 'tags' : person ? 'people' : null;
  finder(at, {
    a, top: 0, choose: remove, hint: findWords(a),
    heading: person ? 'No longer for' : `Take ${some(oneOf(a))} off ${papers(n)}`,
    rows: field ? named(field, sendable()) : null,
  });
}

function moveMenu(at) {
  const goal = (id) => [...document.querySelectorAll(`.l-band-dock [data-key="folder-${id}"]`)].find((el) => el.checkVisibility());
  openAt(at, collections().map((c) => ({
    label: [folder(c, 'small', { fly: false }), h('span', null, c.name)],
    fn: () => {
      const to = goal(c.id);
      if (to) [...(T.openEl?.querySelectorAll('.l-card.picked .l-card-page') || [])].slice(0, 6).forEach((page) => send(page, to));
      bulk({ op: 'set_collection', value: { id: c.id } }, (n) => `Moved ${papers(n)} to ${c.name}`,
        { already: (n, ids) => `${subject(n, ids)} already in ${c.name}` });
    },
  })));
}

function forMenu(at) {
  const a = attr('person');
  const { add: give, create } = several(a);
  finder(at, {
    a, hint: `Find or add ${some(oneOf(a))}`, top: 0, counts: false, choose: give, create,
    picture: (v) => face(v, 's', { fly: false }),
  });
}

// The drawn words for the two the household has not renamed; a name of its own is said as it is.
const ready = (a) => (a.builtin === 'sender' && a.name === 'Sender') || (a.builtin === 'type' && a.name === 'Type');

// What a paper has one of: who sent it, what kind it is, a date, an amount, an account and the household's own.
function setOne(at, a, n) {
  const core = CORE.includes(a.builtin);
  // A name from a list goes by value; an account, date, amount or text by the change an edit of one document sends.
  const named = a.kind === 'one';
  const change = (v) => (core ? { op: `set_${a.builtin}`, value: v } : { op: 'set_value', attribute: a.key, [named ? 'value' : 'change']: v });
  const kind = a.builtin === 'type' && ready(a);
  const word = kind ? 'kind' : lower(a.name);
  const label = kind ? 'Kind' : a.name;
  // A kind's name is the household's own, in any language: it is said as it is.
  const said = {
    sender: (name, c) => `${papers(c)} now from ${name}`,
    type: (name, c, ids) => `${subject(c, ids)} now “${name}”`,
  }[a.builtin] || ((name, c) => `${label} set to “${name}” for ${papers(c)}`);
  const cleared = core ? (c) => `${label} taken off ${papers(c)}` : (c) => `${label} cleared for ${papers(c)}`;
  const has = {
    sender: (name, c, ids) => `${subject(c, ids)} already from ${name}`,
    type: (name, c, ids) => `${subject(c, ids)} already “${name}”`,
  }[a.builtin] || ((name, c) => `${label} is already “${name}” for ${papers(c)}`);
  const set = (v, name, refused, keep) => bulk({ ...change(v), keep }, (c, ids) => said(name, c, ids), { already: (c, ids) => has(name, c, ids), refused });
  const clear = () => bulk(change(named ? {} : { clear: true }), cleared, { already: (c) => (core ? `${papers(c)} ${c === 1 ? 'has' : 'have'} no ${word}` : `${label} is already empty for ${papers(c)}`) });
  const heading = `${label} of ${papers(n)}`;
  const hint = ready(a) ? `Find or add a ${word}` : findWords(a);
  if (a.kind === 'id') finder(at, { a, heading, hint, choose: (id, name, keep) => set({ id }, name, undefined, keep), create: (id) => set({ id }, id), none: { label: `No ${word}`, fn: clear } });
  else if (named) finder(at, { a, heading, hint, choose: (id, name) => set({ id }, name), create: (name) => set({ name }, name), none: { label: `No ${word}`, fn: clear } });
  else oneField(at, a, `${a.name} for ${papers(n)}`, set, clear);
}

// The field the document page has for the kind, and what it says of what it cannot take.
function oneField(at, a, heading, set, clear) {
  const { kind } = a;
  const amount = kind === 'amount';
  const word = lower(a.name);
  const input = h('input', { class: 'field compact', autocomplete: 'off', 'aria-label': a.name,
    ...(kind === 'date' ? { type: 'date' } : { maxlength: amount ? '40' : '2000' }) });
  const error = h('p', { class: 'step-error', role: 'alert', hidden: true });
  const say = (words) => { error.textContent = words; error.hidden = !words; raise(at); };
  const none = kind === 'date' ? 'No date' : `Clear ${word}`;
  const problem = () => {
    if (input.validity.badInput) return 'Not a real date';
    if (!input.value.trim()) return `${kind === 'date' ? 'Choose a date' : 'Type something'} first, or press ${none}.`;
    if (amount) return readAmount(input.value.trim()) === null ? 'Archive cannot read that amount' : '';
    if (kind !== 'date') return '';
    const year = Number(thisCentury(input.value).split('-')[0]);
    return year < 1900 || year > 2199 ? 'Use a date from 1900 to 2199' : '';
  };
  const save = h('button', { type: 'button', class: 'btn primary small', onclick: async () => {
    const wrong = problem();
    say(wrong);
    if (wrong) return;
    const typed = kind === 'date' ? thisCentury(input.value) : input.value.trim();
    const change = amount ? { amount: { figure: typed, currency: '' } } : { [kind]: typed };
    save.disabled = true;
    // Held open until the server has taken it: only it knows what every picked paper holds.
    const taken = await set(change, kind === 'date' ? dateText(typed) : typed, (words) => (error.isConnected ? say(words) : M.ctx.toast(words, { kind: 'bad' })));
    if (taken === false) save.disabled = false;
    else if (error.isConnected) closeMenu();
  } }, 'Save');
  // A date box says what is half typed only by its keys; elsewhere leaving the box must not take the words away.
  for (const type of kind === 'date' ? ['input', 'change', 'keyup'] : ['input']) input.addEventListener(type, (e) => { if (e.key !== 'Enter') error.hidden = true; });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); save.click(); }
    // The arrows are the box's own, and Tab goes on to Save.
    if (e.key === 'Tab' || e.key.startsWith('Arrow')) e.stopPropagation();
  });
  save.addEventListener('keydown', (e) => { if (e.key === 'Tab') e.stopPropagation(); });
  openAt(at, [], h('div', { class: 'l-pick-finder' }, h('div', { class: 'm-title' }, heading),
    h('div', { class: 'm-new' }, input, save), error,
    h('div', { class: 'm-sep' }),
    h('button', { type: 'button', role: 'menuitem', class: 'm-item', onclick: () => { closeMenu(); clear(); } }, icon('close', 's'), h('span', null, none))));
  input.focus();
}

function moreMenu(at) {
  const count = () => sendable().length;
  const search = phone() ? [{ label: 'Search', icon: 'search', fn: () => searchOverPicking(at) }] : [];
  // A phone has no room on the bar for All, so it stands here.
  const all = phone() && !parts.all.hidden
    ? [{ label: total() > BULK_CAP ? `Pick the first ${fmtN(BULK_CAP)} of ${fmtN(total())}` : `Pick all ${fmtN(total())}`, icon: 'check', fn: pickAll }] : [];
  // A phone's menu also leads to the search and to all of them, so it opens with nothing to act on.
  if (search.length && !waiting() && !count()) return openAt(at, [...search, ...all]);
  // Who sent them and their kind first, then the household's own as they come.
  const rank = (a) => ({ sender: 0, type: 1 }[a.builtin] ?? 2);
  const single = bulkable().filter((a) => a.kind !== 'several').sort((a, b) => rank(a) - rank(b)).map((a) => ({
    label: ready(a) ? (a.builtin === 'sender' ? 'Who sent them…' : 'Kind of paper…') : `${a.name}…`,
    icon: { sender: 'mail', type: 'document' }[a.builtin] || 'clock',
    fn: () => setOne(at, a, count()),
  }));
  const tag = attr('tag');
  const person = attr('person');
  const own = bulkable().filter((a) => a.kind === 'several' && a.builtin !== 'person');
  const taking = [
    tag && { label: `Remove ${some(oneOf(tag))}…`, icon: 'tag', fn: () => removeSeveral(at, tag, count()) },
    person && { label: `Remove ${some(oneOf(person))}…`, icon: 'user', fn: () => removeSeveral(at, person, count()) },
    ...own.flatMap((a) => [
      { label: `Add ${oneOf(a)}…`, icon: 'plus', fn: () => addSeveral(at, a, count()) },
      { label: `Remove ${oneOf(a)}…`, icon: 'close', fn: () => removeSeveral(at, a, count()) },
    ]),
  ].filter(Boolean);
  openAt(at, [
    ...search,
    ...(search.length && !all.length ? [{ sep: true }] : []),
    ...(all.length ? [...all, { sep: true }] : []),
    ...single,
    ...(single.length && taking.length ? [{ sep: true }] : []),
    ...taking,
    { sep: true },
    { label: 'File again with AI', icon: 'sparkle', fn: () => rerun('classify', (n) => `Filing ${n} again`) },
    { label: 'Read the text again', icon: 'paragraph', fn: () => rerun('text', (n) => `Reading the text of ${n} again`) },
  ]);
  // The rows stand where they will be, so that none comes under a finger meant for another.
  later = waiting() ? [...document.querySelectorAll('.menu .m-item')].slice(search.length) : [];
  for (const row of later) row.disabled = true;
}

/* ---------- pressing ---------- */

// While picking a press picks, on a tick it always does, and a finger held starts it.
export function longPress(root) {
  let timer;
  let fired = false;
  const paperAt = (target) => (T.openEl?.contains(target) ? target.closest('[data-id]') : null);
  listen(root, 'pointerdown', (e) => {
    fired = false;
    const card = paperAt(e.target);
    if (!card || e.pointerType !== 'touch' || !M.ctx.can('edit') || T.unchecked) return;
    timer = setTimeout(() => {
      fired = true;
      T.selecting = true;
      T.input?.blur();
      add([Number(card.dataset.id)]);
      anchor = Number(card.dataset.id);
      redraw();
      navigator.vibrate?.(10);
    }, 480);
  });
  const cancel = () => clearTimeout(timer);
  listen(root, 'pointerup', cancel);
  listen(root, 'pointercancel', cancel);
  // A held link would otherwise open the browser's own menu.
  listen(root, 'contextmenu', (e) => { if (fired) e.preventDefault(); });
  M.stops.push(cancel, () => { watcher?.disconnect(); watcher = null; });
  listen(root, 'click', (e) => {
    if (fired) {
      fired = false;
      e.stopPropagation();
      return e.preventDefault();
    }
    const card = paperAt(e.target);
    if (!card || !M.ctx.can('edit')) return;
    // A press that asks for a new tab is the link's.
    if (!e.target.closest('[role="checkbox"]') && (!picking() || e.button || e.metaKey || e.ctrlKey)) return;
    e.preventDefault();
    e.stopPropagation();
    // A result pressed leaves a phone's search, and the picking bar is back.
    if (phone()) T.input?.blur();
    pick(Number(card.dataset.id), e.shiftKey);
  }, true);
}
