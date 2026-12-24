// Title, details, people, tags, note and history.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, fmtSize, when, viaText, thisCentury, sameName, spelled } from '../common.js';
import { draw } from '../document.js';
import { place, walk } from './bar.js';
import { beingRead, pageless } from './reader.js';
import { halfAnswered } from './callout.js';
import { confirmDialog } from '../settings/ui.js';
import { st, url, can, patch, save, value, discard, pill, canEdit, SETS, SET_KEY } from './state.js';
import { undo, rerun, moveToTrash, restore, deleteForever } from './actions.js';
import { DOUBT } from '../review/pile.js';

// On a narrow window the details are in a sheet, which stands outside the page: it is looked in first.
const find = (selector) => st.sheet?.panel.querySelector(selector) ?? st.root.querySelector(selector);

// A save that is known to have failed, which going back to the saved value takes back.
const failed = (key) => st.drafts[key]?.failed && !st.drafts[key].doubt;

// A second click of a double click lands on whatever has moved up under the pointer since the first.
const single = (fn) => (e) => { if (e.detail < 2) fn(e); };

const FIELD_LABEL = { date: 'Date', sender: 'Sender', type: 'Type', collection: 'Collection' };
const KIND_ICON = { created: 'mail', reread: 'paragraph', reclassify: 'sparkle', edit: 'edit' };

// What was pressed may go with what it did, leaving the keyboard on nothing: next is what it is given then.
export function keepPlace(act, next) {
  const mine = st;
  const from = document.activeElement;
  return Promise.resolve(act()).then(() => {
    // A sheet takes the keyboard itself when what held it goes.
    const nowhere = [document.body, st?.sheet?.panel].includes(document.activeElement);
    if (st !== mine || from.isConnected || !nowhere) return;
    (next() || st.sheet?.panel || document.getElementById('page')).focus({ preventScroll: true });
  });
}

// Under what could not be saved, which is kept until it is retried or discarded.
export function unsaved(key, what = 'Not saved') {
  const d = st.drafts[key];
  if (!d?.failed) return null;
  const retry = () => {
    const { value: typed, send, held } = st.drafts[key];
    const saved = save(key, typed, send, held);
    draw();
    return saved;
  };
  const kind = SET_KEY.exec(key)?.[2];
  // A person's or tag's key holds the name, which may have a quote in it.
  const at = CSS.escape(key);
  const box = () => find(`[data-key="${at}"] .edit, .doc-head [data-field="${at}"], [data-key="note"] [data-field="${at}"]`)
    || (kind ? addButton(kind) : find(`[data-field="${at}"]`));
  const said = d.send ? what : `${what}: ${d.failed}`;
  return h('p', { class: 'unsaved', role: 'alert', 'data-key': key + '-unsaved' },
    h('span', null, !d.doubt ? said : kind ? `“${d.value}”: ${DOUBT}` : DOUBT),
    d.send && h('button', { type: 'button', class: 'btn ghost small', onclick: () => keepPlace(retry, box) }, 'Retry'),
    // A click takes the focus first, and a box sends what it holds when it is left.
    h('button', { type: 'button', class: 'btn ghost small', onmousedown: (e) => e.preventDefault(), onclick: () => keepPlace(() => discard(key), box) }, 'Discard'));
}

// Title and note: saved on leaving the field, put back by Escape.
function textField(key, el) {
  const saved = () => st.doc[key] || '';
  // The default, not only the value, so that what has been typed since can be told apart.
  el.defaultValue = value(key, saved());
  el.addEventListener('change', () => {
    if (el.dataset.done) return;
    const v = key === 'title' ? el.value.trim() : el.value;
    if (key === 'title' && !v) {
      st.ctx.toast('A document needs a title', { kind: 'bad' });
      el.value = saved();
      discard(key);
    } else if (failed(key) && v === saved()) discard(key);
    else if (v !== value(key, saved())) patch({ [key]: v }, key, v);
  });
  el.addEventListener('keydown', (e) => {
    if (e.key !== 'Escape') return;
    e.preventDefault();
    if (st.drafts[key]?.failed) delete st.drafts[key];
    el.value = value(key, saved());
    draw();
  });
  return el;
}

// A text box as high as what it holds.
function grow(box) {
  let fitted;
  const fit = () => {
    // Measured only when it may have changed: the box is one row while it is, which pulls up a reader at the foot.
    const now = `${box.clientWidth} ${box.value}`;
    if (now === fitted) return;
    fitted = now;
    box.style.height = 'auto';
    box.style.height = box.scrollHeight + 'px';
  };
  box.fit = fit;
  // A box that folds when left moves what is below it, which must not move what is being read.
  const held = (change) => (box.matches('.doc-title') && st?.scroll?.started ? st.scroll.pages.hold(change) : change());
  box.addEventListener('input', () => held(fit));
  box.addEventListener('focus', () => held(() => {
    box.classList.add('unfolded');
    fit();
  }));
  box.addEventListener('blur', () => held(() => {
    box.classList.remove('unfolded');
    box.scrollTop = 0;
  }));
  queueMicrotask(fit);
  requestAnimationFrame(fit);
  return box;
}

// At once, for whoever is about to measure what stands below them.
export const fitBoxes = (within) => within.querySelectorAll('textarea').forEach((box) => box.fit?.());

// Silent while the sheet is open: its own says the same.
export const savepill = () => h('span', { id: 'savepill', role: 'status', 'aria-hidden': st.sheet && 'true' }, pill());

// status is null where the save pill stands elsewhere.
export function head(status = savepill()) {
  const d = st.doc;
  let title;
  if (canEdit()) {
    title = grow(textField('title', h('textarea', { class: 'doc-title', rows: '1', maxlength: '300', 'data-field': 'title', 'aria-label': 'Title' })));
    // Saved without leaving the box, which would drop the keyboard onto nothing.
    title.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter') return;
      e.preventDefault();
      title.value = title.value.trim();
      title.dispatchEvent(new Event('change'));
    });
  } else {
    title = h('h1', { class: 'doc-title readonly', title: d.title || d.file }, d.title || d.file);
  }
  return h('div', { class: 'doc-head', 'data-key': 'head' }, canEdit() && h('h1', { class: 'vh' }, d.title || d.file), title, unsaved('title'), status);
}

const collections = () => (st.ctx.me() || {}).collections || [];

function shown(f) {
  const d = st.doc;
  if (f === 'date') return fmtDate(value(f, d.date));
  if (f === 'collection') {
    const to = st.drafts[f] && collections().find((c) => String(c.id) === st.drafts[f].value);
    return (to || d.collection || {}).name || '';
  }
  return value(f, d[f]?.name) || '';
}

function drow(f) {
  const editable = canEdit() && (f !== 'collection' || collections().length > 1);
  const v = shown(f);
  const label = FIELD_LABEL[f];
  // A box holding something that is no date stays open: nothing else can show what was typed.
  const open = st.editing === f || (f === 'date' && st.drafts.date?.inRow);
  let slot;
  if (editable && open) slot = editor(f);
  else if (editable) {
    slot = h('button', { type: 'button', class: 'edit', 'aria-label': v ? `${label}: ${v}. Change` : `${label}: not set. Add`, onclick: single(() => { st.editing = f; draw(); focusEditor(f); }) },
      v || h('span', { class: 'none' }, `Add ${label.toLowerCase()}`));
  } else slot = h('span', { class: !canEdit() && 'ro' }, v || h('span', { class: 'none' }, 'Not set'));
  return h('div', { class: 'drow', 'data-key': f }, h('span', { class: 'k' }, label), h('span', { class: 'v', 'data-key': 'v' }, slot));
}

const row = (f) => find(`.drow[data-key="${f}"]`);

function focusEditor(f) {
  const el = row(f)?.querySelector('input, select');
  if (!el) return;
  el.focus();
  // Typing replaces the old name; a caret left before it would run the two together.
  el.select?.();
  // An open calendar takes the keys, so it opens by itself only where there is no keyboard to type with.
  if (el.showPicker && el.type === 'date' && matchMedia('(pointer: coarse)').matches) try { el.showPicker(); } catch { /* needs a gesture */ }
}

// Closes f's editor, unless another has been opened since.
function close(f) {
  if (st.editing === f) st.editing = null;
  draw();
}

// After Enter or Escape the keyboard stays on the row it was in.
function backTo(f) {
  close(f);
  row(f)?.querySelector('.edit')?.focus();
}

// The server takes a day from 1900 to a year from now.
function dateProblem(v) {
  if (!v) return '';
  const latest = new Date();
  latest.setUTCFullYear(latest.getUTCFullYear() + 1);
  const year = Number(v.split('-')[0]);
  if (year < 1000) return 'type the full year';
  if (year < 1900 || year > latest.getUTCFullYear() || v > latest.toISOString().slice(0, 10)) return 'use a date from 1900 to a year from now';
  return '';
}

function setDate(v) {
  const saved = st.doc.date || '';
  if (failed('date') && v === saved) delete st.drafts.date;
  if (v === value('date', saved)) return Promise.resolve(false);
  // The draft or the save holds it now: the box that asks for one must not bring it back after an undo.
  delete st.needsDate;
  const problem = dateProblem(v);
  if (problem) {
    st.drafts.date = { value: v, failed: problem };
    return Promise.resolve(false);
  }
  return patch({ date: v }, 'date', v);
}

// Saves what a date box holds, or says why it cannot. inRow is for the box in the Date row itself.
export function takeDate(input, inRow) {
  // A day such as 31 February, or half a date, has no value to keep: the box itself is kept.
  if (input.validity.badInput) {
    input.dataset.held = 'true';
    st.drafts.date = { value: st.doc.date || '', failed: 'not a real date', inRow };
    return Promise.resolve(false);
  }
  delete input.dataset.held;
  input.dataset.done = 'true';
  const v = thisCentury(input.value);
  if (v !== input.value) {
    input.value = v;
    // The box that asks for a date is drawn again from this.
    if (!inRow) st.needsDate = v;
  }
  return setDate(v);
}

function dateEditor() {
  const mine = st;
  const input = h('input', { class: 'field compact', type: 'date', value: value('date', st.doc.date || ''), 'data-field': 'date', 'aria-label': 'Date' });
  // A date being typed passes through years such as 0002, so only one picked from the calendar saves at once.
  let typed = false;
  const commit = () => {
    if (st !== mine || input.dataset.done) return;
    takeDate(input, true);
    close('date');
  };
  input.commit = commit;
  input.addEventListener('change', () => {
    if (typed || Number(input.value.split('-')[0]) < 1000) return;
    st.editing = null;
    takeDate(input, true);
    if (st.drafts.date?.failed) draw();
  });
  input.addEventListener('blur', () => setTimeout(commit, 200));
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(); row('date')?.querySelector('.edit')?.focus(); }
    else if (e.key === 'Escape') {
      input.dataset.done = 'true';
      delete input.dataset.held;
      if (st.drafts.date?.failed) delete st.drafts.date;
      backTo('date');
    } else if (e.key !== 'Tab') typed = true;
  });
  return input;
}

function collectionEditor() {
  const mine = st;
  const d = st.doc;
  const current = value('collection', String(d.collection?.id));
  const list = collections();
  const sel = h('select', { class: 'field compact', 'aria-label': 'Collection' },
    // Nothing is chosen yet, so that picking the collection it is already in counts as a choice.
    d.waiting && h('option', { value: '', disabled: true, selected: true, hidden: true }, 'Choose…'),
    // Or it is in one this reader may not see, which must not read as the first they may.
    !d.waiting && !list.some((c) => String(c.id) === current) && h('option', { value: '', disabled: true, selected: true }, d.collection?.name),
    list.map((c) => h('option', { value: c.id, selected: !d.waiting && String(c.id) === current }, c.name)));
  sel.addEventListener('change', () => {
    const to = list.find((c) => String(c.id) === sel.value);
    const moved = to.id !== d.collection?.id;
    sel.dataset.done = 'true';
    st.editing = null;
    keepPlace(() => patch({ collection: to.id }, 'collection', sel.value).then((ok) => ok && mine.ctx.toast(moved ? `Moved to ${to.name}. Who can see it changed.` : `Filed in ${to.name}`, { kind: 'ok' })),
      () => row('collection')?.querySelector('.edit'));
  });
  sel.addEventListener('blur', () => setTimeout(() => { if (st === mine) close('collection'); }, 200));
  sel.addEventListener('keydown', (e) => { if (e.key === 'Escape') backTo('collection'); });
  return sel;
}

function editor(f) {
  if (f === 'date') return dateEditor();
  if (f === 'collection') return collectionEditor();
  return namePicker(f, value(f, st.doc[f]?.name || ''), FIELD_LABEL[f], {
    pick: (name, ref) => {
      const saved = st.doc[f]?.name || '';
      if (st.editing === f) st.editing = null;
      if (failed(f) && name === saved) discard(f);
      else if (name === value(f, saved)) draw();
      else patch({ [f]: ref }, f, name);
    },
    cancel: () => {
      if (st.drafts[f]?.failed) delete st.drafts[f];
      backTo(f);
    },
    entered: () => { draw(); row(f)?.querySelector('.edit')?.focus(); },
  });
}

// A text field that offers existing values of one kind as you type. pick gets the name and {id}, {name},
// or {} to clear.
function namePicker(kind, current, label, { pick, cancel, entered }) {
  const mine = st;
  const listId = 'values-' + kind;
  const list = h('datalist', { id: listId });
  const input = h('input', { class: 'field compact', list: listId, value: current, maxlength: '200', autocomplete: 'off', placeholder: 'Name', 'data-field': kind, 'aria-label': label });
  let known = [];
  let timer;
  const fill = async () => {
    if (st !== mine) return;
    try {
      const r = await mine.ctx.api.get(`/api/values/${kind}?q=${encodeURIComponent(input.value.trim())}`);
      known = r.values || [];
      // The redraw may keep this field and swap the list beside it.
      clear(input.nextSibling).append(...known.map((v) => h('option', { value: v.name })));
    } catch { /* suggestions are optional */ }
  };
  fill();
  input.addEventListener('input', () => { delete input.dataset.done; clearTimeout(timer); timer = setTimeout(fill, 150); });
  const commit = () => {
    if (st !== mine || input.dataset.done) return;
    input.dataset.done = 'true';
    const name = input.value.trim();
    // Only the very spelling goes by its id. The server, which knows every stored name, matches any other.
    const hit = known.find((v) => spelled(v.name, name));
    pick(name, !name ? {} : hit ? { id: hit.id } : { name });
  };
  input.commit = commit;
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(); entered(); }
    if (e.key === 'Escape') { input.dataset.done = 'true'; cancel(); }
  });
  input.addEventListener('change', commit);
  input.addEventListener('blur', () => setTimeout(commit, 200));
  return h('span', { class: 'picker' }, input, list);
}

export function details(inSheet) {
  const d = st.doc;
  // Where the date is asked for above, what is wrong with it is said there; the sheet hides that, so says it again.
  const asked = d.status === 'needs' && d.fix === 'date' && canEdit() && !d.in_trash;
  return h('section', { 'aria-label': 'Details', 'data-key': 'details' }, h('div', null,
    drow('date'), (inSheet || !asked) && unsaved('date'), drow('sender'), unsaved('sender'), drow('type'), unsaved('type'), valueSet('person'),
    drow('collection'), unsaved('collection'),
    d.waiting && h('p', { class: 'awaiting', 'data-key': 'awaiting' }, 'Only people who see every collection can see this until it is filed.')));
}

// What the details say of each set of values, and where it keeps that one is being added.
const SET = {
  tag: { title: 'Tags', add: 'Add tag', adding: 'addingTag' },
  person: { title: 'People', add: 'Add person', adding: 'addingPerson' },
};

const addButton = (kind) => find(`[data-key="${SETS[kind].list}"] .tags-edit .chip.outline`);

function setPicker(kind) {
  const { list, add } = SETS[kind];
  const stop = () => {
    st[SET[kind].adding] = false;
    draw();
  };
  const picker = namePicker(kind, '', `New ${kind}`, {
    pick: (name, ref) => {
      const dup = st.doc[list].some((t) => (ref.id ? t.id === ref.id : sameName(t.name, name)));
      if (!name || dup) { stop(); return; }
      st[SET[kind].adding] = false;
      keepPlace(() => patch({ [add]: [ref] }, `${kind}:${name.toLowerCase()}`, name), () => addButton(kind));
    },
    cancel: () => { stop(); addButton(kind)?.focus(); },
    entered: () => { draw(); addButton(kind)?.focus(); },
  });
  return h('span', { class: 'tag-add', 'data-key': 'add' }, picker);
}

// Tags or people: each with a button that removes it, and one that adds another.
function valueSet(kind) {
  const { list, remove: removal } = SETS[kind];
  const { title, add: addLabel, adding } = SET[kind];
  const values = st.doc[list];
  const edit = canEdit();
  const remove = (t, i) => keepPlace(() => patch({ [removal]: [t.id] }, `un${kind}:${t.id}`, t.name),
    () => (st.sheet?.panel ?? st.root).querySelectorAll(`[data-key="${list}"] .tags-edit .x`)[i] || addButton(kind));
  const chips = values.map((t, i) => h('span', { class: ['chip', edit && 'has-x'], title: t.name, 'data-key': t.id }, h('span', { class: 't' }, t.name),
    edit && h('button', { type: 'button', class: 'x', 'aria-label': `Remove ${kind} ${t.name}`, onclick: () => remove(t, i) }, icon('close', 's'))));
  let add = null;
  if (edit && st[adding]) add = setPicker(kind);
  else if (edit) {
    add = h('button', { type: 'button', class: 'chip outline', onclick: single(() => { st[adding] = true; draw(); find(`[data-key="${list}"] .tag-add input`).focus(); }) }, icon('plus', 's'), addLabel);
  }
  // Each value on its way has a draft of its own, so that one never takes another's place.
  const failed = Object.entries(st.drafts).filter(([k]) => SET_KEY.exec(k)?.[2] === kind)
    .map(([k, draft]) => unsaved(k, `“${draft.value}” not ${k.startsWith('un') ? 'removed' : 'saved'}`));
  return h('section', { 'data-key': list }, h('h2', { class: 'section-h' }, title),
    h('div', { class: 'tags-edit' }, chips, add, !edit && !values.length && h('span', { class: 't3' }, `No ${list}`)), failed);
}

export const tags = () => valueSet('tag');

export function note() {
  const d = st.doc;
  if (!canEdit()) return h('section', { 'data-key': 'note' }, h('h2', { class: 'section-h' }, 'Note'), h('p', { class: 't2' }, d.note || 'No note'));
  const area = grow(textField('note', h('textarea', { class: 'field', rows: '1', maxlength: '2000', placeholder: 'Add a note for the household', 'data-field': 'note', 'aria-label': 'Note' })));
  return h('section', { 'data-key': 'note' }, h('h2', { class: 'section-h' }, 'Note'), area, unsaved('note'));
}

const byArchive = (e) => e.who === 'Archive' && !e.by_claude;

// Archive files a document in several steps at once: what it did within a minute is read as one row.
function together(history) {
  const groups = [];
  for (const e of history) {
    const last = groups.at(-1);
    if (last && byArchive(e) && byArchive(last[0]) && Date.parse(last[0].at) - Date.parse(e.at) <= 60_000) last.push(e);
    else groups.push([e]);
  }
  return groups;
}

// What the file is and how it got here.
function origins() {
  const d = st.doc;
  return [
    h('div', { class: 'drow', 'data-key': 'file' }, h('span', { class: 'k' }, 'File'), h('span', { class: 'v ro file' },
      h('span', { class: 'name', title: d.file }, d.file),
      h('small', null, fmtSize(d.size_bytes), d.pages > 0 && ` · ${d.pages} ${d.pages === 1 ? 'page' : 'pages'}`))),
    h('div', { class: 'drow', 'data-key': 'via' }, h('span', { class: 'k' }, 'Came in'), h('span', { class: 'v ro' }, viaText(d.via))),
  ];
}

export function historyList() {
  const d = st.doc;
  if (!d.history.length) return h('section', { 'data-key': 'history' }, origins());
  // The next Undo down, or the folded row that holds it, or where the list starts.
  const undoAt = (i) => {
    const button = (st.sheet?.panel ?? st.root).querySelectorAll('.history .ev > button')[i];
    const fold = button?.closest('.ev-group .fold')?.previousElementSibling;
    if (fold?.ariaExpanded === 'false') return fold;
    return button || find('.history-h');
  };
  const undoable = d.history.filter((e) => e.can_undo && !e.undone);
  const row = (e) => h('div', { class: ['ev', e.undone && 'undone'], 'data-key': e.id },
    h('span', { class: ['mk', e.by_claude && 'claude'] }, icon(KIND_ICON[e.kind] || 'edit')),
    h('div', null, h('div', { class: 'what' }, e.what),
      h('div', { class: 'who' }, `${e.by_claude ? 'Claude for ' : ''}${e.who} · ${when(e.at)}`)),
    e.can_undo && !e.undone && can('edit')
      ? h('button', { type: 'button', class: 'btn ghost small', onclick: () => keepPlace(() => undo(e), () => undoAt(undoable.indexOf(e))) }, icon('undo', 's'), 'Undo')
      : h('span'));
  st.unfolded ??= new Set();
  const group = (entries) => {
    const oldest = entries.at(-1);
    const open = st.unfolded.has(oldest.id);
    // Changed in place, so that the row opens with its motion; a later draw reads it from st.
    const toggle = (ev) => {
      const was = ev.currentTarget.ariaExpanded === 'true';
      if (was) st.unfolded.delete(oldest.id);
      else st.unfolded.add(oldest.id);
      ev.currentTarget.ariaExpanded = String(!was);
    };
    return h('div', { class: 'ev-group', 'data-key': 'g' + oldest.id },
      h('button', { type: 'button', class: 'ev ev-fold', 'aria-expanded': String(open), onclick: toggle },
        h('span', { class: 'mk' }, icon(KIND_ICON[oldest.kind] || 'edit')),
        h('span', null, h('span', { class: 'what' }, 'Filed by Archive'),
          h('span', { class: 'who' }, `${fmtDate(new Date(entries[0].at).toLocaleDateString('en-CA'))} · ${entries.length} details`)),
        icon('chevron-down', 's')),
      h('div', { class: 'fold' }, h('div', null, entries.map(row))));
  };
  const toggle = (ev) => {
    st.historyOpen = ev.currentTarget.ariaExpanded !== 'true';
    ev.currentTarget.ariaExpanded = String(st.historyOpen);
  };
  return h('section', { class: 'past', 'data-key': 'history' },
    h('h2', { class: 'section-h' }, h('button', { type: 'button', class: 'history-h', 'aria-expanded': String(Boolean(st.historyOpen)), onclick: toggle },
      'History', icon('chevron-down', 's'))),
    h('div', { class: 'fold' }, h('div', null,
      h('div', { class: 'history' }, together(d.history).map((g) => (g.length > 1 ? group(g) : row(g[0])))),
      origins())));
}

// The way back to the list and along it, kept apart from whatever moves inside the document.
export function along(status) {
  const here = place();
  return h('div', { class: 'along', 'data-key': 'along' },
    h('a', { class: 'back', href: '#/library' }, icon('chevron-left', 's'), 'Library'),
    status,
    here && neighbours(here));
}

function neighbours({ list, at }) {
  // A list fetched to its end is as long as it is; before that, the count the server gave.
  const total = list.cursor ? Math.max(list.total || 0, list.ids.length) : list.ids.length;
  // Not `disabled` at an end of the list: that would take the focus from the button just pressed.
  const step = (label, key, glyph, by, end) => h('button', {
    type: 'button', class: 'icon-btn', 'aria-label': label, title: `${label} (${key})`, 'aria-disabled': String(end), onclick: () => walk(by, label),
  }, icon(glyph, 's'));
  return h('div', { class: 'along-n', role: 'group', 'aria-label': 'Documents' },
    step('Previous document', 'P', 'chevron-left', -1, at <= 0),
    h('span', null, `${at + 1} of ${total}`),
    step('Next document', 'N', 'chevron-right', 1, at >= list.ids.length - 1 && !list.cursor));
}

// What the rarer actions are, for the menu that holds them.
function rarer() {
  const d = st.doc;
  if (d.in_trash) {
    return [can('restore') && { label: 'Restore', icon: 'restore', fn: restore },
      can('delete_forever') && { label: 'Delete for good…', icon: 'trash', danger: true, fn: deleteForever }].filter(Boolean);
  }
  // Where no page came of it, there is nothing to read again, whatever its status now says.
  if (!can('rerun') || (!beingRead(d) && pageless(d))) return [];
  return [{ label: 'File again with AI', hint: 'If the title, date or sender is wrong', icon: 'sparkle', fn: askingFirst('File again with AI?', 'File again', () => rerun('classify', 'Filing again')) },
    { label: 'Read the text again', hint: 'If words are missing or wrong', icon: 'paragraph', fn: askingFirst('Read the text again?', 'Read again', () => rerun('text', 'Reading the text again')) }];
}

// What is picked or typed in answer to a question, and not saved, may not outlast another filing.
const askingFirst = (title, label, run) => () => (halfAnswered()
  ? confirmDialog(st.ctx, { title, label, danger: false, keep: 'Keep editing', desc: 'What you picked or typed in answer is not saved, and this may drop it.' }, run)
  : run());

export function actions() {
  const d = st.doc;
  const bin = !d.in_trash && can('trash');
  const more = rarer().length > 0;
  if (!can('download') && !bin && !more) return null;
  return h('div', { class: 'acts-row', 'data-key': 'actions' },
    can('download') && h('a', { class: 'btn get', href: url('/download'), download: '' }, icon('download', 's'), 'Download'),
    more && h('button', { type: 'button', class: 'icon-btn', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', title: 'More actions', onclick: (e) => st.ctx.menu(e.currentTarget, rarer()) }, icon('more')),
    bin && h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Move to Trash', title: 'Move to Trash', onclick: single(moveToTrash) }, icon('trash', 's')));
}

// The main values in one line, which opens all the details. Questions stand under it; a save that failed would be out
// of sight in the sheet, so it is said here.
export function summary(open) {
  const values = [...['date', 'sender', 'type'].map(shown), st.doc.people.map((p) => p.name).join(', ')].filter(Boolean);
  // A title that could not be saved says so under the title itself.
  const failed = Object.entries(st.drafts).some(([key, draft]) => key !== 'title' && draft.failed);
  return h('button', { type: 'button', class: 'summary', 'data-key': 'summary', 'aria-haspopup': 'dialog', onclick: open },
    h('span', { class: 'cut' }, values.join(' · ') || 'No details yet'),
    failed && h('span', { class: 'flag' }, 'Not saved'),
    icon('chevron-right', 's'), h('span', { class: 'vh' }, 'All details'));
}
