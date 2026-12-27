// What was changed, by Claude and by people in Settings, each with Undo. Names in it come from documents, so
// they are only ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { when } from '../common.js';
import { act, load } from '../activity.js';
import { lossLines, seesTrash } from '../settings/attribute-delete.js';
import { changes, restPress, takeUp } from '../settings/reprocess.js';
import { dialog, submitter } from '../settings/ui.js';
import { A } from './ui.js';

const plural = (n) => (n === 1 ? '1 document' : `${n} documents`);

// The lists, each read a page at a time: what to ask the server for, what it answers with and the heading.
export const LISTS = [
  { asks: 'claude', answers: 'claude', heading: 'Changed by Claude' },
  { asks: 'edits', answers: 'claude_edits', heading: 'Details edited by Claude' },
  { asks: 'people', answers: 'people', heading: 'Changed in Settings' },
];

export function changedByClaude({ asks, answers, heading }) {
  const changed = A.st.data[answers];
  if (!changed) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, heading),
    changed.rows.length ? h('div', { class: 'card list-card' }, changed.rows.map(row)) : null,
    pages(asks, changed.more));
}

function pages(asks, more) {
  const page = A.st.pages[asks] || 0;
  if (!page && !more) return null;
  const turn = (to, act, label) => h('button', { type: 'button', class: 'btn small', 'data-act': act,
    onclick: (e) => busy(e.currentTarget, () => { A.st.pages[asks] = to; return load(); }) }, label);
  const el = h('p', { class: 'changed-pages' }, page > 0 && turn(page - 1, 'newer', 'Newer'), more && turn(page + 1, 'older', 'Older'));
  el.dataset.key = 'pages';
  el.dataset.as = JSON.stringify([page, more]);
  return el;
}

function row(r) {
  // A count of none may stand for one that is only in the Trash, which not every reader is told.
  const again = r.again || [];
  // Where no price is known, the tokens it would still send stand in for one.
  const tokens = again.filter((a) => !a.known && a.rest).map((a) => `${a.do === 'retry' ? 'Trying again' : 'Carrying on'} would send about ${a.rest} more`);
  const about = [r.documents ? plural(r.documents) : seesTrash(A.st.ctx) && 'No documents', when(r.at), r.who,
    again.some((a) => a.do === 'carry_on') && 'Stopped', again.some((a) => a.do === 'retry') && 'Some got no answer', ...tokens,
    r.replaced && 'Changed since',
    r.undo && A.st.reach.has(r.id) && 'Some documents are not yours to change'].filter(Boolean).join(' · ');
  const what = `changed-${r.id}`;
  const el = h('div', { class: 'li col changed' },
    h('div', { class: 'grow' }, h('div', { class: 't', id: what }, h('bdi', null, r.what)), h('div', { class: 's' }, about)),
    (r.run || r.undo || r.undone) && h('div', { class: 'acts' },
      again.map((a) => h('button', { type: 'button', class: 'btn small', 'data-act': `${a.do}-${a.id}`, 'aria-describedby': what, onclick: (e) => busy(e.currentTarget, () => carry(r, a)) },
        restPress(`${a.do === 'retry' ? 'Try those again' : 'Carry on'}${again.length > 1 ? `: ${a.name}` : ''}`, a))),
      r.run && (r.documents || !again.length) && h('button', { type: 'button', class: 'btn small ghost', 'data-act': 'see', 'aria-describedby': what, onclick: (e) => busy(e.currentTarget, () => see(r)) }, 'See what changed'),
      r.undo
        ? h('button', { type: 'button', class: 'btn small', 'data-act': 'undo', 'aria-describedby': what, onclick: (e) => busy(e.currentTarget, () => undo(r)) }, 'Undo')
        // Takes the keyboard from the button it replaces.
        : r.undone && h('span', { class: 'fn t2', 'data-act': 'undo', tabindex: '-1' }, 'Undone')));
  el.dataset.as = JSON.stringify([r.what, about, r.undo, r.undone, again]);
  return el;
}

// The message said last, which the next one takes the place of.
let told;

// It stays until dismissed: the row it was pressed in may be gone, and this says where the run is followed.
function goesOn(ctx, words) {
  told?.close();
  const may = ctx.can('manage_settings');
  const lead = may ? `${words}. Follow it in ` : `${words}.`;
  const mine = ctx.toast(may ? `${lead}Classification rules` : lead, { kind: 'ok', sticky: true, dismiss: () => {} });
  told = mine;
  if (!may) return;
  // A message takes only words, so the link is put into the newest box.
  const msg = [...document.querySelectorAll('.toasts > .toast.running:not(.tray, .leaving)')].at(-1)?.querySelector('.msg');
  msg?.replaceChildren(lead, h('a', { href: '#/settings/rules', onclick: () => mine.close() }, 'Classification rules'));
}

async function carry(r, a) {
  const { ctx } = A.st;
  const rowsNow = () => [...document.querySelectorAll('.li.changed')];
  const at = rowsNow().findIndex((el) => el.dataset.key === r.id);
  const pressed = `${a.do}-${a.id}`;
  // Where the row goes as the list is drawn anew, the keyboard in it would be put on another change's button.
  // It leaves before the press is sent, since the list is also read by the clock, and again for one who went back.
  const letGo = () => { if (document.activeElement?.closest('.li.changed')?.dataset.key === r.id) document.activeElement.blur(); };
  letGo();
  const went = await takeUp(ctx, a.id, a.do === 'retry' ? 'retry' : 'carry-on', { rest: a.rest });
  letGo();
  await load();
  if (went) goesOn(ctx, a.do === 'retry' ? 'Trying those again' : 'Carrying on');
  // Back on the button where it is still there, else on what is named where it was.
  if (!A.st || (document.activeElement && document.activeElement !== document.body)) return;
  const rows = rowsNow();
  const same = rows.find((el) => el.dataset.key === r.id);
  const button = same?.querySelector(`[data-act="${pressed}"]`);
  const target = button || (same || rows[Math.min(at, rows.length - 1)])?.querySelector('.t') || document.querySelector('#page h1');
  if (!target) return;
  if (!button) target.tabIndex = -1;
  target.focus({ preventScroll: true });
}

// Every document of the run, where the page that started it shows the first few. Its own Undo says what came back.
function see(r) {
  const { ctx } = A.st;
  return changes(ctx, r.run, { all: true, onUndone: () => readAgain(ctx).then(load) });
}

function undo(r) {
  const { ctx } = A.st;
  return act(ctx.api.post(r.undo).then((out) => undone(ctx, r, out), (e) => {
    // It deletes something documents carry: nothing is sent again until that has been shown.
    if (!e.impact) throw e;
    if (A.st) ask(r, e.impact);
  }));
}

// Said and read again even where the person has left Activity, whose own state is then gone.
async function undone(ctx, r, out) {
  if (out?.out_of_reach) A.st?.reach.add(r.id);
  ctx.toast(said(r, out), { kind: 'ok' });
  await readAgain(ctx);
}

async function readAgain(ctx) {
  // Names, filters and menus come from the attributes, which may have changed; a failure here says nothing of the undo.
  await ctx.refreshMe().catch(() => {});
  // That redraws the frame, so its count has to be said again.
  if (A.st) A.st.waiting = null;
}

function ask(r, impact) {
  const { ctx } = A.st;
  const lines = lossLines(ctx, impact, { word: (one) => (one ? 'value in it' : 'values in it'), noun: 'value' });
  const desc = `${r.what}. Undoing that deletes it, and clears it from its documents, which keep everything else.`;
  dialog(ctx, { title: 'Undo and delete?', desc }, (close) => {
    const { note, btn } = submitter('Delete', async () => {
      const out = await ctx.api.post(r.undo, { confirm: true });
      close();
      await undone(ctx, r, out);
      await load();
      return true;
    }, { danger: true });
    return {
      body: [h('div', { class: 'impact' }, lines), h('p', { class: 'hint' }, 'You can undo this in Activity for 30 days.'), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

// A list change says for itself what came back; an edit to documents answers with counts.
function said(r, out) {
  if (out?.message) return out.message;
  // One entry of one document's history answers with that document.
  const count = out?.count ?? 1;
  const skipped = (out?.skipped || []).filter((s) => s.why !== 'already restored');
  const since = skipped.filter((s) => s.why === 'a later change replaced this one').length;
  const other = skipped.length - since;
  return [
    // Somebody with limited sight is not told of the others, which may have been put back.
    !count ? `Nothing ${out?.unseen ? 'you can see ' : ''}was put back` : r.trash ? `Brought back ${plural(count)} from Trash` : `Put back ${plural(count)}${out?.unseen ? ', and any in collections you can’t see' : ''}`,
    since && (since === 1 ? '1 has a later change, which stays' : `${since} have later changes, which stay`),
    // A run may have put the rest of such a document back.
    other && `${other} could not be put back${r.run ? ' in full' : ''}`,
  ].filter(Boolean).join('. ');
}
