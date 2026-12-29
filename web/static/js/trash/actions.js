// What the Trash does: putting back, answering Claude, and deleting for good. Each sends, tells how it went, moves the
// focus on and brings the page up to date.
import { api } from '../api.js';
import { confirmStepUp } from '../stepup.js';
import { navigate } from '../router.js';
import { st, kept, key, load, redraw, may } from './state.js';
import * as words from './words.js';
import { where, stepBack } from './place.js';
import { releaseButtons } from './paper.js';
import * as motion from './motion.js';
import * as filed from './filed.js';
import { going } from './going.js';
import { placeOf, inSight, unmoved } from './tray.js';
import { folderEl, lower } from './folders.js';

// Requests on their way. They outlive the screen, so that coming back cannot delete what is being put back.
const busy = new Set();
const deciding = new Set();
export const RESTORING = 'Putting back, one moment';
export const restoring = (id) => busy.has(id);
export const onItsWay = (id) => busy.has(id) || deciding.has(id);
export const anyRestoring = () => busy.size > 0;
// A delete on its way, which outlives its dialog and the screen.
let deleting = false;
export const DELETING = 'Deleting…, one moment';
export const deletePending = () => deleting;
// One not answered in this time is given up on, so that it cannot hold up every other.
const TIMEOUT = 60_000;
const UNSURE = 'No answer came back, so it may or may not have been deleted.';
const ALREADY = 'Already deleted: the first try went through.';
// A hidden document answers as a deleted one does, and these words are true of both.
const NOT_HERE = 'This document is no longer here';
// What a gateway answers when it lost Archive's own answer, or gave up waiting for it.
const GATEWAY = [502, 503, 504];
const unanswered = (e) => !e.status || GATEWAY.includes(e.status);
// Whether a delete was refused for want of a document. One restored meanwhile is "not found" too, and is still here.
export const isGone = async (api, id, e) => e.status === 404 && api.get(`/api/documents/${id}`).then(() => false, (now) => now.status === 404);
export const deletedWords = (gone, lost, notHere = NOT_HERE) => (!gone ? 'Deleted for good' : lost ? ALREADY : notHere);

// Sends one delete, once. send(opts) hands opts to its request.
export async function sendDelete(token, send) {
  deleting = true;
  try {
    return await send({ headers: { 'X-Archive-Stepup': token }, timeout: TIMEOUT });
  } catch (e) {
    // The answer was lost on the way, and the server may have done it all the same.
    if (unanswered(e)) throw Object.assign(new Error(UNSURE), { lost: true });
    throw e;
  } finally {
    deleting = false;
  }
}

const papersIn = () => [...document.querySelectorAll('.td-p[data-id]')];
const nameOf = (el) => el?.querySelector('[data-role="name"]');
const focus = (el) => (el || document.querySelector('.td-page h1'))?.focus({ preventScroll: true });

// Takes the papers off the page: they fly home, the rest close up and the focus goes on. landed: called once nothing
// flies any more. alsoGone: papers that have left the Trash by another hand, which get no focus.
async function leave(ids, move, landed, alsoGone = []) {
  const mine = st;
  if (where().paper && ids.includes(where().paper)) {
    await stepBack();
    // It leaves from its place, so that there are never two of it.
    await motion.shrunk();
  }
  if (st !== mine) return;
  const order = papersIn().map((el) => Number(el.dataset.id));
  const gone = ids.map(placeOf).filter(Boolean);
  const at = document.activeElement;
  const first = order.findIndex((id) => ids.includes(id));
  // The bar of picked papers and the note over Claude's day go with the last of them. Safari gives a pressed button no
  // focus: it goes to the page.
  const held = at === document.body || at.id === 'page' || !at.isConnected || gone.some((el) => el.contains(at)) || at.closest('.td-picked, .td-daynote');
  // The reader is at a single paper in sight. Under Claude's question, or with picked papers, they may have swept the
  // tray elsewhere.
  const there = gone.length === 1 && inSight(gone[0], true);
  const run = gone[0]?.closest('.td-papers') && gone[0].closest('.td-run');
  const swept = run && run.scrollWidth > run.clientWidth;
  if (move) await move(gone);
  landed?.();
  if (st !== mine) return;
  mine.waiting -= mine.rows.filter((d) => ids.includes(d.id) && d.by_claude && !d.agreed_at).length;
  mine.rows = mine.rows.filter((d) => !ids.includes(d.id));
  mine.total = Math.max(mine.total - ids.length, mine.rows.length);
  ids.forEach((id) => kept.picked.delete(id));
  // With none of the listed ones left, there is nothing to show until those beyond them come.
  if (!mine.rows.length && mine.total) {
    mine.phase = 'loading';
    await load();
  } else redraw();
  if (held && !where().paper) {
    const stays = (id) => !ids.includes(id) && !alsoGone.includes(id);
    // A search may have hidden all that left: then the first on screen.
    const next = first < 0 ? papersIn().map((el) => Number(el.dataset.id)).find(stays)
      : order.slice(first).find(stays) ?? order.slice(0, first).reverse().find(stays);
    let to = placeOf(next);
    // From a swept tray to Claude's paper under it, the page would jump.
    if (swept && !to?.closest('.td-papers')) to = [...document.querySelectorAll('.td-papers .td-p[data-id]')].filter((el) => inSight(el)).pop() ?? to;
    focus(nameOf(there ? to : unmoved(to)));
  }
  // The mark is of what was listed, which has just changed; and more may have been waiting beyond it.
  await load();
}

// On a phone the messages stand where Claude's answers can be: they keep above them for as long as they would
// cover them, the page scrolling under them as it may.
let keeping = false;
function keepClear() {
  const stack = document.querySelector('.toasts');
  if (keeping || !stack || matchMedia('(width >= 700px)').matches) return;
  keeping = true;
  const step = () => {
    const box = stack.getBoundingClientRect();
    const had = parseFloat(stack.style.marginBottom) || 0;
    const bottom = box.bottom + had;
    let lift = 0;
    // The files being added stay for long, and keep their place.
    const speaks = stack.querySelector('.toast:not(.tray)');
    if (speaks && document.querySelector('.td-page') && !document.querySelector('.overlay')) {
      const answers = [...document.querySelectorAll('.td-opts')].map((el) => el.getBoundingClientRect());
      // The lowest first: clear of it, a message may still lie over one higher up.
      for (const a of answers.sort((x, y) => y.top - x.top)) {
        if (a.height && bottom - lift > a.top && bottom - lift - box.height < a.bottom) lift = bottom - a.top + 8;
      }
    }
    const value = box.height && lift ? `${lift}px` : '';
    if (stack.style.marginBottom !== value) stack.style.marginBottom = value;
    if (speaks) return void requestAnimationFrame(step);
    keeping = false;
  };
  step();
}

const flyHome = (els) => motion.goHome(els, (el) => {
  const d = st.rows.find((r) => r.id === Number(el.dataset.id));
  return d && folderEl(key(d));
}).then(lower);

// One at a time; a paper already on its way is left to the request that has it.
export async function putBack(ids) {
  const mine = st;
  const { ctx } = mine;
  const todo = mine.rows.filter((d) => ids.includes(d.id) && !onItsWay(d.id));
  if (!todo.length) return;
  todo.forEach((d) => busy.add(d.id));
  redraw();
  const done = [];
  // Someone else put these back, or deleted them for good.
  const gone = [];
  let error;
  for (const d of todo) {
    try {
      await ctx.api.post(`/api/documents/${d.id}/restore`, undefined, { timeout: TIMEOUT });
      done.push(d);
    } catch (e) {
      // A lost answer may have been a yes.
      const now = e.unanswered && await ctx.api.get(`/api/documents/${d.id}`).catch(() => null);
      if (now && !now.in_trash) done.push(d);
      else if (e.status === 404) gone.push(d);
      else error = e;
    }
  }
  todo.forEach((d) => busy.delete(d.id));
  if (done.length) ctx.refreshMe();
  if (error) releaseButtons();
  const reason = error && !unanswered(error) && !error.unanswered ? error.message : '';
  const left = gone.map((d) => d.title);
  let told = false;
  const tell = () => {
    if (told) return;
    told = true;
    // Picked papers that were not asked for, or did not come back, keep the picking on.
    if (!error && done.length && [...kept.picked].every((id) => [...done, ...gone].some((d) => d.id === id))) kept.picking = false;
    // The folders count a paper once it is in.
    if (done.length) filed.forget();
    if (error) {
      const failed = todo.length > 1 ? words.someBack(done.length, todo.length, reason) : words.failedPutBack(todo[0].title, reason);
      ctx.toast(words.withGone(failed, left), { kind: 'bad' });
    } else if (!done.length) {
      ctx.toast(words.wasGone(left), { kind: '' });
    } else {
      const open = todo.length === 1 && ctx.can('view') && { label: 'Open', fn: () => navigate(`#/doc/${done[0].id}`) };
      const said = done.length > 1 ? words.backMany(done) : words.backOne(done[0]);
      ctx.toast(words.withGone(said, left), { kind: 'ok', ...(open && { action: open }) });
    }
    keepClear();
  };
  gone.forEach((d) => kept.picked.delete(d.id));
  // Where nothing flies it is said at once; else once the paper has landed, also if the page has been left.
  if (!done.length || st !== mine) tell();
  if (!st) return;
  // The Trash was opened again while this ran: its list may still hold what has now left.
  if (st !== mine) {
    redraw();
    if (done.length) await load();
    return;
  }
  redraw();
  if (done.length) {
    await leave(done.map((d) => d.id), flyHome, tell, gone.map((d) => d.id));
    tell();
  }
  // Someone else got there first: show what is really in the Trash. A grown paper that was named as gone is closed
  // first, or the page would say a second time that it is not there.
  if (st === mine && gone.length) {
    if (gone.some((d) => d.id === where().paper)) await stepBack();
    await load();
  }
}

// from: what the answer is given from, where no Trash is on screen: { ctx, papers }.
const here = () => ({ ctx: st.ctx, papers: st.rows, listed: true });

// How these papers stand now, or null where that cannot be read. The Trash reads its list; a document's page its own
// paper, which someone who may only throw away may read, and the list not.
async function look(todo, from) {
  if (from.listed) return api.get('/api/trash').then((list) => list.documents, () => null);
  const rows = await Promise.all(todo.map((id) => api.get(`/api/documents/${id}`).then(
    (d) => d.in_trash && { ...d.trash, id, title: d.title || d.file },
    (e) => (e.status === 404 ? false : null))));
  return rows.includes(null) ? null : rows.filter(Boolean);
}

// Brings what shows the papers up to date, or has the screen on show do so.
async function refreshed() {
  if (!st) return dispatchEvent(new CustomEvent('archive:uploaded'));
  await load();
  redraw();
}

async function decide(path, todo) {
  todo.forEach((id) => deciding.add(id));
  redraw();
  try {
    return await api.post(path, { ids: todo }, { timeout: TIMEOUT });
  } finally {
    todo.forEach((id) => deciding.delete(id));
  }
}

export async function agree(ids, from = here()) {
  const { ctx } = from;
  const todo = ids.filter((id) => !onItsWay(id));
  if (!todo.length) return;
  const mine = st;
  const focused = document.activeElement?.closest?.('.td-note');
  const named = (list) => from.papers.filter((d) => list.includes(d.id));
  let done;
  let goes;
  let lost = false;
  try {
    ({ ids: done, goes_at: goes } = await decide('/api/trash/agree', todo));
  } catch (e) {
    if (!unanswered(e)) {
      redraw();
      ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
      return;
    }
    lost = true;
  }
  ctx.refreshMe();
  if (lost) {
    const rows = await look(todo, from);
    await refreshed();
    if (!rows) {
      ctx.toast(words.yesUnheard(), { kind: 'bad' });
      return;
    }
    const now = rows.filter((d) => todo.includes(d.id) && d.agreed_at);
    const undo = may('trash', ctx) && { undo: () => askAgain(now.map((d) => d.id), from) };
    if (now.length) ctx.toast(words.goesOn(now, now[0].goes_at), { kind: 'ok', ...undo });
    else if (rows.some((d) => todo.includes(d.id))) ctx.toast(words.STILL_ASKS, { kind: 'bad' });
    else ctx.toast(words.wasGone(named(todo).map((d) => d.title)), { kind: '' });
    return;
  }
  const skipped = todo.length - done.length;
  const stepped = st && st === mine ? done.map(placeOf) : [];
  if (done.length) {
    const said = skipped ? `${words.goesSome(done.length, goes)}. ${words.decidedOn(skipped)}` : words.goesOn(named(done), goes);
    ctx.toast(said, { kind: 'ok', ...(may('trash', ctx) && { undo: () => askAgain(done, from) }) });
  } else ctx.toast(words.decidedOn(skipped), { kind: '' });
  await motion.step(stepped, refreshed);
  if (focused && st && st === mine && !where().paper) focus(nameOf(placeOf(done[0])) || nameOf(papersIn()[0]));
}

export async function askAgain(ids, from = here()) {
  const { ctx } = from;
  const todo = ids.filter((id) => !onItsWay(id));
  if (!todo.length) return;
  const titles = new Map(from.papers.map((d) => [d.id, d.title]));
  let done = [];
  let lost = false;
  try {
    ({ ids: done } = await decide('/api/trash/ask-again', todo));
  } catch (e) {
    if (!unanswered(e)) {
      redraw();
      ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
      return;
    }
    lost = true;
  }
  ctx.refreshMe();
  // What the answer does not name may have been deleted, or put back, meanwhile.
  const rest = todo.filter((id) => !done.includes(id));
  const now = rest.length ? await look(rest, from) : [];
  await refreshed();
  if (!now && !done.length) {
    // Where nothing was heard, the yes may still stand.
    if (lost) ctx.toast(words.mayStillGo(todo.length), { kind: 'bad' });
    else ctx.toast(words.decidedOn(todo.length), { kind: '' });
    return;
  }
  const rows = new Map((now || []).map((d) => [d.id, d]));
  const gone = now ? rest.filter((id) => !rows.has(id)) : [];
  const agreed = rest.filter((id) => rows.get(id)?.agreed_at);
  const back = done.length + rest.length - gone.length - agreed.length;
  const titlesOf = gone.map((id) => titles.get(id) || 'That paper');
  if (back) ctx.toast(words.withGone(words.QUESTION_BACK, titlesOf), { kind: 'ok' });
  else if (gone.length) ctx.toast(words.wasGone(titlesOf), { kind: '' });
  else if (agreed.length) ctx.toast(lost ? words.stillGoes(rows.get(agreed[0]).goes_at) : words.decidedOn(agreed.length), { kind: 'bad' });
  else ctx.toast(words.STILL_ASKS, { kind: 'bad' });
  if (st && back && !where().paper) focus(nameOf(todo.map(placeOf).find(Boolean)));
}

export async function remove(id) {
  const mine = st;
  const { ctx } = mine;
  const row = mine.rows.find((d) => d.id === id);
  if (deleting) return ctx.toast(DELETING);
  if (!row || mine.asking || busy.has(id)) return;
  mine.asking = true;
  let lost = false;
  let gone = false;
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + id,
    title: words.deleteTitle(row.title),
    body: going([row], { total: 1, waiting: 0, all: false }),
    run: async (token) => {
      if (busy.has(id)) throw new Error(RESTORING);
      try {
        await sendDelete(token, (opts) => ctx.api.del(`/api/documents/${id}`, undefined, opts));
      } catch (e) {
        gone = await isGone(ctx.api, id, e);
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
  filed.forget();
  ctx.toast(deletedWords(gone, lost, words.NO_PAPER), { kind: 'ok' });
  if (st === mine) await leave([id], motion.drift);
  // Another visit to the Trash may still list it.
  else if (st) await load();
}

// since says why the question is being asked a second time; lost, that a try before it was never answered.
export async function empty(since, lost = false) {
  const mine = st;
  const { ctx } = mine;
  if (deleting) return ctx.toast(DELETING);
  if (mine.asking || busy.size) return;
  mine.asking = true;
  const { total: n, seen, waiting } = mine;
  let deleted = n;
  let changed = false;
  let dismissed = false;
  const done = await confirmStepUp(ctx, {
    action: 'empty_trash',
    title: words.deleteAllTitle(n),
    what: since,
    body: going(mine.rows, { total: n, waiting, all: true }),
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
    const told = lost ? words.NOTHING_MORE : words.NOTHING_DELETED;
    if (listed && !dismissed && st === mine && mine.total && !busy.size) await empty(told, lost);
    else ctx.toast(told, { kind: 'bad' });
  } else if (done) {
    filed.forget();
    if (st === mine) await motion.drift(papersIn());
    // None may mean an earlier try deleted them, or that they were put back: only this much is known.
    ctx.toast(words.deleted(deleted), { kind: 'ok' });
    ctx.refreshMe();
    if (st) await load();
  }
}
