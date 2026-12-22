// What can be done to the open document.
import { sendStepup, confirmStepUp } from '../stepup.js';
import { load, draw } from '../document.js';
import { restoring, RESTORING } from '../trash.js';
import { st, url, fail, setPill } from './state.js';

export async function rerun(what, message) {
  try {
    st.doc = await st.ctx.api.post(url('/rerun'), { what });
    draw();
    st.ctx.toast(message + '…');
    clearTimeout(st.timer);
    st.timer = setTimeout(load, 3000);
  } catch (e) { fail(e); }
}

export async function moveToTrash() {
  const { api, navigate, toast, refreshMe, can: allowed } = st.ctx;
  const id = st.id;
  try {
    await api.post(url('/trash'));
  } catch (e) { return fail(e); }
  navigate('#/library');
  refreshMe();
  const problem = (e) => toast(e.message || 'Something went wrong', { kind: 'bad' });
  toast('Moved to Trash. Deleted for good in 30 days.', {
    undo: allowed('restore')
      ? () => api.post(`/api/documents/${encodeURIComponent(id)}/restore`)
        .then(() => { navigate('#/doc/' + id); toast('Restored', { kind: 'ok' }); refreshMe(); }).catch(problem)
      : undefined,
  });
}

export async function restore() {
  try {
    await st.ctx.api.post(url('/restore'));
    st.ctx.toast('Restored', { kind: 'ok' });
    st.ctx.refreshMe();
    await load();
  } catch (e) { fail(e); }
}

export async function deleteForever() {
  const { ctx } = st;
  const d = st.doc;
  const path = url();
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + d.id,
    title: 'Delete 1 document for good?',
    what: `“${d.title || d.file}” and its history will be gone.`,
    run: (token) => {
      if (restoring(d.id)) throw new Error(RESTORING);
      return sendStepup('DELETE', path, token);
    },
  });
  if (done) {
    ctx.navigate('#/trash');
    ctx.toast('Deleted for good', { kind: 'ok' });
  }
}

export async function noDate() {
  setPill('saving');
  try {
    await st.ctx.api.post(url('/no-date'));
    st.ctx.refreshMe();
    await load();
    setPill('saved');
  } catch (e) { fail(e); }
}

export async function undo(entry) {
  setPill('saving');
  try {
    st.doc = await st.ctx.api.post(`/api/history/${entry.id}/undo`);
    draw();
    setPill('saved');
  } catch (e) { fail(e); }
}
