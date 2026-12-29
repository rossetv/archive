// The bar at the foot: search, and what is picked.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { label } from '../attributes.js';
import { showFirstPage, thumb } from '../common.js';
import { st, kept, may, redraw, shown, days, asked } from './state.js';
import { where, grow } from './place.js';
import { putBack } from './actions.js';
import { placeOf } from './tray.js';
import * as words from './words.js';

const wide = matchMedia('(width >= 700px)');
wide.addEventListener('change', () => redraw());

let find, input, wipe, slash, select, sep;
let pick, hand, count, unseen, all, seek, put, inHand;
// The search is wanted while picking, which otherwise has the foot to itself.
let called = false;
// The bar's own Put back is on its way.
let sending = false;

const tool = (props, ...children) => h('button', { type: 'button', class: 'tool', ...props }, ...children);

function setQuery(value) {
  kept.query = value;
  input.value = value;
  redraw();
}

function stopPicking() {
  // Safari gives a pressed button no focus: it goes to the page, or to what holds it.
  const held = pick.contains(document.activeElement) || document.activeElement?.contains(pick);
  const on = document.activeElement?.closest('.td-p')?.dataset.id;
  kept.picking = false;
  kept.picked.clear();
  redraw();
  // A laid-out day on a phone has no Select: its own "Select all" stands for it.
  if (held) (select.getClientRects().length ? select : document.querySelector('[data-key="day-all"]'))?.focus({ preventScroll: true });
  // Claude's papers lose their ticks with the picking, and the focus with them.
  else if (on && document.activeElement === document.body) nameOf({ id: on })?.focus();
}

const firstFound = () => laidOut()[0] ?? days()[0]?.papers[0] ?? asked()[0];
const nameOf = (d) => d && placeOf(d.id)?.querySelector('[data-role="name"]');

// The papers of the day laid out, if one is.
function laidOut() {
  const { day } = where();
  return (day === 'claude' ? asked() : days().find((d) => d.day === day)?.papers) ?? [];
}

// Clears the search and gives the keyboard the paper that was found, or the first where none was.
function leaveSearch() {
  const found = firstFound();
  setQuery('');
  if (picking() && wide.matches) return void seek.focus();
  const to = found ?? firstFound();
  // A pile, and Claude's question, show only some of their papers: one of those stands for the rest.
  const beside = days().find((d) => d.papers.includes(to))?.papers ?? asked();
  ([to, ...beside].map(nameOf).find(Boolean) ?? document.querySelector('.td-page h1')).focus();
}

// The papers on screen: a laid-out day's where there is one.
function onScreen() {
  const laid = laidOut();
  return (laid.length ? laid : shown()).map((d) => d.id);
}

function toggleAll() {
  const visible = onScreen();
  const every = visible.every((id) => kept.picked.has(id));
  visible.forEach((id) => (every ? kept.picked.delete(id) : kept.picked.add(id)));
  redraw();
}

async function putPicked() {
  if (sending) return;
  sending = true;
  try {
    await putBack([...kept.picked]);
  } finally {
    sending = false;
    redraw();
  }
}

function build() {
  input = h('input', { type: 'search', 'aria-label': 'Search the Trash', autocomplete: 'off', spellcheck: 'false', 'data-key': 'search' });
  input.addEventListener('input', () => { called = true; kept.query = input.value; redraw(); });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      leaveSearch();
    } else if (e.key === 'Enter' && !e.isComposing) {
      e.preventDefault();
      const first = firstFound();
      if (first) grow(first.id, nameOf(first));
    }
  });
  wipe = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: () => { called = true; input.focus(); setQuery(''); } }, icon('close', 's'));
  slash = h('span', { class: 'kbd-hint', 'aria-hidden': 'true' }, '/');
  sep = h('span', { class: 'sep' });
  select = tool({ 'data-key': 'select', onclick: () => { kept.picking = true; redraw(); all.focus(); } }, icon('check', 's'), h('span', { class: 'lbl' }, 'Select'));
  find = h('div', { class: 'bar glass td-find', role: 'search' }, h('label', { class: 'find' }, icon('search'), input), wipe, slash, sep, select);
  find.addEventListener('focusout', (e) => {
    if (find.contains(e.relatedTarget) || !called) return;
    called = false;
    lay();
  });

  hand = h('span', { class: 'td-hand', 'aria-hidden': 'true' });
  count = h('span', null);
  unseen = h('i', null);
  all = tool({ 'data-key': 'all', onclick: toggleAll });
  seek = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Search the Trash', 'data-key': 'seek', onclick: focusSearch }, icon('search', 's'));
  put = h('button', { type: 'button', class: 'btn primary', 'data-key': 'put-picked', onclick: putPicked });
  pick = h('div', { class: 'bar glass solid td-picked td-pick', role: 'toolbar', 'aria-label': 'Picked papers' },
    hand, h('span', { class: 'td-sel', 'aria-live': 'polite' }, count, unseen), all, seek, h('span', { class: 'sep' }), put,
    h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Stop picking', 'data-key': 'stop', onclick: stopPicking }, icon('close', 's')));
}

export function focusSearch() {
  if (!find?.isConnected) return;
  called = true;
  lay();
  input.focus();
}

// The last four picked, as small first pages.
function holdUp() {
  const last = [...kept.picked].slice(-4).map((id) => st.rows.find((d) => d.id === id)).filter(Boolean);
  const ids = last.map((d) => d.id).join();
  hand.hidden = !last.length;
  if (ids === inHand) return;
  inHand = ids;
  clear(hand).append(...last.map((d) => showFirstPage(thumb({ photo: d.photo, type: d.type }), d, 240)));
}

function drawPick() {
  const visible = onScreen();
  const every = visible.length > 0 && visible.every((id) => kept.picked.has(id));
  const hidden = [...kept.picked].filter((id) => !visible.includes(id)).length;
  const n = kept.picked.size;
  // Until the papers have landed.
  const busy = sending && n ? 'true' : null;
  holdUp();
  count.textContent = n ? `${words.num(n)} picked` : 'Press the papers you want';
  unseen.textContent = hidden ? `${words.num(hidden)} not shown` : '';
  all.hidden = !visible.length;
  all.textContent = every ? 'None' : `All ${words.num(visible.length)}`;
  put.disabled = !n;
  put.removeAttribute('aria-busy');
  if (busy) put.setAttribute('aria-busy', busy);
  put.setAttribute('aria-disabled', String(Boolean(busy || !n)));
  clear(put).append(h('span', { class: 'spinner', 'aria-hidden': 'true' }), n ? `Put ${words.num(n)} back` : 'Put back');
}

// What the search goes by. A name somebody chose may be a proper noun, so only a default one reads as a common word.
function goesBy() {
  const own = ['sender', 'type'].map((key) => label(st.ctx, key)).filter(Boolean)
    .map((name) => (name === 'Sender' || name === 'Type' ? name.toLowerCase() : name));
  return `Search by ${['title', ...own, 'date', 'folder'].join(', ')} or who threw it away`;
}

const picking = () => kept.picking && may('restore');

// What depends on picking and on the width, without drawing the page again.
function lay() {
  const above = wide.matches && picking();
  find.hidden = above && !kept.query && !called;
  // Not taken away as the box opens: the bar would move under a press that closes it again.
  seek.hidden = !wide.matches || Boolean(kept.query);
  find.classList.toggle('td-raised', above && !find.hidden);
  find.classList.toggle('td-choosing', picking());
}

export function drawFoot() {
  if (!find) build();
  const page = document.querySelector('.td-page');
  if (!page || st.phase === 'loading' || st.phase === 'failed' || st.phase === 'empty') {
    find.remove();
    pick.remove();
    return null;
  }
  if (input.value !== kept.query) input.value = kept.query;
  input.placeholder = words.searchHint(st.rows.length);
  input.title = goesBy();
  wipe.hidden = !kept.query;
  slash.hidden = Boolean(kept.query);
  sep.hidden = select.hidden = !may('restore');
  lay();

  const held = document.activeElement;
  const mine = find.contains(held) || pick.contains(held);
  const from = find.parentElement;
  // At the end of the page, where Tab comes to it last; on a phone the search stands under the heading instead.
  if (wide.matches && find.parentElement !== page) page.insertBefore(find, pick.parentElement === page ? pick : null);
  if (picking()) {
    drawPick();
    if (pick.parentElement !== page) page.append(pick);
  } else pick.remove();
  // A box that changes its place at the other width loses the focus, which is given back.
  if (mine && (wide.matches ? from !== page : from === page)) queueMicrotask(() => { if (held.isConnected && document.activeElement === document.body) held.focus({ preventScroll: true }); });
  return wide.matches ? null : find;
}

// "/" comes as an event that cannot be refused; the Search tab's can, and goes to the Library.
addEventListener('archive:search', (e) => {
  if (!e.cancelable && st && !where().paper && !document.querySelector('.overlay, .menu')) focusSearch();
});
// Escape leaves picking. Ahead of the other listeners, which can then see that it is taken.
addEventListener('keydown', (e) => {
  if (e.key !== 'Escape' || e.defaultPrevented || !st || !picking() || !pick?.isConnected) return;
  if (e.target === input || where().paper || document.querySelector('.overlay, .menu')) return;
  e.preventDefault();
  stopPicking();
}, true);
