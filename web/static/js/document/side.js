// Title, details, people, tags, note and history.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, fmtSize, when, viaText, thisCentury, sameName } from '../common.js';
import { draw } from '../document.js';
import { place, walk } from './bar.js';
import { lookUp, offers } from './names.js';
import { beingRead, pageless } from './reader.js';
import { halfAnswered } from './callout.js';
import { confirmDialog } from '../settings/ui.js';
import { st, url, can, patch, save, value, discard, pill, canEdit, textOf, setOf, SET_KEY } from './state.js';
import { undo, rerun, moveToTrash, deleteForever } from './actions.js';
import { libraryAddress } from '../library/context.js';
import { kept } from '../trash/state.js';
import { DOUBT } from '../review/pile.js';
import { attributes, byKey, dateText, accountText, valueText } from '../attributes.js';

// On a narrow window the details, and on a phone the question, are in sheets outside the page: they are looked in first.
const find = (selector) => st.sheet?.panel.querySelector(selector) ?? st.asking?.panel.querySelector(selector) ?? st.root.querySelector(selector);

// A save that is known to have failed, which going back to the saved value takes back.
const failed = (key) => st.drafts[key]?.failed && !st.drafts[key].doubt;

// A second click of a double click lands on whatever has moved up under the pointer since the first.
const single = (fn) => (e) => { if (e.detail < 2) fn(e); };

// Every document has these two. The rest are the household's attributes, under the names it gave them.
const FIXED = { date: 'Date', collection: 'Collection' };
// Those that have a place of their own on the page, and the name each comes with.
const OWN_PLACE = { sender: 'Sender', type: 'Type', person: 'People', tag: 'Tags', note: 'Note' };
// What the menu says of an attribute that comes ready-made, where its own line is too long for one.
const HINT = { account: 'Your number or ID with a provider', about: 'What it concerns, such as the car',expires: 'When it runs out',number: 'The document’s own number' };

const attr = (key) => byKey(st.ctx, key);
const labelOf = (key) => FIXED[key] || attr(key)?.name;
// The household's added attributes, in its order.
const added = () => attributes(st.ctx).filter((a) => !(a.key in OWN_PLACE));

// What a sentence about unsaved changes calls a value: the attribute's name, in lower case while it has the one it
// came with.
export function wordOf(ctx, key) {
  const name = byKey(ctx, key)?.name;
  if (!name) return key;
  return name === OWN_PLACE[key] ? name.toLowerCase() : name;
}

const KIND_ICON = { created: 'mail', reread: 'paragraph', reclassify: 'sparkle', edit: 'edit' };

// What was pressed may go with what it did, leaving the keyboard on nothing: next is what it is given then.
export function keepPlace(act, next) {
  const mine = st;
  const from = document.activeElement;
  return Promise.resolve(act()).then(() => {
    // A sheet takes the keyboard itself when what held it goes.
    const nowhere = [document.body, st?.sheet?.panel, st?.asking?.panel].includes(document.activeElement);
    if (st !== mine || from.isConnected || !nowhere) return;
    (next() || st.sheet?.panel || st.asking?.panel || document.getElementById('page')).focus({ preventScroll: true });
  });
}

// Under what could not be saved, which is kept until it is retried or discarded.
export function unsaved(key, what = 'Not saved') {
  const d = st.drafts[key];
  if (!d?.failed) return null;
  const retry = () => {
    const { value: typed, send, held, done } = st.drafts[key];
    const saved = save(key, typed, send, held, done);
    draw();
    return saved;
  };
  const kind = SET_KEY.exec(key)?.[2];
  // A person's or tag's key holds the name, which may have a quote in it.
  const at = CSS.escape(key);
  const box = () => find(`[data-key="${at}"] .edit, .doc-head [data-field="${at}"], [data-key="note"] [data-field="${at}"]`)
    || (kind ? addButton(kind) : find(`[data-field="${at}"]`));
  const said = d.send && !d.near ? what : `${what}: ${d.failed}`;
  const choice = (label, take) => h('button', { type: 'button', class: 'btn ghost small', onmousedown: (e) => e.preventDefault(), onclick: () => keepPlace(take, box) }, label);
  return h('p', { class: 'unsaved', role: 'alert', 'data-key': key + '-unsaved' },
    h('span', null, !d.doubt ? said : kind ? `“${d.value}”: ${DOUBT}` : DOUBT),
    d.near ? [choice(d.near.name, () => d.take(d.near)), choice(`Add “${d.value}”`, () => d.take())]
      : d.send && h('button', { type: 'button', class: 'btn ghost small', onclick: () => keepPlace(retry, box) }, 'Retry'),
    // A click takes the focus first, and a box sends what it holds when it is left.
    h('button', { type: 'button', class: 'btn ghost small', onmousedown: (e) => e.preventDefault(), onclick: () => keepPlace(() => discard(key), box) }, 'Discard'));
}

// Title and note: saved on leaving the field, put back by Escape.
// In every editor, a value the person picks or enters is sent also where the detail has it already, which is how they
// say a guess is right. A box only left sends what changed.
function textField(key, el) {
  const saved = () => st.doc[key] || '';
  // The default, not only the value, so that what has been typed since can be told apart.
  el.defaultValue = value(key, saved());
  let typed = false;
  let sent; // what this box last saved
  el.addEventListener('input', () => { typed = true; });
  const keep = (e) => {
    const entered = e?.detail === 'entered';
    typed = false;
    if (el.dataset.done) return;
    const v = key === 'title' ? el.value.trim() : el.value;
    if (key === 'title' && !v) {
      st.ctx.toast('A document needs a title', { kind: 'bad' });
      el.value = saved();
      discard(key);
    } else if (failed(key) && v === saved() && !entered) discard(key);
    else if (entered || v !== value(key, saved())) {
      sent = v;
      patch({ [key]: v }, key, v);
    }
  };
  el.addEventListener('change', keep);
  // The browser tells of no change where its own undo took the box back past a save to what it held when entered.
  // Only past this box's own save, or it would write over what somebody else has changed meanwhile.
  el.addEventListener('blur', () => { if (typed && sent?.trim() === value(key, saved()).trim()) keep(); });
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
// It stands beside the way back, where it covers nothing and moves nothing.
export const savepill = () => h('span', { id: 'savepill', role: 'status', 'aria-hidden': st.sheet && 'true' }, pill());

export function head() {
  const d = st.doc;
  let title;
  if (canEdit()) {
    title = grow(textField('title', h('textarea', { class: 'doc-title', rows: '1', maxlength: '300', 'data-field': 'title', 'aria-label': 'Title' })));
    // Saved without leaving the box, which would drop the keyboard onto nothing.
    title.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter') return;
      e.preventDefault();
      if (e.repeat) return;
      title.value = title.value.trim();
      title.dispatchEvent(new CustomEvent('change', { detail: 'entered' }));
    });
  } else {
    title = h('h1', { class: 'doc-title readonly', title: d.title || d.file }, d.title || d.file);
  }
  return h('div', { class: 'doc-head', 'data-key': 'head' }, canEdit() && h('h1', { class: 'vh' }, d.title || d.file), title, unsaved('title'));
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

// The way to the Library on the documents that share a value.
function seeAll(key, id, what) {
  const n = st.doc.see_all?.[key];
  return n > 0 && id && h('a', { class: 'see-all', href: `#/library?${key}=${id}`, 'aria-label': `See all ${n} from ${what}` }, `See all ${n}`);
}

// The button that opens a row's editor. text is what it shows, "" for nothing yet.
const editButton = (key, label, text) => h('button', { type: 'button', class: 'edit', 'aria-label': text ? `${label}: ${text}. Change` : `${label}: not set. Add`, onclick: single(() => { st.editing = key; draw(); focusEditor(key); }) },
  text || h('span', { class: 'none' }, `Add ${label.toLowerCase()}`));

const readOnly = (text) => h('span', { class: !canEdit() && 'ro' }, text || h('span', { class: 'none' }, 'Not set'));

function drow(f) {
  const label = labelOf(f);
  if (!label) return null;
  const editable = canEdit() && (f !== 'collection' || collections().length > 1);
  const v = shown(f);
  // A box holding something that is no date stays open: nothing else can show what was typed.
  const open = st.editing === f || (f === 'date' && st.drafts.date?.inRow);
  let slot;
  if (editable && open) slot = editor(f);
  else if (editable) slot = editButton(f, label, v);
  else slot = readOnly(v);
  const all = !(f in FIXED) && !open && !st.drafts[f] && seeAll(f, st.doc[f]?.id, v);
  return h('div', { class: 'drow', 'data-key': f }, h('span', { class: 'k' }, label), h('span', { class: 'v', 'data-key': 'v' }, slot, all));
}

const row = (f) => find(`.drow[data-key="${f}"]`);
const addAttributeButton = () => find('.add-own button');
// Where the keyboard goes once a row's editor is closed: the row, or what adds it again where it has gone.
const rowButton = (f) => row(f)?.querySelector('.edit') || addAttributeButton();

// The server may write a value another way than typed, which draws the row's button anew under the keyboard.
const saveRow = (f, send) => keepPlace(send, () => rowButton(f));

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
  rowButton(f)?.focus();
}

// A box left without a value takes its row with it, and the keyboard stays wherever the person has put it.
function catchFocus(f) {
  if (!find(`[data-key="${setOf(f).list}"]`) && [document.body, st.sheet?.panel].includes(document.activeElement)) addAttributeButton()?.focus({ preventScroll: true });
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

function setDate(v, entered) {
  const saved = st.doc.date || '';
  if (failed('date') && v === saved) delete st.drafts.date;
  if (v === value('date', saved) && !(entered && v)) return Promise.resolve(false);
  // The draft or the save holds it now: the box that asks for one must not bring it back after an undo.
  delete st.needsDate;
  // The server leaves a stored date be, whatever it is.
  const problem = v !== saved && dateProblem(v);
  if (problem) {
    st.drafts.date = { value: v, failed: problem };
    return Promise.resolve(false);
  }
  return patch({ date: v }, 'date', v);
}

// Saves what a date box holds, or says why it cannot. inRow is for the box in the Date row itself.
export function takeDate(input, inRow, entered) {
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
  return setDate(v, entered);
}

// The date box of an added attribute's row, which takes any day, past or to come, from 1900 to 2199.
function takeAttributeDate(input, key, seen, entered) {
  const saved = textOf(st.doc, key);
  if (input.validity.badInput) {
    input.dataset.held = 'true';
    st.drafts[key] = { value: saved, failed: 'not a real date', inRow: true };
    return;
  }
  delete input.dataset.held;
  input.dataset.done = 'true';
  const v = thisCentury(input.value);
  input.value = v;
  if (failed(key) && v === saved) delete st.drafts[key];
  if (v === value(key, saved) && !(entered && v)) return;
  const year = Number(v.split('-')[0]);
  if (v && v !== saved && (year < 1900 || year > 2199)) st.drafts[key] = { value: v, failed: 'use a date from 1900 to 2199' };
  else patch({ attributes: { [key]: v ? { date: v } : { clear: true } } }, key, v, seen);
}

// The box for the document's date, or for an added attribute's.
function dateEditor(f) {
  const mine = st;
  const own = f !== 'date';
  const saved = own ? textOf(st.doc, f) : st.doc.date || '';
  const seen = own && st.drafts[f] && !st.drafts[f].failed ? null : saved;
  const input = h('input', { class: 'field compact', type: 'date', value: value(f, saved), 'data-field': f, 'aria-label': labelOf(f) });
  const take = (entered) => (own ? takeAttributeDate(input, f, seen, entered) : takeDate(input, true, entered));
  // A date being typed passes through years such as 0002, so only one picked from the calendar saves at once.
  let typed = false;
  const commit = (entered) => {
    if (st !== mine || input.dataset.done) return;
    take(entered);
    close(f);
    catchFocus(f);
  };
  input.commit = commit;
  input.addEventListener('change', () => {
    if (typed || Number(input.value.split('-')[0]) < 1000) return;
    st.editing = null;
    take();
    if (own || st.drafts.date?.failed) draw();
  });
  input.addEventListener('blur', () => setTimeout(() => commit(), 200));
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(true); rowButton(f)?.focus(); }
    else if (e.key === 'Escape') {
      input.dataset.done = 'true';
      delete input.dataset.held;
      if (st.drafts[f]?.failed) delete st.drafts[f];
      backTo(f);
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
    const said = () => (moved ? `Moved to ${to.name}. Who can see it changed.` : `Filed in ${to.name}`);
    keepPlace(() => patch({ collection: to.id }, 'collection', sel.value, undefined, said),
      () => row('collection')?.querySelector('.edit'));
  });
  sel.addEventListener('blur', () => setTimeout(() => { if (st === mine) close('collection'); }, 200));
  sel.addEventListener('keydown', (e) => { if (e.key === 'Escape') backTo('collection'); });
  return sel;
}

function editor(f) {
  if (f === 'date') return dateEditor(f);
  if (f === 'collection') return collectionEditor();
  return namePicker(f, value(f, st.doc[f]?.name || ''), labelOf(f), {
    pick: (name, ref, first, entered) => {
      const saved = st.doc[f]?.name || '';
      const again = entered && name;
      if (st.editing === f) st.editing = null;
      if (failed(f) && name === saved && !again) discard(f);
      else if (name === value(f, saved) && !again) draw();
      else saveRow(f, () => patch({ [f]: ownRef(ref, name, st.doc[f]) }, f, name, undefined, undefined, first));
    },
    cancel: () => {
      if (st.drafts[f]?.failed) delete st.drafts[f];
      backTo(f);
    },
    entered: () => { draw(); rowButton(f)?.focus(); },
  });
}

// The editor of an added attribute's row. A box emptied takes the value off.
function attributeEditor(a) {
  const { key, kind } = a;
  if (kind === 'date') return dateEditor(key);
  const saved = textOf(st.doc, key);
  // What the box opened on, which is what the person saw.
  const seen = st.drafts[key] && !st.drafts[key].failed ? null : saved;
  const current = value(key, saved);
  const take = (typed, change, first, entered) => {
    const again = entered && typed;
    if (st.editing === key) st.editing = null;
    if (failed(key) && typed === saved && !again) discard(key);
    else if (typed === value(key, saved) && !again) draw();
    else {
      saveRow(key, () => patch({ attributes: { [key]: typed ? change : { clear: true } } }, key, typed, seen, undefined, first));
      draw();
    }
    catchFocus(key);
  };
  const hooks = {
    cancel: () => {
      if (st.drafts[key]?.failed) delete st.drafts[key];
      backTo(key);
    },
    entered: () => { draw(); rowButton(key)?.focus(); },
  };
  if (kind === 'one') {
    const own = () => st.doc.attributes?.find((v) => v.key === key)?.refs?.[0];
    return namePicker(key, current, a.name, { ...hooks, pick: (name, ref, first, entered) => take(name, { ref: ownRef(ref, name, own()) }, first, entered) });
  }
  if (kind === 'id') {
    // The sender's accounts, or every one while the document names no sender.
    const mine = st;
    const of = () => mine.doc.sender?.name || '';
    return namePicker(key, current, a.name, { ...hooks, ids: true, of, pick: (name, ref, first, entered) => take(name, { id: name }, first, entered) });
  }
  const amount = kind === 'amount';
  const input = h('input', { class: 'field compact', value: current, maxlength: amount ? '40' : '2000', inputmode: amount && 'decimal', autocomplete: 'off', 'data-field': key, 'aria-label': a.name });
  return box(input, { ...hooks, take: (typed, entered) => take(typed, amount ? { amount: { figure: typed, currency: '' } } : { text: typed }, undefined, entered) });
}

// The name a detail has is sent as the value it holds, or it could come to mean another stored name spelled alike.
const ownRef = (ref, name, held) => (!ref.id && held?.id && name === held.name ? { id: held.id } : ref);

// What every box of a row does: take gets what it holds and whether Enter was pressed, on Enter and on being left, and
// Escape puts it back.
function box(input, { take, cancel, entered }) {
  const mine = st;
  input.addEventListener('input', () => { delete input.dataset.done; });
  const commit = (entered) => {
    if (st !== mine || input.dataset.done) return;
    input.dataset.done = 'true';
    take(input.value.trim(), entered);
  };
  input.commit = commit;
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(true); entered(); }
    if (e.key === 'Escape') { input.dataset.done = 'true'; cancel(); }
  });
  input.addEventListener('change', () => commit());
  input.addEventListener('blur', () => setTimeout(() => commit(), 200));
  return input;
}

// A text field that offers existing values of one kind as you type, and the adding of another. pick gets the name and
// {id}, {name}, or {} to clear, and what is to go before the save. ids is for a kind known by its IDs; of, the sender
// whose values alone are asked for; keyFor, the key of the draft that holds a name, where it is not the kind.
function namePicker(kind, current, label, { pick, cancel, entered, ids, of, hint = 'Name', keyFor = () => kind }) {
  const mine = st;
  const input = h('input', { class: 'field compact', type: 'text', value: current, maxlength: '200', autocomplete: 'off', placeholder: hint, 'data-field': kind, 'aria-label': label });
  const look = (typed) => lookUp(mine.ctx.api, kind, typed, { ids, of });
  // Told which it is, the name is taken as said, and nothing is left unsaved of what was typed for it.
  const choose = (name, ref, typed) => {
    const key = keyFor(typed);
    if (st.drafts[key]?.near) delete st.drafts[key];
    pick(name, ref, undefined, true);
  };
  const { list, enter, lit, known } = offers(input, 'values-' + kind, {
    look,
    take: (name, ref) => {
      if (st !== mine || input.dataset.done) return;
      input.dataset.done = 'true';
      choose(name, ref, input.value.trim());
      entered();
    },
  });
  // A box left takes what it holds, unless that is only part of a name there is: which is meant is then asked.
  const settled = (name) => async () => {
    const { found, sure } = await look(name);
    if (sure) return;
    const [near] = found;
    const draft = mine.drafts[keyFor(name)];
    if (draft?.value === name) Object.assign(draft, { near, take: (v) => (v ? choose(v.name, v.id ? { id: v.id } : { name: v.name }, name) : choose(name, { name }, name)) });
    throw new Error(`“${name}” is part of “${near.name}”. Which is it?`);
  };
  input.addEventListener('keydown', (e) => {
    const typed = input.value.trim();
    if (e.key !== 'Enter' || (!lit() && (!typed || (typed === current && !st.drafts[keyFor(typed)]?.near)))) return;
    e.preventDefault();
    e.stopImmediatePropagation();
    // A key held down is one press.
    if (!e.repeat) enter();
  });
  box(input, { cancel, entered, take: (name, said) => {
    const ref = name ? known(name) : {};
    pick(name, ref || { name }, ref || name === current ? undefined : settled(name), said);
  } });
  return h('span', { class: 'picker' }, input, list);
}

// The ID alone, ready to paste into the provider's own page.
function copyButton(id) {
  let back;
  const show = (btn, done) => {
    btn.classList.toggle('copied', done);
    btn.replaceChildren(icon(done ? 'check' : 'copy', 's'));
    // Found beside the button as it stands: a redraw may have kept one and not the other.
    btn.nextSibling.textContent = done ? 'Copied' : '';
  };
  const copy = async (e) => {
    const btn = e.currentTarget;
    try {
      await navigator.clipboard.writeText(id);
    } catch {
      st.ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
      return;
    }
    clearTimeout(back);
    show(btn, true);
    back = setTimeout(show, 1800, btn, false);
  };
  return [h('button', { type: 'button', class: 'icon-btn small copy-id', 'aria-label': `Copy ${id}`, title: 'Copy the ID', onclick: copy }, icon('copy', 's')),
    h('span', { class: 'vh', role: 'status' })];
}

// Whether an added attribute has a row: it holds something, or something is being put in it.
function has(a) {
  const { key, kind } = a;
  if (kind === 'several') return Boolean(st.adding[key] || setOf(key).values(st.doc).length || Object.keys(st.drafts).some((k) => SET_KEY.exec(k)?.[2] === key));
  const draft = st.drafts[key];
  // One being taken off has no row, unless that failed.
  return st.editing === key || (draft ? Boolean(draft.failed) || draft.value !== '' : textOf(st.doc, key) !== '');
}

// What an added attribute's row reads: what was typed, until the server has it.
function attributeText({ key, kind }) {
  const draft = st.drafts[key];
  if (draft) return kind === 'date' ? dateText(draft.value) : draft.value;
  return valueText(st.doc.attributes?.find((v) => v.key === key));
}

function attributeRow(a) {
  const { key, kind, name } = a;
  if (kind === 'several') return valueSet(key);
  const editable = canEdit();
  const open = editable && (st.editing === key || st.drafts[key]?.inRow);
  const text = attributeText(a);
  // What is saved, which what is still on its way has no count or ID to go with.
  const held = !st.drafts[key] && st.doc.attributes?.find((v) => v.key === key);
  const account = !open && held?.account;
  let slot;
  if (open) slot = attributeEditor(a);
  else if (editable) slot = editButton(key, name, text);
  else slot = readOnly(text);
  const id = held?.account?.value_id ?? held?.refs?.[0]?.id;
  return [h('div', { class: ['drow', kind === 'id' && 'id-row', account && 'has-under'], 'data-key': key }, h('span', { class: 'k' }, name),
    h('span', { class: 'v', 'data-key': 'v' }, slot, account && copyButton(account.id), !open && seeAll(key, id, account ? accountText(account) : text))),
  unsaved(key)];
}

// Whether the attribute is used in the document's collection.
const applies = (a) => a.everywhere || a.collections.includes(st.doc.collection?.id);

// Chosen from the menu, its row comes with the editor open.
function start({ key, kind }) {
  if (kind === 'several') {
    st.adding[key] = true;
    draw();
    find(`[data-key="${key}"] .tag-add input`)?.focus();
  } else {
    st.editing = key;
    draw();
    focusEditor(key);
  }
}

export function addAttribute() {
  const left = () => added().filter((a) => applies(a) && !has(a));
  if (!canEdit() || !left().length) return null;
  // Worked out as it opens: the button outlives the draw that made it.
  const offer = (e) => st.ctx.menu(e.currentTarget, left().map((a) => ({ label: a.name, hint: HINT[a.builtin] ?? a.line, fn: () => start(a) })));
  return h('div', { class: 'drow add-own', 'data-key': 'add-own' }, h('span', { class: 'k' }), h('span', { class: 'v' },
    h('button', { type: 'button', class: 'chip outline', 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: offer }, icon('plus', 's'), 'Add attribute')));
}

export function details(inSheet) {
  const d = st.doc;
  // Where the date is asked for above, what is wrong with it is said there; the sheet hides that, so says it again.
  const asked = d.status === 'needs' && d.fix === 'date' && canEdit() && !d.in_trash;
  return h('section', { 'aria-label': 'Details', 'data-key': 'details' }, h('div', null,
    drow('date'), (inSheet || !asked) && unsaved('date'), drow('sender'), unsaved('sender'), drow('type'), unsaved('type'), attr('person') && valueSet('person'),
    drow('collection'), unsaved('collection'),
    d.waiting && h('p', { class: 'awaiting', 'data-key': 'awaiting' }, 'Only people who see every collection can see this until it is filed.'),
    added().filter(has).map(attributeRow)));
}

// What a set of values says of itself. People and tags have words of their own while they keep their names.
const SET_WORDS = {
  person: { add: 'Add person', one: 'person', none: 'No people' },
  tag: { add: 'Add tag', one: 'tag', none: 'No tags' },
};
function setWords(kind) {
  const { name } = attr(kind);
  const own = name === OWN_PLACE[kind] && SET_WORDS[kind];
  return {
    title: name,
    add: own ? own.add : `Add to ${name}`,
    adding: own ? `Find or add a ${own.one}` : `Find or add in ${name}`,
    remove: (value) => (own ? `Remove ${own.one} ${value}` : `Remove ${value} from ${name}`),
    none: own ? own.none : 'None',
  };
}

const addButton = (kind) => find(`[data-key="${setOf(kind).list}"] .tags-edit .chip.outline`);

function setPicker(kind) {
  const set = setOf(kind);
  const stop = () => {
    st.adding[kind] = false;
    draw();
  };
  // Where the whole row went with the box, what brings it back takes the keyboard.
  const back = () => (addButton(kind) || addAttributeButton())?.focus();
  const keyFor = (name) => `${kind}:${name.toLowerCase()}`;
  const words = setWords(kind).adding;
  const picker = namePicker(kind, '', words, {
    hint: words,
    pick: (name, ref, first) => {
      const dup = set.values(st.doc).some((t) => (ref.id ? t.id === ref.id : sameName(t.name, name)));
      if (!name || dup) { stop(); catchFocus(kind); return; }
      st.adding[kind] = false;
      keepPlace(() => patch(set.add(ref), keyFor(name), name, undefined, undefined, first), () => addButton(kind));
    },
    cancel: () => { stop(); back(); },
    entered: () => { draw(); back(); },
    keyFor,
  });
  return h('span', { class: 'tag-add', 'data-key': 'add' }, picker);
}

// People, tags, or an added attribute's several names: each with a button that removes it, and one that adds another.
function valueSet(kind) {
  const set = setOf(kind);
  const { list } = set;
  const words = setWords(kind);
  const values = set.values(st.doc);
  const edit = canEdit();
  const remove = (t, i) => keepPlace(() => patch(set.remove(t.id), `un${kind}:${t.id}`, t.name),
    () => (st.sheet?.panel ?? st.root).querySelectorAll(`[data-key="${list}"] .tags-edit .x`)[i] || addButton(kind) || addAttributeButton());
  // A name opens the Library on it.
  const chips = values.map((t, i) => h('span', { class: ['chip', edit && 'has-x'], title: t.name, 'data-key': t.id }, h('a', { class: 't', href: `#/library?${kind}=${t.id}` }, t.name),
    edit && h('button', { type: 'button', class: 'x', 'aria-label': words.remove(t.name), onclick: () => remove(t, i) }, icon('close', 's'))));
  let add = null;
  if (edit && st.adding[kind]) add = setPicker(kind);
  else if (edit) {
    add = h('button', { type: 'button', class: 'chip outline', onclick: single(() => { st.adding[kind] = true; draw(); find(`[data-key="${list}"] .tag-add input`).focus(); }) }, icon('plus', 's'), words.add);
  }
  // Each value on its way has a draft of its own, so that one never takes another's place.
  const failed = Object.entries(st.drafts).filter(([k]) => SET_KEY.exec(k)?.[2] === kind)
    .map(([k, draft]) => unsaved(k, `“${draft.value}” not ${k.startsWith('un') ? 'removed' : 'saved'}`));
  return h('section', { class: !(kind in OWN_PLACE) && 'own-set', 'data-key': list }, h('h2', { class: 'section-h' }, words.title),
    h('div', { class: 'tags-edit' }, chips, add, !edit && !values.length && h('span', { class: 't3' }, words.none)), failed);
}

export const tags = () => (attr('tag') ? valueSet('tag') : null);

export function note() {
  const d = st.doc;
  const name = attr('note')?.name;
  if (!name) return null;
  const section = (...body) => h('section', { 'data-key': 'note' }, h('h2', { class: 'section-h' }, name), body);
  if (!canEdit()) return section(h('p', { class: 't2' }, d.note || `No ${name.toLowerCase()}`));
  const area = grow(textField('note', h('textarea', { class: 'field', rows: '1', placeholder: 'Add a note for the household', 'data-field': 'note', 'aria-label': name })));
  // Two notes joined by an answer can be over the limit, where any maxlength cuts what is typed without a word. The
  // server refuses a longer one and says by how much.
  const limit = () => {
    if (Math.max(area.defaultValue.length, area.value.length) > 2000) area.removeAttribute('maxlength');
    else area.maxLength = 2000;
  };
  limit();
  // Again at every draw: a box being typed in is kept, and may have been given a longer note.
  const { fit } = area;
  area.fit = () => { limit(); fit(); };
  const why = st.drafts.note?.failed;
  return section(area, unsaved('note', why?.startsWith('The note is ') ? `Not saved. ${why}` : 'Not saved'));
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
  // What Archive was unsure of is said above the row it was filed in, not folded into it.
  return groups.flatMap((group) => {
    const rest = group.filter((e) => e.field !== 'unsure');
    return [...group.filter((e) => e.field === 'unsure').map((e) => [e]), ...(rest.length ? [rest] : [])];
  });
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

// The large paper is the entry beneath, so a plain press steps back to it: a new entry would leave Back coming here.
function backToLarge(e) {
  if (st.doc.in_trash || !history.state?.large || history.state.overlay || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  history.back();
}

// The way back to the list and along it, kept apart from whatever moves inside the document.
export function along(status) {
  const here = place();
  return h('div', { class: 'along', 'data-key': 'along' },
    // In the Trash, the way back is to this paper there, where it was opened from it.
    toTrash() ? h('a', { class: 'back', href: kept.at === `#/trash?paper=${st.doc.id}` ? kept.at : '#/trash' }, icon('chevron-left', 's'), 'Trash') :
    h('a', { class: 'back', href: (!st.doc.in_trash && history.state?.large) || libraryAddress(), onclick: backToLarge }, icon('chevron-left', 's'), 'Library'),
    status,
    here && neighbours(here));
}

// The Trash is open to those who may put back or delete for good.
const toTrash = () => st.doc?.in_trash && st.ctx.can('view') && (st.ctx.can('restore') || st.ctx.can('empty_trash'));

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
    return can('delete_forever') ? [{ label: 'Delete for good…', icon: 'trash', danger: true, fn: deleteForever }] : [];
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
