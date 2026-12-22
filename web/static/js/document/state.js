// The open document, shared by the modules of this screen.
import { h, clear } from '../dom.js';
import { draw, load } from '../document.js';

export let st = null;
export const setState = (next) => { st = next; };

export const url = (suffix = '') => `/api/documents/${encodeURIComponent(st.id)}${suffix}`;
export const can = (action) => st.doc.actions.includes(action);

export function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

// What a field shows: what was typed, until the server has it.
export const value = (key, saved) => st.drafts[key]?.value ?? saved;

export function discard(key) {
  delete st.drafts[key];
  // Nothing the field's boxes hold is sent from here on, not even by a blur that has not run yet.
  for (const box of st.root.querySelectorAll('[data-field]')) {
    if (box.dataset.field !== key) continue;
    if (box.matches('textarea')) box.value = box.defaultValue = st.doc[key] || '';
    else {
      box.dataset.done = 'true';
      box.value = '';
      delete box.dataset.held;
    }
  }
  if (st.editing === key) st.editing = null;
  if (key === 'date') delete st.needsDate;
  draw();
}

// A save that is not answered in this time counts as failed, and lets the ones behind it go.
const SAVE_TIMEOUT = 30_000;

// Saves go one at a time, so that an earlier one never lands on top of a later one. send(opts) resolves to the
// document as saved, and hands opts to its requests. With a key, the typed value is kept until then, and for
// good if it fails.
export function save(key, typed, send) {
  const mine = st;
  const draft = key && (mine.drafts[key] = { value: typed, send });
  mine.pending++;
  setPill('saving');
  mine.queue = mine.queue.then(async () => {
    try {
      const doc = await send({ timeout: SAVE_TIMEOUT });
      mine.pending--;
      mine.writes++;
      mine.doc = doc;
      if (draft && mine.drafts[key] === draft) delete mine.drafts[key];
      if (st !== mine) return true;
      setPill(mine.pending ? 'saving' : 'saved');
      draw();
      return true;
    } catch (e) {
      mine.pending--;
      if (draft && mine.drafts[key] === draft) draft.failed = e.message || 'Something went wrong';
      if (st !== mine) {
        mine.ctx.toast(`Not saved: ${e.message || 'something went wrong'}`, { kind: 'bad' });
        return false;
      }
      setPill(mine.pending ? 'saving' : null);
      draw();
      // Refused rather than lost on the way: what the page was showing may be why.
      const before = mine.doc;
      if (e.status >= 400 && e.status < 500) load().then(() => {
        if (st !== mine) return;
        // The server's own reason says little to a person once the page shows that something else happened first.
        fail(mine.doc === before ? e : new Error(`Not done: this document was changed elsewhere. It now shows the latest.${draft ? ' What you typed is kept.' : ''}`));
      });
      else fail(e);
      return false;
    }
  });
  return mine.queue;
}

export function patch(body, key, typed) {
  const { api } = st.ctx;
  const path = url();
  return save(key, typed, (opts) => api.patch(path, body, opts));
}

export function pill() {
  if (!st.pill) return null;
  return h('span', { class: ['pill', st.pill], 'aria-hidden': st.pill === 'saving' && 'true' }, h('span', { class: 'dot' }), st.pill === 'saving' ? 'Saving' : 'Saved');
}

export function setPill(kind) {
  st.pill = kind;
  const el = st.root.querySelector('#savepill');
  if (el) clear(el).append(...[pill()].filter(Boolean));
}

export function canEdit() { return can('edit') && st.doc.status !== 'processing'; }
