// Selecting documents and acting on all of them at once. An action only reaches the ticked documents
// that are part of the current result; the other ticks are remembered and said so.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { BULK_CAP, fmtN, pageOf, put, S, T, M, filterCount, selectionOn, CORE, attr, lower, some, oneOf, takesArticle, findWords, readAmount } from './state.js';
import { attributes, accountText, dateText } from '../attributes.js';
import { load } from './data.js';
import { sameName, thisCentury } from '../common.js';
import { list, nameParts } from './rail.js';
import { filterParams, clearAll } from './filters.js';
import { drawMain } from './main-view.js';
import { drawBar, placeBar } from './bar.js';
import { clearSearch, focusSearch } from './search.js';
import { listen } from './drop.js';

const docs = (n) => pageOf(n, 'document', 'documents');

let anchor = null; // the last row ticked by itself, where a range starts
let shift = false; // whether the click that is being handled held Shift
let busy = false;
let noIds = false; // the server cannot list every match
let el = null;
let parts = null;

const rows = () => [...T.main.querySelectorAll('.entry[data-id]')];
const shownIds = () => [...new Set(rows().map((r) => Number(r.dataset.id)))];
// The ids of every match of one query, fetched for "select all matching".
const matched = () => (T.matched && T.matched.lib === T.lib && T.matched.query === String(filterParams()) ? T.matched : null);

// The ids held answer another query, or are from before a change: nothing is acted on until load() asks again.
export const awaitingIds = () => Boolean(T.matched && (T.matched.old || !matched()));
const waiting = () => busy || awaitingIds();

function sendable() {
  const here = new Set([...T.docs.map((d) => d.id), ...shownIds(), ...(matched()?.ids || [])]);
  return [...T.picked].filter((id) => here.has(id));
}

// A phone has its Select above the list; wider screens have it in the search bar.
const selectButton = () => (T.selectBtn?.offsetWidth ? T.selectBtn : T.main.querySelector('.lib-tools .select'));

export function startSelecting() {
  const pressed = document.activeElement === selectButton();
  // A search still holding the keyboard would keep the selection's bar out of sight.
  T.input.blur();
  T.selecting = true;
  drawBar();
  mark();
  // Select goes, and must not take the focus with it.
  if (pressed) el.querySelector('button.tool').focus({ preventScroll: true });
}

function tool(cls, ic, label, fn) {
  const b = h('button', { type: 'button', class: ['tool', cls], 'aria-haspopup': ic === 'trash' ? null : 'menu',
    onclick: (e) => { if (!waiting() && b.getAttribute('aria-disabled') !== 'true') fn(e); } }, icon(ic, 's'), h('span', { class: 'lbl' }, label));
  parts.tools.push(b);
  return b;
}

// The attributes whose values can be set, added or taken off several documents, but for Tags, which has its own,
// and the note, which each document has for itself.
const bulkable = () => attributes(M.ctx).filter((a) => a.builtin !== 'tag' && a.builtin !== 'note');

function build() {
  parts = { tools: [] };
  const tag = attr('tag');
  const details = bulkable().length > 0 || (M.ctx.me().collections || []).length > 1;
  parts.num = h('span', { class: 'num' });
  parts.word = h('span', { class: 'word' });
  parts.count = h('button', { type: 'button', class: 'tool sel-count', 'aria-haspopup': 'menu', onclick: selectMenu },
    h('span', { class: 'tabular' }, parts.num, parts.word), icon('chevron-down', 's'));
  parts.hidden = h('span');
  parts.show = h('button', { type: 'button', class: 'btn ghost small', onclick: showHidden }, 'Show');
  parts.note = h('div', { class: 'sel-note' }, parts.hidden, parts.show,
    h('button', { type: 'button', class: 'btn ghost small', onclick: dropHidden }, 'Drop'));
  return h('div', { class: 'bar glass fit in-list selection', role: 'toolbar', 'aria-label': 'Selection' },
    parts.note,
    parts.count,
    h('button', { type: 'button', class: 'tool find-low', onclick: focusSearch }, icon('search', 's'), h('span', { class: 'lbl' }, 'Search')),
    h('span', { class: 'sep' }),
    tag && tool('', 'tag', capital(oneOf(tag)), tagMenu), details && tool('', 'edit', 'Details', setMenu), tool('', 'refresh', 'Read again', rerunMenu),
    M.ctx.can('trash') && tool('bad', 'trash', 'Trash', trashSelected),
    h('span', { class: 'sep' }),
    h('button', { type: 'button', class: 'tool', 'aria-label': 'End selection', onclick: endSelecting }, icon('close', 's')));
}

// The bar is kept and updated, so that it neither blinks nor drops the focus.
export function selectionBar() {
  if (!el || el.inert || !T.barHost.contains(el)) el = build();
  const n = T.picked.size;
  const can = sendable().length;
  const touch = matchMedia('(pointer: coarse)').matches;
  const empty = innerWidth < 700 ? 'None yet' : `${touch ? 'Tap' : 'Click'} documents`;
  parts.num.textContent = String(n);
  parts.word.textContent = n ? ' selected' : empty;
  parts.count.classList.toggle('none', !n);
  parts.count.setAttribute('aria-label', n ? `${n} selected` : empty);
  const filtered = Boolean(S.q || filterCount());
  parts.note.hidden = n === can;
  parts.hidden.textContent = `${n - can} ${filtered ? 'hidden by filters' : 'not shown'}`;
  parts.show.hidden = !filtered;
  for (const b of parts.tools) {
    b.setAttribute('aria-disabled', String(waiting() || !can));
    b.setAttribute('aria-busy', String(busy));
  }
  return el;
}

// Ticks change on the rows as they are: drawing the list again would lose the focus and the place.
function mark() {
  T.lib.classList.toggle('selecting', selectionOn());
  for (const r of rows()) {
    const on = T.picked.has(Number(r.dataset.id));
    r.classList.toggle('picked', on);
    r.querySelector('.check')?.setAttribute('aria-checked', String(on));
    const said = r.querySelector('.said');
    if (said) said.textContent = on ? 'Selected' : '';
  }
  const count = T.picked.size ? `${T.picked.size} selected` : '';
  if (T.said.textContent !== count && (count || T.said.textContent.endsWith(' selected'))) T.said.textContent = count;
}

function redraw() {
  drawBar();
  mark();
  placeBar();
}

// Nothing is ticked, and so nothing can be done to a document, until a kept list has been confirmed.
function add(ids) {
  if (T.unchecked) return;
  for (const id of ids) {
    if (T.picked.has(id)) continue;
    if (T.picked.size >= BULK_CAP) return M.ctx.toast(`Up to ${BULK_CAP} documents at a time`);
    T.picked.add(id);
  }
}

export function pick(id, range = shift) {
  if (T.unchecked) return;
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

// What had the focus on the selection bar is gone: the bar takes it back where it stays, else the row now at
// that place, else Select.
function keepKeyboard(at) {
  if (document.activeElement !== document.body) return;
  if (el.isConnected && !el.inert) return parts.count.focus({ preventScroll: true });
  const all = rows();
  (all[Math.min(at, all.length - 1)] || selectButton() || T.main.querySelector('button'))?.focus({ preventScroll: true });
}

export function endSelecting() {
  const onRow = document.activeElement?.closest('.entry');
  T.picked.clear();
  T.selecting = false;
  redraw();
  // Not the search box: that would raise the phone's keyboard.
  if (!onRow) selectButton()?.focus({ preventScroll: true });
}

function showHidden() {
  // The button goes with the filters, and must not take the focus with it.
  parts.count.focus({ preventScroll: true });
  clearAll();
  if (S.q) clearSearch();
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

// For a list about to be drawn with these rows: asks again which documents match, if a tick is on none of them.
export async function matchTicked(docs) {
  const here = new Set(docs.map((d) => d.id));
  if (noIds || [...T.picked].every((id) => here.has(id))) return null;
  // The order the ticks were made under, so that a new sort does not change which are the first ones.
  const under = T.matched ? T.matched.sort : new URLSearchParams(T.query || '').get('sort');
  // The server has no best match without a search.
  const sort = under === 'best' && !S.q ? null : under;
  try {
    const found = await fetchMatched(sort);
    // Only the first ones are given: newer documents push ticks past them, and the other end still has those.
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

// After a change the ids fetched before may name documents that have left.
function forgetMatched() {
  if (!T.matched) return;
  T.matched.old = true;
  drawBar();
}

async function selectMenu(e) {
  if (T.unchecked) return;
  const at = e.currentTarget;
  let all = null;
  const listed = T.docs;
  if (T.next && !noIds) {
    try {
      all = await fetchMatched(S.sort);
      // Ids for filters that have changed since would leave the actions waiting.
      if (all.query === String(filterParams())) T.matched = all;
      else all = null;
    } catch (err) {
      if (err.status === 404) noIds = true;
      else M.ctx.toast(err.message, { kind: 'bad' });
    }
    if (!at.isConnected) return;
  }
  const n = Math.min(shownIds().length, BULK_CAP);
  // The narrowest phones have no room in the bar for its Search.
  const searchHere = innerWidth < 700 && !at.parentElement.querySelector('.find-low').offsetWidth;
  M.ctx.menu(at, [
    searchHere && { label: 'Search', icon: 'search', fn: focusSearch },
    { label: `Select all ${fmtN(n)} shown`, icon: 'check', fn: () => { add(shownIds()); redraw(); } },
    all && { label: all.total > all.ids.length ? `Select first ${fmtN(all.ids.length)} of ${fmtN(all.total)} matching` : `Select all ${fmtN(all.total)} matching`,
      icon: 'check', fn: () => {
        T.picked = new Set(all.ids.slice(0, BULK_CAP));
        T.matched = all;
        // The list was loaded again under the menu, so the ids are asked again too.
        if (T.docs !== listed) { forgetMatched(); load(); }
        redraw();
      } },
    { label: 'Clear selection', icon: 'close', fn: endSelecting },
  ].filter(Boolean));
}

// undo: whether the toast offers Undo (a re-run cannot be taken back; a trash only by someone who may restore).
// refused takes the words of a change the server turns down, which answers false; else they are a toast.
async function bulk(body, message, undo = true, refused) {
  const ids = sendable();
  if (waiting() || !ids.length) return false;
  const lib = T.lib;
  // Where the keyboard goes back to, should the bar go with what it acted on.
  const held = el.contains(document.activeElement);
  const at = Math.max(0, rows().findIndex((r) => ids.includes(Number(r.dataset.id))));
  busy = true;
  drawBar();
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
    if (!r.count) M.ctx.toast(why || 'Nothing to change');
    else {
      const rest = ids.length - r.count;
      M.ctx.toast(message(r.count) + (why ? `; ${why}` : rest > 0 ? ` (${fmtN(rest)} unchanged)` : ''), {
        undo: undo && r.undoable !== false ? async () => {
          try {
            const u = await M.ctx.api.post(`/api/bulk/${r.batch}/undo`);
            const left = u.skipped?.length;
            const done = left ? `${u.count ? `${fmtN(u.count)} undone` : 'Nothing undone'}, ${fmtN(left)} had changed since`
              : u.count ? `Undone for ${docs(u.count)}` : 'Nothing left to undo';
            M.ctx.toast(done, { kind: u.count ? 'ok' : '' });
            forgetMatched();
            if (T.lib) load();
            M.ctx.refreshMe();
          } catch (e) { M.ctx.toast(e.message, { kind: 'bad' }); }
        } : undefined,
      });
    }
    M.ctx.refreshMe();
    if (T.lib !== lib) return;
    if (body.op === 'trash') for (const id of ids) T.picked.delete(id);
    if (!T.picked.size) T.selecting = false;
    forgetMatched();
    await load();
    if (held && T.lib === lib) keepKeyboard(at);
  } catch (e) {
    M.ctx.toast(e.message, { kind: 'bad' });
  } finally {
    busy = false;
    if (T.lib === lib) { drawBar(); mark(); }
  }
}

// Marks a list that goes on below what shows of it.
export function markMore(el) {
  const check = () => el.classList.toggle('more-below', el.scrollHeight - el.clientHeight - el.scrollTop > 2);
  el.onscroll = check;
  check();
}

const capital = (word) => word.charAt(0).toUpperCase() + word.slice(1);

const ICONS = { tag: 'tag', person: 'user' };
// The ops of the two that had their own before other attributes did.
const OPS = { tag: ['add_tag', 'remove_tag'], person: ['add_people', 'remove_people'] };

// What a document can name several of: one is added to the ticked documents or taken off them in the same way.
function listActions(a, n) {
  const word = oneOf(a);
  const label = capital(word);
  const [addOp, removeOp] = OPS[a.builtin] || ['add_value', 'remove_value'];
  const attribute = OPS[a.builtin] ? undefined : a.key;
  const add = (id, name) => bulk({ op: addOp, attribute, value: { id } }, (c) => `${label} “${name}” added to ${docs(c)}`);
  const create = (name) => bulk({ op: addOp, attribute, value: { name } }, (c) => `${label} “${name}” added to ${docs(c)}`);
  const remove = (id, name) => bulk({ op: removeOp, attribute, value: { id } }, (c) => `${label} “${name}” removed from ${docs(c)}`);
  return {
    add,
    findAdd: () => finder(a, word, `Add ${some(word)} to ${docs(n)}`, add, create),
    findRemove: () => finder(a, word, `Remove ${some(word)} from ${docs(n)}`, remove),
  };
}

function tagMenu(e) {
  const a = attr('tag');
  if (!a) return;
  const word = oneOf(a);
  const tags = [...list('tag')].sort((x, y) => y.count - x.count).slice(0, 8);
  const n = sendable().length;
  const { add, findAdd, findRemove } = listActions(a, n);
  const marker = h('span', { class: 'tag-list' });
  M.ctx.menu(e.currentTarget, [
    { title: `Add ${some(word)} to ${docs(n)}` },
    { label: `Find or add ${some(word)}…`, icon: 'search', fn: findAdd },
    ...tags.map((t) => ({ label: t.name, icon: 'tag', fn: () => add(Number(t.value), t.name) })),
    { sep: true },
    { label: `Remove ${some(word)}…`, icon: 'close', fn: findRemove },
  ], marker);
  markMore(marker.parentElement);
}

// An ID as it is matched: spaces, dashes, dots and capitals make no difference.
const bare = (id) => id.replace(/[\s.\p{Pd}]/gu, '').toUpperCase();

// A search box over every value of a kind, not only the ones the current view shows.
// create: offers the typed name as a new value. none: offers leaving the field empty.
// An account is picked and made by an ID, which choose gets in place of the value's own id, and after it
// whether the account was only picked: the ID not typed.
function finder(a, word, heading, choose, create, none) {
  const kind = a.key;
  const input = h('input', { class: 'field', type: 'search', autocomplete: 'off', placeholder: findWords(a), 'aria-label': findWords(a) });
  const results = h('div', { class: 'value-results' }, h('p', { class: 't2' }, 'Loading…'));
  let s;
  let timer;
  let latest = 0;
  const hit = (ic, label, count, fn) => h('button', { type: 'button', class: 'value-hit', onclick: () => { s.close(); fn(); } },
    icon(ic, 's'), h('span', { class: 'name' }, label), count != null && h('span', { class: 'c' }, fmtN(count)));
  const fill = async () => {
    const mine = ++latest;
    const typed = input.value.trim();
    let values = [];
    try {
      values = (await M.ctx.api.get(`/api/values/${kind}?q=${encodeURIComponent(typed)}`)).values || [];
    } catch (err) {
      return put(results, h('p', { class: 't2' }, err.message));
    }
    if (mine !== latest) return;
    const account = a.kind === 'id';
    if (account) values = values.filter((v) => v.ids?.length);
    const fresh = create && (account ? bare(typed) : typed) && !values.some((v) => (account ? v.ids.some((id) => bare(id) === bare(typed)) : sameName(v.name, typed)));
    const row = (v) => {
      if (!account) return hit(ICONS[kind] || 'check', v.name, v.count, () => choose(v.id, v.name));
      const of = v.own || v.of;
      // The ID that was typed, else the one that was searched for.
      const want = bare(typed);
      const id = v.ids.find((x) => bare(x) === want) || (want && v.ids.find((x) => bare(x).includes(want))) || v.ids[0];
      return hit('check', nameParts({ of, id, name: id }), v.count, () => choose(id, accountText({ of, id }), bare(id) !== want));
    };
    put(results, none && !typed && hit('close', `No ${word}`, null, none),
      values.map(row),
      fresh && hit('plus', `New ${word} “${typed}”`, null, () => create(typed)),
      !values.length && !fresh && h('p', { class: 't2' }, !takesArticle(a) ? (typed ? 'Nothing matches.' : 'Nothing yet.') : typed ? `No ${word} matches.` : `No ${word} yet.`));
    markMore(results);
  };
  input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(fill, 150); });
  s = M.ctx.sheet(h('div', { class: 'finder' }, h('div', { class: 'panel-head' }, h('h2', null, heading)),
    h('div', { class: 'panel-body' }, input, results),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'))), { label: heading });
  fill();
}

function setMenu(e) {
  const n = sendable().length;
  // Type before Sender as ever, then those that hold several, then the household's own single ones.
  const rank = (a) => (CORE.includes(a.builtin) ? ['type', 'sender', 'person'].indexOf(a.builtin) : 3);
  const items = bulkable().sort((a, b) => rank(a) - rank(b)).flatMap((a) => {
    if (a.kind === 'several') {
      const { findAdd, findRemove } = listActions(a, n);
      return [{ label: `Add ${oneOf(a)}…`, fn: findAdd }, { label: `Remove ${oneOf(a)}…`, fn: findRemove }];
    }
    const label = a.name;
    const word = lower(label);
    const heading = `Set ${word} for ${docs(n)}`;
    const core = CORE.includes(a.builtin);
    // A name from a list goes by value; an account, date, amount or text by the change an edit of one document sends.
    const named = a.kind === 'one';
    const send = (v) => (core ? { op: `set_${a.builtin}`, value: v } : { op: 'set_value', attribute: a.key, [named ? 'value' : 'change']: v });
    const set = (v, name, refused, keep) => bulk({ ...send(v), keep }, (c) => `${label} set to “${name}” for ${docs(c)}`, true, refused);
    const clear = () => bulk(send(named ? {} : { clear: true }), (c) => `${label} cleared for ${docs(c)}`);
    return [{ label: label + '…', fn: () => {
      if (a.kind === 'id') finder(a, word, heading, (id, name, keep) => set({ id }, name, undefined, keep), (id) => set({ id }, id), clear);
      else if (named) finder(a, word, heading, (id, name) => set({ id }, name), (name) => set({ name }, name), clear);
      else detailSheet(a, word, heading, set, clear);
    } }];
  });
  const cols = M.ctx.me().collections || [];
  if (cols.length > 1) items.push({ label: 'Collection…', fn: () => collectionSheet(cols, n) });
  const marker = h('span', { class: 'tag-list' });
  M.ctx.menu(e.currentTarget, items, marker);
  markMore(marker.parentElement);
}

// The box the document page has for the kind, and what it says of what it cannot take.
function detailSheet(a, word, heading, set, clear) {
  const { kind } = a;
  const amount = kind === 'amount';
  const input = h('input', { class: 'field', autocomplete: 'off', 'aria-label': a.name,
    ...(kind === 'date' ? { type: 'date' } : { maxlength: amount ? '40' : '2000' }) });
  const error = h('p', { class: 'step-error', role: 'alert', hidden: true });
  const say = (said) => {
    error.textContent = said;
    error.hidden = !said;
  };
  const problem = () => {
    if (input.validity.badInput) return 'Not a real date';
    if (amount) return readAmount(input.value.trim()) === null ? 'Archive cannot read that amount' : '';
    if (kind !== 'date') return '';
    const year = Number(thisCentury(input.value).split('-')[0]);
    return year < 1900 || year > 2199 ? 'Use a date from 1900 to 2199' : '';
  };
  const none = h('button', { type: 'button', class: 'btn ghost small', onclick: () => { sheet.close(); clear(); } }, `Clear ${word}`);
  const sheet = sheetShell(heading, [input, error, h('div', null, none)], `Set ${word}`, () => {
    const said = problem();
    say(said);
    if (said) return false;
    const typed = kind === 'date' ? thisCentury(input.value) : input.value.trim();
    if (!typed) return false;
    const change = amount ? { amount: { figure: typed, currency: '' } } : { [kind]: typed };
    // Held open until the server has taken it: only it knows what every selected document holds.
    return set(change, kind === 'date' ? dateText(typed) : typed, (words) => (error.isConnected ? say(words) : M.ctx.toast(words, { kind: 'bad' })));
  });
  const filled = () => Boolean(input.value.trim() || input.validity.badInput);
  const check = () => { sheet.go.disabled = !filled(); error.hidden = true; };
  check();
  // A date box says what is half typed only by its keys; elsewhere leaving the box must not take the words away.
  for (const type of kind === 'date' ? ['input', 'change', 'keyup'] : ['input']) input.addEventListener(type, (e) => { if (e.key !== 'Enter') check(); });
  input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); sheet.go.click(); } });
}

function sheetShell(heading, fields, goLabel, go) {
  let s;
  const btn = h('button', { type: 'button', class: 'btn primary', onclick: async () => {
    btn.disabled = true;
    if (await go() === false) btn.disabled = false;
    else s.close();
  } }, goLabel);
  s = M.ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, heading)), h('div', { class: 'panel-body' }, fields),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'), btn)), { label: heading });
  return { go: btn, close: s.close };
}

function collectionSheet(cols, n) {
  const select = h('select', { class: 'field', 'aria-label': 'Collection' },
    h('option', { value: '', disabled: true, selected: true }, 'Choose a collection'),
    cols.map((c) => h('option', { value: String(c.id) }, c.name)));
  const { go } = sheetShell(`Set collection for ${docs(n)}`, [select], 'Set collection', () => {
    if (!select.value) return false;
    const name = select.selectedOptions[0].textContent;
    bulk({ op: 'set_collection', value: { id: Number(select.value) } }, (c) => `${docs(c)} moved to “${name}”`);
  });
  go.disabled = true;
  select.addEventListener('change', () => { go.disabled = !select.value; });
}

function rerunMenu(e) {
  const run = (what, text) => () => bulk({ op: 'rerun', what }, (n) => `${docs(n)} queued ${text}`, false);
  M.ctx.menu(e.currentTarget, [
    { label: 'File again with AI', icon: 'sparkle', fn: run('classify', 'to file again') },
    { label: 'Read the text again', icon: 'paragraph', fn: run('text', 'to read the text again') },
  ]);
}

function trashSelected() {
  bulk({ op: 'trash' }, (n) => `${docs(n)} moved to Trash`, M.ctx.can('restore'));
}

export function longPress(root) {
  let timer;
  let fired = false;
  listen(root, 'pointerdown', (e) => {
    const r = e.target.closest('.entry');
    if (!r || e.pointerType !== 'touch' || !M.ctx.can('edit') || T.unchecked) return;
    fired = false;
    timer = setTimeout(() => {
      fired = true;
      T.selecting = true;
      T.input.blur();
      add([Number(r.dataset.id)]);
      anchor = Number(r.dataset.id);
      redraw();
      navigator.vibrate && navigator.vibrate(10);
    }, 480);
  });
  const cancel = () => clearTimeout(timer);
  listen(root, 'pointerup', cancel);
  listen(root, 'pointercancel', cancel);
  M.stops.push(cancel);
  listen(root, 'click', (e) => { shift = e.shiftKey; if (fired) { fired = false; e.stopPropagation(); e.preventDefault(); } }, true);
}
