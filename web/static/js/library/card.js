// One paper as it lies on the desk or in what is open.
import { h, mark } from '../dom.js';
import { showFirstPage } from '../common.js';
import { S, T, M, title, fmtDate } from './state.js';
import { openPaper } from './view.js';

// Opening a search result carries the search words, so the document opens with the match marked. One close in meaning
// has none to mark.
export function docQuery(d) {
  const p = new URLSearchParams();
  if (d.match && d.match.page > 1) p.set('page', String(d.match.page));
  if (S.q && !d.near) p.set('q', S.q);
  const text = p.toString();
  return text ? '?' + text : '';
}

// lead: the large first one. said: a line to say instead of its date and sender. style: as h() takes it.
export function card(d, { lead = false, said, style } = {}) {
  const page = h('span', { class: 'l-card-page', 'aria-hidden': 'true' });
  const el = h('a', {
    class: ['l-card', lead && 'l-card-lead'], href: `#/doc/${d.id}${docQuery(d)}`, 'data-id': d.id, 'data-nav': true, style,
    onclick: (e) => {
      if (e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
      e.preventDefault();
      openPaper(d.id, { among: T.docs, from: el });
    },
  }, page,
  h('span', { class: 'l-card-title' }, mark(title(d), [])),
  h('span', { class: 'l-card-said' }, said ?? [d.date && fmtDate(d.date), d.sender?.name].filter(Boolean).join(' · ')),
  d.status === 'needs' && h('span', { class: 'l-card-needs' }, 'Needs a look'));
  showFirstPage(page, d, 240);
  return el;
}

// Redraws one paper's cards in place, leaving the rest of the page, the scroll and the focus alone.
export function patchRow(d) {
  // A reply can come after the session has ended, with the page still up.
  if (!M.ctx.me()) return;
  for (const old of T.lib?.querySelectorAll(`.l-card[data-id="${d.id}"]`) || []) {
    const fresh = card(d, { lead: old.classList.contains('l-card-lead') });
    const focused = document.activeElement === old;
    old.replaceWith(fresh);
    if (focused) fresh.focus({ preventScroll: true });
  }
}
