// What can be done to the open document.
import { sendStepup, confirmStepUp } from '../stepup.js';
import { load } from '../document.js';
import { st, url, save } from './state.js';

export async function rerun(what, message) {
  const mine = st;
  const { api, toast } = mine.ctx;
  const path = url('/rerun');
  if (!await save(null, null, () => api.post(path, { what })) || st !== mine) return;
  toast(message + '…');
  load();
}

export async function moveToTrash() {
  const mine = st;
  const { api, navigate, toast, refreshMe, can: allowed } = mine.ctx;
  const id = mine.id;
  const problem = (e) => toast(e.message || 'Something went wrong', { kind: 'bad' });
  try {
    await api.post(url('/trash'));
  } catch (e) { return problem(e); }
  if (st === mine) {
    // Nothing typed can be saved to a trashed document, so leaving has nothing to ask.
    mine.drafts = {};
    navigate('#/library');
  }
  refreshMe();
  toast('Moved to Trash. Deleted for good in 30 days.', {
    undo: allowed('restore')
      ? () => api.post(`/api/documents/${encodeURIComponent(id)}/restore`)
        .then(() => { navigate('#/doc/' + id); toast('Restored', { kind: 'ok' }); refreshMe(); }).catch(problem)
      : undefined,
  });
}

export async function restore() {
  const mine = st;
  try {
    await mine.ctx.api.post(url('/restore'));
    mine.ctx.toast('Restored', { kind: 'ok' });
    mine.ctx.refreshMe();
    if (st === mine) await load();
  } catch (e) { mine.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' }); }
}

export async function deleteForever() {
  const { ctx } = st;
  const d = st.doc;
  const path = url();
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + d.id,
    title: 'Delete 1 document for good?',
    what: `“${d.title || d.file}” and its history will be gone.`,
    run: (token) => sendStepup('DELETE', path, token),
  });
  if (done) {
    ctx.navigate('#/trash');
    ctx.toast('Deleted for good', { kind: 'ok' });
  }
}

export async function noDate() {
  const { api, refreshMe } = st.ctx;
  const doc = url();
  const path = url('/no-date');
  if (await save(null, null, async () => { await api.post(path); return api.get(doc); })) refreshMe();
}

export function undo(entry) {
  const mine = st;
  const { api, toast, navigate, refreshMe } = mine.ctx;
  return save(null, null, async () => {
    const doc = await api.post(`/api/history/${entry.id}/undo`);
    refreshMe();
    if (doc) return doc;
    // No document back: the undo applied and it is no longer ours to see.
    toast('Undone');
    if (st === mine) {
      mine.drafts = {};
      navigate('#/library');
    }
    return mine.doc;
  });
}
