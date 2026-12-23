// Documents that could not be filed without a person, as one pile.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { KEY, keyless, openReview, reviewable } from '../review/pile.js';
import { load } from '../activity.js';
import { S } from '../library/state.js';
import { A } from './ui.js';

const plural = (n) => `${n} ${n === 1 ? 'document' : 'documents'}`;

export function needsLook() {
  const { needs_look: rows, needs_look_total: total } = A.st.data;
  if (!total) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Needs a look'), pile(rows, total));
}

const UNSURE = ['doubt', 'no_date', 'no_sender'];
// The causes told apart under the headline; any other is a document that couldn't be filed.
const GROUPS = [
  [UNSURE, 'the AI wasn’t sure about'],
  [[...KEY], 'waiting for an AI key'],
  [['ai_down', 'ai_refused', 'no_credit'], 'the AI didn’t finish'],
  [['no_collection'], 'waiting for a collection'],
  [['locked'], 'locked'],
  [['unread_pages'], 'with pages not read'],
];

// The headline says only what holds for every document counted.
function words(causes, total) {
  const sum = (names) => names.reduce((n, c) => n + (causes?.[c] || 0), 0);
  if (sum(UNSURE) === total) {
    const quick = total > 1 ? 'Each one takes a few seconds' : 'It takes a few seconds';
    const other = `Someone who may edit can settle ${total > 1 ? 'them' : 'it'}`;
    return [`The AI wasn’t sure about ${plural(total)}`, A.st.ctx.can('edit') ? quick : other];
  }
  if (keyless(causes) === total) return [`${plural(total)} ${total === 1 ? 'is' : 'are'} waiting for an AI key`, A.st.ctx.can('manage_settings') ? 'One key files them all' : 'An admin can add it in Settings'];
  let rest = total;
  const parts = GROUPS.map(([names, why]) => {
    const n = sum(names);
    rest -= n;
    return n && `${n} ${why}`;
  });
  parts.push(rest && `${rest} couldn’t be filed`);
  return [`${total} ${total === 1 ? 'needs' : 'need'} a look`, parts.filter(Boolean).join(' · ')];
}

function pile(rows, total) {
  const { ctx } = A.st;
  const { needs_look_causes: causes, retry_ids: again } = A.st.data;
  const [headline, sub] = words(causes, total);
  const mine = reviewable(causes, total, ctx.can);
  const top = rows.slice(0, 3).reverse();
  const retry = ctx.can('edit') && !!again?.length;
  const card = h('div', { class: 'card pile' },
    h('span', { class: 'pile-stack', 'aria-hidden': 'true' }, top.map((d) => showFirstPage(thumb(d), d, 240))),
    h('div', { class: 'grow' }, h('div', { class: 'headline' }, headline), h('div', { class: 's' }, sub)),
    h('div', { class: 'pile-acts' },
      retry && h('button', { type: 'button', class: 'btn', 'data-act': 'retry', onclick: retryAll }, 'Retry all'),
      mine > 0
        ? h('button', { type: 'button', class: 'btn primary', 'data-act': 'open', onclick: () => openReview(ctx.navigate) }, `Review ${mine}`)
        : h('button', { type: 'button', class: 'btn', 'data-act': 'open', onclick: showInLibrary }, 'Show in the Library')));
  // Thumbnails load into the card, so it is compared by what it was built from.
  card.dataset.as = JSON.stringify([headline, sub, mine, retry, top.map((d) => d.id)]);
  return card;
}

function showInLibrary() {
  const { ctx } = A.st;
  import('../library.js').then((lib) => {
    lib.showNeedsLook();
    // The address carries the filter, so that it outlasts a reload made on the way there.
    const q = new URLSearchParams({ status: 'needs' });
    if (S.sort) q.set('sort', S.sort);
    if (S.view === 'grid') q.set('view', 'grid');
    ctx.navigate(`#/library?${q}`);
  });
}

let retrying = false;

// One request takes only so many, so it is asked again until there is nothing left that has not been sent.
async function retryAll() {
  if (retrying) return;
  retrying = true;
  const { ctx, data } = A.st;
  const sent = new Set();
  let count = 0;
  try {
    for (let again = data.retry_ids; ;) {
      const ids = (again || []).filter((id) => !sent.has(id));
      if (!ids.length) break;
      ids.forEach((id) => sent.add(id));
      count += (await ctx.api.post('/api/bulk', { op: 'rerun', what: 'retry', ids })).count;
      again = (await ctx.api.get('/api/activity')).retry_ids;
    }
    ctx.toast(`Trying ${plural(count)} again`, { kind: 'ok' });
  } catch (e) {
    ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
  }
  retrying = false;
  if (A.st) await load();
}
