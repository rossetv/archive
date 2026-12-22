// Documents moved to the Trash: restore one, delete one for good, or empty the lot (both need a passkey).
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { addStylesheet, fmtDate, thumb } from './common.js';
import { confirmStepUp, sendStepup } from './stepup.js';

let st = null;

export async function render(root, params, ctx) {
  addStylesheet('/css/trash.css');
  st = { root, ctx, rows: [] };
  if (!ctx.can('restore')) {
    root.append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('trash', 'xl'),
      h('h2', null, 'Trash isn’t available to you'), h('p', null, 'Ask an admin if a document needs removing.'))));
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
    st.rows = r.documents;
    st.total = r.total || r.documents.length;
    draw();
  } catch (e) {
    if (st !== mine) return;
    clear(mine.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('warning', 'xl'),
      h('h2', null, 'The Trash can’t be shown'), h('p', null, e.message),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')))));
  }
}

function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

async function restore(row) {
  try {
    await st.ctx.api.post(`/api/documents/${row.id}/restore`);
    st.ctx.toast(`Restored “${row.title}”`, { kind: 'ok' });
    st.ctx.refreshMe();
    await load();
  } catch (e) { fail(e); }
}

async function deleteForever(row) {
  const ctx = st.ctx;
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + row.id,
    title: 'Delete 1 document for good?',
    what: `“${row.title}” and its history will be gone.`,
    run: (token) => sendStepup('DELETE', `/api/documents/${row.id}`, token),
  });
  if (done && st) {
    ctx.toast('Deleted for good', { kind: 'ok' });
    await load();
  }
}

export function trashSummary(n, waiting) {
  if (!n) return 'Empty';
  return [`${n} ${n === 1 ? 'document' : 'documents'}`, n > waiting && `${n - waiting} deleted automatically after 30 days`,
    waiting > 0 && `${waiting} waiting for you`].filter(Boolean).join(' · ');
}

// shown is how many rows the list holds; past that the two kinds cannot be counted.
export function emptyWords(total, shown, waiting) {
  const all = total === 1 ? 'It and its history will be gone.' : `All ${total} and their history will be gone.`;
  if (total > shown) return all;
  const moved = [total > waiting && `${total - waiting} you or others moved here`, waiting > 0 && `${waiting} Claude moved here`].filter(Boolean);
  return `${moved.join(', and ')}. ${all}`;
}

async function emptyTrash() {
  const ctx = st.ctx;
  const n = st.total;
  const waiting = st.rows.filter((r) => r.days_left == null).length;
  let deleted = n;
  const done = await confirmStepUp(ctx, {
    action: 'empty_trash',
    title: `Delete ${n} ${n === 1 ? 'document' : 'documents'} for good?`,
    what: emptyWords(n, st.rows.length, waiting),
    run: async (token) => { deleted = (await sendStepup('POST', '/api/trash/empty', token)).count; },
  });
  if (done && st) {
    ctx.toast(`${deleted} ${deleted === 1 ? 'document' : 'documents'} deleted for good`, { kind: 'ok' });
    ctx.refreshMe();
    await load();
  }
}

function draw() {
  const { ctx, rows } = st;
  const waiting = rows.filter((r) => r.days_left == null).length;
  const sub = trashSummary(rows.length, waiting);
  clear(st.root).append(h('div', { class: 'column wide' },
    h('div', { class: 'page-head' },
      h('div', null, h('h1', { class: 'title-1' }, 'Trash'), h('p', { class: 'sub' }, sub)),
      ctx.can('empty_trash') && rows.length > 0 && h('button', { type: 'button', class: 'btn danger', onclick: emptyTrash }, icon('trash', 's'), 'Empty Trash…')),
    h('div', { class: 'callout neutral trash-note' }, icon('info'), h('div', null,
      'What a person moves here is deleted for good 30 days later. What Claude moves here stays until a person empties the Trash. Emptying asks for your passkey.')),
    rows.length
      ? h('div', { class: 'card list-card' }, rows.map(row))
      : h('div', { class: 'empty' }, icon('trash', 'xl'), h('h2', null, 'Trash is empty'), h('p', null, 'Documents you move to Trash wait here for 30 days.'))));
}

function row(r) {
  const meta = [r.sender && r.sender.name, r.type && r.type.name, r.date && fmtDate(r.date)].filter(Boolean)
    .flatMap((x, i) => (i ? [' · ', h('bdi', null, x)] : [h('bdi', null, x)]));
  const who = r.days_left == null
    ? [h('span', { class: 'badge tiny accent' }, icon('sparkle', 's'), `Claude, for ${r.moved_by}`), ' waits for you']
    : [`Moved by ${r.moved_by} · `, h('span', { class: r.days_left <= 7 && 'soon' }, `${r.days_left} ${r.days_left === 1 ? 'day' : 'days'} left`)];
  return h('div', { class: 'li col' }, thumb({ photo: r.photo, type: r.type }),
    h('div', { class: 'grow' }, h('div', { class: 't' }, r.title), meta.length > 0 && h('div', { class: 's' }, meta), h('div', { class: 's moved' }, who)),
    h('div', { class: 'acts' },
      h('button', { type: 'button', class: 'btn small', onclick: () => restore(r) }, icon('restore', 's'), 'Restore'),
      st.ctx.can('empty_trash') && h('button', { type: 'button', class: 'btn ghost small', onclick: () => deleteForever(r) }, 'Delete forever…')));
}
