// What can be done to the open document.
import { confirmStepUp } from '../stepup.js';
import { byKey } from '../attributes.js';
import { load, draw } from '../document.js';
import { getPlace } from '../library/context.js';
import { restoring, RESTORING, deletePending, DELETING, sendDelete, isGone, deletedWords } from '../trash.js';
import { st, url, save, doubt, patch, setPill } from './state.js';
import { answers, find, known, land, landed } from './callout.js';
import { DOUBT, late, ran } from '../review/pile.js';
import { arrived, entriesSince, file, onScreen, said as filed, takeBack, undoable } from '../review/step.js';

const said = (e) => (e.unanswered ? DOUBT : e.message || 'Something went wrong');

// The Library as it was left: the bare address is the desk.
export function libraryAddress() {
  const query = getPlace()?.query;
  return query ? `#/library?${query}` : '#/library';
}

export async function rerun(what, message) {
  const mine = st;
  const { api, toast } = mine.ctx;
  const path = url('/rerun');
  const had = new Set(mine.doc.history.map((e) => e.id));
  // Kept only where the document, read after, shows that it did not run.
  const send = (opts) => api.post(path, { what }, opts).catch((e) => {
    if (e.unanswered) e.message = 'No answer came back, and it was not read again.';
    throw e;
  });
  if (!await save(null, null, send, (d) => ran(d, had)) || st !== mine) return;
  toast(message + '…');
  load();
}

export async function moveToTrash() {
  const mine = st;
  const { api, navigate, toast, refreshMe, can: allowed } = mine.ctx;
  const id = mine.id;
  const problem = (e) => toast(said(e), { kind: 'bad' });
  const path = url();
  try {
    await api.post(url('/trash'));
  } catch (e) {
    // A lost answer may have been a yes, and an earlier one is why this says there is no such document.
    const now = (e.unanswered || e.status === 404) && await api.get(path).catch(() => null);
    if (!now?.in_trash) {
      // Read, so it is known not to have moved, unless the server may yet move it.
      if (now && !late(e)) e.unanswered = false;
      else if (e.unanswered && st === mine) doubt(mine);
      problem(e);
      return reloadRefused(mine, e);
    }
  }
  if (st === mine) {
    // Nothing typed can be saved to a trashed document, so leaving has nothing to ask.
    mine.drafts = {};
    delete mine.ask;
    navigate(libraryAddress());
  }
  refreshMe();
  const name = `“${mine.doc.title || mine.doc.file}”`;
  const note = toast(`${name} moved to Trash`, {
    undo: allowed('restore')
      ? () => api.post(`/api/documents/${encodeURIComponent(id)}/restore`).then(() => {
        // The message that offered it says so, unless another has taken its place meanwhile.
        const said = { text: `Restored ${name}`, kind: 'ok' };
        if (note.shown()) note.update({ ...said, action: null });
        else toast(said.text, said);
        refreshMe();
        // Whatever is open now shows it again: a list, the Trash, or the document itself.
        dispatchEvent(new CustomEvent('archive:uploaded'));
        if (location.hash === '#/trash') navigate(location.hash);
        else if (st?.id === id) return load();
      }).catch(problem)
      : undefined,
  });
}

export async function restore() {
  const mine = st;
  // The bar, its menu and the notice all ask through here: one at a time.
  if (mine.restoring) return;
  const busy = (on) => {
    mine.restoring = on;
    // Not over the page that says the document is gone.
    if (st === mine && mine.root.querySelector('.docframe')) draw();
  };
  const path = url();
  busy(true);
  try {
    try {
      await mine.ctx.api.post(url('/restore'));
    } catch (e) {
      // A lost answer may have been a yes, and after one the next says there is nothing to restore.
      const now = (e.unanswered || e.status === 404) && await mine.ctx.api.get(path).catch(() => null);
      if (!now || now.in_trash) {
        if (now && !late(e)) e.unanswered = false;
        else if (e.unanswered && st === mine) doubt(mine);
        mine.ctx.toast(said(e), { kind: 'bad' });
        return await reloadRefused(mine, e);
      }
    }
    mine.ctx.toast('Restored', { kind: 'ok' });
    mine.ctx.refreshMe();
    if (st === mine) await load();
  } finally {
    busy(false);
  }
}

// Refused rather than lost on the way: the document may no longer be as the page shows it.
function reloadRefused(mine, e) {
  if (st === mine && e.status >= 400 && e.status < 500) return load();
}

export async function deleteForever() {
  const mine = st;
  const { ctx } = mine;
  const d = mine.doc;
  const path = url();
  if (deletePending()) return ctx.toast(DELETING);
  let failed = false;
  let lost = false;
  let gone = false;
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + d.id,
    title: 'Delete 1 document for good?',
    what: `“${d.title || d.file}” and its history will be gone.`,
    run: async (token) => {
      if (restoring(d.id)) throw new Error(RESTORING);
      try {
        await sendDelete(token, (opts) => ctx.api.del(path, undefined, opts));
      } catch (e) {
        gone = await isGone(ctx.api, d.id, e);
        if (gone) return;
        lost ||= e.lost;
        failed = true;
        throw e;
      }
    },
  });
  if (done) {
    // The person may have gone elsewhere while it ran.
    if (st === mine) ctx.navigate('#/trash');
    ctx.toast(deletedWords(gone, lost), { kind: 'ok' });
  } else if (failed && st === mine) await load();
}

export async function noDate() {
  const { api, refreshMe } = st.ctx;
  const doc = url();
  const path = url('/no-date');
  const send = async (opts) => {
    await api.post(path, undefined, opts);
    // Sent and taken: what failed to come back is only the reading of it.
    return api.get(doc, opts).catch((e) => { throw Object.assign(e, { unanswered: true }); });
  };
  if (await save(null, null, send, (d) => !(d.status === 'needs' && d.fix === 'date'))) refreshMe();
}

// Takes back the "Saved" of a send that wrote nothing.
const wroteNothing = (mine) => { if (st === mine) setPill(mine.pending ? 'saving' : null); };

// The values of a document as its page shows them. Naming one that is off refuses the save.
const seenIn = (ctx, d) => ({
  title: d.title || '', date: d.date || '',
  ...(byKey(ctx, 'sender') && { sender: d.sender?.name || '' }),
  ...(byKey(ctx, 'type') && { type: d.type?.name || '' }),
  ...(byKey(ctx, 'person') && { people: d.people.map((p) => p.name) }),
  collection: d.collection.id,
});

// Settles a document that needs a look as it is.
export async function looksRight() {
  const mine = st;
  if (mine.confirming) return;
  const { api, toast, refreshMe } = mine.ctx;
  const path = url();
  const before = new Set(mine.doc.history.map((e) => e.id));
  // The button is redrawn, which would drop the keyboard's place.
  const redraw = () => {
    if (st !== mine) return;
    draw();
    if (document.activeElement === document.body) (find('.callout .confirm') || document.getElementById('page')).focus({ preventScroll: true });
  };
  mine.confirming = true;
  redraw();
  let changed = false;
  const ok = await save(null, null, async (opts) => {
    try {
      // Read when sent, after the person's own saves before it.
      return await api.patch(path, { confirm: true, seen: seenIn(mine.ctx, mine.doc) }, opts);
    } catch (e) {
      if (e.status !== 409) throw e;
      changed = true;
      return api.get(path, opts);
    }
  }, (d) => d.status !== 'needs');
  if (ok && changed) wroteNothing(mine);
  mine.confirming = false;
  redraw();
  if (!ok) {
    // Refused, it may be, over an attribute turned off since: the next press leaves it out.
    refreshMe().then(() => { if (st === mine) draw(); });
    return;
  }
  refreshMe();
  if (changed) {
    const settled = mine.doc.status !== 'needs';
    toast(`“${mine.doc.title || mine.doc.file}” was ${settled ? 'already sorted out' : 'changed meanwhile, so nothing was saved'}`);
  }
  // Also left as it is when something else is now asked first, which the callout says.
  if (changed || mine.doc.status === 'needs') return;
  const entry = mine.doc.history.find((e) => !before.has(e.id) && e.can_undo);
  toast('Marked as looking right', {
    undo: entry && (() => {
      if (st === mine) return undo(entry);
      // Another screen by now, or the same document opened again.
      return api.post(`/api/history/${entry.id}/undo`).then(() => {
        refreshMe();
        toast('Undone');
        if (st?.id === mine.id) return load();
      }).catch((e) => toast(said(e), { kind: 'bad' }));
    }),
  });
}

// Files a document with the answers held when their turn comes, after the person's own saves before them: those may have
// carried some, or have filed it already. keep also accepts everything else on screen. Resolves to whether nothing of
// it is left to save.
export async function answer(ask, keep) {
  const mine = st;
  const { api, toast, refreshMe } = mine.ctx;
  const path = url();
  const title = mine.doc.title || mine.doc.file;
  let picks;
  let result;
  let beaten = false;
  let idle = false;
  mine.confirming = true;
  draw();
  const ok = await save(null, null, async (opts) => {
    land(mine);
    picks = answers(ask);
    const fields = Object.keys(picks);
    idle = ask.filed && !fields.length;
    if (idle) return mine.doc;
    try {
      // What went through of a try whose answer was lost is not sent again.
      result = await file(mine.id, picks, keep ? onScreen(ask.data.doc) : known(ask, fields), ask.lost, ask.filed);
    } catch (e) {
      // Refused: somebody else was there first.
      if (e.status !== 409) {
        if ('lost' in e) ask.lost = e.lost;
        throw e;
      }
    }
    beaten = !result;
    if (beaten) {
      // Asked about anew.
      Object.assign(ask, { about: null, filed: false, failed: false });
      return api.get(path, opts);
    }
    landed(ask, result.doc, picks);
    ask.lost = null;
    if (!Object.keys(answers(ask)).length) delete mine.ask;
    return result.doc;
  }, (d) => {
    const there = ask.lost && arrived(d, ask.lost);
    if (there) landed(ask, d, there);
    return !!there;
  });
  mine.confirming = false;
  if (ok && beaten) wroteNothing(mine);
  // Before the redraw, which would send answers held on a filed document that show no failure.
  if (!ok) ask.failed ||= 'Not saved.';
  if (st === mine) draw();
  if (!ok) return false;
  refreshMe();
  if (idle) return true;
  const settled = mine.doc.status !== 'needs';
  // Found on the document without being sent again, after an answer that was lost.
  const sent = !result && !beaten;
  const entries = sent ? undoable(ask.lost.had, ask.lost.undo, mine.doc) : result?.undo;
  if (!entries) toast(`“${title}” was ${settled ? 'already sorted out' : 'changed meanwhile, so nothing was saved'}`);
  else if (settled) toast(filed(title, sent ? arrived(mine.doc, ask.lost) : picks), { kind: 'ok', undo: entries.length > 0 && (() => takeAnswerBack(mine, entries)) });
  return !beaten;
}

// Only the collection is changed, so that nothing else the document waits on is settled with it.
export async function chooseCollection(collection) {
  const mine = st;
  const title = mine.doc.title || mine.doc.file;
  const had = new Set(mine.doc.history.map((e) => e.id));
  if (!await patch({ collection }, 'collection', String(collection))) return;
  mine.ctx.refreshMe();
  if (mine.doc.status === 'needs') return;
  const entries = entriesSince(mine.doc, had);
  mine.ctx.toast(filed(title, { collection }), { kind: 'ok', undo: entries.length > 0 && (() => takeAnswerBack(mine, entries)) });
}

async function takeAnswerBack(mine, entries) {
  const { toast, refreshMe } = mine.ctx;
  try {
    await takeBack(entries);
  } catch (e) {
    // What is left to take back can be asked for again.
    toast(`Not undone: ${said(e)}`, { kind: 'bad', undo: () => takeAnswerBack(mine, entries) });
    if (st?.id === mine.id) await load();
    return;
  }
  refreshMe();
  toast('Undone');
  if (st?.id === mine.id) await load();
}

export function undo(entry) {
  const mine = st;
  const { api, toast, navigate, refreshMe } = mine.ctx;
  return save(null, null, async (opts) => {
    const doc = await api.post(`/api/history/${entry.id}/undo`, undefined, opts);
    if (doc) return doc;
    // No document back: the undo applied and it is no longer ours to see.
    toast('Undone');
    if (st === mine) {
      mine.drafts = {};
      navigate(libraryAddress());
    }
    return mine.doc;
  }, (d) => d.history.some((h) => h.id === entry.id && h.undone))
    // Also where the answer was lost and the Undo was found made.
    .then((ok) => { if (ok) refreshMe(); return ok; });
}
