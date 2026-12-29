// What can be done to the open document.
import { confirmStepUp } from '../stepup.js';
import { byKey } from '../attributes.js';
import { h } from '../dom.js';
import { pageSrc } from '../common.js';
import * as words from '../trash/words.js';
import * as folderCounts from '../trash/filed.js';
import { folderCard } from '../trash/folders.js';
import { going } from '../trash/going.js';
import * as motion from '../trash/motion.js';
import { load, draw } from '../document.js';
import { libraryAddress } from '../library/context.js';
import { restoring, RESTORING, deletePending, DELETING, sendDelete, isGone, deletedWords } from '../trash.js';
import { st, url, save, doubt, patch, setPill } from './state.js';
import { answers, find, known, land, landed } from './callout.js';
import { DOUBT, late, ran } from '../review/pile.js';
import { arrived, entriesSince, file, filedAlong, onScreen, orderGone, othersAgainst, othersBack, said as filed, saidWithOthers, takeBack, takeOrder, undoable } from '../review/step.js';

const said = (e) => (e.unanswered ? DOUBT : e.message || 'Something went wrong');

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

// Has whatever screen is open now, such as a list or the Trash, read again.
const elsewhere = () => dispatchEvent(new CustomEvent('archive:uploaded'));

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
    toTrashTab(mine);
    navigate(libraryAddress());
  } else elsewhere();
  refreshMe();
  folderCounts.forget();
  const doc = { title: mine.doc.title || mine.doc.file, collection: mine.doc.collection };
  const until = new Date(Date.now() + mine.ctx.me().trash_days * 86_400_000).toISOString();
  const note = toast(words.thrownAway(doc.title, until), {
    kind: 'ok',
    undo: allowed('restore')
      ? () => api.post(`/api/documents/${encodeURIComponent(id)}/restore`).then(() => {
        // The message that offered it says so, unless another has taken its place meanwhile.
        const said = { text: words.backOne(doc), kind: 'ok', action: allowed('view') ? { label: 'Open', fn: () => navigate(`#/doc/${id}`) } : null };
        folderCounts.forget();
        if (note.shown()) note.update(said);
        else toast(said.text, said);
        refreshMe();
        elsewhere();
        if (st?.id === id) return load();
      }).catch(problem)
      : undefined,
  });
}

// What only the flight needs is not waited for longer than this.
const LATE = 300;
const pause = (ms) => new Promise((r) => { setTimeout(r, ms); });

const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches;
// The paper as a picture of its own, over the page, to be flown somewhere.
const ghost = (src, at, width) => h('img', { class: 'td-fly', src, alt: '', style: { left: `${at.left}px`, top: `${at.top}px`, width: `${width}px` } });

// Thrown away: the page goes up into Trash in the bar (a phone's account button), while the Library opens.
function toTrashTab(mine) {
  const page = mine.root.querySelector('.reader img');
  const to = [...document.querySelectorAll('.nav [data-tab="trash"], .user-trigger')].find((el) => el.getClientRects().length);
  if (still() || !page || !to) return;
  const a = page.getBoundingClientRect();
  const b = to.getBoundingClientRect();
  const top = Math.max(a.top, 0);
  const copy = ghost(page.currentSrc || page.src, { left: a.left, top }, a.width);
  document.body.append(copy);
  const s = 26 / a.width;
  const at = (dy, k) => `translate(${b.left + 13 - a.left}px, ${b.top + dy - top}px) scale(${k})`;
  copy.animate([{ transform: 'none' }, { transform: at(6, s), opacity: 1, offset: 0.9 }, { transform: at(14, s * 0.8), opacity: 0 }],
    { duration: 560, easing: 'cubic-bezier(.4,0,.2,1)', fill: 'forwards' }).finished.then(() => copy.remove(), () => copy.remove());
}

// Whether all of it can be seen: neither scrolled away nor under a bar.
function inView(el) {
  const { left, right, top, bottom, width } = el.getBoundingClientRect();
  return width > 0 && [top + 1, bottom - 1].every((y) => el.contains(document.elementFromPoint((left + right) / 2, y)));
}

// Put back: a copy of the page flies into its folder, which leans open and counts it. A folder out of sight, such as a
// phone's, rises at the foot for it.
async function flyHome(mine, d) {
  const folder = d.collection;
  if (!folder) return;
  let home = [...document.querySelectorAll('.td-kept .td-fold')].find(inView);
  // One not read in time rises by its name alone.
  const bare = () => ({ ...folder, count: null, papers: [] });
  const found = !home && await Promise.race([folderCounts.folderOf(mine.ctx, folder).catch(bare), pause(LATE).then(bare)]);
  let rise;
  if (found) {
    home = folderCard(found, { size: 'mid' });
    rise = h('div', { class: 'td-rise', 'aria-hidden': 'true', inert: true }, home);
    document.body.append(rise);
  }
  const page = mine.root.querySelector('.reader img');
  if (!home || !page || st !== mine) return rise?.remove();
  const a = page.getBoundingClientRect();
  const f = home.getBoundingClientRect();
  const wide = matchMedia('(width >= 700px)').matches;
  const copy = wide
    ? ghost(page.currentSrc || page.src, { left: a.right - 240, top: Math.max(70, f.top - 40) }, 220)
    : ghost(page.currentSrc || page.src, { left: a.left, top: Math.max(70, a.top) }, a.width);
  // With less motion the folder only shows its edge, and no copy stands over the page.
  if (!still()) document.body.append(copy);
  await motion.goHome([copy], () => home);
  copy.remove();
  // The count goes up where the folder stands.
  folderCounts.forget();
  folderCounts.folderOf(mine.ctx, folder).then((now) => {
    const count = home.querySelector('small');
    if (count && now?.count != null) count.textContent = words.papers(now.count);
  }, () => {});
  await pause(still() ? 900 : LATE);
  rise?.remove();
}

export async function restore() {
  const mine = st;
  // The bar, its menu and the notice all ask through here: one at a time.
  if (mine.restoring) return;
  const redraw = () => {
    // Not over the page that says the document is gone.
    if (st === mine && mine.root.querySelector('.docframe')) draw();
  };
  let ring;
  const busy = (on) => {
    mine.restoring = on;
    clearTimeout(ring);
    // A ring only where the answer takes a moment.
    if (on) ring = setTimeout(() => { mine.ringing = true; redraw(); }, 150);
    else {
      mine.ringing = false;
      redraw();
    }
  };
  const path = url();
  const doc = { title: mine.doc.title || mine.doc.file, collection: mine.doc.collection };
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
        mine.ctx.toast(words.failedPutBack(doc.title, said(e)), { kind: 'bad' });
        return await reloadRefused(mine, e);
      }
    }
    // Done: what is left is to show it.
    clearTimeout(ring);
    if (mine.ringing) {
      mine.ringing = false;
      redraw();
    }
    if (st === mine) await flyHome(mine, doc);
    folderCounts.forget();
    mine.ctx.toast(words.backOne(doc), { kind: 'ok' });
    mine.ctx.refreshMe();
    if (st === mine) await load();
    else elsewhere();
  } finally {
    busy(false);
    // The button pressed has gone with the Trash. Not on to one that acts, which a second Enter would press.
    if (st === mine && document.activeElement === document.body) document.getElementById('page')?.focus({ preventScroll: true });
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
  const title = d.title || d.file;
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + d.id,
    title: words.deleteTitle(title),
    body: going([{ ...d, ...d.trash, title }], { total: 1, waiting: 0, all: false }),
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
    else elsewhere();
    ctx.toast(deletedWords(gone, lost), { kind: 'ok' });
  } else if (failed && st === mine) await load();
}

export async function noDate() {
  const { api, refreshMe } = st.ctx;
  const doc = url();
  const path = url('/no-date');
  const mine = st;
  let wrote;
  const send = async (opts) => {
    ({ wrote } = await api.post(path, undefined, opts));
    // Sent and taken: what failed to come back is only the reading of it.
    return api.get(doc, opts).catch((e) => { throw Object.assign(e, { unanswered: true }); });
  };
  const done = (d) => saidSaved(mine, d, wrote, 'date');
  if (await save(null, null, send, (d) => !(d.status === 'needs' && d.fix === 'date'), done)) refreshMe();
}

// How often anything has been typed, to tell a box left as it was saved from one written in since.
let typings = 0;
addEventListener('input', () => typings++, true);

// The entry of a field that a save wrote. wrote is what its answer named: nothing where no answer came back.
const writtenBy = (doc, wrote, field) => doc.history?.find((e) => wrote?.includes(e.id) && e.field === field && e.can_undo);

// What tells, once a save is made, whether it answered a date that filed other papers along, and what takes that back.
export const asBefore = (doc) => ({ entries: new Set(doc.history.map((e) => e.id)), batch: doc.date_order?.batch });
function alongSince(mine, doc, before) {
  const undo = entriesSince(doc, before.entries, mine.ctx);
  return { undo, order: filedAlong(doc, before.batch, undo) };
}

// On a narrow window the details and the question are in sheets, which have no undo of their own but in a box.
const inSheet = (mine, el) => !el.matches('input, textarea, select') && [mine.sheet, mine.asking].some((s) => s?.panel.contains(el));

// Says what a save changed, with the Undo of just that. before: the document as asBefore() has it, where the save may
// have carried answers.
export function saidSaved(mine, doc, wrote, field, words, before) {
  const { ctx } = mine;
  const key = field === 'tags' ? 'tag' : field;
  const label = { title: 'Title', date: 'Date', collection: 'Collection' }[key] || byKey(ctx, key)?.name;
  const entry = writtenBy(doc, wrote, field);
  // A save that wrote nothing has nothing to say, unless the screen has words for it.
  const text = words?.(doc) || (entry && `${label} saved`);
  if (!text) return;
  const back = before && alongSince(mine, doc, before);
  if (back?.order) {
    sayAnswered(mine, text, {}, back);
    return;
  }
  const at = typings;
  // The title and the note keep the cursor once saved, and then have nothing of their own to undo.
  const untouched = (box) => typings === at && box.dataset?.field === field && box.value === (doc[field] || '');
  const boxed = ['title', 'note'].includes(field);
  const undo = async () => {
    // Pressed from the box itself, which the redraw leaves as it is under the cursor.
    const box = document.activeElement;
    const fromBox = boxed && untouched(box);
    await takeSaved(mine, entry.id, label, note);
    if (!fromBox || typings !== at) return;
    box.value = box.defaultValue = mine.doc[field] || '';
    box.fit?.();
  };
  const note = ctx.toast(text, { kind: 'ok', undo: entry && undo, undoFrom: (el) => (boxed && untouched(el)) || inSheet(mine, el) });
  if (field === 'date') offerOthers(mine, doc);
}

// A date put right the other way than its answer had it leaves those the answer filed along as they are: says so, and
// offers to take them back.
function offerOthers(mine, doc) {
  const { api, toast, refreshMe } = mine.ctx;
  if (!doc.date_order?.against) return;
  const fn = async () => {
    // As it is by now: the date may have been put back since, and then they stand.
    const now = await api.get(`/api/documents/${doc.id}`).catch((e) => e);
    if (now instanceof Error) return toast(`Not undone: ${said(now)}`, { kind: 'bad' });
    if (!now.date_order?.against) return toast('Nothing left to undo');
    const back = { undo: now.history.filter((e) => !e.undone).map((e) => e.id), order: { ...now.date_order, last: Infinity } };
    try {
      await takeOrder(back, doc.id);
    } catch (e) {
      const after = e.unanswered && back.order && await api.get(`/api/documents/${doc.id}`).catch(() => null);
      if (back.order && !(after && orderGone(back, after))) return toast(`Not undone: ${said(e)}`, { kind: 'bad' });
    }
    refreshMe();
    toast(othersBack(back.along, false) || 'Nothing left to undo');
    if (st?.id === mine.id) await load();
    return undefined;
  };
  toast(othersAgainst(doc.date_order), { action: { label: 'Take them back', fn } });
}

// Takes one saved change back, after the saves before it. The server refuses one that is already undone or that a
// later change replaced, and says no more than that it refused: the document tells which it was.
async function takeSaved(mine, entry, label, note) {
  const { api, toast, navigate, refreshMe } = mine.ctx;
  const path = `/api/history/${entry}/undo`;
  const at = `/api/documents/${encodeURIComponent(mine.id)}`;
  // now is the document as read after e, null where it could not be read.
  const refused = (e, now) => {
    const found = now?.history.find((x) => x.id === entry);
    if (!now || found?.can_undo) return toast(`Not undone: ${said(e)}`, { kind: 'bad' });
    note?.close();
    if (found?.undone) toast(label ? `“${label}” was already undone` : 'Already undone');
    else toast(`${label ? `“${label}”` : 'The document'} was changed since, so nothing was undone`, { kind: 'bad' });
  };
  if (st !== mine) {
    try {
      await api.post(path);
    } catch (e) {
      const now = await api.get(at).catch(() => null);
      // Only the answer was lost where the entry now reads as undone.
      if (!(e.unanswered && now?.history.some((x) => x.id === entry && x.undone))) return refused(e, now);
    }
    refreshMe();
    toast('Undone');
    if (st?.id === mine.id) await load();
    return;
  }
  let changed = false;
  const ok = await save(null, null, async (opts) => {
    let doc;
    try {
      doc = await api.post(path, undefined, opts);
    } catch (e) {
      if (e.status !== 400) throw e;
      changed = true;
      const now = await api.get(at, opts);
      refused(e, now);
      return now;
    }
    toast('Undone');
    // No document back: the undo applied and it is no longer ours to see.
    if (!doc && st === mine) {
      mine.drafts = {};
      navigate(libraryAddress());
    }
    return doc || mine.doc;
  }, (d) => d.history.some((h) => h.id === entry && h.undone));
  if (ok && changed) wroteNothing(mine);
  if (ok) refreshMe();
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
  let wrote;
  let before;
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
    before = asBefore(mine.doc);
    try {
      // Read when sent, after the person's own saves before it.
      const doc = await api.patch(path, { confirm: true, seen: seenIn(mine.ctx, mine.doc) }, opts);
      ({ wrote } = doc);
      return doc;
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
  // Found settled by a press whose answer was lost, there is nothing to compare with.
  const back = !changed && before && alongSince(mine, mine.doc, before);
  if (back?.order) {
    sayAnswered(mine, mine.doc.status === 'needs' ? '' : 'Marked as looking right', {}, back);
    return;
  }
  // Also left as it is when something else is now asked first, which the callout says.
  if (changed || mine.doc.status === 'needs') return;
  const entry = writtenBy(mine.doc, wrote, 'confirmed');
  toast('Marked as looking right', { undo: entry && (() => takeSaved(mine, entry.id)) });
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
  else {
    const order = sent ? filedAlong(mine.doc, ask.lost.batch, entries) : result.order;
    const given = sent ? arrived(mine.doc, ask.lost) : picks;
    if (settled) sayAnswered(mine, filed(title, given), given, { undo: entries, order });
    else if (order) sayAnswered(mine, '', {}, { undo: entries, order });
  }
  return !beaten;
}

// Says what an answer did, the papers it filed along included, with the Undo of all of it. text is empty for a document
// that still asks something. back: { undo, order } as file() has them.
function sayAnswered(mine, text, picks, back) {
  mine.ctx.toast(back.order ? saidWithOthers(text, picks, back.order) : text, {
    kind: 'ok', undo: back.undo.length > 0 && (() => takeAnswerBack(mine, back)), undoFrom: (el) => inSheet(mine, el),
  });
  if (!back.order && 'date' in picks) offerOthers(mine, mine.doc);
}

// Only the collection is changed, so that nothing else the document waits on is settled with it.
export async function chooseCollection(collection) {
  const mine = st;
  const title = mine.doc.title || mine.doc.file;
  const words = (doc) => doc.status !== 'needs' && filed(title, { collection });
  if (await patch({ collection }, 'collection', String(collection), undefined, words)) mine.ctx.refreshMe();
}

async function takeAnswerBack(mine, back) {
  const { api, toast, refreshMe } = mine.ctx;
  const all = async () => {
    if (back.order) await takeOrder(back, mine.doc.id);
    await takeBack(back.undo);
  };
  try {
    await all().catch(async (e) => {
      // With its answer lost, the document tells whether the papers filed along were taken back.
      const now = e.unanswered && back.order && await api.get(`/api/documents/${encodeURIComponent(mine.id)}`).catch(() => null);
      if (!now || !orderGone(back, now)) throw e;
      const left = back.undo.filter((id) => !now.history.some((x) => x.id === id && x.undone));
      back.undo.splice(0, back.undo.length, ...left);
      await all();
    });
  } catch (e) {
    const others = othersBack(back.along, false);
    back.along = null;
    // What is left to take back can be asked for again.
    toast(others ? `Not undone: ${said(e).replace(/\.?$/, '.')} ${others}` : `Not undone: ${said(e)}`, { kind: 'bad', undo: () => takeAnswerBack(mine, back) });
    if (others) refreshMe();
    if (st?.id === mine.id) await load();
    return;
  }
  refreshMe();
  const others = othersBack(back.along, true);
  toast(others ? `Undone. ${others}` : 'Undone');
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
