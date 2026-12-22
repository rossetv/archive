// The open document, shared by the modules of this screen.
import { h, clear } from '../dom.js';
import { draw } from '../document.js';

export let st = null;
export const setState = (next) => { st = next; };

export const url = (suffix = '') => `/api/documents/${encodeURIComponent(st.id)}${suffix}`;
export const can = (action) => st.doc.actions.includes(action);

export function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

export async function patch(body) {
  setPill('saving');
  try {
    st.doc = await st.ctx.api.patch(url(), body);
    st.editing = null;
    st.addingTag = false;
    draw();
    setPill('saved');
    return true;
  } catch (e) {
    st.editing = null;
    st.addingTag = false;
    draw();
    fail(e);
    return false;
  }
}

export function setPill(kind) {
  if (!st.pill) return;
  clear(st.pill).append(h('span', { class: ['pill', kind] }, h('span', { class: 'dot' }), kind === 'saving' ? 'Saving' : 'Saved'));
}

export function canEdit() { return can('edit') && st.doc.status !== 'processing'; }
