// Settings: a board of tiles, and the panel one of them grows into. The address names the panel (#/settings/:page/:key),
// and what it does as it changes is here: who may open what, history, and that only one panel is open.
// Everything shown is what the API sends; secrets are write-only, so a stored key or password is never displayed.
import { h } from './dom.js';
import { loadStyles } from './shell.js';
import { fold, parse, replace } from './router.js';
import { uncovered } from './steps.js';
import { destroy as cleanUp } from './settings/ui.js';
import { makeBoard, NAMES } from './settings/board.js';
import { GRANT_MS, makePanel } from './settings/panel.js';
import { grow, shrink } from './settings/grow.js';

const AREAS = {
  email: () => import('./settings/email.js'),
  users: () => import('./settings/users.js'),
  account: () => import('./settings/account.js'),
  theme: () => import('./settings/theme.js'),
  filing: () => import('./settings/filing.js'),
  claude: () => import('./settings/claude.js'),
  collections: () => import('./settings/collections.js'),
  signin: () => import('./settings/signin.js'),
  ai: () => import('./settings/ai.js'),
  log: () => import('./settings/log.js'),
  overview: () => import('./settings/overview.js'),
};

const BOARD = '#/settings';
const FILING = ['rules', 'attributes', 'taxonomy'];
const TWICE_MS = 400; // two taps on the same place within this are a double one
const SAME_PX = 20;
// What is on the tile travels into the panel once the panel has it too. A panel pressed for on the board waits this long
// for that, with its tile pressed in; any other only as long as nobody notices, since nothing on show says it was asked for.
const PRESSED_MS = 250;
const UNNOTICED_MS = 100;

// Which panel an address names, and what of it: the rest of the address. For Filing that is the whole of it.
function target({ page, key }) {
  if (!page || page === 'theme') return {};
  if (page === 'confirmations') return { area: 'email', arg: 'confirmations' };
  if (page === 'taxonomy') return { area: 'filing', arg: 'attributes' };
  if (FILING.includes(page)) return { area: 'filing', arg: key ? `${page}/${key}` : page };
  return page !== 'filing' && Object.hasOwn(AREAS, page) ? { area: page, arg: key } : {};
}
function addressOf(area, arg) {
  if (area === 'filing') return `${BOARD}/${encodeURI(arg || 'rules')}`;
  if (area === 'email' && arg === 'confirmations') return `${BOARD}/confirmations`;
  return `${BOARD}/${area}${arg ? `/${encodeURI(arg)}` : ''}`;
}

// Who sees which tiles, in the order they stand and are read in.
function tilesFor(ctx) {
  const { recovery, link_session: byLink } = ctx.me();
  const admin = ctx.can('manage_settings');
  // Such a link may mend how its person signs in and nothing else; one for a passkey cannot even open Sign-in.
  if (recovery) return { kind: 'recovering', shown: ['account', admin && !byLink && 'signin', 'theme'].filter(Boolean) };
  const people = ctx.can('manage_users');
  if (admin) return { kind: '', shown: ['email', people && 'users', 'account', 'theme', 'filing', 'claude', 'collections', 'signin', 'ai', 'log'].filter(Boolean) };
  return { kind: people ? 'small with-people' : 'small', shown: ['account', 'theme', 'claude', people && 'users'].filter(Boolean) };
}

let screen = null;

export const canLeave = () => screen?.view?.mayLeave() ?? true;
export function destroy() {
  const old = screen;
  screen = null;
  old?.stop();
  cleanUp();
}
// Whoever signs out takes nothing unsaved with them.
addEventListener('archive:signout', destroy);

// The address changed within Settings, and whatever is open has said yes to it.
export function move(params, fresh) { screen?.move(target(params), fresh); }

export async function render(root, params, ctx) {
  const mine = screen = { view: null, move: (to) => { mine.first = to; }, first: target(params), stop() {} };
  const { kind, shown } = tilesFor(ctx);
  await Promise.all(['settings', 'art', 'settings/board', 'settings/panels'].map(loadStyles));
  if (screen !== mine) return;

  const mods = new Map();
  const loaded = new Map();
  const module = (area) => {
    if (!mods.has(area)) mods.set(area, AREAS[area]().then((mod) => { loaded.set(area, mod); return mod; }, (e) => {
      console.warn(e);
      // The browser keeps an import that failed as failed until the page is loaded anew.
      throw Object.assign(new Error('Check your connection and try again.'), { reload: true });
    }));
    return mods.get(area);
  };
  const mayOpen = (area) => (area === 'overview' ? !kind : shown.includes(area) && area !== 'theme');
  // An area whose module has come without a panel has nothing to open.
  const opens = (area) => mayOpen(area) && !(loaded.has(area) && !loaded.get(area).panel);

  const press = (area, arg) => {
    const to = addressOf(area, arg);
    // Pressed again while it is on its way it would start over.
    if (opens(area) && !(view && !view.tile && left !== view && location.hash === to)) ctx.navigate(to);
  };
  const board = makeBoard(ctx, { shown, kind, module, open: press });
  const stage = h('div', { class: 'sboard sb-stage' });
  root.append(board.el, stage);

  /* ---------- opening and closing ---------- */

  let view = null;
  let folding = null; // a step of history being taken back
  let left = null; // the panel whose step back is on its way
  const set = (next) => { view = mine.view = next; };

  async function open(area, arg, fromBoard) {
    const next = makePanel({
      area, ctx, name: NAMES[area],
      spec: () => loaded.get(area)?.panel || {},
      ready: async () => {
        const mod = await module(area);
        await Promise.all((mod.panel?.styles || []).map((s) => loadStyles(`settings/${s}`)));
      },
      data: () => board.data(area),
      plain: () => addressOf(area),
      arg: (hash) => { const to = target(parse(hash).params); return to.area === area ? to.arg : undefined; },
      folding: () => folding,
      changed: (areas) => board.changed(...areas),
      close: () => leave(),
      go: (to, rest) => go(to, rest),
      follow(href, p) {
        const to = target(parse(href).params);
        if (to.area) p.go(to.area, to.arg);
        else p.close();
      },
    });
    next.stage = stage;
    set(next);
    // Filled at once where it can be, so that what is on the tile finds its place in the panel.
    next.shell.classList.add('unseen');
    stage.append(next.scrim, next.shell);
    const from = board.from(area);
    from.classList.toggle('pressed', Boolean(fromBoard));
    const filled = next.fill(arg);
    await Promise.race([filled, new Promise((resolve) => { setTimeout(resolve, fromBoard ? PRESSED_MS : UNNOTICED_MS); })]);
    if (view !== next) return;
    next.shell.classList.remove('unseen');
    if (loaded.has(area) && !loaded.get(area).panel) {
      set(null);
      next.shut();
      next.shell.remove();
      next.scrim.remove();
      from.classList.remove('pressed');
      replace(BOARD);
      return;
    }
    board.el.inert = true;
    from.classList.remove('pressed');
    grow(next, from);
    next.arrive();
  }

  function shut(atOnce) {
    const old = view;
    set(null);
    old.shut();
    // Closed before it had begun to grow.
    if (!old.tile) {
      board.from(old.area).classList.remove('pressed');
      old.shell.remove();
      old.scrim.remove();
      return;
    }
    if (!atOnce) board.el.inert = false;
    shrink(old, atOnce, () => {
      const at = document.activeElement;
      // Not from under somebody who has gone on meanwhile.
      if (!view && screen === mine && (!at || at === document.body || !at.isConnected || at.id === 'page')) board.door(old.area)?.focus({ preventScroll: true });
    });
  }

  // Another panel in this one's place, on the same step of history.
  async function go(area, arg) {
    if (!opens(area)) return;
    if (view?.area === area) while (view.asking()) view.stay();
    else shut(true);
    await folding;
    await uncovered();
    if (screen !== mine) return;
    replace(addressOf(area, arg));
    if (outdated) { redraw(); return; }
    if (view) view.fill(arg);
    else open(area, arg);
  }

  // Closed from within. A step that leads back to the board is taken back; without one the board takes the address.
  async function leave() {
    const old = view;
    while (old.asking()) old.stay();
    await folding;
    await uncovered();
    if (view !== old || left === old) return;
    if (history.state?.board) {
      old.grant();
      left = old;
      // For as long as the step may go unasked.
      setTimeout(() => { if (left === old) left = null; }, GRANT_MS);
      history.back();
      return;
    }
    replace(BOARD);
    if (outdated) redraw();
    else shut();
  }

  function move({ area, arg }, fresh) {
    if (outdated) {
      if (fresh && area) fold().then(redraw);
      else redraw();
      return;
    }
    if (!area || !opens(area)) {
      if (location.hash !== BOARD) replace(BOARD);
      if (view) shut();
      else board.load();
      return;
    }
    // One panel at a time in history too, so that Back leads from any of them to the board.
    if (view && fresh) folding = fold().finally(() => { folding = null; });
    if (view?.area === area) {
      view.fill(arg);
      board.load();
      return;
    }
    const fromBoard = !view?.tile;
    if (view) shut(true);
    else if (fresh) replace(location.hash, { board: true });
    open(area, arg, fromBoard);
  }

  // The second press of a double click belongs to where the first was, not to what that has put under it. On a button
  // that is on or off it is no press of its own: it would undo the first.
  let pressed = null;
  let before = null;
  const onPress = (e) => {
    const where = e.target.closest('.spanel, .sb-scrim, .board-wrap');
    // Not every browser counts a finger's taps.
    const second = e.detail > 1 || (e.pointerType === 'touch' && before?.pointerType === 'touch'
      && e.timeStamp - before.timeStamp < TWICE_MS && Math.hypot(e.clientX - before.clientX, e.clientY - before.clientY) < SAME_PX);
    before = e;
    if (!second) pressed = where;
    else if (where !== pressed || e.target.closest('[aria-pressed], [role="switch"]')) {
      e.preventDefault();
      e.stopImmediatePropagation();
    }
  };
  addEventListener('click', onPress, true);

  // What this person may see can change under them, and then the whole of it is drawn again, as the address says.
  const allowed = JSON.stringify(tilesFor(ctx));
  // An open panel they may still use is left first where something typed in it would be lost. The board is out of reach
  // behind it.
  let outdated = false;
  const onMe = () => queueMicrotask(() => {
    if (screen !== mine || !ctx.me()) return;
    const now = tilesFor(ctx);
    outdated = JSON.stringify(now) !== allowed;
    if (!outdated) return;
    const still = view && (view.area === 'overview' ? !now.kind : now.shown.includes(view.area));
    if (!still || dispatchEvent(new Event('archive:unsaved', { cancelable: true }))) redraw();
  });
  async function redraw() {
    if (screen !== mine) return;
    // Its step back to the board is on its way already.
    const closing = view && left === view;
    destroy();
    board.el.remove();
    stage.remove();
    await render(root, parse(location.hash).params, ctx);
    // The panel went, and its step in history goes with it, or Back would lead from the board to the board.
    if (!closing && location.hash === BOARD && history.state?.board) await fold();
  }
  addEventListener('archive:me', onMe);

  mine.move = move;
  mine.stop = () => {
    removeEventListener('archive:me', onMe);
    removeEventListener('click', onPress, true);
    board.stop();
    if (!view) return;
    view.shut();
    set(null);
  };
  board.load();
  const { area, arg } = mine.first;
  if (area && mayOpen(area)) open(area, arg);
  else if (location.hash !== BOARD) replace(BOARD);
}
