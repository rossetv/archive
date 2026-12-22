// The middle column: heading, active filters, the list and its empty states.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { uploadFiles } from '../shell.js';
import { PAGE, SORTS, SORT_LABEL, fmtN, put, S, T, M, filterCount, plain, effectiveSort, selectionOn } from './state.js';
import { load } from './data.js';
import { clearFacet, clearAll, changed } from './filters.js';
import { entry, groups } from './list.js';
import { list, chipFor, activeChips } from './rail.js';
import { arrivalsCard } from './arrivals.js';
import { drawBarCount, clearSearch } from './search.js';
import { placeBar } from './bar.js';

export function emptyArchive() {
  const input = h('input', { type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
    onchange: () => { const files = [...input.files]; input.value = ''; if (files.length) uploadFiles(files); } });
  return h('div', { class: 'column wide' },
    h('div', { class: 'empty', style: 'max-width:560px' }, icon('library', 'xl'), h('h2', null, 'Your archive is empty'),
      h('p', null, 'Add your first documents. Archive reads each one, gives it a title, date, sender, type and tags, and files it. Nobody has to sort anything by hand.')),
    M.ctx.can('upload') && h('div', { class: 'dropzone', role: 'button', tabindex: '0', onclick: () => input.click(),
      onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); input.click(); } } },
    icon('upload', 'l'), h('strong', { class: 'dz-title' }, 'Drop PDFs or photos here'), h('span', { class: 'fn' }, 'or choose files'), input),
    h('div', { class: 'welcome' },
      h('div', { class: 'card pad' }, icon('camera'), h('strong', null, 'Photograph paper'), h('p', { class: 'cl t2' }, 'On a phone, Upload opens the camera. Letters, receipts and certificates all work.')),
      h('div', { class: 'card pad' }, icon('mail'), h('strong', null, 'Forward email'), h('p', { class: 'cl t2' }, 'Send attachments to the inbox address from a sender on the allow-list.')),
      h('div', { class: 'card pad' }, icon('plug'), h('strong', null, 'Ask Claude'), h('p', { class: 'cl t2' }, 'Connect Claude and it can find, read and file documents for you.'),
        h('a', { href: '#/settings/claude', class: 'cl' }, 'Connector address'))));
}

function noMatch() {
  const filtered = filterCount() > 0;
  return h('div', { class: 'empty' }, icon('search', 'xl'),
    h('h2', null, S.q ? `Nothing matches “${S.q}”` : 'No documents match'),
    h('p', null, filtered ? 'Some filters are on. Take one off, or clear them all.' : 'Check the spelling, or try a sender’s name or a single word from the document.'),
    h('div', { class: 'actions' },
      filtered && h('button', { type: 'button', class: 'btn', onclick: clearAll }, 'Clear filters'),
      S.q && h('button', { type: 'button', class: 'btn ghost', onclick: clearSearch }, 'Clear search')));
}

export function drawMain() {
  const main = T.main;
  if (!main || !T.loaded) return;
  if (T.error && !T.docs.length) {
    if (T.noAccess) return put(main, h('div', { class: 'empty' }, icon('shield', 'xl'), h('h2', null, 'No documents to show yet'), h('p', null, T.error)));
    return put(main, h('div', { class: 'empty' }, icon('warning', 'xl'), h('h2', null, 'The library didn’t load'), h('p', null, T.error),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: () => load() }, 'Try again'))));
  }
  const arrivals = plain() ? arrivalsCard() : null;
  const shown = arrivals ? T.docs.filter((d) => !T.carded.has(d.id)) : T.docs;
  const types = list('type');
  const kinds = h('div', { class: 'kinds only-narrow', role: 'group', 'aria-label': 'Type' },
    h('button', { type: 'button', class: ['chip', !S.f.type.size && 'on'], onclick: () => clearFacet('type') }, 'All types'),
    types.map((v) => chipFor('type', v)));
  const sort = effectiveSort();
  const scope = M.ctx.me().all_collections === false ? ` · ${M.ctx.me().collections.map((c) => c.name).join(', ')} only` : '';
  const sub = T.base == null ? '' : (S.q || filterCount()) ? `${fmtN(T.matches)} of ${fmtN(T.base)} documents` : `${fmtN(T.base)} documents`;
  const more = T.next && h('div', { class: 'more-row' }, h('span', null, `Showing ${fmtN(T.docs.length)} of ${fmtN(T.matches)}`),
    h('button', { type: 'button', class: 'btn', onclick: () => load({ more: true }) }, `Show ${Math.min(PAGE, T.matches - T.docs.length)} more`));
  const listing = !T.docs.length && !arrivals ? noMatch()
    : [arrivals, S.view === 'grid' ? h('div', { class: 'cards' }, shown.map((d) => entry(d))) : T.docs.length > 0 && groups(shown), more];
  const head = h('div', { class: 'page-head' },
    h('div', null, h('h1', { class: 'title-1' }, 'Library'), h('p', { class: 'sub', 'aria-live': 'polite' }, sub + scope)),
    h('div', { class: 'lib-tools' },
      h('button', { type: 'button', class: 'btn ghost small', 'aria-haspopup': 'menu', onclick: sortMenu }, icon('sort', 's'), SORT_LABEL[sort]),
      h('div', { class: 'seg icons', role: 'group', 'aria-label': 'View' },
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'list'), 'aria-label': 'List', onclick: () => { S.view = 'list'; drawMain(); } }, icon('list-lines', 's')),
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'grid'), 'aria-label': 'Grid', onclick: () => { S.view = 'grid'; drawMain(); } }, icon('grid', 's')))));
  T.lib.classList.toggle('selecting', selectionOn());
  put(main, head, kinds, activeChips(), listing);
  placeBar();
  drawBarCount();
}

function sortMenu(e) {
  const items = SORTS.map(([k, l]) => ({ label: l, checked: effectiveSort() === k, fn: () => { S.sort = k; changed(); } }));
  if (S.q) items.unshift({ label: 'Best match', checked: effectiveSort() === 'best', fn: () => { S.sort = null; changed(); } });
  M.ctx.menu(e.currentTarget, items);
}
