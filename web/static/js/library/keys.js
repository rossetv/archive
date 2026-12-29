// The keys of the Library. `/` comes from the shell, and Ctrl or Cmd with Z is the message's own.
import { T, S, M, layer, selectionOn } from './state.js';
import { closePaper } from './view.js';
import { away } from './open.js';
import { end as endPicking, pick, pickPile, tab } from './pick.js';
import { take } from './find.js';
import { reveal } from './spread.js';
import { load } from './data.js';
import { clearSearch, closePanel, panelOpen } from './band.js';

// Where the keyboard was before it went down to the desk at the foot.
let came = null;

// The way each moving key goes.
const WAYS = { ArrowRight: [1, 0], ArrowLeft: [-1, 0], ArrowDown: [0, 1], ArrowUp: [0, -1], j: [0, 1], k: [0, -1] };

export function onKey(e) {
  if (e.metaKey || e.ctrlKey || e.altKey || e.defaultPrevented) return;
  // A menu or sheet that this same key has just closed is still leaving.
  if (document.querySelector('.menu,.overlay,.leaving:not(.toast, .bar)')) return;
  if (e.key === 'Tab') return tab(e);
  const typing = e.target.closest?.('input,textarea,select,[contenteditable="true"]');
  if (e.key === 'Escape') return escape(e, typing);
  if (typing) {
    if (e.target === T.input && !e.isComposing) searchKey(e);
    return;
  }
  // The large view has keys of its own.
  if (S.paper) return;
  if (WAYS[e.key]) return move(e);
  const at = document.activeElement;
  if (e.key.toLowerCase() === 'x') return toggle(e, at);
  if (selectionOn() && (e.key === 'Enter' || e.key === ' ') && at?.matches('.l-card[data-id]')) {
    e.preventDefault();
    pick(Number(at.dataset.id), e.shiftKey);
  }
}

// One step at a time: the panel, the large paper, picking, the words, what is open.
function escape(e, typing) {
  const inBox = e.target === T.input;
  if (closePanel()) { /* and no further */ } else if (S.paper) closePaper();
  else if (selectionOn()) endPicking();
  else if (typing && !inBox) return;
  else if (S.q || S.made.length || (inBox && T.input.value)) clearSearch();
  else if (layer() === 'open') away(true);
  else if (inBox) T.input.blur();
  else return;
  e.preventDefault();
}

const hasWords = () => Boolean(T.input.value.trim() || S.q);

function searchKey(e) {
  if (e.key !== 'ArrowDown' && e.key !== 'Enter') return;
  e.preventDefault();
  if (e.key === 'ArrowDown' && panelOpen()) moveTo(T.searchEl.querySelector('.l-band-panel [data-nav]'));
  // What was found is the search's to go to, also before the words are read.
  else if (hasWords()) take();
}

function toggle(e, at) {
  if (!M.ctx.can('edit')) return;
  const pile = at?.dataset.key && T.piles?.piles.find((p) => p.key === at.dataset.key);
  const card = at?.closest('.l-card[data-id]') ?? (T.current && reveal(T.current));
  if (!pile && !card) return;
  e.preventDefault();
  if (pile) return pickPile(pile);
  card.focus({ preventScroll: true });
  pick(Number(card.dataset.id), e.shiftKey);
}

const reachable = (el) => !el.closest('[inert]') && el.checkVisibility({ visibilityProperty: true });
const middle = (el) => { const r = el.getBoundingClientRect(); return [r.left + r.width / 2, r.top + r.height / 2]; };

// To the nearest thing that lies that way. The desk at the foot is fixed over the page, so it is gone to only when
// nothing in the page lies that way.
function move(e) {
  const [x, y] = WAYS[e.key];
  const panel = document.activeElement?.closest('.l-band-panel');
  // The paper last on may be so far out of sight that it has left the page.
  if (!panel && !document.activeElement?.closest('[data-nav]') && T.current) reveal(T.current);
  const page = [...(panel ?? T.lib).querySelectorAll('[data-nav]')].filter(reachable);
  const foot = panel ? [] : [...T.searchEl.querySelectorAll('.l-band-dock [data-nav]')].filter(reachable);
  const from = document.activeElement?.closest('[data-nav]');
  const atFoot = foot.includes(from);
  let best = null;
  if (!from || !(atFoot || page.includes(from))) {
    const all = [...page, ...foot];
    best = all.find((el) => el.dataset.id && Number(el.dataset.id) === T.current) ?? all.find((el) => el.dataset.id) ?? all[0];
  } else if (atFoot && y < 0 && page.includes(came)) {
    best = came;
  } else {
    best = nearest(from, atFoot ? foot : page, x, y);
    // The next papers are still on their way: the keyboard waits for them where it is.
    if (!best && !atFoot && !panel && y > 0 && layer() === 'open' && T.next && !T.error && !T.unchecked) {
      e.preventDefault();
      if (!T.busy) load({ more: true });
      return;
    }
    best ??= nearest(from, atFoot ? page : foot, x, y);
    if (!atFoot && foot.includes(best)) came = from;
  }
  if (!best) return;
  e.preventDefault();
  moveTo(best);
}

function nearest(from, among, x, y) {
  const [ax, ay] = middle(from);
  let best = null;
  let least = Infinity;
  for (const el of among) {
    if (el === from) continue;
    const [bx, by] = middle(el);
    const along = (bx - ax) * x + (by - ay) * y;
    // What lies off to a side counts for more than what lies further on.
    const score = along + (Math.abs((bx - ax) * y) + Math.abs((by - ay) * x)) * 2.2;
    if (along > 8 && score < least) { least = score; best = el; }
  }
  return best;
}

export function moveTo(el) {
  T.current = Number(el.dataset.id) || null;
  el.focus({ preventScroll: true });
  // Scrolled only as far as its margins ask, clear of the top bar and of the band at the foot.
  const band = !el.closest('.l-band, .l-view') && T.searchEl.querySelector('.l-band-dock');
  if (band) el.style.scrollMarginBlock = `96px ${Math.max(0, innerHeight - band.getBoundingClientRect().top) + 16}px`;
  el.scrollIntoView({ block: 'nearest' });
}

// To the first of what was found, with what is said of the search in sight above it.
export function moveToFirst(el) {
  T.current = Number(el.dataset.id) || null;
  el.focus({ preventScroll: true });
  scrollTo(0, 0);
}
