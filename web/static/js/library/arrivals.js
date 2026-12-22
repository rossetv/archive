// The card of documents still arriving or needing a look.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { navigate } from '../router.js';
import { can } from '../shell.js';
import { openReview, reviewable } from '../review/pile.js';
import { fmtN, S, T } from './state.js';
import { changed } from './filters.js';
import { entry } from './list.js';

// With nothing on its way the card is one line, and those documents keep their place in the list below.
export const cardRows = () => (T.arrivals?.processing_total ? T.arrivals.processing.concat(T.arrivals.needs_look).slice(0, 4) : []);

export function arrivalsWords(processing, needs) {
  return [processing > 0 && `${fmtN(processing)} arriving`, needs > 0 && `${fmtN(needs)} ${needs === 1 ? 'needs' : 'need'} a look`].filter(Boolean).join(' · ');
}

export function arrivalsCard() {
  const a = T.arrivals;
  if (!a || (!a.processing_total && !a.needs_look_total)) return null;
  const arriving = a.processing_total > 0;
  const rows = cardRows();
  T.carded = new Set(rows.map((d) => d.id));
  const rest = a.processing_total + a.needs_look_total - rows.length;
  const n = a.needs_look_total;
  const review = n > 0 ? reviewable(a.needs_look_causes, n, can) : 0;
  return h('section', { class: 'card arrivals', 'aria-label': 'Arriving and needing a look' },
    h('div', { class: 'arrivals-head' }, h('span', { class: ['dot', arriving ? 'busy' : 'warn'] }),
      h('span', null, arrivalsWords(a.processing_total, n)),
      !arriving && h('button', { type: 'button', class: 'btn ghost small', 'aria-label': 'Show documents that need a look', onclick: showPending }, 'Show'),
      review > 0
        ? h('button', { type: 'button', class: 'btn primary small', 'data-key': 'arrivals-review', onclick: () => openReview(navigate) }, `Review ${review}`)
        : h('a', { href: '#/activity', class: 'arrivals-activity' }, 'Activity', icon('chevron-right', 's'))),
    rows.map((d) => entry(d)),
    arriving && rest > 0 && h('button', { type: 'button', class: 'btn ghost small arrivals-more', 'data-key': 'arrivals-more', onclick: showPending }, `Show ${fmtN(rest)} more`));
}

// Every document that is not ready yet, in the list below.
function showPending() {
  S.f.status.add('needs');
  if (T.arrivals.processing_total) S.f.status.add('processing');
  changed();
}
