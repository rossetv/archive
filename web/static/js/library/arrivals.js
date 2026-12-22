// The card of documents still arriving or needing a look.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { navigate } from '../router.js';
import { can } from '../shell.js';
import { openReview, reviewable } from '../review/pile.js';
import { fmtN, S, T } from './state.js';
import { changed } from './filters.js';
import { entry } from './list.js';

// With something on its way the card is open on the first few; otherwise it is one line, and those documents keep
// their place in the list below. The first list with rows settles which, and it stays so until the person leaves: a
// card that came, opened or went under a reader would move the rows from under a finger. An answer kept from an
// earlier visit settles only a card it shows: one that the server's answer then adds comes as the one line.
function card() {
  const a = T.arrivals;
  if (!a) return 'none';
  const now = a.processing_total ? 'open' : a.needs_look_total ? 'shut' : 'none';
  if (!T.docs.length) return T.card ?? now;
  if (T.unchecked) {
    if (now === 'none') T.late = true;
    else T.card ??= now;
    return now;
  }
  return (T.card ??= T.late && now !== 'none' ? 'shut' : now);
}

export const cardRows = () => (card() === 'open' ? T.arrivals.processing.concat(T.arrivals.needs_look).slice(0, 4) : []);

export function arrivalsWords(processing, needs) {
  return [processing > 0 && `${fmtN(processing)} arriving`, needs > 0 && `${fmtN(needs)} ${needs === 1 ? 'needs' : 'need'} a look`].filter(Boolean).join(' · ');
}

export function arrivalsCard() {
  const a = T.arrivals;
  if (card() === 'none') return null;
  const arriving = a.processing_total > 0;
  const settled = !arriving && !a.needs_look_total;
  // Nor does the card get shorter as its documents are seen to.
  const held = T.main?.querySelector('.arrivals')?.getBoundingClientRect().height;
  const rows = cardRows();
  T.carded = new Set(rows.map((d) => d.id));
  const rest = a.processing_total + a.needs_look_total - rows.length;
  const n = a.needs_look_total;
  const review = n > 0 ? reviewable(a.needs_look_causes, n, can) : 0;
  return h('section', { class: 'card arrivals', 'aria-label': 'Arriving and needing a look', style: held && `min-height:${held}px` },
    h('div', { class: 'arrivals-head' }, h('span', { class: ['dot', arriving ? 'busy' : settled ? 'ok' : 'warn'] }),
      h('span', null, settled ? 'All settled' : arrivalsWords(a.processing_total, n)),
      !arriving && !settled && h('button', { type: 'button', class: 'btn ghost small', 'aria-label': 'Show documents that need a look', onclick: showPending }, 'Show'),
      review > 0
        ? h('button', { type: 'button', class: 'btn primary small', onclick: () => openReview(navigate) }, `Review ${review}`)
        : !settled && h('a', { href: '#/activity', class: 'arrivals-activity' }, 'Activity', icon('chevron-right', 's'))),
    rows.map((d) => entry(d)),
    arriving && rows.length > 0 && rest > 0 && h('button', { type: 'button', class: 'btn ghost small arrivals-more', onclick: showPending }, `Show ${fmtN(rest)} more`));
}

// Every document that is not ready yet, in the list below.
function showPending() {
  S.f.status.add('needs');
  if (T.arrivals.processing_total) S.f.status.add('processing');
  changed();
}
