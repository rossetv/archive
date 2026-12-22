// Title, details, tags, note and history.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, fmtSize, when, viaText } from '../common.js';
import { draw } from '../document.js';
import { st, can, patch, canEdit } from './state.js';
import { undo } from './actions.js';

const FIELD_LABEL = { date: 'Date', sender: 'Sender', type: 'Type', person: 'Person', collection: 'Collection' };
const KIND_ICON = { created: 'mail', reread: 'paragraph', reclassify: 'sparkle', edit: 'edit' };

export function head() {
  const d = st.doc;
  let title;
  if (canEdit()) {
    title = h('textarea', { class: 'doc-title', rows: '1', 'aria-label': 'Title' }, d.title || '');
    const fit = () => { title.style.height = 'auto'; title.style.height = title.scrollHeight + 'px'; };
    title.addEventListener('input', fit);
    title.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); title.blur(); } });
    title.addEventListener('change', () => { const v = title.value.trim(); if (v !== (d.title || '')) patch({ title: v }); });
    queueMicrotask(fit);
    requestAnimationFrame(fit);
  } else {
    title = h('h1', { class: 'doc-title readonly' }, d.title || d.file);
  }
  return h('div', { class: 'doc-head' }, title,
    h('div', { class: 'byline' }, h('span', null, (d.sender && d.sender.name) || 'Sender not known yet'), st.pill));
}

function shown(f) {
  const d = st.doc;
  if (f === 'date') return fmtDate(d.date);
  return (d[f] && d[f].name) || '';
}

function drow(f) {
  const editable = canEdit() && (f !== 'collection' || ((st.ctx.me() || {}).collections || []).length > 1);
  const v = shown(f);
  const label = FIELD_LABEL[f];
  let slot;
  if (editable && st.editing === f) slot = editor(f);
  else if (editable) {
    slot = h('button', { type: 'button', class: 'edit', 'aria-label': `${label}: ${v || 'unknown'}. Change`, onclick: () => { st.editing = f; draw(); focusEditor(); } },
      v || h('span', { class: 'none' }, 'Unknown'));
  } else slot = h('span', { class: 'ro' }, v || h('span', { class: 'none' }, 'Unknown'));
  return h('div', { class: 'drow' }, h('span', { class: 'k' }, label), h('span', { class: 'v' }, slot));
}

function focusEditor() {
  const el = st.root.querySelector('.drow .v input, .drow .v select');
  if (el) { el.focus(); if (el.showPicker && el.type === 'date') try { el.showPicker(); } catch { /* needs a gesture */ } }
}

function editor(f) {
  const d = st.doc;
  const cancel = () => { if (st.editing === f) { st.editing = null; draw(); } };
  if (f === 'date') {
    const input = h('input', { class: 'field compact', type: 'date', value: d.date || '', 'aria-label': 'Date' });
    input.addEventListener('change', () => patch({ date: input.value }));
    input.addEventListener('blur', () => setTimeout(cancel, 200));
    input.addEventListener('keydown', (e) => { if (e.key === 'Escape') cancel(); });
    return input;
  }
  if (f === 'collection') {
    const list = (st.ctx.me() || {}).collections || [];
    const sel = h('select', { class: 'field compact', 'aria-label': 'Collection' },
      list.map((c) => h('option', { value: c.id, selected: c.id === (d.collection && d.collection.id) }, c.name)));
    sel.addEventListener('change', () => {
      const to = list.find((c) => String(c.id) === sel.value);
      patch({ collection: Number(sel.value) }).then((ok) => ok && to && st.ctx.toast(`Moved to ${to.name}. Who can see it changed.`, { kind: 'ok' }));
    });
    sel.addEventListener('blur', () => setTimeout(cancel, 200));
    sel.addEventListener('keydown', (e) => { if (e.key === 'Escape') cancel(); });
    return sel;
  }
  return namePicker(f, shown(f), (ref) => patch({ [f]: ref }), cancel, FIELD_LABEL[f]);
}

// A text field that offers existing values of one kind as you type. onPick gets {id}, {name}, or {} to clear.
function namePicker(kind, current, onPick, onCancel, label) {
  const listId = 'values-' + kind;
  const list = h('datalist', { id: listId });
  const input = h('input', { class: 'field compact', list: listId, value: current, autocomplete: 'off', placeholder: 'Name', 'aria-label': label });
  let known = [];
  let timer;
  let done = false;
  const fill = async () => {
    try {
      const r = await st.ctx.api.get(`/api/values/${kind}?q=${encodeURIComponent(input.value.trim())}`);
      known = r.values || [];
      clear(list).append(...known.map((v) => h('option', { value: v.name })));
    } catch { /* suggestions are optional */ }
  };
  fill();
  input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(fill, 150); });
  const commit = () => {
    if (done) return;
    done = true;
    const name = input.value.trim();
    if (name === current) return onCancel();
    if (!name) return onPick({});
    const hit = known.find((v) => v.name.toLowerCase() === name.toLowerCase());
    onPick(hit ? { id: hit.id } : { name });
  };
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(); }
    if (e.key === 'Escape') { done = true; onCancel(); }
  });
  input.addEventListener('change', commit);
  input.addEventListener('blur', () => setTimeout(commit, 200));
  return h('span', { class: 'picker' }, input, list);
}

export function details() {
  const d = st.doc;
  return h('section', { 'aria-label': 'Details' }, h('div', null,
    drow('date'), drow('sender'), drow('type'), drow('person'), drow('collection'),
    h('div', { class: 'drow' }, h('span', { class: 'k' }, 'File'), h('span', { class: 'v ro' }, `${d.file} · ${fmtSize(d.size_bytes)} · ${d.pages} ${d.pages === 1 ? 'page' : 'pages'}`)),
    h('div', { class: 'drow' }, h('span', { class: 'k' }, 'Came in'), h('span', { class: 'v ro' }, viaText(d.via)))));
}

export function tags() {
  const d = st.doc;
  const edit = canEdit();
  const chips = d.tags.map((t) => h('span', { class: ['chip', edit && 'has-x'] }, t.name,
    edit && h('button', { type: 'button', class: 'x', 'aria-label': `Remove tag ${t.name}`, onclick: () => patch({ remove_tags: [t.id] }) }, icon('close', 's'))));
  let add = null;
  if (edit && st.addingTag) {
    const stop = () => { st.addingTag = false; draw(); };
    const picker = namePicker('tag', '', (ref) => {
      const dup = d.tags.some((t) => t.id === ref.id || t.name.toLowerCase() === (ref.name || '').toLowerCase());
      if ((!ref.id && !ref.name) || dup) stop();
      else patch({ add_tags: [ref] });
    }, stop, 'New tag');
    add = h('span', { class: 'tag-add' }, picker);
    queueMicrotask(() => picker.querySelector('input').focus());
  } else if (edit) {
    add = h('button', { type: 'button', class: 'chip outline', onclick: () => { st.addingTag = true; draw(); } }, icon('plus', 's'), 'Add tag');
  }
  return h('section', null, h('h2', { class: 'section-h' }, 'Tags'),
    h('div', { class: 'tags-edit' }, chips, add, !edit && !d.tags.length && h('span', { class: 't3' }, 'No tags')));
}

export function note() {
  const d = st.doc;
  if (!canEdit()) return h('section', null, h('h2', { class: 'section-h' }, 'Note'), h('p', { class: 't2' }, d.note || 'No note'));
  const area = h('textarea', { class: 'field', rows: '2', placeholder: 'Add a note for the household', 'aria-label': 'Note' }, d.note || '');
  area.addEventListener('change', () => { if (area.value !== (d.note || '')) patch({ note: area.value }); });
  return h('section', null, h('h2', { class: 'section-h' }, 'Note'), area);
}

export function historyList() {
  const d = st.doc;
  const rows = d.history.map((e) => h('div', { class: ['ev', e.undone && 'undone'] },
    h('span', { class: ['mk', e.by_claude && 'claude'] }, icon(KIND_ICON[e.kind] || 'edit')),
    h('div', null, h('div', { class: 'what' }, e.what),
      h('div', { class: 'who' }, `${e.by_claude ? 'Claude for ' : ''}${e.who} · ${when(e.at)}`)),
    e.can_undo && !e.undone && can('edit')
      ? h('button', { type: 'button', class: 'btn ghost small', onclick: () => undo(e) }, icon('undo', 's'), 'Undo')
      : h('span')));
  return h('section', null,
    h('h2', { class: 'section-h' }, 'History ', h('span', { class: 'fn t3 count-note' }, `${d.history.length} ${d.history.length === 1 ? 'event' : 'events'}`)),
    h('div', { class: 'history' }, rows));
}
