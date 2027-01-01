// The open document, shared by the modules of this screen.
import { h, clear } from '../dom.js';
import { sameName } from '../common.js';
import { amountText } from '../attributes.js';
import { draw, load } from '../document.js';
import { DOUBT, whenBack, late } from '../review/pile.js';
import { lookAnswers, withPicks } from './callout.js';
import { refuseMoved } from '../review/step.js';
import { asBefore, saidSaved } from './actions.js';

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
  // The sheets of the details and of the question stand outside the page.
  for (const box of [st.root, st.sheet?.panel, st.asking?.panel].flatMap((el) => (el ? [...el.querySelectorAll('[data-field]')] : []))) {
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

const SETS = {
  tag: { list: 'tags', values: (doc) => doc.tags, add: (ref) => ({ add_tags: [ref] }), remove: (id) => ({ remove_tags: [id] }) },
  person: { list: 'people', values: (doc) => doc.people, add: (ref) => ({ add_people: [ref] }), remove: (id) => ({ remove_people: [id] }) },
};

// The values a document holds any number of: people and tags, or those of an attribute the household added, under
// its key. What is being added or removed is kept under kind:name and unkind:id.
export const setOf = (kind) => SETS[kind] || {
  list: kind,
  values: (doc) => doc.attributes?.find((v) => v.key === kind)?.refs || [],
  add: (ref) => ({ attributes: { [kind]: { add: [ref] } } }),
  remove: (id) => ({ attributes: { [kind]: { remove: [id] } } }),
};
export const SET_KEY = /^(un)?(tag|person|a\d+):(.*)/;

// The words the server compares what was seen with: "" for none.
export function textOf(doc, key) {
  const v = doc.attributes?.find((x) => x.key === key);
  if (!v) return '';
  if (v.refs) return v.refs.map((r) => r.name).join(', ');
  if (v.amount) return amountText(v.amount);
  return v.account?.id || v.date || v.text || '';
}

const figures = (text) => Number(text.replace(/[^\d.-]/g, ''));
const bare = (text) => text.toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');

function holdsAdded(doc, key, typed) {
  const v = doc.attributes?.find((x) => x.key === key);
  const now = textOf(doc, key);
  if (!typed || !now) return !typed && !now;
  if (v.amount) return figures(now) === figures(typed);
  if (v.account) return bare(now) === bare(typed);
  return now === typed.trim() || sameName(now, typed);
}

// Whether the document holds what was typed for key. id is that of a stored name picked: two of those may
// differ by an apostrophe alone, so only a name sent without one is matched as the server would match it.
function holds(doc, key, typed, id) {
  const [, un, kind, rest] = SET_KEY.exec(key) || [];
  if (un) return !setOf(kind).values(doc).some((t) => String(t.id) === rest);
  const is = (ref) => (id ? ref?.id === id : sameName(ref?.name || '', typed));
  if (kind) return setOf(kind).values(doc).some(is);
  if (key === 'collection') return String(doc.collection.id) === typed;
  if (['title', 'date', 'note'].includes(key)) return (doc[key] || '') === typed.trim();
  if (key === 'sender' || key === 'type') return is(doc[key]);
  return holdsAdded(doc, key, typed);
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
      draft.done?.(doc);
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
// good if it fails. done is told the document once the change is saved.
export function save(key, typed, send, held = key && ((doc) => holds(doc, key, typed)), done) {
  const mine = st;
  const path = url();
  const draft = key && (mine.drafts[key] = { value: typed, send, held, done });
  mine.pending++;
  setPill('saving');
  mine.queue = mine.queue.then(async () => {
    try {
      const doc = await sent(mine, path, send, held);
      mine.pending--;
      mine.writes++;
      mine.doc = doc;
      if (draft && mine.drafts[key] === draft) delete mine.drafts[key];
      done?.(doc);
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

// seen, for an added attribute, is what its value read when the person changed it, so that a change made elsewhere
// meanwhile is refused rather than overwritten. null stands for what it reads when the save is sent. words, given
// the saved document, gives the message that says so, where "… saved" would not do. first() goes before the change is
// sent, and stops it by failing.
export function patch(body, key, typed, seen, words, first) {
  const mine = st;
  const { api } = mine.ctx;
  const path = url();
  const kind = SET_KEY.exec(key)?.[2];
  const id = (kind ? body.add_people || body.add_tags || body.attributes?.[kind]?.add : [body[key]])?.[0]?.id;
  let was = seen;
  // The history entries the save wrote, as its answer names them: none for one that found all as typed already.
  let wrote;
  let before;
  const send = async (opts) => {
    await lookAnswers(mine, key, typed);
    before = asBefore(mine.doc);
    const all = seen === undefined ? body : { ...body, seen: { attributes: { [key]: was ?? textOf(mine.doc, key) } } };
    const unseen = {};
    const full = withPicks(mine, all, key, typed, unseen);
    const sending = Promise.resolve(first?.()).then(() => (Object.keys(unseen).length
      ? api.get(path, opts).then((now) => { refuseMoved(now, unseen); return api.patch(path, full, opts); })
      : api.patch(path, full, opts)));
    return sending.then((doc) => {
      wrote = doc?.wrote;
      return doc;
    }, (e) => {
      // By the time of a Retry the person has been shown what it reads now.
      if (e.status === 409) was = null;
      throw e;
    });
  };
  const field = kind === 'tag' ? 'tags' : kind || key;
  // A value the document already has cannot show that the server heard it, so a lost answer is not taken for a yes.
  const again = key !== 'collection' && holds(mine.doc, key, typed, id);
  return save(key, typed, send, (doc) => !again && holds(doc, key, typed, id), (doc) => saidSaved(mine, doc, wrote, field, words, before));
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
