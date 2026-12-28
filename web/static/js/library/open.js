// What is open where it stands: its heading, the year tabs and its papers, in piles or spread out.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { T, M, S, fmtN, lower, put, opened, ordered, piled, open, narrow, takeOff, putAway } from './state.js';
import { load, apiQuery, placed } from './data.js';
import { card } from './card.js';
import { spread, reveal } from './spread.js';
import { piles, pileName } from './piles.js';
import { chips } from './more.js';
import { found, line, under } from './find.js';
import { placeOf } from './desk.js';
import { MOTION, fly, still } from './fly.js';
import { start } from './pick.js';

const ORDERS = [['newest', 'Newest first'], ['oldest', 'Oldest first'], ['added', 'Recently added'], ['title', 'Title, A to Z']];
const BEST = ['best', 'Best match first'];
const YEARS_SHOWN = 8;
const FAN = 8;
// How the one-offs lie: a few pixels down and a degree or so round, each its own way.
const DROP = [4, 0, 5, 1, 4, 0, 3, 1];
const TURN = [-1.6, 0.9, -0.7, 1.4, -1.1, 0.8, -1.3, 1.2];

const papers = (n) => `${fmtN(n)} ${n === 1 ? 'paper' : 'papers'}`;
const joined = (words) => (words.length > 1 ? `${words.slice(0, -1).join(', ')} and ${words.at(-1)}` : words[0] ?? '');
const capital = (s) => s.charAt(0).toUpperCase() + s.slice(1);

/* ---------- the heading ---------- */

export const nameOf = (facet, id) => (T.all?.[facet] ?? T.facets?.[facet])?.find((v) => v.value === String(id))?.name;

// The names chosen of one kind, as words of one phrase: what follows the first is in lower case.
const chosenNames = (facet) => joined([...S.f[facet]].map((v) => nameOf(facet, v)).filter(Boolean).map((n, i) => (i ? lower(n) : n)));

function folderName(id) {
  return M.ctx.me().collections?.find((c) => c.id === id)?.name ?? nameOf('collection', id);
}

function title(at) {
  if (S.pile.size) return joined([...S.pile].map((key) => pileName(key, redrawOpen)));
  switch (at.kind) {
    case 'all': return 'All papers';
    case 'week': return 'In this week';
    case 'year': return `Everything from ${joined([...S.f.year].sort())}`;
    case 'folder': return joined([...S.f.collection].map((v) => folderName(Number(v))).filter(Boolean)) || 'Folder';
    case 'face': {
      const names = joined([...S.f.person].map((v) => nameOf('person', v)).filter(Boolean));
      return names ? `${names}’s papers` : 'Papers';
    }
    case 'sender': return chosenNames('sender') || 'Sender';
    case 'type': return chosenNames('type') || 'Kind';
    case 'tag': return capital(chosenNames('tag') || 'tag');
    default: {
      const only = ordered().map(([k]) => k);
      if (S.noDate && only.every((k) => k === 'date')) return 'No date';
      if (only.every((k) => k === 'status')) return S.f.status.has('needs') ? 'Needs a look' : 'Being read';
      return 'Chosen papers';
    }
  }
}

function heading(at) {
  let text = title(at);
  if (S.loose && !S.pile.size) text = `One-offs in ${text}`;
  const years = at.kind === 'year' || at.key === 'date' ? [] : [...S.f.year].sort().concat(S.noDate ? ['no date'] : []);
  return years.length ? `${text}, ${joined(years)}` : text;
}

/* ---------- the head ---------- */

const sorting = () => S.sort || (S.q ? 'best' : 'newest');
const orderLabel = () => (piled() ? 'In piles' : (sorting() === 'best' ? BEST : ORDERS.find(([k]) => k === sorting()))[1]);

function orderMenu(e) {
  const at = opened();
  const items = [];
  // Piles lie only for one folder or face, with nothing beside it but years.
  if ((at.kind === 'folder' || at.kind === 'face') && S.f[at.key].size === 1 && ordered().every(([k]) => k === at.key || k === 'year' || k === 'date')) {
    items.push({ label: 'In piles', checked: piled(), fn: () => narrow('view', 'piles') });
  }
  for (const [k, label] of S.q ? [BEST, ...ORDERS] : ORDERS) items.push({ label, checked: !piled() && sorting() === k, fn: () => narrow('sort', k) });
  items.push({ sep: true },
    { label: 'As pictures', checked: S.view !== 'lines', fn: () => S.view === 'lines' && narrow('view', '') },
    { label: 'As lines', checked: S.view === 'lines', fn: () => narrow('view', 'lines') });
  M.ctx.menu(e.currentTarget, items);
}

// The same button through every redraw: an open menu gives the focus back to it.
function orderButton() {
  T.orderButton ||= h('button', { type: 'button', class: 'btn ghost l-open-order', 'aria-haspopup': 'menu', 'data-key': 'order', onclick: orderMenu });
  const label = orderLabel();
  T.orderButton.setAttribute('aria-label', `Order: ${label}`);
  return put(T.orderButton, icon('sort', 's'), h('span', { class: 'l-open-lbl' }, label));
}

// Up to ten of the papers in sight shrink back to where they came from; the desk is there beneath at once.
function stow(to) {
  if (!to || still()) return;
  const goal = to.getBoundingClientRect();
  const seen = [...T.openEl.querySelectorAll('.l-card-page, .l-open-front')].filter((el) => {
    const box = el.getBoundingClientRect();
    return box.width && box.bottom > 0 && box.top < innerHeight;
  }).slice(0, 10);
  for (const el of seen) {
    const box = el.getBoundingClientRect();
    const ghost = el.cloneNode(true);
    ghost.setAttribute('aria-hidden', 'true');
    Object.assign(ghost.style, { position: 'fixed', top: `${box.top}px`, left: `${box.left}px`, width: `${box.width}px`, height: `${box.height}px`, margin: '0', zIndex: '1000', pointerEvents: 'none' });
    document.body.append(ghost);
    const translate = `${goal.left + goal.width / 2 - box.left - box.width / 2}px ${goal.top + goal.height * 0.3 - box.top - box.height / 2}px`;
    ghost.animate([{ translate: '0 0', scale: '1', opacity: 1 }, { translate, scale: '.2', opacity: 0 }], { duration: MOTION.away.ms, easing: MOTION.away.ease })
      .finished.finally(() => ghost.remove());
  }
}

// The router gives the focus to the page as it hears of a new address, so what is focused here is focused once more.
function focusAfterMove(target, ring = false) {
  const focus = () => target()?.focus({ preventScroll: true, focusVisible: ring });
  focus();
  const again = (e) => {
    if (e.target.id !== 'page') return;
    stop();
    focus();
  };
  const stop = () => document.removeEventListener('focusin', again);
  document.addEventListener('focusin', again);
  setTimeout(stop, 1000);
}

// byKeys: the keyboard was used, so the place it lands on is shown.
export function away(byKeys) {
  const at = opened();
  const what = at?.kind === 'folder' || at?.kind === 'face' ? { [at.kind]: at.id } : 'all';
  stow(placeOf(what) ?? placeOf('all'));
  putAway();
  focusAfterMove(() => placeOf(what) ?? placeOf('all'), byKeys);
}

function failure() {
  // What is up answers an earlier question, rather than only lacking its next page.
  const before = T.stale || T.query !== apiQuery();
  return h('div', { class: 'l-open-failed', role: 'alert' }, icon('warning', 's'),
    h('p', null, before ? `${T.error.replace(/[.]?$/, '.')} The list below is from before.` : T.error),
    T.retry && h('button', { type: 'button', class: 'btn small', 'data-key': 'retry', onclick: T.retry }, 'Try again'));
}

// Lays the list as it now is, from its top, where those that came since were kept out of it.
async function layAnew(e) {
  const ring = e.detail === 0;
  scrollTo(0, 0);
  if (await load()) T.openEl.querySelector('h1')?.focus({ preventScroll: true, focusVisible: ring });
}

/* ---------- what stands under the head ---------- */

// A folder, a face or this week alone needs no chip: the heading says it.
function chosen() {
  const pairs = ordered();
  if (pairs.length === 1 && ['collection', 'person', 'added'].includes(pairs[0][0])) return [];
  return chips();
}

function lineUnder(searching) {
  const me = M.ctx.me();
  // Somebody who sees only some folders is told which.
  const scope = me.all_collections === false && T.base != null && `${me.collections.map((c) => c.name).join(', ')} only`;
  const told = scope && h('span', { class: 'l-open-scope' }, scope);
  // A search's line stands under the head by itself, as it brings its own space.
  if (searching) return [line(), told && h('div', { class: 'l-open-line' }, told)];
  const kids = [chosen(), told].flat().filter(Boolean);
  return kids.length > 0 && h('div', { class: 'l-open-line' }, kids);
}

function yearTab(value, label, on) {
  return h('button', {
    type: 'button', class: 'l-open-tab', 'aria-pressed': String(on), 'data-nav': true, 'data-key': `year:${value}`,
    onclick: () => {
      T.from = null;
      const key = value === 'none' ? 'date' : 'year';
      if (on) takeOff(key, value === 'none' ? undefined : value);
      else narrow(key, value);
    },
  }, label, on && icon('close', 's'));
}

function years() {
  const list = (T.facets?.year || []).map((v) => v.value);
  for (const v of S.f.year) if (!list.includes(v)) list.push(v);
  list.sort().reverse();
  const none = T.facets?.no_date > 0 || S.noDate;
  if (list.length + (none ? 1 : 0) < 2 && !S.f.year.size && !S.noDate) return null;
  // Past the first eight, only those chosen have a tab of their own.
  const shown = list.filter((y, i) => i < YEARS_SHOWN || S.f.year.has(y));
  const earlier = list.filter((y) => !shown.includes(y));
  return h('div', { class: ['l-open-years', (S.f.year.size > 0 || S.noDate) && 'lit'], role: 'group', 'aria-label': 'Year' },
    shown.map((y) => yearTab(y, y, S.f.year.has(y))),
    earlier.length > 0 && h('button', {
      type: 'button', class: 'l-open-tab', 'aria-haspopup': 'menu', 'data-nav': true, 'data-key': 'earlier',
      onclick: (e) => M.ctx.menu(e.currentTarget, earlier.map((y) => ({ label: y, fn: () => { T.from = null; narrow('year', y); } }))),
    }, 'Earlier'),
    none && yearTab('none', 'No date', S.noDate));
}

/* ---------- the papers ---------- */

function inPiles() {
  const { piles: regular, one_offs: fan, loose } = T.piles;
  const few = fan.slice(0, FAN);
  const more = loose > few.length;
  const big = !regular.length;
  const width = big ? 316 : 186;
  // Overlapping only where eight do not fit side by side; a few that do not overlap lie straight.
  const apart = innerWidth >= 1000 && (1240 - width) / Math.max(few.length - 1, 1) > width;
  return [
    (regular.length > 0 || more) && few.length + (more ? 1 : 0) > 0 && h('h2', { class: 'l-open-lab' }, 'One-offs',
      more && h('button', { type: 'button', class: 'l-open-all', 'data-nav': true, 'data-key': 'all', onclick: () => { T.from = null; narrow('loose', 1); } }, `All ${fmtN(loose)}`)),
    few.length > 0 && h('div', { class: ['l-open-fan', big && 'big', !regular.length && !more && 'alone'], style: { '--n': few.length } },
      few.map((d, i) => h('div', { class: 'l-open-slot l-pick-slot', style: { '--i': i, '--y': `${DROP[i]}px`, '--r': `${apart ? 0 : TURN[i]}deg` } }, card(d)))),
    regular.length > 0 && [h('h2', { class: 'l-open-lab' }, 'Regular post'), piles(regular)],
  ];
}

function listed() {
  return [
    h('div', { class: 'l-open-list' }, spread(T.docs)),
    T.next && !T.stale && h('button', { type: 'button', class: 'btn l-open-more', 'data-key': 'more', onclick: () => load({ more: true }) },
      `Show ${fmtN(Math.min(60, placed() - T.docs.length))} more`),
  ];
}

/* ---------- when there is nothing ---------- */

const button = (label, key, fn, cls) => h('button', { type: 'button', class: ['btn', cls], 'data-key': key, onclick: fn }, label);

// A search says for itself what it did not find.
function nothing() {
  return ordered().length
    ? h('div', { class: 'l-open-none' }, h('p', null, 'No papers match all of this. Take something off.'),
      button('Take everything off', 'clear', () => open({})))
    : h('div', { class: 'l-open-none' }, h('p', null, 'Nothing has been filed yet.'));
}

// The words of a refusal: somebody who may only add is in a group already, and is told what became of theirs.
function noAccess() {
  const [head, text] = !M.ctx.can('upload') || M.ctx.can('view') ? ['No documents to show yet', T.error]
    : T.news ? ['Your upload arrived', 'Your groups don’t let you view documents, so it isn’t listed here.']
      : ['You can add files here', 'Your groups don’t let you view documents, so none are listed here.'];
  return h('div', { class: 'l-open-none', role: 'alert' }, h('h2', null, head), h('p', null, text));
}

const failedAtFirst = () => h('div', { class: 'l-open-none', role: 'alert' }, h('h2', null, 'The Library didn’t load'), h('p', null, T.error),
  T.retry && button('Try again', 'retry', T.retry));

const blanks = () => h('div', { class: 'l-open-blanks', 'aria-hidden': 'true' }, Array.from({ length: 7 }, () => h('span')));

/* ---------- drawing ---------- */

export const drawOpen = () => redrawOpen();

// keep: the ids of the papers that have not changed.
export function redrawOpen(keep) {
  const el = T.openEl;
  // A reply can come after the session has ended, with the page still up.
  if (!el || !M.ctx.me()) return;
  const at = opened();
  if (!at) return;
  const focused = document.activeElement;
  const inside = el.contains(focused);
  const key = inside ? focused.dataset.key : null;
  const id = inside ? focused.dataset.id : null;
  const old = new Map(keep ? [...el.querySelectorAll('.l-card[data-id]')].map((c) => [c.dataset.id, c]) : []);

  // What is up answers what was asked, or is the last answer while the next is on its way.
  const loading = !T.error && T.query !== apiQuery();
  const inpiles = Boolean(T.query?.startsWith('piles?') && T.piles);
  const held = inpiles ? T.piles.piles.length + T.piles.one_offs.length > 0 : T.docs.length > 0;
  const settled = !loading && T.loaded && !T.error;
  // Words that were all taken for choices are a search still.
  const searching = Boolean(S.q || S.made.length);
  const none = settled && !T.matches && !searching;
  const name = heading(at);
  const names = (at.key === 'pile' ? S.pile.size : S.f[at.key]?.size) > 1;

  let body;
  if (T.noAccess && T.error) body = noAccess();
  else if (T.error && !held) body = failedAtFirst();
  else if (none) body = nothing();
  else if (held) body = inpiles ? inPiles() : listed();
  else if (loading || !T.loaded) body = blanks();

  put(el,
    h('div', { class: ['l-open-head', M.ctx.can('edit') && 'l-pick-head'] },
      searching ? found() : [
        h('h1', { class: ['title-1', names && 'l-open-many'], tabindex: '-1', 'data-key': 'heading' }, name),
        settled && !T.stale && h('span', { class: 'l-open-count' }, papers(T.matches)),
      ],
      settled && !T.stale && !inpiles && T.waiting > 0 && h('button', { type: 'button', class: 'btn ghost small l-open-new', 'data-nav': true, 'data-key': 'new', onclick: layAnew }, `${fmtN(T.waiting)} new`),
      h('span', { class: 'l-open-gap' }),
      T.error && held && failure(),
      M.ctx.can('edit') && h('button', { type: 'button', class: 'btn ghost l-pick-select', 'data-nav': true, 'data-key': 'pick', onclick: start }, 'Select'),
      orderButton(),
      h('button', { type: 'button', class: 'btn l-open-away', 'data-nav': true, 'data-key': 'away', 'aria-label': 'Put away', onclick: (e) => away(e.detail === 0) },
        icon('close', 's'), h('span', { class: 'l-open-lbl' }, 'Put away'))),
    lineUnder(searching),
    // Until a list has answered, the years at hand are those of the whole Library.
    T.query && years(),
    body,
    searching && under());

  for (const fresh of el.querySelectorAll('.l-card[data-id]')) {
    const was = old.get(fresh.dataset.id);
    if (was && keep.has(Number(fresh.dataset.id)) && was.className === fresh.className) fresh.replaceWith(was);
  }
  const again = key ? el.querySelector(`[data-key="${CSS.escape(key)}"]`) : id && reveal(Number(id));
  if (again) again.focus({ preventScroll: true });
  // A press that opened this lands on its heading, as what was pressed has gone.
  else if (T.from && !S.paper && (document.activeElement === document.body || T.deskEl.contains(document.activeElement))) {
    focusAfterMove(() => el.querySelector('h1'));
  }

  if (T.from && !S.paper && !loading && held && T.flown !== T.query) {
    T.flown = T.query;
    fly(el.querySelectorAll('.l-open-slot, .l-open-pile, .l-card-spread .l-card'), T.from);
    T.from = null;
  }
  if (settled && T.said) {
    const text = searching ? `${papers(T.matches)} found` : `${name}, ${papers(T.matches)}`;
    if (T.told !== text) T.said.textContent = T.told = text;
  }
}
