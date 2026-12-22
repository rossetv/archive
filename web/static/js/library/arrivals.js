// The card of documents still arriving or needing a look.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtN, S, T } from './state.js';
import { changed } from './filters.js';
import { entry } from './list.js';

export const cardRows = () => (T.arrivals ? T.arrivals.needs_look.concat(T.arrivals.processing).slice(0, 4) : []);

export function arrivalsWords(processing, needs) {
  return [processing > 0 && `${fmtN(processing)} arriving`, needs > 0 && `${fmtN(needs)} ${needs === 1 ? 'needs' : 'need'} a look`].filter(Boolean).join(' · ');
}

export function arrivalsCard() {
  const a = T.arrivals;
  if (!a || (!a.processing_total && !a.needs_look_total)) return null;
  const rows = cardRows();
  T.carded = new Set(rows.map((d) => d.id));
  const rest = a.processing_total + a.needs_look_total - rows.length;
  return h('section', { class: 'card arrivals', 'aria-label': 'Arriving and needing a look' },
    h('div', { class: 'arrivals-head' }, h('span', { class: ['dot', a.processing_total ? 'busy' : 'warn'] }),
      h('span', null, arrivalsWords(a.processing_total, a.needs_look_total)),
      h('a', { href: '#/activity', class: 'row-flex', style: 'gap:2px;flex-wrap:nowrap' }, 'Activity', icon('chevron-right', 's'))),
    rows.map((d) => entry(d)),
    rest > 0 && h('button', { type: 'button', class: 'btn ghost small arrivals-more', onclick: showPending }, `Show ${rest} more`));
}

// Every document that is not ready yet, in the list below.
function showPending() {
  S.f.status.add('needs');
  S.f.status.add('processing');
  changed();
}
