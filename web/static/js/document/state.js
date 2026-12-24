// The open document, shared by the modules of this screen.
import { h, clear } from '../dom.js';
import { sameName } from '../common.js';
import { draw, load } from '../document.js';
import { DOUBT, whenBack, late } from '../review/pile.js';
import { withPicks } from './callout.js';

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
  // What the server holds may not be what the page shows.
  if (st.unsure) load();
  // Nothing the field's boxes hold is sent from here on, not even by a blur that has not run yet.
  // The sheet of the details stands outside the page.
  for (const box of [st.root, st.sheet?.panel].flatMap((el) => (el ? [...el.querySelectorAll('[data-field]')] : []))) {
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

// The values a document holds any number of, under the names the server has for them. What is being added or removed
// is kept under tag:name and untag:id, person:name and unperson:id.
export const SETS = {
  tag: { list: 'tags', add: 'add_tags', remove: 'remove_tags' },
  person: { list: 'people', add: 'add_people', remove: 'remove_people' },
};
export const SET_KEY = /^(un)?(tag|person):(.*)/;

// Whether the document holds what was typed for key. id is that of a stored name picked: two of those may
// differ by an apostrophe alone, so only a name sent without one is matched as the server would match it.
function holds(doc, key, typed, id) {
  const [, un, kind, rest] = SET_KEY.exec(key) || [];
  if (un) return !doc[SETS[kind].list].some((t) => String(t.id) === rest);
  const is = (ref) => (id ? ref?.id === id : sameName(ref?.name || '', typed));
  if (kind) return doc[SETS[kind].list].some(is);
  if (key === 'collection') return String(doc.collection.id) === typed;
  if (['title', 'date', 'note'].includes(key)) return (doc[key] || '') === typed.trim();
  return is(doc[key]);
}

// Sorts what was left in doubt by what the server now holds.
export function settle(mine, doc) {
  if (!mine.unsure) return;
  mine.unsure = false;
  let made = mine.lost?.(doc);
  mine.lost = null;
  for (const [key, draft] of Object.entries(mine.drafts)) {
    if (!draft.doubt) continue;
    if (draft.held(doc)) {
      delete mine.drafts[key];
      made = true;
    // The server may yet do what a gateway gave up on, so that stays in doubt.
    } else if (draft.late) mine.unsure = true;
    else Object.assign(draft, { doubt: false, failed: 'no answer came back' });
  }
  if (!made) return;
  mine.ctx.refreshMe();
  if (st === mine) setPill('saved');
}

// Reads the document once the line is back, to end the doubt.
export function doubt(mine) {
  mine.unsure = true;
  mine.waiting?.();
  mine.waiting = whenBack(async () => {
    if (st === mine) await load();
    if (st === mine && mine.unsure) throw new Error('still in doubt');
  });
}

// Sends a change. One whose answer was lost, now or before, is first looked for on the document, so that it is
// neither sent twice nor called unsaved when the server holds it. held says whether a document has it.
async function sent(mine, path, send, held) {
  const opts = { timeout: SAVE_TIMEOUT };
  const read = () => mine.ctx.api.get(path, opts).catch(() => null);
  if (mine.unsure) {
    const now = await read();
    if (!now) throw Object.assign(new Error(DOUBT), { unsure: true });
    settle(mine, now);
    mine.doc = now;
    if (held?.(now)) return now;
  }
  try {
    return await send(opts);
  } catch (e) {
    if (!e.unanswered) throw e;
    const now = await read();
    if (now && held?.(now)) return now;
    if (now) mine.doc = now;
    if (!now || late(e)) throw Object.assign(e, { unsure: true, late: late(e), message: DOUBT });
    throw e;
  }
}

// Saves go one at a time, so that an earlier one never lands on top of a later one. send(opts) resolves to the
// document as saved, and hands opts to its requests. With a key, the typed value is kept until then, and for
// good if it fails.
export function save(key, typed, send, held = key && ((doc) => holds(doc, key, typed))) {
  const mine = st;
  const path = url();
  const draft = key && (mine.drafts[key] = { value: typed, send, held });
  mine.pending++;
  setPill('saving');
  mine.queue = mine.queue.then(async () => {
    try {
      const doc = await sent(mine, path, send, held);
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
      const kept = draft && mine.drafts[key] === draft;
      if (kept) Object.assign(draft, { failed: e.message || 'Something went wrong', doubt: e.unsure, late: e.late });
      if (e.unsure) {
        if (!kept) mine.lost = held;
        doubt(mine);
      }
      if (st !== mine) {
        const title = mine.doc.title || mine.doc.file;
        mine.ctx.toast(e.unsure ? `No answer: “${title}”. It may or may not have been saved.` : `Not saved: ${e.message || 'something went wrong'}`, { kind: 'bad' });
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
  const mine = st;
  const { api } = mine.ctx;
  const path = url();
  const kind = SET_KEY.exec(key)?.[2];
  const id = (kind ? body[SETS[kind].add] : [body[key]])?.[0]?.id;
  return save(key, typed, (opts) => api.patch(path, withPicks(mine, body, key, typed), opts), (doc) => holds(doc, key, typed, id));
}

export function pill() {
  if (!st.pill) return null;
  return h('span', { class: ['pill', st.pill], 'aria-hidden': st.pill === 'saving' && 'true' }, h('span', { class: 'dot' }), st.pill === 'saving' ? 'Saving' : 'Saved');
}

export function setPill(kind) {
  st.pill = kind;
  const now = pill();
  const show = (el, what) => clear(el).append(...[what].filter(Boolean));
  const el = st.root.querySelector('#savepill');
  if (el) show(el, now);
  // The sheet of the details stands outside the page, with a pill of its own. It is filled a task later: a sheet
  // takes the keyboard if its content changes while nothing holds it, as when a box is left by Tab and saved.
  const own = st.sheet?.panel.querySelector('.sheet-pill');
  if (own) setTimeout(show, 0, own, pill());
}

export function canEdit() { return can('edit') && st.doc.status !== 'processing'; }
