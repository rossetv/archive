// The board: one screen of tiles, and at its top right how things stand. An area's module exports
//   tile = { open, load(ctx), draw(data, tools) }
// open names the button that covers the tile, load reads what it shows (reads.js), draw returns its nodes. tools:
//   ctx, small (a smaller board), state: { problem, todo } from /api/health: the part that is failing, with its
//   state 'bad' or 'warn', and what is left to set up
//   open(arg)          opens the panel, at arg
//   redraw(data)       draws the tile again, with what was read or with other data
//   changed(...areas)  has those tiles, the Log's and the line at the top read anew: after a save made on the tile
// Each tile asks for itself: one that fails or is slow holds up no other, and still opens. Until it is drawn, and until
// the next answer, it stands as it was: the first time with its name alone, in the size it will have.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { loadStyles, signOut } from '../shell.js';
import { say } from './ui.js';
import * as reads from './reads.js';
import { released } from './save.js';
import { quiet, tileHead } from './parts.js';

export const NAMES = {
  email: 'Email', users: 'People', account: 'You', theme: 'Theme', filing: 'Filing', claude: 'Claude', collections: 'Collections',
  signin: 'Sign-in', ai: 'AI', log: 'Log', overview: 'How things stand',
};
// As they stand under each other on a phone, where the smaller boards have You first.
const NARROW = ['email', 'users', 'filing', 'collections', 'account', 'theme', 'claude', 'signin', 'ai', 'log'];
const narrow = matchMedia('(width < 900px)');

// The place of a part of the health report, or of what is left to do.
const PLACES = { confirmations: 'email', rules: 'filing', attributes: 'filing', taxonomy: 'filing' };
const placeOf = (link = '') => {
  const [, page] = link.match(/^#\/settings\/(\w+)/) || [];
  return PLACES[page] || page;
};

const NEEDS = { ai: 'The AI has stopped' };

// What the line says, and what each tile is told: by place { problem, todo }.
export function standing({ parts, todo = [] }, may = () => true) {
  const by = {};
  const at = (area) => (by[area] ||= { problem: null, todo: [] });
  const failing = parts.filter((x) => (x.state === 'bad' || x.state === 'warn') && may(PLACES[x.key] || x.key));
  // The worst of a place's parts stands for it.
  for (const x of [...failing].sort((a, b) => (b.state === 'bad') - (a.state === 'bad'))) at(PLACES[x.key] || x.key).problem ||= x;
  for (const x of todo) if (placeOf(x.link)) at(placeOf(x.link)).todo.push(x);
  const places = Object.keys(by).filter((area) => by[area].problem);
  let tone = 'ok';
  let text = 'Everything is working';
  if (places.length) {
    tone = 'bad';
    const [area] = places;
    text = places.length > 1 ? `${places.length} things need you`
      : (area === 'ai' && by.ai.problem.state === 'bad' && NEEDS.ai) || (NAMES[area] ? `${NAMES[area]} needs you` : '1 thing needs you');
  } else if (todo.length) {
    tone = 'warn';
    text = `${todo.length} ${todo.length === 1 ? 'thing' : 'things'} left to set up`;
  }
  return { tone, text, by };
}

const NOTHING = { problem: null, todo: [] };

// The quick tiles are drawn together: the first wait this long for the others.
const TOGETHER_MS = 300;
// A tile says how its area stands, so none says it before that is known, short of an answer that never comes.
const STANDING_MS = 2000;
const after = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });
// Of these the health report says nothing.
const PRIVATE = ['account', 'theme'];

// In a narrow window a row is as tall as what is in it, so this device keeps how tall each tile last was at a width, and
// nothing of what it says: { who, at: [[width, { area: height }]] }, the width seen last at the end. Without it the style
// sheet's heights stand.
const HEIGHTS = 'archive-tiles';
const WIDTHS = 4; // upright, on its side, and a window or two
function heightsOf(who) {
  try {
    const all = JSON.parse(localStorage.getItem(HEIGHTS));
    if (all?.who === who) return new Map(all.at);
  } catch { /* private mode, or not ours */ }
  return new Map();
}
function keepHeights(who, at) {
  try { localStorage.setItem(HEIGHTS, JSON.stringify({ who, at: [...at] })); } catch { /* the next opening goes by the style sheet */ }
}

// kind: '' for the whole board, else 'small', 'small with-people' or 'recovering'. module(area) resolves to the area's.
export function makeBoard(ctx, { shown, kind, module, open }) {
  const full = !kind;
  let state = {};
  const tiles = new Map();

  let known;
  const standingKnown = new Promise((resolve) => { known = resolve; });
  const came = new Set();
  let all;
  const allCame = new Promise((resolve) => { all = resolve; });
  let together;
  // Resolves once a tile may be drawn for the first time.
  const first = (area) => {
    came.add(area);
    if (came.size === tiles.size) all();
    return together;
  };
  // The name stands where it will.
  const nameAlone = (area) => {
    if (area === 'theme' || (area === 'account' && full)) return h('div', { class: 'say' }, h('h2', null, NAMES[area]), quiet('\u00a0'));
    return [tileHead(NAMES[area]), area === 'signin' && quiet('\u00a0')];
  };

  function makeTile(area) {
    const opens = area !== 'theme' && h('button', { type: 'button', class: 'open', 'aria-label': `Open ${NAMES[area]}`, 'aria-haspopup': 'dialog', onclick: () => open(area) });
    const el = h('article', { class: `tile t-${area} waiting`, 'data-tile': area }, opens, h('div', { class: 'inner' }, nameAlone(area)));
    const it = { area, el, data: undefined, mod: null, turn: 0 };
    const show = (nodes) => {
      const inner = el.querySelector(':scope > .inner');
      const at = inner.contains(document.activeElement) && (document.activeElement.getAttribute('aria-label') || document.activeElement.textContent);
      const next = h('div', { class: 'inner' }, nodes);
      inner.replaceWith(next);
      stand(it, false);
      measureSoon();
      // Drawn again, it keeps the keyboard's place.
      if (at) ([...next.querySelectorAll('button, input, a[href]')].find((x) => (x.getAttribute('aria-label') || x.textContent) === at) || opens || null)?.focus({ preventScroll: true });
    };
    it.draw = (data = it.data) => {
      it.data = data;
      if (!it.came || it.failed) return;
      show(it.mod.tile.draw(data, { ctx, small: !full, state: state[area] || NOTHING, open: (arg) => open(area, arg), redraw: it.draw, changed }));
    };
    it.load = async () => {
      const mine = ++it.turn;
      try {
        it.mod ||= await module(area);
        const { tile, panel } = it.mod;
        // An area with nothing to open is only told of.
        if (opens) {
          opens.hidden = !panel;
          opens.setAttribute('aria-label', tile?.open || `Open ${NAMES[area]}`);
        }
        if (!tile) {
          stand(it, false);
          first(area);
          return;
        }
        const [data] = await Promise.all([tile.load?.(ctx), ...(panel?.styles || []).map((s) => loadStyles(`settings/${s}`))]);
        if (!it.came) {
          if (full && !PRIVATE.includes(area)) await standingKnown;
          await first(area);
        }
        // Drawn under a press, a tile moves what is pressed from under it.
        await released();
        // A later answer is newer.
        if (mine !== it.turn) return;
        it.failed = false;
        it.came = true;
        it.draw(data);
      } catch (e) {
        await first(area);
        await released();
        if (mine !== it.turn) return;
        console.warn(e);
        it.failed = true;
        show([tileHead(NAMES[area]), h('p', { class: 'sb-quiet' }, 'Didn’t load')]);
      }
    };
    tiles.set(area, it);
    return it;
  }
  shown.forEach(makeTile);

  /* ---------- how tall they were ---------- */

  const who = ctx.me().user?.id;
  const heights = heightsOf(who);
  function stand(it, waiting = it.el.classList.contains('waiting')) {
    it.el.classList.toggle('waiting', waiting);
    const last = waiting && narrow.matches && heights.get(innerWidth)?.[it.area];
    it.el.style.minHeight = last ? `${last}px` : '';
  }
  function measure() {
    if (!narrow.matches || !el.isConnected) return;
    // To the fraction of a pixel, or what stands below a waiting tile lands beside where it will.
    const now = [...tiles.values()].filter((it) => it.came && !it.failed && it.el.offsetHeight).map((it) => [it.area, parseFloat(getComputedStyle(it.el).height)]);
    if (!now.length) return;
    const next = { ...heights.get(innerWidth), ...Object.fromEntries(now) };
    heights.delete(innerWidth);
    heights.set(innerWidth, next);
    if (heights.size > WIDTHS) heights.delete(heights.keys().next().value);
    keepHeights(who, heights);
  }
  // No ResizeObserver: WebKit reports an error when a tile changes size while an observer of it is being told.
  let due = 0;
  function measureSoon() {
    due ||= requestAnimationFrame(() => { due = 0; measure(); });
  }
  addEventListener('resize', measureSoon);
  addEventListener('pagehide', measure);
  document.fonts.ready.then(measureSoon);

  /* ---------- how things stand ---------- */

  const line = full && h('button', { type: 'button', class: 'health-line', 'data-tile': 'overview', 'aria-haspopup': 'dialog', hidden: true, onclick: () => open('overview') });
  let asked = 0;
  async function look() {
    if (!full) return;
    const mine = ++asked;
    let told;
    try { told = await reads.health(); } catch { known(); return; } // what was said stays, and the next look tries again
    await released();
    if (mine !== asked) return;
    const { tone, text, by } = standing(told, (area) => area !== 'users' || ctx.can('manage_users'));
    line.hidden = false;
    line.className = `health-line ${tone}`;
    line.replaceChildren(h('span', { class: ['dot', tone] }), text);
    const before = state;
    state = by;
    for (const it of tiles.values()) if (JSON.stringify(before[it.area]) !== JSON.stringify(by[it.area])) it.draw();
    known();
  }
  // Who is signed in is read again whenever something may have been mended or broken.
  addEventListener('archive:me', look);

  async function changed(...areas) {
    for (const area of new Set([...areas.flat(), 'log'])) tiles.get(area)?.load();
    if (full) await ctx.refreshMe().catch(look);
    else if (areas.includes('account')) await ctx.refreshMe().catch(() => {});
  }

  /* ---------- the board ---------- */

  const grid = h('div', { class: ['board', full && !shown.includes('users') && 'no-people'] });
  // The keyboard goes from tile to tile as they stand.
  const order = () => {
    const at = document.activeElement;
    const list = narrow.matches ? [...shown].sort((a, b) => ((!full && b === 'account') - (!full && a === 'account')) || NARROW.indexOf(a) - NARROW.indexOf(b)) : shown;
    grid.append(...list.map((area) => tiles.get(area).el));
    tiles.forEach((it) => stand(it));
    if (grid.contains(at)) at.focus({ preventScroll: true });
  };
  order();
  narrow.addEventListener('change', order);

  const el = h('div', { class: ['sboard', 'board-wrap', kind] },
    h('div', { class: 'board-head' }, h('h1', { class: 'title-1' }, 'Settings'), line),
    kind === 'recovering' && h('p', { class: 'recovering-note' }, icon('info'),
      h('span', null, 'This link only opens your own settings. Once you have added a way to sign in, sign out and sign in with it to see your documents.'),
      h('button', { type: 'button', class: 'btn small', onclick: () => signOut() }, 'Sign out')),
    grid);
  // The region that says what only shows is there before there is anything to say.
  say('');

  return {
    el, changed,
    // Where a panel grows from: its tile, or the line at the top.
    from: (area) => (area === 'overview' ? line : tiles.get(area)?.el),
    door: (area) => (area === 'overview' ? line : tiles.get(area)?.el.querySelector(':scope > .open')),
    data: (area) => tiles.get(area)?.data,
    load() {
      together ||= Promise.race([allCame, after(TOGETHER_MS)]);
      after(STANDING_MS).then(known);
      tiles.forEach((it) => it.load());
      look();
    },
    stop() {
      removeEventListener('archive:me', look);
      narrow.removeEventListener('change', order);
      removeEventListener('resize', measureSoon);
      removeEventListener('pagehide', measure);
      cancelAnimationFrame(due);
      // Left before it was told of what has just been drawn.
      measure();
      tiles.forEach((it) => { it.turn += 1; });
    },
  };
}
