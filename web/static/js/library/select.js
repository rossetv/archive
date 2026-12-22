// Selecting documents and acting on all of them at once.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { BULK_CAP, fmtN, pageOf, put, T, M } from './state.js';
import { load } from './data.js';
import { list } from './rail.js';
import { drawMain } from './main-view.js';
import { drawBar } from './bar.js';
import { listen } from './drop.js';

export function startSelecting() {
  T.selecting = true;
  drawBar();
  drawMain();
  M.ctx.toast(matchMedia('(pointer: coarse)').matches ? 'Tap documents to select them' : 'Click documents to select them, or press x on one');
}

export function selectionBar() {
  const n = T.picked.size;
  const tool = (cls, ic, label, fn, haspopup) => h('button', { type: 'button', class: ['tool', cls], disabled: !n, 'aria-haspopup': haspopup ? 'menu' : null, onclick: fn }, icon(ic, 's'), h('span', { class: 'lbl' }, label));
  return h('div', { class: 'bar glass fit in-list', role: 'toolbar', 'aria-label': 'Selection' },
    h('button', { type: 'button', class: 'tool', 'aria-haspopup': 'menu', onclick: selectMenu }, h('span', { class: 'tabular' }, `${n} selected`), icon('chevron-down', 's')),
    h('span', { class: 'sep' }),
    tool('', 'tag', 'Tag', tagMenu, true), tool('', 'edit', 'Set', setMenu, true), tool('', 'refresh', 'Re-run', rerunMenu, true),
    M.ctx.can('trash') && tool('bad', 'trash', 'Trash', trashSelected),
    h('span', { class: 'sep' }),
    h('button', { type: 'button', class: 'tool', 'aria-label': 'End selection', onclick: endSelecting }, icon('close', 's')));
}

export function pick(id) {
  if (T.picked.has(id)) T.picked.delete(id);
  else if (T.picked.size < BULK_CAP) T.picked.add(id);
  else M.ctx.toast(`Up to ${BULK_CAP} documents at a time`);
  if (!T.picked.size) T.selecting = false;
  drawBar();
  drawMain();
}

function endSelecting() {
  T.picked.clear();
  T.selecting = false;
  drawBar();
  drawMain();
  T.input && T.input.focus();
}

function selectMenu(e) {
  const n = Math.min(T.docs.length, BULK_CAP);
  M.ctx.menu(e.currentTarget, [
    { label: `Select all ${fmtN(n)} shown`, icon: 'check', fn: () => { T.docs.slice(0, BULK_CAP).forEach((d) => T.picked.add(d.id)); drawBar(); drawMain(); } },
    { label: 'Clear selection', icon: 'close', fn: endSelecting },
  ]);
}

// undo: whether the toast offers Undo (a re-run cannot be taken back; a trash only by someone who may restore).
async function bulk(body, message, undo = true) {
  const ids = [...T.picked];
  try {
    const r = await M.ctx.api.post('/api/bulk', { ids, ...body });
    M.ctx.toast(message(r.count), {
      undo: undo && r.undoable !== false ? async () => {
        try {
          await M.ctx.api.post(`/api/bulk/${r.batch}/undo`);
          M.ctx.toast('Undone', { kind: 'ok' });
          load();
          M.ctx.refreshMe();
        } catch (e) { M.ctx.toast(e.message, { kind: 'bad' }); }
      } : undefined,
    });
    T.picked.clear();
    T.selecting = false;
    drawBar();
    load();
    M.ctx.refreshMe();
  } catch (e) {
    M.ctx.toast(e.message, { kind: 'bad' });
  }
}

const docs = (n) => pageOf(n, 'document', 'documents');

function tagMenu(e) {
  const tags = list('tag').slice(0, 14);
  const add = (id, name) => bulk({ op: 'add_tag', value: { id } }, (n) => `Tag “${name}” added to ${docs(n)}`);
  const remove = (id, name) => bulk({ op: 'remove_tag', value: { id } }, (n) => `Tag “${name}” removed from ${docs(n)}`);
  M.ctx.menu(e.currentTarget, [
    { title: `Add a tag to ${T.picked.size}` },
    ...tags.map((t) => ({ label: t.name, icon: 'tag', fn: () => add(Number(t.value), t.name) })),
    { label: 'Find a tag…', icon: 'search', fn: () => tagFinder(`Add a tag to ${docs(T.picked.size)}`, add) },
    { label: 'New tag…', icon: 'plus', fn: () => nameSheet('Add a new tag', 'Tag name', (name) => bulk({ op: 'add_tag', value: { name } }, (n) => `Tag “${name}” added to ${docs(n)}`)) },
    { sep: true },
    { label: 'Remove a tag…', icon: 'close', fn: () => tagFinder(`Remove a tag from ${docs(T.picked.size)}`, remove) },
  ]);
}

// A search box over every tag, not only the ones the current view shows.
function tagFinder(heading, pickTag) {
  const input = h('input', { class: 'field', type: 'search', autocomplete: 'off', placeholder: 'Find a tag', 'aria-label': 'Find a tag' });
  const results = h('div', { class: 'tag-results' });
  let s;
  let timer;
  let latest = 0;
  const fill = async () => {
    const mine = ++latest;
    let values = [];
    try {
      values = (await M.ctx.api.get('/api/values/tag?q=' + encodeURIComponent(input.value.trim()))).values || [];
    } catch (err) {
      return put(results, h('p', { class: 't2' }, err.message));
    }
    if (mine !== latest) return;
    put(results, values.length ? values.map((v) => h('button', { type: 'button', class: 'tag-hit', onclick: () => { s.close(); pickTag(v.id, v.name); } },
      icon('tag', 's'), h('span', null, v.name), v.count != null && h('span', { class: 'c' }, fmtN(v.count)))) : h('p', { class: 't2' }, 'No tag matches.'));
  };
  input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(fill, 150); });
  s = M.ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, heading)),
    h('div', { class: 'panel-body' }, input, results),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'))), { label: heading });
  fill();
}

function setMenu(e) {
  const kinds = [['type', 'Type', 'set_type'], ['sender', 'Sender', 'set_sender'], ['person', 'Person', 'set_person']];
  const items = kinds.map(([k, label, op]) => ({ label: label + '…', fn: () => setSheet(label, op, list(k).map((v) => [v.value, v.name]), true) }));
  const cols = M.ctx.me().collections || [];
  if (cols.length > 1) items.push({ label: 'Collection…', fn: () => setSheet('Collection', 'set_collection', cols.map((c) => [String(c.id), c.name]), false) });
  M.ctx.menu(e.currentTarget, items);
}

function sheetShell(heading, fields, goLabel, go) {
  let s;
  const btn = h('button', { type: 'button', class: 'btn primary', onclick: () => { const ok = go(); if (ok !== false) s.close(); } }, goLabel);
  s = M.ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, heading)), h('div', { class: 'panel-body' }, fields),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => s.close() }, 'Cancel'), btn)), { label: heading });
  return s;
}

function setSheet(label, op, options, allowNew) {
  const select = h('select', { class: 'field', 'aria-label': label }, options.map(([v, name]) => h('option', { value: v }, name)));
  const fresh = allowNew && h('input', { class: 'field', type: 'text', placeholder: `Or a new ${label.toLowerCase()}`, 'aria-label': `New ${label.toLowerCase()}` });
  sheetShell(`Set ${label.toLowerCase()} for ${docs(T.picked.size)}`, [select, fresh], `Set ${label.toLowerCase()}`, () => {
    const name = fresh && fresh.value.trim();
    const value = name ? { name } : select.value ? { id: Number(select.value) } : null;
    if (!value) return false;
    bulk({ op, value }, (n) => `${label} set for ${docs(n)}`);
  });
}

function nameSheet(heading, label, fn) {
  const input = h('input', { class: 'field', type: 'text', 'aria-label': label, placeholder: label });
  sheetShell(heading, [input], 'Add', () => { const v = input.value.trim(); if (!v) return false; fn(v); });
}

function rerunMenu(e) {
  const run = (what, text) => () => bulk({ op: 'rerun', what }, (n) => `${docs(n)} queued ${text}`, false);
  M.ctx.menu(e.currentTarget, [
    { label: 'Classify again', icon: 'sparkle', fn: run('classify', 'to classify again') },
    { label: 'Re-read text', icon: 'paragraph', fn: run('text', 'to re-read') },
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
    if (!r || e.pointerType !== 'touch' || !M.ctx.can('edit')) return;
    fired = false;
    timer = setTimeout(() => {
      fired = true;
      T.selecting = true;
      T.picked.add(Number(r.dataset.id));
      drawBar();
      drawMain();
      navigator.vibrate && navigator.vibrate(10);
    }, 480);
  });
  const cancel = () => clearTimeout(timer);
  listen(root, 'pointerup', cancel);
  listen(root, 'pointercancel', cancel);
  listen(root, 'click', (e) => { if (fired) { fired = false; e.stopPropagation(); e.preventDefault(); } }, true);
}
