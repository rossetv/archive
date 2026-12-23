// What Claude changed, each with Undo. Names in it come from documents, so they are only ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { when } from '../common.js';
import { act, load } from '../activity.js';
import { A } from './ui.js';

const plural = (n) => (n === 1 ? '1 document' : `${n} documents`);

// The two lists, each read a page at a time: what to ask the server for, what it answers with and the heading.
export const LISTS = [
  { asks: 'claude', answers: 'claude', heading: 'Changed by Claude' },
  { asks: 'edits', answers: 'claude_edits', heading: 'Details edited by Claude' },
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
  const about = [r.documents ? plural(r.documents) : 'No documents', when(r.at), r.who,
    r.replaced && 'Changed since',
    r.undo && A.st.reach.has(r.id) && 'Some documents are not yours to change'].filter(Boolean).join(' · ');
  const what = `changed-${r.id}`;
  const el = h('div', { class: 'li col changed' },
    h('div', { class: 'grow' }, h('div', { class: 't', id: what }, h('bdi', null, r.what)), h('div', { class: 's' }, about)),
    (r.undo || r.undone) && h('div', { class: 'acts' }, r.undo
      ? h('button', { type: 'button', class: 'btn small', 'data-act': 'undo', 'aria-describedby': what, onclick: (e) => busy(e.currentTarget, () => undo(r)) }, 'Undo')
      // Takes the keyboard from the button it replaces.
      : h('span', { class: 'fn t2', 'data-act': 'undo', tabindex: '-1' }, 'Undone')));
  el.dataset.as = JSON.stringify([r.what, about, r.undo, r.undone]);
  return el;
}

function undo(r) {
  const { ctx, reach } = A.st;
  return act(ctx.api.post(r.undo).then((out) => {
    if (out?.out_of_reach) reach.add(r.id);
    ctx.toast(said(r, out), { kind: 'ok' });
  }));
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
    !count ? 'Nothing was put back' : r.trash ? `Brought back ${plural(count)} from Trash` : `Put back ${plural(count)}`,
    since && (since === 1 ? '1 has a later change, which stays' : `${since} have later changes, which stay`),
    other && `${other} could not be put back`,
  ].filter(Boolean).join('. ');
}
