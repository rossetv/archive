// What can be done with a change, made by Claude or by a person in Settings. Names in it come from documents, so
// they are only ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { load, redraw } from '../activity.js';
import { lossLines } from '../settings/attribute-delete.js';
import { restPress, takeUp } from '../settings/reprocess.js';
import { dialog, submitter } from '../settings/ui.js';
import { BOTH_BACK } from '../trash/words.js';
import { grow, shrink } from './grow.js';
import { seeLine } from './line.js';
import { sheet } from './things.js';
import { A, guarded } from './ui.js';

const plural = (n) => (n === 1 ? '1 paper' : `${n} papers`);

// What is left to take up in a run.
export function stops(r) {
  const again = r.again || [];
  return [again.some((a) => a.do === 'carry_on') && 'Stopped', again.some((a) => a.do === 'retry') && 'Some got no answer'].filter(Boolean);
}

// What an undo was refused with, or lost, for as long as the change stays as it was.
const refusals = () => (A.st.refused ??= new Map());
const outOfReach = () => (A.st.reach ??= new Set());
function refusalOf(r) {
  const said = refusals().get(r.id);
  return said?.of === JSON.stringify(r) ? said : null;
}

// A held key must not go on to what takes the button's place, or pay for another go.
const once = (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); };
const button = (label, more, ...inside) => h('button', { type: 'button', onkeydown: once, ...more, class: ['dk-nb', more.class] }, inside, label);
// Where its button stood; it takes the keyboard from it.
const stays = (r, words, cls) => h('div', { class: ['dk-gone', cls], 'data-act': 'undo', 'data-f': `n-${r.id}`, tabindex: '-1' }, words);
// A known price is a guess, as Settings says it; with none, rest counts tokens.
const price = (label, run) => (run.known ? restPress(label, run) : run.rest ? `${label} · ${run.rest}` : label);
export const noteEl = (r) => document.querySelector(`${A.st?.grown.length ? '.dk-open:not(.leaving) ' : ''}[data-change="${CSS.escape(r.id)}"]`);

// What stands at the foot of a change's note: els, and what they were drawn from besides the change.
export function acts(r) {
  const refused = r.undo && !r.undone ? refusalOf(r) : null;
  const unreachable = Boolean(r.undo && outOfReach().has(r.id));
  const again = r.again || [];
  const els = [];
  for (const a of again) {
    const label = price(`${a.do === 'retry' ? 'Try those again' : 'Carry on'}${again.length > 1 ? `: ${a.name}` : ''}`, a);
    els.push(button(label, { class: 'strong', 'data-act': `${a.do}-${a.id}`, 'data-f': `go-${r.id}-${a.do}-${a.id}`, 'aria-label': `${label}: ${r.what}`, onclick: guarded((e) => busy(e.currentTarget, () => carry(r, a))) }));
  }
  // A choice between scans is seen on the paper kept; its sheet is only for why it can't be undone.
  if (!(r.scan && r.undo) && (r.see || (r.run && (r.documents || !again.length)))) {
    els.push(button('See changes', { 'data-act': 'see', 'data-f': `s-${r.first}`, 'aria-label': `See what changed: ${r.what}`, onclick: (e) => { const from = e.currentTarget.closest('.dk-note'); return busy(e.currentTarget, () => (r.run ? see(r, from) : seeLine(r, from))); } }));
  }
  if (r.scan) els.push(h('a', { class: 'dk-nb', href: `#/doc/${r.scan}`, 'data-act': 'scan', 'data-f': `k-${r.first}`, 'aria-label': `See the scan: ${r.what}` }, 'See the scan'));
  if (r.undone) els.push(stays(r, 'Undone'));
  else if (refused && !refused.lost) els.push(stays(r, refused.words, 'dk-stays'));
  else if (unreachable) els.push(stays(r, 'Some papers are not yours to change', 'dk-stays'));
  // Several are taken back where what each did can be read first.
  else if (r.undo && !(r.changes > 1)) {
    // With no answer it may still be there to undo, so the button stays under what was said.
    if (refused) els.push(h('div', { class: 'dk-gone dk-stays', role: 'status' }, refused.words));
    els.push(button('Undo', { 'data-act': 'undo', 'data-f': `n-${r.id}`, 'aria-label': `Undo: ${r.what}`, onclick: guarded((e) => { const from = e.currentTarget.closest('.dk-note'); return busy(e.currentTarget, () => undo(r, from)); }) }, icon('undo', 's')));
  } else if (r.replaced && !r.undo) els.push(stays(r, 'Changed since', 'dk-stays'));
  return { els, state: [refused?.words, refused?.lost, unreachable] };
}

// The message said last, which the next one takes the place of.
let last;

// It stays until dismissed: the note it was pressed on may be gone, and this says where the run is followed.
function goesOn(ctx, words) {
  last?.close();
  const may = ctx.can('manage_settings');
  const lead = may ? `${words}. Follow it in ` : `${words}.`;
  const mine = ctx.toast(may ? `${lead}Filing` : lead, { kind: 'ok', sticky: true, dismiss: () => {} });
  last = mine;
  if (!may) return;
  // A message takes only words, so the link is put into the newest box.
  const msg = [...document.querySelectorAll('.toasts > .toast.running:not(.tray, .leaving)')].at(-1)?.querySelector('.msg');
  msg?.replaceChildren(lead, h('a', { href: '#/settings/rules', onclick: () => mine.close() }, 'Filing'));
}

async function carry(r, a) {
  const { ctx } = A.st;
  const rowsNow = () => [...(A.st?.grown.at(-1)?.box ?? document).querySelectorAll('[data-change]')];
  const at = rowsNow().findIndex((el) => el.dataset.change === r.id);
  const pressed = `${a.do}-${a.id}`;
  // Where the note goes as the list is drawn anew, the keyboard in it would be put on another change's button.
  // It leaves before the press is sent, since the list is also read by the clock, and again for one who went back.
  const letGo = () => { if (document.activeElement?.closest('[data-change]')?.dataset.change === r.id) document.activeElement.blur(); };
  letGo();
  const went = await takeUp(ctx, a.id, a.do === 'retry' ? 'retry' : 'carry-on', { rest: a.rest });
  letGo();
  if (went) A.st?.refused?.clear();
  await load();
  if (went) goesOn(ctx, a.do === 'retry' ? 'Trying those again' : 'Carrying on');
  // Back on the button where it is still there, else on what is named where it was.
  if (!A.st || (document.activeElement && document.activeElement !== document.body)) return;
  const rows = rowsNow();
  const same = rows.find((el) => el.dataset.change === r.id);
  const kept = same?.querySelector(`[data-act="${pressed}"]`);
  const target = kept || (same || rows[Math.min(at, rows.length - 1)])?.querySelector('.what') || document.querySelector('#page h1');
  if (!target) return;
  if (!kept) target.tabIndex = -1;
  target.focus({ preventScroll: true });
}

async function undo(r, from) {
  const { ctx } = A.st;
  try {
    const out = await ctx.api.post(r.undo);
    await undone(ctx, r, out);
    await load();
  } catch (e) {
    // It deletes something documents carry: nothing is sent again until that has been shown.
    if (e.impact) {
      if (A.st) ask(r, e.impact, from);
      return;
    }
    ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
    if (!A.st) return;
    const no = [403, 404, 409].includes(e.status);
    refusals().set(r.id, { words: e.message || 'Something went wrong', lost: !no, of: JSON.stringify(r) });
    // It may have changed all the same; the button's words and the keyboard follow either way.
    await load();
    redraw();
  }
}

// Said and read again even where the person has left Activity, whose own state is then gone.
async function undone(ctx, r, out) {
  if (A.st) {
    A.st.refused?.clear();
    if (out?.out_of_reach) outOfReach().add(r.id);
  }
  ctx.toast(told(r, out), { kind: 'ok' });
  await readAgain(ctx);
}

export async function readAgain(ctx) {
  // Names, filters and menus come from the attributes, which may have changed; a failure here says nothing of the undo.
  await ctx.refreshMe().catch(() => {});
  // That redraws the frame, so its count has to be said again.
  if (A.st) A.st.waiting = null;
}

// Grows a sheet from the note it was asked from, and takes it back there as it closes.
export function fromNote(handle, find) {
  const panel = handle.panel;
  const view = { box: panel, dim: panel.previousElementSibling, layer: panel.parentElement };
  grow(view, find());
  return () => shrink(view, find());
}

// then runs in place of what follows an undo from a note, given the server's answer; others is how many more
// changes the same press takes back; body goes with the confirmation; failed takes what was refused because
// something changed.
export function ask(r, impact, from, { then, others = 0, body, failed } = {}) {
  const { ctx } = A.st;
  const find = () => (from?.isConnected ? from : noteEl(r));
  const lines = lossLines(ctx, impact, { word: (one) => (one ? 'value in it' : 'values in it'), noun: 'value' });
  let back;
  let cancel;
  const handle = dialog(ctx, { title: 'Undo and delete?', desc: h('bdi', null, r.what), onClose: () => back?.() }, (close) => {
    const { note, btn } = submitter(others ? 'Delete, and undo the rest' : 'Delete', async () => {
      let out;
      try {
        out = await ctx.api.post(r.undo, { ...body, confirm: true });
      } catch (e) {
        if (!failed || e.status !== 409 || e.impact) throw e;
        close();
        await failed(e);
        return true;
      }
      close();
      if (then) { await then(out); return true; }
      await undone(ctx, r, out);
      await load();
      return true;
    }, { danger: true });
    cancel = h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel');
    return {
      body: [h('p', null, 'Undoing that deletes it, and clears it from its papers, which keep everything else.'),
        h('div', { class: 'impact' }, lines), others > 0 && h('p', null, others === 1 ? 'The other change is taken back too.' : `The other ${others} changes are taken back too.`), h('p', { class: 'hint' }, 'You can undo this in Activity for 30 days.'), note],
      foot: [cancel, btn],
    };
  });
  const tone = [...(find()?.classList ?? [])].find((c) => c.startsWith('dk-tone-')) ?? 'dk-tone-instruction';
  handle.panel.classList.add('dk-noted', tone);
  back = fromNote(handle, find);
  cancel.focus({ preventScroll: true });
}

// A list change says for itself what came back; an edit to documents answers with counts.
export function told(r, out) {
  if (out?.message) return out.message;
  if (r.scan) return BOTH_BACK;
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

/* ---------- what a run changed ---------- */

const side = (text, was) => (!text ? h('span', null, 'Nothing') : was ? h('s', null, text) : h('b', null, text));
export const listed = (doc, close) => h('li', null,
  h('span', { class: 'dk-mini' }, sheet({ id: doc.id }, { width: 34 })),
  h('a', { href: `#/doc/${doc.id}`, onclick: close }, h('bdi', null, doc.title || 'Untitled')),
  h('span', { class: 'dk-ba' }, doc.changes.map((c) => h('span', null,
    h('small', null, h('bdi', null, c.detail)), h('span', { class: 'vh' }, 'was '), side(c.before, true),
    h('span', { 'aria-hidden': 'true' }, ' → '), h('span', { class: 'vh' }, ', now '), side(c.after)))));

// Every document of the run, where the page that started it shows the first few, with the one Undo for all of them
// and those of its press.
async function see(r, from) {
  const { ctx } = A.st;
  const page = (after) => ctx.api.get(`/api/reprocess/${r.run}/changes?limit=50${after ? `&after=${encodeURIComponent(after)}` : ''}`);
  let runs;
  let first;
  try {
    [{ runs }, first] = await Promise.all([ctx.api.get('/api/reprocess'), page()]);
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
    return;
  }
  if (!A.st) return;
  const find = () => (from?.isConnected ? from : noteEl(r));
  const run = runs.find((x) => x.id === r.run);
  const batch = run ? [run, ...runs.filter((x) => run.together.includes(x.id))] : [];
  const total = Math.max(0, ...batch.map((x) => (x.state === 'ended' ? x.documents : x.done)));
  const none = first.unseen && !first.changed;
  const count = none ? '' : total ? `${first.changed} of ${total} changed` : `${plural(first.changed)} changed`;
  let handle;
  let back;
  const close = () => handle.close();
  const list = h('ul', { class: 'changes' }, first.documents.map((d) => listed(d, close)));
  let { next } = first;
  const more = h('button', {
    type: 'button', class: 'btn small dk-moreb', hidden: !next,
    onclick: (e) => busy(e.currentTarget, async () => {
      try {
        const got = await page(next);
        next = got.next;
        const rows = got.documents.map((d) => listed(d, close));
        list.append(...rows);
        more.hidden = !next;
        if (rows.length) { rows[0].tabIndex = -1; rows[0].focus(); }
      } catch (err) {
        ctx.toast(err.message, { kind: 'bad' });
      }
    }),
  }, 'Show more');
  const undoAll = run?.can.includes('undo') && h('button', {
    type: 'button', class: 'btn undo-all',
    onclick: () => busy(undoAll, async () => {
      try {
        const out = await ctx.api.post(`/api/reprocess/${r.run}/undo`);
        close();
        await undone(ctx, r, out);
        await load();
      } catch (e) {
        if (e.status === 403) { undoAll.replaceWith(h('span', { class: 't2' }, 'Some papers are not yours to change')); return; }
        ctx.toast(e.message, { kind: 'bad' });
        await load();
      }
    }),
  }, icon('undo', 's'), 'Undo all');
  const again = r.again || [];
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'dk-runhead' }, h('h2', null, h('bdi', null, r.what)), h('p', { class: 'dk-why' }, [count, ...stops(r)].filter(Boolean).join('. ')),
      h('button', { type: 'button', class: 'icon-btn dk-x', 'aria-label': 'Close', onclick: close }, icon('close'))),
    h('div', { class: 'dk-runbody' },
      first.documents.length ? list : h('p', { class: 'hint' }, none ? 'Nothing you can see changed.' : 'Nothing changed.'),
      more, first.unseen && h('p', { class: 'hint' }, 'There may be more in collections you can’t see.')),
    h('div', { class: 'dk-runfoot' },
      from?.closest('.of-lately') && h('button', { type: 'button', class: 'btn ghost', onclick: close }, icon('chevron-left', 's'), 'Back to lately'),
      h('span'),
      ...again.map((a) => h('button', { type: 'button', class: 'btn primary', onclick: () => { close(); carry(r, a); } },
        price(`${a.do === 'retry' ? 'Try those again' : 'Carry on'}${again.length > 1 ? `: ${a.name}` : ''}`, a))),
      undoAll));
  handle = ctx.sheet(content, { label: 'What changed', wide: true, onClose: () => back?.() });
  handle.panel.classList.add('dk-runsheet');
  back = fromNote(handle, find);
}
