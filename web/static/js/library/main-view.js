// The middle column: heading, active filters, the list and its empty states.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { uploadFiles } from '../shell.js';
import { PAGE, SORTS, SORT_LABEL, fmtN, put, S, T, M, filterCount, foundNothing, plain, effectiveSort, selectionOn, attr, lower, plural } from './state.js';
import { load, writeAddress } from './data.js';
import { setSort, getSort } from './context.js';
import { clearFacet, clearAll, changed } from './filters.js';
import { groups, closeGroup, waitingGroup, tilePictures, markStuck } from './list.js';
import { sync, alone, closeDocs } from './meaning.js';
import { end, shut } from './panel.js';
import { markShown } from './preview.js';
import { list, chipFor, activeChips, openFilters } from './rail.js';
import { startSelecting } from './select.js';
import { arrivalsCard } from './arrivals.js';
import { drawBarCount, clearSearch } from './search.js';
import { placeBar, drawBar } from './bar.js';

export function emptyArchive() {
  const input = h('input', { type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
    onchange: () => { const files = [...input.files]; input.value = ''; if (files.length) uploadFiles(files); } });
  const upload = M.ctx.can('upload');
  // A phone cannot be dropped on.
  const touch = matchMedia('(pointer: coarse)').matches;
  return h('div', { class: 'column wide' },
    h('div', { class: 'empty', style: 'max-width:560px' }, icon('library', 'xl'), h('h2', null, 'Your archive is empty'),
      h('p', null, upload ? 'Add your first documents. Archive reads each one, gives it a title, a date and what you asked it to fill in, and files it. Nobody has to sort anything by hand.'
        : 'Nothing has been filed yet.')),
    upload && h('div', { class: 'dropzone', role: 'button', tabindex: '0', onclick: () => input.click(),
      onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); input.click(); } } },
    icon('upload', 'l'), h('strong', { class: 'dz-title' }, touch ? 'Add your first document' : 'Drop PDFs or photos here'),
    h('span', { class: 'fn' }, touch ? 'A PDF, or a photo of a letter or receipt' : 'or choose files, or paste one'), input),
    h('div', { class: 'welcome' },
      upload && h('div', { class: 'card pad' }, icon('camera'), h('strong', null, 'Photograph paper'), h('p', { class: 'cl t2' }, 'On a phone, Add opens the camera. Letters, receipts and certificates all work.')),
      h('div', { class: 'card pad' }, icon('mail'), h('strong', null, 'Forward email'), M.ctx.can('manage_settings')
        ? h('p', { class: 'cl t2' }, h('a', { href: '#/settings/email' }, 'Set up the email inbox'), ', then send attachments to it from an address listed under Who may send in.')
        : h('p', { class: 'cl t2' }, 'Ask an admin which address to send attachments to.')),
      h('div', { class: 'card pad' }, icon('plug'), h('strong', null, 'Ask Claude'), h('p', { class: 'cl t2' }, 'Connect Claude and it can find, read and file documents for you.'),
        h('a', { href: '#/settings/claude', class: 'cl' }, 'Connector address'))));
}

function noAccess() {
  // Somebody who may add files but not view them is in a group already, and is told what became of theirs. A
  // refusal to somebody who may view is not about that.
  const [title, text] = !M.ctx.can('upload') || M.ctx.can('view') ? ['No documents to show yet', T.error]
    : T.news ? ['Your upload arrived', 'Your groups don’t let you view documents, so it isn’t listed here.']
      : ['You can add files here', 'Your groups don’t let you view documents, so none are listed here.'];
  return h('div', { class: 'empty' }, icon('shield', 'xl'), h('h2', null, title), h('p', null, text));
}

// Turns one type on, over the whole library.
function startFrom(value) {
  // Ends what is still on its way too: the words being read, and what they were asked by meaning.
  end();
  if (T.input) T.input.value = '';
  S.f.type.add(value);
  changed();
}

// What is said where no page has it: what became of asking by meaning, or without that, what to try.
function noneSaid(types) {
  if (S.q && T.close?.state === 'silent') return 'No page says it, and search by meaning isn’t answering just now.';
  if (S.q && T.close?.state === 'ok') return `No page says it, and none comes close in meaning. Try saying it another way${types ? ', or start from a type:' : '.'}`;
  // Nothing is said of a sender or a type where that attribute is off.
  const tries = [attr('sender') && 'try who sent it', types && 'start from a type'].filter(Boolean).join(', or ');
  return `No page says it.${tries && ` ${tries[0].toUpperCase()}${tries.slice(1)}${types ? ':' : '.'}`}`;
}

function filtersSaid() {
  const silent = S.q && T.close?.state === 'silent';
  return `Some filters are on. Take one off, or clear them all.${silent ? ' Search by meaning isn’t answering just now.' : ''}`;
}

function noMatch() {
  const filtered = filterCount() > 0;
  const types = filtered || !attr('type') ? [] : (T.all?.type || []).filter((v) => v.count);
  return h('div', { class: 'empty' }, icon('search', 'xl'),
    h('h2', null, S.q ? `Nothing matches “${S.q}”` : 'No documents match'),
    h('p', null, filtered ? filtersSaid() : noneSaid(types.length > 0)),
    types.length > 0 && h('div', { class: 'types', role: 'group', 'aria-label': 'Types' },
      types.map((v) => h('button', { type: 'button', class: 'chip', onclick: () => startFrom(v.value) }, v.name))),
    h('div', { class: 'actions' },
      filtered && h('button', { type: 'button', class: 'btn', onclick: clearAll }, 'Clear filters'),
      S.q && h('button', { type: 'button', class: 'btn', onclick: clearSearch }, 'Clear search')));
}

export function drawMain() {
  const main = T.main;
  // A reply can come after the session has ended, with the page still up.
  if (!main || !T.loaded || !M.ctx.me()) return;
  // With no document to see there is nothing to search or filter.
  T.searchEl.hidden = !!T.noAccess;
  sync();
  const refocus = holdFocus(main);
  const chips = main.querySelector('.kinds')?.scrollLeft;
  paint(main);
  drawTheEnd(main);
  markStuck();
  if (chips) main.querySelector('.kinds')?.scrollTo(chips, 0);
  refocus();
}

// The entries by the end are drawn wherever the reader is: a jump to "Show more" would otherwise draw them there,
// and one that grew or shrank would move the button from under the press.
const AT_END = 24;
function drawTheEnd(main) {
  const all = main.querySelectorAll('.entry');
  all.forEach((el, i) => el.toggleAttribute('data-end', i >= all.length - AT_END));
}

// Drawing takes the focused control away: this finds the one that stands for it afterwards.
function holdFocus(main) {
  const at = document.activeElement;
  if (!main.contains(at)) return () => {};
  const all = (selector) => [...main.querySelectorAll(selector)];
  const name = (el) => el.getAttribute('data-key') || el.getAttribute('aria-label') || el.textContent;
  const entryId = at.closest('.entry')?.dataset.id;
  const onCheck = at.matches('.check');
  const onMore = at.closest('.more-row');
  const chip = all('.active-chips .x').indexOf(at);
  const count = all('.entry').length;
  return () => {
    // A control kept from before loses the focus too as it moves.
    if (at.isConnected) return at.focus({ preventScroll: true });
    let next;
    if (entryId) next = main.querySelector(`.entry[data-id="${entryId}"]${onCheck ? ' .check' : ''}`);
    // With nothing more to show, on to the first of the rows that came.
    else if (onMore) next = main.querySelector('.more-row button') || all('.entry')[count];
    // A chip taken off hands on to the next one's cross, and the last to the current row.
    else next = all(at.tagName).find((el) => name(el) === name(at))
      || (chip >= 0 && (all('.active-chips .x')[chip] || main.querySelector('.entry.current') || main.querySelector('.entry')));
    (next || main.querySelector('.lib-tools > .sort') || main.querySelector('button'))?.focus({ preventScroll: true });
  };
}

// A phone has its Filters above the list.
function filtersChip() {
  return h('button', {
    type: 'button', class: ['chip phone-only filters-chip', filterCount() && 'on'], 'data-key': 'filters', 'aria-haspopup': 'dialog', 'aria-label': filterCount() ? `Filters, ${filterCount()} on` : 'Filters', onclick: openFilters,
  }, icon('filter', 's'), filterCount() > 0 && filterCount());
}

const joined = (parts, word) => parts.flatMap((part, i) => (i ? [i === parts.length - 1 ? ` ${word} ` : ', ', part] : [part]));

// What was done to the words: one put right, one looked for where no page has them all, or all of them heard by
// meaning.
function searchNote() {
  const n = S.note;
  const near = S.near && alone();
  const words = S.q.toLowerCase();
  const stands = ([k, v]) => S.made.some(([key, value]) => key === k && value === v);
  const mended = n?.mended?.filter((m) => words.includes(m.to.toLowerCase()) || m.as.some(stands)) || [];
  const only = S.q && n?.only;
  if (!(only || mended.length || near)) return null;
  let said;
  if (only) said = ['No page has all of these words. Showing ', h('strong', null, `“${only}”`), '.'];
  else if (mended.length) {
    const from = mended.map((m) => `“${m.from}”`);
    said = ['No page says ', ...joined(from, 'or'), '. Showing ', ...joined(mended.map((m) => h('strong', null, `“${m.to}”`)), 'and'), '.'];
  }
  else if (near.waiting) said = 'No page has all of these words. Looking for what comes close in meaning…';
  else {
    const quoted = near.documents.some((d) => d.match?.quote) ? ', with the passage that does' : '';
    said = `${/\s/.test(S.q) ? 'No page has all of these words.' : `No page says “${S.q}”.`} These come close in meaning${quoted}.`;
  }
  return h('p', { class: 'search-note' }, said);
}

const NO_ANSWER = 'Search by meaning isn’t answering just now. These are found by your words alone.';
const NOTHING_CLOSE = 'Nothing else comes close in meaning.';

// Under the pages with the words: what is close in meaning, asked for, come or not to be had. One place, so that
// nothing above it moves.
function under() {
  const c = T.close;
  if (T.docs.length && S.unheard) return h('div', { id: 'under' }, h('p', { class: 'looking' }, NO_ANSWER));
  // There before anything is asked, so that what comes has its place.
  if (!T.docs.length || !S.q || c?.state === 'off') return null;
  const found = closeDocs();
  let kids = null;
  if (c?.state === 'wait') kids = h('p', { class: 'looking' }, h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Looking for what comes close in meaning…');
  else if (c?.state === 'silent') kids = h('p', { class: 'looking' }, NO_ANSWER);
  else if (c?.state === 'ok') kids = found.length ? closeGroup(found) : h('p', { class: 'looking' }, NOTHING_CLOSE);
  return h('div', { id: 'under' }, kids);
}

// The line under "Library". Its second half goes to what came close in meaning.
function counts() {
  const near = alone();
  const scope = M.ctx.me().all_collections === false && T.base != null && `${M.ctx.me().collections.map((c) => c.name).join(', ')} only`;
  const all = `${fmtN(T.base)} ${T.base === 1 ? 'document' : 'documents'}`;
  // A phone leaves the noun off "84 of 192", so that it stays on one line.
  const of = near ? !near.waiting : Boolean(S.q || filterCount());
  const n = near ? near.documents.length : T.matches;
  const close = !near && T.docs.length ? closeDocs().length : 0;
  // With the collections named too the line is long, so what comes close has one of its own, there while it is asked for.
  const held = scope && !near && T.docs.length && S.q && T.close && T.close.state !== 'off';
  return [T.base != null && h('span', { class: 'n-of' }, of ? [`${fmtN(n)} of ${fmtN(T.base)}`, h('span', { class: 'noun' }, T.base === 1 ? ' document' : ' documents')] : all),
    // A phone has this on a line of its own, and where that is too narrow leaves "in meaning" to the heading.
    (close > 0 || held) && h('span', { class: 'close-part' }, close > 0 && [h('span', { class: 'mid' }, ' · '),
      h('button', { type: 'button', class: 'to-close', 'data-key': 'to-close', 'aria-label': `${fmtN(close)} more close in meaning`, onclick: toClose },
        `${fmtN(close)} more close`, h('span', { class: 'noun' }, ' in meaning'))]),
    scope && h('span', { class: 'scope' }, h('span', { class: 'mid' }, ' · '), scope)];
}

function toClose() {
  shut();
  const group = T.main.querySelector('#close');
  if (!group) return;
  // With its heading already in sight, above the search bar, a scroll would only take the title away.
  const { top } = group.getBoundingClientRect();
  // Zero while a selection's bar stands in for the search bar.
  const foot = T.searchEl.getBoundingClientRect().top || innerHeight;
  if (top >= 0 && top + group.firstElementChild.offsetHeight <= foot) return;
  // A row or tile out of sight stands at an estimated height, which would end the scroll short of the group.
  for (const row of T.main.querySelectorAll('.entry')) row.setAttribute('data-end', '');
  group.scrollIntoView({ block: 'start', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
}

// What is close in meaning has come under pages with the words: it and the line under "Library" change in place, and
// nothing else, so that nothing above it or under the pointer moves.
export function drawUnder() {
  const box = T.main?.querySelector('#under');
  const fresh = under();
  if (!box || !fresh) return;
  const at = box.contains(document.activeElement) && document.activeElement.closest('.entry')?.dataset.id;
  box.replaceChildren(...fresh.childNodes);
  put(T.main.querySelector('.page-head .sub'), counts());
  markShown();
  tilePictures(box);
  drawTheEnd(T.main);
  markStuck();
  if (at) box.querySelector(`.entry[data-id="${at}"]`)?.focus({ preventScroll: true });
  // A selection says how many of the ticked are on screen, and its actions reach those.
  drawBar();
  const { state } = T.close;
  const found = closeDocs().length;
  if (state === 'silent') T.said.textContent = NO_ANSWER;
  else if (state === 'ok') T.said.textContent = found ? `${fmtN(found)} more close in meaning` : NOTHING_CLOSE;
}

function paint(main) {
  if (T.error && !T.docs.length) {
    if (T.noAccess) return put(main, noAccess());
    // The chips stay, so that a filter the server refuses can still be taken off.
    return put(main, h('div', { class: 'kinds phone-only' }, filtersChip()), activeChips(), h('div', { class: 'empty' }, icon('warning', 'xl'), h('h2', null, 'The library didn’t load'), h('p', null, T.error),
      T.retry && h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: T.retry }, 'Try again'))));
  }
  const arrivals = plain() ? arrivalsCard() : null;
  // With no card up, no row is one of its own.
  if (!arrivals) T.carded = new Set();
  const shown = arrivals ? T.docs.filter((d) => !T.carded.has(d.id)) : T.docs;
  const type = attr('type');
  const types = type ? list('type') : [];
  const near = alone();
  const nothing = foundNothing() && !near;
  // With a type chosen the row stays: it is where the choice is taken off.
  const kinds = !(nothing && !filterCount()) && h('div', { class: 'kinds only-narrow', role: 'group', 'aria-label': type?.name || 'Filters' },
    filtersChip(),
    type && h('button', { type: 'button', class: ['chip', !S.f.type.size && 'on'], onclick: () => clearFacet('type') }, `All ${plural(lower(type.name))}`),
    types.map((v) => chipFor('type', v)));
  const all = `${fmtN(T.base)} ${T.base === 1 ? 'document' : 'documents'}`;
  const failed = T.error ? failure() : null;
  const more = T.next && !T.stale && h('div', { class: 'more-row' }, h('span', null, `Showing ${fmtN(T.docs.length)} of ${fmtN(T.matches)}`),
    h('button', { type: 'button', class: 'btn', onclick: () => load({ more: true }) }, `Show ${Math.min(PAGE, T.matches - T.docs.length)} more`));
  let listing;
  if (near) listing = [near.waiting ? waitingGroup() : closeGroup(near.documents), !T.stale && failed];
  else if (!T.docs.length && !arrivals) listing = noMatch();
  else listing = [arrivals, T.docs.length > 0 && groups(shown), !T.stale && failed, more, under()];
  const head = h('div', { class: 'page-head' },
    h('div', null, h('h1', { class: 'title-1' }, 'Library'), h('p', { class: 'sub' }, counts())),
    !nothing && h('div', { class: 'lib-tools' },
      M.ctx.can('edit') && h('button', { type: 'button', class: 'btn ghost small select phone-only', 'aria-label': 'Select', onclick: startSelecting }, icon('check', 's')),
      // What is close in meaning is nearest first, and nothing else.
      !near && sortButton(effectiveSort()),
      h('div', { class: 'seg icons', role: 'group', 'aria-label': 'View' },
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'list'), 'aria-label': 'List', onclick: () => setView('list') }, icon('list-lines', 's')),
        h('button', { type: 'button', 'aria-pressed': String(S.view === 'grid'), 'aria-label': 'Grid', onclick: () => setView('grid') }, icon('grid', 's')))));
  T.lib.classList.toggle('selecting', selectionOn());
  put(main, head, kinds, activeChips(), searchNote(), T.stale && failed, listing);
  // Before anything is measured: a mark put on a row that has been styled would fade in.
  markShown();
  tilePictures(main);
  placeBar();
  drawBarCount();
  announce(all);
}

// Says what a search or filter came to, once, when it has changed.
function announce(all) {
  const near = alone();
  if (T.stale || T.error || T.base == null || near?.waiting) return;
  const narrowed = S.q || filterCount();
  const n = near ? near.documents.length : T.matches;
  const text = narrowed ? (n ? `${fmtN(n)} of ${all}` : 'Nothing matches') : T.told && all;
  // Compared with what was last told of the list, so that a redraw does not talk over a tick's count.
  if (T.told !== text) T.said.textContent = T.told = text;
}

// The same button through every redraw: an open menu gives the focus back to it.
function sortButton(sort) {
  T.sortButton ||= h('button', { type: 'button', class: 'btn ghost small sort', 'aria-haspopup': 'menu', onclick: sortMenu });
  T.sortButton.setAttribute('aria-label', `Sort: ${SORT_LABEL[sort]}`);
  return put(T.sortButton, icon('sort', 's'), h('span', { class: 'lbl' }, SORT_LABEL[sort]));
}

function setView(view) {
  const from = view !== S.view && !matchMedia('(prefers-reduced-motion: reduce)').matches && picturesInSight();
  S.view = view;
  drawMain();
  writeAddress();
  if (from) glide(from);
}

// Where each page picture on screen is. The rows go down the page, so those below the window are not asked.
function picturesInSight() {
  const at = new Map();
  for (const row of T.main.querySelectorAll('.entry')) {
    const thumb = row.querySelector('.thumb');
    const box = thumb.getBoundingClientRect();
    if (box.top >= innerHeight) break;
    if (box.bottom > 0) at.set(row.dataset.id, { row, thumb, box });
  }
  return at;
}

// Each picture seen before and after moves from its old place to its new one; words and newcomers fade in once
// the pictures have all but landed, and in the same time.
function glide(from) {
  const token = (name) => getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  const move = { duration: parseFloat(token('--duration-sheet')), easing: token('--easing-spring') };
  const quick = parseFloat(token('--duration-quick'));
  // Held unseen until their turn.
  const fade = { duration: quick, delay: move.duration - quick, easing: token('--easing-out'), fill: 'backwards' };
  for (const [id, { row, thumb, box }] of picturesInSight()) {
    const old = from.get(id);
    if (!old) {
      row.animate([{ opacity: 0 }, { opacity: 1 }], fade);
      continue;
    }
    // A row clips what reaches past its box.
    row.style.contentVisibility = 'visible';
    // A press meant for what it passes over must not land on it.
    thumb.style.pointerEvents = 'none';
    // Over the words and month labels it passes on the way.
    const flight = thumb.animate([{
      zIndex: 3, transformOrigin: '0 0', transform: `translate(${old.box.left - box.left}px, ${old.box.top - box.top}px) scale(${old.box.width / box.width}, ${old.box.height / box.height})`,
    }, { zIndex: 3, transformOrigin: '0 0', transform: 'none' }], move);
    flight.finished.then(() => {
      row.style.removeProperty('content-visibility');
      thumb.style.removeProperty('pointer-events');
    }, () => {});
    for (const words of row.querySelectorAll(':scope > .text, :scope > .side')) words.animate([{ opacity: 0 }, { opacity: 1 }], fade);
  }
  for (const month of T.main.querySelectorAll('.group-h')) month.animate([{ opacity: 0 }, { opacity: 1 }], fade);
}

function failure() {
  // A refusal may come without a full stop.
  const said = /[.!?…]$/.test(T.error) ? T.error : `${T.error}.`;
  return h('div', { class: ['callout bad', T.stale && 'stale'], role: 'alert', style: 'margin-block:var(--space-12)' }, icon('warning', 's'),
    h('div', null, h('p', null, T.stale ? `${said} The list below is from before.` : T.error),
      T.retry && h('div', { class: 'c-actions' }, h('button', { type: 'button', class: 'btn small', onclick: T.retry }, 'Try again'))));
}

// Draws the column again around rows that have not changed, keeping focus and the row under the eye in place.
export function redrawMain(keep) {
  const main = T.main;
  const at = main.contains(document.activeElement) ? document.activeElement : null;
  const old = new Map([...main.querySelectorAll('.entry')].map((r) => [r.dataset.id, r]));
  // The row the keyboard is on, else the first in view; only one that is the same as it was, or a moved or refiled
  // document would take the page with it. What is close in meaning is not fetched with the list, so it has not moved.
  const seen = scrollY > 0 ? listRows(main).filter((r) => {
    const box = r.getBoundingClientRect();
    return (keep.has(Number(r.dataset.id)) || r.closest('#close')) && box.bottom > 0 && box.top < innerHeight;
  }) : [];
  const read = seen.find((r) => r.contains(at)) || seen[0];
  const top = read && read.getBoundingClientRect().top;
  drawMain();
  for (const fresh of main.querySelectorAll('.entry')) {
    const was = old.get(fresh.dataset.id);
    // A tick or the current mark may have moved since the old row was built.
    if (was && keep.has(Number(fresh.dataset.id)) && was.className === fresh.className) fresh.replaceWith(was);
  }
  drawTheEnd(main);
  // An old row put back takes its focus again.
  if (at?.isConnected) at.focus({ preventScroll: true });
  const now = read && listRows(main).find((r) => r.dataset.id === read.dataset.id);
  if (now) scrollBy(0, now.getBoundingClientRect().top - top);
}

// The arrivals card's rows come and go on their own.
const listRows = (main) => [...main.querySelectorAll('.entry')].filter((r) => !r.closest('.arrivals'));

// Only an order picked here is remembered: one that came with an address is that address's own.
// Best match is for this search only, so it stands in the address over any order the person has.
function chooseBest() {
  S.sort = getSort() ? 'best' : null;
  S.shown = false;
  changed();
}

function choose(sort) {
  S.sort = sort;
  S.shown = false;
  setSort(sort);
  changed();
}

function sortMenu(e) {
  const items = SORTS.map(([k, l]) => ({ label: l, checked: effectiveSort() === k, fn: () => choose(k) }));
  if (S.q) items.unshift({ label: 'Best match', checked: effectiveSort() === 'best', fn: chooseBest });
  M.ctx.menu(e.currentTarget, items);
}
