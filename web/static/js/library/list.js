// One document as a row or card, and the rows grouped by month.
import { h, svg, mark } from '../dom.js';
import { showFirstPage } from '../common.js';
import { icon } from '../icons.js';
import { WIDE, stepLabel, MONTHS, PAPER, fmtN, fmtDate, viaText, title, S, T, M, effectiveSort, selectionOn } from './state.js';
import { drawMain } from './main-view.js';
import { drawPreview } from './preview.js';
import { pick } from './select.js';

function thumb(d, cls = '') {
  const kind = d.status === 'processing' ? 'processing'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(d.type && d.type.name) ? 't-bill'
        : ['ID', 'Certificate'].includes(d.type && d.type.name) ? 't-cert' : '';
  const colour = PAPER[(d.sender ? d.sender.id : d.id) % PAPER.length];
  return showFirstPage(h('span', { class: ['thumb', kind, cls], style: `--tc:${colour}`, 'aria-hidden': 'true' }), d);
}

function checkBox(on, label, fn) {
  return h('button', {
    type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(on), 'aria-label': label,
    onclick: (e) => { e.stopPropagation(); fn(); },
  }, svg('svg', { class: 'i s', viewBox: '0 0 24 24' }, svg('path', { d: 'M5.5 12.5l4.2 4.2L18.5 7.5' })));
}

// Spans with a dot between each two; a dot takes its neighbour's class, so that both are hidden together.
const dotted = (items) => items.flatMap((x, i) => (i ? [h('span', { class: ['sep', x.className] }, '·'), x] : [x]));
const whole = (items) => items.map((x) => x.textContent).join(' · ');
const metaLine = (items) => items.length > 0 && h('span', { class: 'meta', title: whole(items) }, dotted(items));

// A tile stacks sender, then date and type, then person and collection; a row has the date and type at its side.
export function entry(d, tile = false) {
  const picked = T.picked.has(d.id);
  const canEdit = M.ctx.can('edit');
  const m = d.match;
  const busy = d.status === 'processing';
  // Each name on its own, so that a right-to-left one does not reorder what stands beside it.
  const named = (name, cls) => h('span', { class: cls }, h('bdi', null, name));
  const from = busy ? named(viaText(d.via)) : d.sender && named(d.sender.name);
  const who = busy ? [] : [
    d.person && d.person.name !== 'Household' && named(d.person.name),
    M.ctx.me().collections.length > 1 && d.collection.name !== 'Household' && named(d.collection.name, 'coll'),
  ].filter(Boolean);
  let side, sideText;
  if (busy) {
    side = h('span', { class: 'state' }, h('span', { class: 'dot busy' }), h('span', { class: 'st-l' }, stepLabel(d)));
  } else if (d.status === 'needs') {
    side = h('span', { class: 'state bad', title: d.reason || 'Needs a look' }, icon('warning', 's'), h('span', { class: 'st-l' }, 'Needs a look'));
  } else {
    const items = [
      h('span', { class: 'date' }, d.date ? fmtDate(d.date) : h('span', { class: 't3' }, 'No date')),
      d.type && named(d.type.name, 'kind'),
    ].filter(Boolean);
    side = tile ? dotted(items) : items;
    sideText = whole(items);
  }
  side = h('span', { class: 'side', title: tile && sideText }, side);
  const el = h('div', {
    class: ['entry', T.current === d.id && 'current', picked && 'picked'], role: 'link', tabindex: '0',
    'data-id': String(d.id), 'aria-label': title(d),
    onclick: (e) => rowClick(d, e),
    onkeydown: (e) => { if (e.key === 'Enter' && e.target === el && !selectionOn()) { e.preventDefault(); open(d); } },
  },
  h('span', { class: 'thumbwrap' }, thumb(d), canEdit && checkBox(picked, 'Select ' + title(d), () => pick(d.id))),
  h('span', { class: 'text' },
    h('span', { class: ['ttl', !d.title && 'untitled'], title: title(d) }, title(d)),
    tile ? [metaLine([from].filter(Boolean)), side, metaLine(who)] : metaLine([from, ...who].filter(Boolean)),
    m && h('p', { class: 'match' }, h('b', null, m.page ? `text, page ${m.page}` : 'details'), mark(m.text, m.ranges))),
  !tile && side);
  return el;
}

// Redraws one document's rows in place, leaving the rest of the list, the scroll and the focus alone.
export function patchRow(d) {
  for (const old of T.main?.querySelectorAll(`.entry[data-id="${d.id}"]`) || []) {
    const fresh = entry(d, !!old.closest('.cards'));
    const at = document.activeElement;
    const focus = at === old ? fresh : old.contains(at) ? fresh.querySelector('.check') : null;
    old.replaceWith(fresh);
    focus?.focus({ preventScroll: true });
  }
}

// Opening a search result carries the search words, so the document opens with the match marked.
export function docQuery(d) {
  const p = new URLSearchParams();
  if (d.match && d.match.page > 1) p.set('page', String(d.match.page));
  if (S.q) p.set('q', S.q);
  const text = p.toString();
  return text ? '?' + text : '';
}

function open(d) {
  M.ctx.navigate(`#/doc/${d.id}${docQuery(d)}`);
}

function rowClick(d, e) {
  if (selectionOn()) return pick(d.id);
  if (innerWidth >= WIDE && e.detail !== 2 && !e.metaKey) { T.current = d.id; drawMain(); drawPreview(); return; }
  open(d);
}

export function groups(shown) {
  const sort = effectiveSort();
  if (S.q || sort === 'title' || sort === 'added') {
    const label = S.q ? 'Best matches' : sort === 'title' ? 'By title' : 'Recently added';
    return h('div', { class: 'group' }, h('div', { class: ['group-h', S.q && 'best'] }, label, h('span', { class: 't3' }, fmtN(T.matches))), shown.map((d) => entry(d)));
  }
  const out = [];
  for (const d of shown) {
    const k = d.date ? d.date.slice(0, 7) : 'none';
    let g = out[out.length - 1];
    if (!g || g.k !== k) out.push((g = { k, items: [] }));
    g.items.push(d);
  }
  return out.map((g, i) => h('section', { class: 'group' },
    h('h2', { class: 'group-h' }, g.k === 'none' ? 'No date' : `${MONTHS[+g.k.slice(5) - 1]} ${g.k.slice(0, 4)}`,
      // The last month may continue on the next page, so its count would mislead.
      !(T.next && i === out.length - 1) && h('span', { class: 't3' }, g.items.length)),
    g.items.map((d) => entry(d))));
}
