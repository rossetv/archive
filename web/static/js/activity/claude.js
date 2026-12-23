// What Claude changed, each with Undo. Names in it come from documents, so they are only ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { when } from '../common.js';
import { act, load } from '../activity.js';
import { A } from './ui.js';

const FIRST = 5;
const STEP = 20;
const plural = (n) => (n === 1 ? '1 document' : `${n} documents`);

export function changedByClaude() {
  const changed = A.st.data.claude;
  if (!changed) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Changed by Claude'),
    h('div', { class: 'card list-card' }, changed.rows.map(row)),
    changed.more && h('p', { class: 'changed-more' }, h('button', { type: 'button', class: 'btn small', 'data-act': 'more', onclick: (e) => busy(e.currentTarget, more) }, 'Show more')));
}

function more() {
  A.st.changes = (A.st.changes || FIRST) + STEP;
  return load();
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
    since && (since === 1 ? '1 was changed since and stays as it is' : `${since} were changed since and stay as they are`),
    other && `${other} could not be put back`,
  ].filter(Boolean).join('. ');
}
