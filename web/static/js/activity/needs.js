// Documents that could not be filed without a person, as one pile.
import { h } from '../dom.js';
import { showFirstPage, thumb } from '../common.js';
import { keyless, openReview, reviewable } from '../review/pile.js';
import { load } from '../activity.js';
import { A, count } from './ui.js';

const plural = (n) => `${n} ${n === 1 ? 'document' : 'documents'}`;

export function needsLook() {
  const { needs_look: rows, needs_look_total: total } = A.st.data;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Needs a look ', count(total ? '' : 'Nothing waiting')),
    total ? pile(rows, total) : h('p', { class: 't2' }, 'Everything has been filed.'));
}

function words(causes, total) {
  const key = keyless(causes);
  const unsure = total - key;
  const more = `${key} more ${key === 1 ? 'is' : 'are'} waiting for an AI key`;
  if (unsure) return [`The AI wasn’t sure about ${plural(unsure)}`, key ? more : unsure > 1 ? 'Each one takes a few seconds' : 'It takes a few seconds'];
  return [`${plural(key)} ${key === 1 ? 'is' : 'are'} waiting for an AI key`, A.st.ctx.can('manage_settings') ? 'One key files them all' : 'An admin can add it in Settings'];
}

function pile(rows, total) {
  const { ctx } = A.st;
  const { needs_look_causes: causes, retry_ids: again } = A.st.data;
  const [headline, sub] = words(causes, total);
  const mine = reviewable(causes, total, ctx.can);
  const top = rows.slice(0, 3).reverse();
  const retry = ctx.can('edit') && !!again?.length;
  const card = h('div', { class: 'card pile' },
    h('span', { class: 'pile-stack', 'aria-hidden': 'true' }, top.map((d) => showFirstPage(thumb(d), d))),
    h('div', { class: 'grow' }, h('div', { class: 'headline' }, headline), h('div', { class: 's' }, sub)),
    h('div', { class: 'pile-acts' },
      retry && h('button', { type: 'button', class: 'btn', onclick: retryAll }, 'Retry all'),
      mine > 0
        ? h('button', { type: 'button', class: 'btn primary', onclick: () => openReview(ctx.navigate) }, `Review ${mine}`)
        : h('button', { type: 'button', class: 'btn', onclick: showInLibrary }, 'Show in the Library')));
  // Thumbnails load into the card, so it is compared by what it was built from.
  card.dataset.as = JSON.stringify([headline, sub, mine, retry, top.map((d) => d.id)]);
  return card;
}

function showInLibrary() {
  const { ctx } = A.st;
  import('../library.js').then((lib) => { lib.showNeedsLook(); ctx.navigate('#/library'); });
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
