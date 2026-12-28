// Documents moved to the Trash: find and restore them, delete one for good, or empty the lot (both deletes need a passkey).
import { h, clear } from './dom.js';
import { label as attributeName } from './attributes.js';
import { icon } from './icons.js';
import { addStylesheet, fmtDate, fold, showFirstPage, thumb } from './common.js';
import { confirmStepUp } from './stepup.js';
import { navigate } from './router.js';

let st = null;
// The filter and the ticks, kept so that a look at a document loses neither.
let kept = { query: '', picked: new Set() };
addEventListener('archive:signout', () => { kept = { query: '', picked: new Set() }; });
// Restores on their way. They outlive the screen, so that coming back cannot delete what is being restored.
const busy = new Set();
export const RESTORING = 'Restoring…, one moment';
export const restoring = (id) => busy.has(id);
// A delete on its way, which outlives its dialog and the screen.
let deleting = false;
export const DELETING = 'Deleting…, one moment';
export const deletePending = () => deleting;
// One not answered in this time is given up on, so that it cannot hold up every other.
const DELETE_TIMEOUT = 60_000;
const UNSURE = 'No answer came back, so it may or may not have been deleted.';
const ALREADY = 'Already deleted: the first try went through.';
// A hidden document answers as a deleted one does, and these words are true of both.
const NOT_HERE = 'This document is no longer here';
// What a gateway answers when it lost Archive's own answer, or gave up waiting for it.
const GATEWAY = [502, 503, 504];
// Whether a delete was refused for want of a document. One restored meanwhile is "not found" too, and is still here.
export const isGone = async (api, id, e) => e.status === 404 && api.get(`/api/documents/${id}`).then(() => false, (now) => now.status === 404);
export const deletedWords = (gone, lost) => (!gone ? 'Deleted for good' : lost ? ALREADY : NOT_HERE);

// Sends one delete, once. send(opts) hands opts to its request.
export async function sendDelete(token, send) {
  deleting = true;
  try {
    return await send({ headers: { 'X-Archive-Stepup': token }, timeout: DELETE_TIMEOUT });
  } catch (e) {
    // The answer was lost on the way, and the server may have done it all the same.
    if (!e.status || GATEWAY.includes(e.status)) throw Object.assign(new Error(UNSURE), { lost: true });
    throw e;
  } finally {
    deleting = false;
  }
}

export async function render(root, params, ctx) {
  addStylesheet('/css/trash.css');
  st = { root, ctx, rows: [], total: 0, seen: '', picked: kept.picked, els: new Map(), ui: null, asking: false };
  if (!ctx.can('view') || !(ctx.can('restore') || ctx.can('empty_trash'))) {
    const why = ctx.can('view') ? 'Ask an admin if a document needs removing.' : 'Your groups don’t let you view documents. Ask an admin if you need to.';
    root.append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('trash', 'xl'),
      h('h2', null, 'Trash isn’t available to you'), h('p', null, why))));
    return;
  }
  await load();
}

export function destroy() {
  st = null;
}

async function load() {
  const mine = st;
  try {
    const r = await mine.ctx.api.get('/api/trash');
    if (st !== mine) return;
    const total = r.total || r.documents.length;
    // Listing what is already on the screen redraws nothing, so that a row sliding up is left to finish.
    const same = st.ui && total === st.total && JSON.stringify(r.documents) === JSON.stringify(st.rows);
    st.seen = r.seen;
    if (same) return true;
    st.rows = r.documents;
    st.total = total;
    const ids = new Set(st.rows.map((d) => d.id));
    for (const id of st.picked) if (!ids.has(id)) st.picked.delete(id);
    draw();
    return true;
  } catch (e) {
    if (st !== mine) return;
    if (mine.ui) return fail(e);
    clear(mine.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('warning', 'xl'),
      h('h2', null, 'The Trash can’t be shown'), h('p', null, e.message),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')))));
  }
}

function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

const plural = (n) => `${n} ${n === 1 ? 'document' : 'documents'}`;

function working(button, on) {
  if (!button) return;
  button.querySelector('.spinner')?.remove();
  if (on) {
    button.setAttribute('aria-busy', 'true');
    button.setAttribute('aria-disabled', 'true');
    button.prepend(h('span', { class: 'spinner', 'aria-hidden': 'true' }));
  } else {
    button.removeAttribute('aria-busy');
    button.removeAttribute('aria-disabled');
  }
}

// Restores one at a time; a document already on its way is left to the request that has it.
async function restore(rows) {
  const mine = st;
  const todo = rows.filter((r) => !busy.has(r.id));
  if (!todo.length) return;
  const buttons = todo.map((r) => mine.els.get(r.id).querySelector('.restore'));
  todo.forEach((r) => busy.add(r.id));
  buttons.forEach((b) => working(b, true));
  update();
  const done = [];
  // Someone else restored these, or deleted them for good.
  const gone = [];
  let error;
  for (const r of todo) {
    try {
      await mine.ctx.api.post(`/api/documents/${r.id}/restore`);
      done.push(r);
    } catch (e) {
      if (e.status === 404) gone.push(r);
      else error = e;
    }
  }
  todo.forEach((r) => busy.delete(r.id));
  buttons.forEach((b) => working(b, false));
  if (done.length) mine.ctx.refreshMe();
  const left = !gone.length ? ''
    : `${gone.length === 1 ? `“${gone[0].title}” was` : `${gone.length} were`} no longer in the Trash`;
  if (error) {
    const failed = todo.length > 1 ? `Restored ${done.length} of ${todo.length}. ${error.message}` : `Couldn’t restore “${todo[0].title}”. ${error.message}`;
    mine.ctx.toast(left ? `${failed}. ${left}` : failed, { kind: 'bad' });
  } else if (left) {
    mine.ctx.toast(done.length ? `Restored ${plural(done.length)}. ${left}.` : `${left}.`, { kind: done.length ? 'ok' : '' });
  } else {
    const open = todo.length === 1 && mine.ctx.can('view') && { label: 'Open', fn: () => navigate(`#/doc/${todo[0].id}`) };
    mine.ctx.toast(todo.length > 1 ? `Restored ${plural(done.length)}` : `Restored “${todo[0].title}”`, { kind: 'ok', ...(open && { action: open }) });
  }
  if (!st) return;
  // The rows may have been drawn again meanwhile, marked as busy.
  todo.forEach((r) => working(st.els.get(r.id)?.querySelector('.restore'), false));
  // The Trash was opened again while this ran: its list may still hold what has now left.
  if (st !== mine) {
    update();
    if (done.length) await load();
    return;
  }
  update();
  if (done.length) await leave(done.map((r) => r.id));
  // Someone else got there first: show what is really in the Trash.
  if (st === mine && gone.length) await load();
}

async function deleteForever(row) {
  const mine = st;
  const ctx = mine.ctx;
  if (deleting) return ctx.toast(DELETING);
  if (mine.asking || busy.has(row.id)) return;
  mine.asking = true;
  let lost = false;
  let gone = false;
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + row.id,
    title: 'Delete 1 document for good?',
    what: `“${row.title}” and its history will be gone.`,
    run: async (token) => {
      if (busy.has(row.id)) throw new Error(RESTORING);
      try {
        await sendDelete(token, (opts) => ctx.api.del(`/api/documents/${row.id}`, undefined, opts));
      } catch (e) {
        gone = await isGone(ctx.api, row.id, e);
        if (gone) return;
        lost ||= e.lost;
        // The list may no longer be as it shows.
        if (st) load();
        throw e;
      }
    },
  });
  mine.asking = false;
  if (!done) return;
  ctx.toast(deletedWords(gone, lost), { kind: 'ok' });
  if (st === mine) await leave([row.id]);
  // Another visit to the Trash may still list it.
  else if (st) await load();
}

// The line under the heading: what will be deleted by itself and what is kept until the person says.
export function trashSummary(n, waiting) {
  const moved = n - waiting;
  const stay = waiting === 1 ? 'stays' : 'stay';
  if (!waiting) return `${plural(n)} ${n === 1 ? 'is' : 'are'} deleted for good 30 days after ${n === 1 ? 'it was' : 'they were'} moved here.`;
  if (!moved) return `${plural(n)} ${n === 1 ? 'was' : 'were'} moved by Claude and ${stay} until you decide.`;
  return `${plural(n)}. ${moved} ${moved === 1 ? 'is' : 'are'} deleted for good 30 days after moving here; ${waiting} moved by Claude ${stay} until you decide.`;
}

// shown is how many rows the list holds; past that the two kinds cannot be counted.
export function emptyWords(total, shown, waiting) {
  const all = total === 1 ? 'It and its history will be gone.' : `All ${total} and their history will be gone.`;
  if (total > shown) return all;
  const moved = [total > waiting && `${total - waiting} you or others moved here`, waiting > 0 && `${waiting} Claude moved here`].filter(Boolean);
  return `${moved.join(', and ')}. ${all}`;
}

const NOTHING_DELETED = 'The Trash changed since you were asked, so nothing was deleted.';
const NOTHING_MORE = 'The Trash has changed, so nothing more was deleted.';

// since says why the question is being asked a second time.
async function emptyTrash(since) {
  const mine = st;
  const ctx = mine.ctx;
  if (deleting) return ctx.toast(DELETING);
  if (mine.asking || busy.size) return;
  mine.asking = true;
  const { total: n, seen } = mine;
  const waiting = mine.rows.filter((r) => r.days_left == null).length;
  let deleted = n;
  let changed = false;
  let dismissed = false;
  let lost = false;
  const done = await confirmStepUp(ctx, {
    action: 'empty_trash',
    title: `Delete ${plural(n)} for good?`,
    what: [since, emptyWords(n, mine.rows.length, waiting)].filter(Boolean).join(' '),
    run: async (token, shut) => {
      if (busy.size) throw new Error(RESTORING);
      try {
        deleted = (await sendDelete(token, (opts) => ctx.api.post('/api/trash/empty', { seen }, opts))).count;
      } catch (e) {
        if (!e.stale) {
          lost ||= e.lost;
          if (st) load();
          throw e;
        }
        changed = true;
        // Nobody who has closed the dialog is asked again.
        dismissed = shut();
      }
    },
  });
  mine.asking = false;
  if (done && changed) {
    const listed = st && await load();
    // A try whose answer was lost may have deleted what was there then.
    const told = lost ? NOTHING_MORE : NOTHING_DELETED;
    if (listed && !dismissed && st === mine && mine.total && !busy.size) await emptyTrash(told);
    else ctx.toast(told, { kind: 'bad' });
  } else if (done) {
    // None may mean an earlier try deleted them, or that they were restored: only this much is known.
    ctx.toast(deleted ? `${plural(deleted)} deleted for good` : 'The Trash is empty now', { kind: 'ok' });
    ctx.refreshMe();
    if (st) await load();
  }
}

// Fades the rows out, then slides the ones below up into the space.
async function leave(ids) {
  const mine = st;
  if (!mine.ui) return;
  const gone = ids.map((id) => mine.els.get(id)).filter(Boolean);
  const held = gone.find((el) => el.contains(document.activeElement));
  const listed = [...mine.ui.list.children];
  for (const el of gone) {
    el.inert = true;
    el.classList.add('leaving');
  }
  if (held) {
    const at = listed.indexOf(held);
    const stays = (el) => !el.classList.contains('leaving');
    const next = listed.slice(at + 1).find(stays) || listed.slice(0, at).reverse().find(stays);
    (next?.querySelector('.acts button') || document.getElementById('page'))?.focus({ preventScroll: true });
  }
  await Promise.race([
    Promise.all(gone.flatMap((el) => el.getAnimations().map((a) => a.finished))).catch(() => {}),
    new Promise((resolve) => setTimeout(resolve, 400)),
  ]);
  if (st !== mine || !mine.ui) return;
  const before = [...mine.ui.list.children].map((el) => [el, el.getBoundingClientRect().top]);
  mine.rows = mine.rows.filter((r) => !ids.includes(r.id));
  mine.total = Math.max(mine.total - ids.length, mine.rows.length);
  ids.forEach((id) => { mine.els.delete(id); mine.picked.delete(id); });
  // More were waiting beyond the listed ones.
  if (mine.total > mine.rows.length) return load();
  if (!mine.rows.length) return draw();
  update();
  for (const [el, top] of before) {
    const by = top - el.getBoundingClientRect().top;
    if (!el.isConnected || !by) continue;
    el.style.setProperty('--slide-from', `${by}px`);
    el.classList.remove('sliding');
    void el.offsetWidth;
    el.classList.add('sliding');
  }
  // The mark is of what was listed, which has just changed.
  await load();
}

function shown() {
  const words = fold(kept.query).split(/\s+/).filter(Boolean);
  return st.rows.filter((r) => {
    const text = fold([r.title, r.sender?.name, r.type?.name, r.date && fmtDate(r.date), r.moved_by].filter(Boolean).join(' '));
    return words.every((w) => text.includes(w));
  });
}

// Brings the list and everything counted from it up to date, leaving the controls themselves in place.
function update() {
  if (!st.ui) return;
  const { ui, rows, total, picked } = st;
  if (ui.empty) ui.empty.disabled = busy.size > 0;
  const waiting = rows.filter((r) => r.days_left == null).length;
  ui.sub.textContent = trashSummary(rows.length, waiting) + (total > rows.length ? ` Showing ${rows.length} of ${total}.` : '');
  const visible = shown();
  const wanted = visible.map((r) => st.els.get(r.id));
  [...ui.list.children].forEach((el) => { if (!wanted.includes(el)) el.remove(); });
  wanted.forEach((el, i) => { if (ui.list.children[i] !== el) ui.list.insertBefore(el, ui.list.children[i] || null); });
  ui.list.hidden = !visible.length;
  // The filter looks at the listed rows only, which on a very full Trash are not all of them.
  const part = !!kept.query.trim() && total > rows.length;
  ui.none.hidden = visible.length > 0 && !part;
  const searched = `Only the newest ${rows.length.toLocaleString('en-GB')} were searched.`;
  ui.none.textContent = !part ? 'Nothing in the Trash matches.' : visible.length ? searched : `Nothing matches. ${searched}`;
  for (const r of rows) st.els.get(r.id).querySelector('.check')?.setAttribute('aria-checked', String(picked.has(r.id)));
  const ticked = visible.filter((r) => picked.has(r.id)).length;
  ui.all.setAttribute('aria-checked', String(visible.length > 0 && ticked === visible.length));
  ui.all.disabled = !visible.length;
  const hidden = picked.size - ticked;
  ui.label.textContent = picked.size ? `Restore ${picked.size} selected${hidden ? ` (${hidden} hidden)` : ''}` : 'Restore selected';
  ui.restore.disabled = !picked.size;
}

function toggle(id) {
  if (!st.picked.delete(id)) st.picked.add(id);
  update();
}

function toggleAll() {
  const visible = shown();
  const on = !visible.every((r) => st.picked.has(r.id));
  visible.forEach((r) => (on ? st.picked.add(r.id) : st.picked.delete(r.id)));
  update();
}

async function restoreSelected() {
  const { ui, picked, rows } = st;
  if (ui.restore.getAttribute('aria-busy')) return;
  const focused = document.activeElement === ui.restore;
  working(ui.restore, true);
  await restore(rows.filter((r) => picked.has(r.id)));
  working(ui.restore, false);
  // With nothing left selected the button is off, and would take the focus with it.
  if (focused && ui.restore.disabled && ui.all.isConnected) ui.all.focus({ preventScroll: true });
}

function draw() {
  const { ctx, rows } = st;
  const head = h('h1', { class: 'title-1' }, 'Trash');
  if (!rows.length) {
    st.ui = null;
    kept.query = '';
    clear(st.root).append(h('div', { class: 'column wide' },
      h('div', { class: 'page-head' }, h('div', null, head)),
      h('div', { class: 'empty' }, icon('trash', 'xl'), h('h2', null, 'Trash is empty'), h('p', null, 'Documents you move to Trash wait here for 30 days.'))));
    return;
  }
  // A row drawn again keeps the picture it has.
  st.els = new Map(rows.map((r) => [r.id, row(r, st.els.get(r.id)?.querySelector('.thumb:has(img)'))]));
  for (const id of busy) working(st.els.get(id)?.querySelector('.restore'), true);
  const label = h('span');
  const ui = st.ui = {
    sub: h('p', { class: 'sub' }),
    list: h('div', { class: 'card list-card trash-list' }),
    none: h('p', { class: 't2 trash-none', role: 'status' }, 'Nothing in the Trash matches.'),
    all: h('button', { type: 'button', class: 'check', role: 'checkbox', 'aria-label': 'Select all shown', onclick: toggleAll }, icon('check', 's')),
    label,
  };
  if (ctx.can('empty_trash')) {
    ui.empty = h('button', { type: 'button', class: 'btn danger', onclick: () => emptyTrash() }, icon('trash', 's'), h('span', null, 'Empty Trash…'));
  }
  ui.restore = h('button', { type: 'button', class: 'btn small', onclick: restoreSelected }, icon('restore', 's'), label);
  const filter = h('input', { class: 'field compact', type: 'search', value: kept.query, 'aria-label': 'Filter the Trash', placeholder: filterHint(ctx) });
  filter.addEventListener('input', () => { kept.query = filter.value; update(); });
  clear(st.root).append(h('div', { class: 'column wide' },
    h('div', { class: 'page-head trash-head' },
      h('div', null, head, ui.sub),
      ui.empty),
    filter,
    ctx.can('restore') && h('div', { class: 'trash-bar' }, h('label', { class: 'trash-all' }, ui.all, h('span', { 'aria-hidden': 'true' }, 'Select all')), ui.restore),
    ui.list, ui.none));
  update();
}

// Names what the filter goes by that the household still has, as the household calls it.
function filterHint(ctx) {
  // A name somebody chose may be a proper noun, so only a default one reads as a common word.
  const by = ['title', ...['sender', 'type'].map((key) => attributeName(ctx, key)).filter(Boolean)
    .map((name) => (name === 'Sender' || name === 'Type' ? name.toLowerCase() : name))];
  return `Filter by ${by.length > 1 ? `${by.slice(0, -1).join(', ')} or ${by.at(-1)}` : by[0]}`;
}

function row(r, picture) {
  const meta = [r.sender && r.sender.name, r.type && r.type.name, r.date && fmtDate(r.date)].filter(Boolean)
    .flatMap((x, i) => (i ? [' · ', h('bdi', null, x)] : [h('bdi', null, x)]));
  const who = r.days_left == null
    ? [h('span', { class: 'badge tiny accent' }, icon('sparkle', 's'), `Claude, for ${r.moved_by}`), 'waits for you']
    : [`Moved by ${r.moved_by} · `, h('span', { class: r.days_left <= 7 && 'soon' }, `${r.days_left} ${r.days_left === 1 ? 'day' : 'days'} left`)];
  return h('div', { class: 'li col' },
    st.ctx.can('restore') && h('button', { type: 'button', class: 'check', role: 'checkbox', 'aria-label': `Select ${r.title}`, onclick: () => toggle(r.id) }, icon('check', 's')),
    h('a', { class: 'open', href: `#/doc/${r.id}` }, picture || showFirstPage(thumb({ photo: r.photo, type: r.type }), r, 240),
      h('span', { class: 'grow' }, h('div', { class: 't' }, r.title), meta.length > 0 && h('div', { class: 's' }, meta), h('div', { class: 's moved' }, h('span', { class: 'who' }, who), h('span', { class: 'going' }, 'Restoring…')))),
    h('div', { class: 'acts' },
      st.ctx.can('restore') && h('button', { type: 'button', class: 'btn small restore', onclick: () => restore([r]) }, icon('restore', 's'), 'Restore'),
      st.ctx.can('empty_trash') && h('button', { type: 'button', class: 'btn ghost small', onclick: () => deleteForever(r) }, 'Delete for good…')));
}
