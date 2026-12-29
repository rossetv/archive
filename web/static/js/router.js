// Hash routes. A screen module exports render(root, params, ctx) and, optionally, destroy(), canLeave(next)
// (a boolean or a promise of one, asked before another address replaces it; next as parse() gives it, none when
// signing out) and move(params, fresh): it then stays on screen when the address changes to another of its own,
// one behind the ? or of another route with the same source included. fresh: a new step in history, not a step
// along it. A screen that moves so looks after its own scroll and focus.
import { h } from './dom.js';
import { lost, session } from './api.js';
import { loadFresh, updated, updatedCard } from './update.js';
import * as steps from './steps.js';

// How long a page may draw nothing before the spinner goes over the old one.
const HOLD_MS = 400;

const routes = [];
const modules = new Map();
let active = null;
let token = 0;
let drawn = 0;
// The history index of the entry on screen, so a refused move can be undone.
let shown = 0;
let spinner = null;
let started = null;
// The page being left, on screen until the next one has something to show.
let held = null;

// pattern: 'library', 'doc/:id', 'settings/:page?'. source: a module or a function returning one (a dynamic import).
export function register(pattern, source) {
  const parts = pattern.split('/').map((p) => {
    const optional = p.endsWith('?');
    return p.startsWith(':') ? { param: p.slice(1).replace('?', ''), optional } : { literal: p };
  });
  routes.push({ pattern, parts, source });
}

export function parse(hash = location.hash) {
  let segs;
  try {
    segs = hash.replace(/^#\/?/, '').split('?')[0].split('/').filter(Boolean).map(decodeURIComponent);
  } catch {
    return { route: null, name: 'not-found', params: {}, hash };
  }
  if (!segs.length) segs.push('library');
  for (const r of routes) {
    const params = {};
    let ok = true;
    r.parts.forEach((p, i) => {
      if (!ok) return;
      if (p.literal !== undefined) ok = segs[i] === p.literal;
      else if (segs[i] !== undefined) params[p.param] = segs[i];
      else ok = p.optional;
    });
    if (ok && segs.length <= r.parts.length) return { route: r, name: segs[0], params, hash };
  }
  return { route: null, name: segs[0], params: {}, hash };
}

export const navigate = (hash) => steps.navigate(hash);

// What the screen on show says to being left for good, as by signing out.
export const canLeave = () => active?.mod.canLeave?.() ?? true;

// Whether next is another address of the screen on show.
const own = (next) => Boolean(next.route) && next.route.source === active?.route?.source;

// Rewrites the address of the screen on show: the entry keeps its place in history, and Back knows where to return.
// more: what the screen keeps in the entry's state.
export function replace(hash, more) {
  // Going back has already put another screen's address there, while this one waits for a save.
  if (active && parse().name !== active.name) return;
  history.replaceState(more ? { ...history.state, ...more } : history.state, '', hash);
  // Or a link back to the address as it was before would look like no change.
  steps.heard();
  // After a step of our own back, this is an entry the router was not told it is on.
  shown = history.state?.n ?? shown;
  const next = parse();
  if (active?.name === next.name) active.hash = location.hash;
  else if (own(next)) {
    Object.assign(active, next);
    started.onChange(next, true);
  }
}

export const current = () => (active ? { name: active.name, params: active.params } : null);

// A sign of life for a slow load; the stylesheet holds it back so that a quick one shows nothing.
export const waiting = () => h('div', { class: 'wait', role: 'status' }, h('span', { class: 'spinner big' }), h('span', { class: 'vh' }, 'Loading'));

async function go() {
  const mine = ++token;
  steps.heard();
  const { ctx, allow } = started;
  const next = parse();
  let entry = history.state?.n;
  // Only now, on the first sight of an entry, is its address newly opened.
  const opened = entry === undefined;
  if (opened) {
    entry = shown + 1;
    history.replaceState({ ...history.state, n: entry }, '');
  }
  if (!allow(next, opened)) return;
  // Signed out, nothing can be saved, so there is nothing to ask.
  if (active?.mod.canLeave && ctx.me()) {
    const move = steps.deciding(entry - shown);
    let ok = false;
    try { ok = await active.mod.canLeave(next); } catch (e) { console.error(e); }
    if (mine !== token) return move.drop();
    if (!ok) return move.stay();
    await move.leave();
    if (mine !== token) return;
    entry = history.state?.n ?? entry;
  }
  shown = entry;
  // Not once signed out, or while a page is on its way in: that one is drawn as ever.
  if (active?.mod.move && !held && ctx.me() && own(next)) {
    Object.assign(active, next);
    started.onChange(next, true);
    active.mod.move(next.params, opened);
    return;
  }
  show(next);
}

// Takes back the step that the address on show was opened with, and puts that address on the entry beneath.
export async function fold() {
  const { hash } = location;
  await steps.under();
  history.replaceState(history.state, '', hash);
  steps.heard();
  shown = history.state?.n ?? shown;
}

function leaveScreen() {
  try { active?.mod.destroy?.(); } catch (e) { console.error(e); }
  active = null;
}

// Lets the new page in: what stood for the old one goes in the same frame, so that neither prints over the other.
function swap() {
  if (!held) return;
  held.watch.disconnect();
  clearTimeout(held.timer);
  for (const el of held.layers) el.remove();
  held.root.style.opacity = '';
  held = null;
}

// A layer of what is being left, which nothing can click, focus or read out.
function layer(el, name) {
  el.classList.add(name);
  el.inert = true;
  el.setAttribute('aria-hidden', 'true');
  return el;
}

// The floating bar, which the screen's destroy() is about to clear, as it looks now.
function copyBar(host) {
  if (!host?.firstElementChild) return null;
  const copy = host.cloneNode(true);
  copy.removeAttribute('id');
  [...host.children].forEach((bar, i) => { copy.children[i].style.width = `${bar.offsetWidth}px`; });
  return layer(copy, 'leaving-bar');
}

// Copies what root shows into a layer in the same place, until the next page draws. A copy, so that
// what the screen left holds is out of the document: nothing it still does can show.
function hold(root) {
  const { top, left, width } = root.getBoundingClientRect();
  // The frame is about to take the new page's classes, which may pad it differently.
  const { padding } = getComputedStyle(root);
  const el = layer(root.cloneNode(false), 'leaving-page');
  el.removeAttribute('id');
  el.classList.toggle('was-scrolled', scrollY > 6);
  Object.assign(el.style, { position: 'fixed', top: `${top}px`, left: `${left}px`, width: `${width}px`, margin: '0', padding });
  // A copy starts a box's scrolling over.
  const inside = [...root.querySelectorAll('*')];
  const scrolled = inside.map((n, i) => [i, n.scrollTop, n.scrollLeft]).filter(([, y, x]) => y || x);
  el.append(...[...root.childNodes].map((n) => n.cloneNode(true)));
  // After root, so that a search of the document meets the new page first.
  root.after(el);
  const copies = el.querySelectorAll('*');
  for (const [i, y, x] of scrolled) { copies[i].scrollTop = y; copies[i].scrollLeft = x; }
  return el;
}

// Text that only a screen reader hears, as a screen's hidden heading, shows nothing yet.
const unseen = (root) => [...root.querySelectorAll('.vh')].reduce((n, el) => n + el.textContent.trim().length, 0);

function show(next) {
  const left = active?.mod;
  const root = started.root(next);
  // Only a screen's own page, and never for the same address drawn again, which may be for other rights,
  // nor once signed out.
  const keep = left && active.hash !== next.hash && started.ctx.me() && root === started.root(active);
  // A page still waiting to draw leaves the older one there.
  const taking = keep && !held && root.childNodes.length > 0;
  const host = started.ctx.barHost;
  const bar = taking ? copyBar(host) : null;
  leaveScreen();
  // Before the frame changes and scrolls to the top.
  const el = taking ? hold(root) : null;
  if (bar) host.before(bar);
  if (!keep) swap();
  started.onChange(next);
  // A box of its own for each visit, taken out with it: what arrives for a screen once left goes nowhere.
  const box = h('div', { class: 'visit' });
  root.replaceChildren(box);
  if (el) held = { layers: [el, bar].filter(Boolean), root };
  if (!held) return fill(next, box, left);
  held.watch?.disconnect();
  root.style.opacity = '0';
  const drawnSomething = () => root.textContent.trim().length > unseen(root) && swap();
  held.watch = new MutationObserver(drawnSomething);
  held.watch.observe(root, { childList: true, subtree: true, characterData: true });
  // Counted from the first page left, so that quick moves cannot keep it for ever.
  held.timer ??= setTimeout(() => {
    // Waited for long enough already: no delay of its own.
    spinner.style.animationDelay = '0s';
    document.body.append(spinner);
  }, HOLD_MS);
  return fill(next, box, left);
}

// Whether an update is behind what failed, which has then been seen to.
async function outdated(mine, box) {
  if (!await updated()) return false;
  if (mine === drawn && !loadFresh()) {
    leaveScreen();
    box.replaceChildren(updatedCard());
  }
  return true;
}

async function fill(next, box, left) {
  const mine = ++drawn;
  const { ctx, unavailable } = started;
  const failed = (problem, retry) => {
    leaveScreen();
    box.replaceChildren(unavailable(problem, retry));
  };
  // One already showing carries on: a new one would be hidden again for a moment.
  const own = spinner = spinner?.isConnected ? spinner : waiting();
  // With the old page still up, it waits for that to go.
  if (!own.isConnected && !held) document.body.append(own);
  try {
    if (!next.route) return failed('unknown');
    let mod = modules.get(next.route);
    if (!mod) {
      const src = next.route.source;
      try {
        mod = typeof src === 'function' ? await src() : src;
      } catch (e) {
        console.error(e);
        if (await outdated(mine, box) || mine !== drawn) return;
        // A browser keeps a failed import failed until the page is reloaded: once, so it cannot go round.
        const reload = () => { session.set('archive-reloaded', location.hash); location.reload(); };
        return failed(session.get('archive-reloaded') === location.hash ? 'broken' : 'unreachable', reload);
      }
      modules.set(next.route, mod);
      if (mine !== drawn) return;
    }
    // A screen may hold what a reload would lose, such as a sign-in half done, so a move within it loads nothing anew.
    if (mod !== left && loadFresh()) return;
    const before = lost();
    let problem = '';
    try {
      active = { name: next.name, route: next.route, params: next.params, hash: next.hash, mod };
      await mod.render(box, next.params, ctx);
    } catch (e) {
      console.error(e);
      problem = 'broken';
    }
    if (mine !== drawn) return;
    // Screens show their own message for a failed read; the unreachable one, which retries, replaces it.
    if (lost() !== before) problem = 'unreachable';
    if (problem === 'broken' && (await outdated(mine, box) || mine !== drawn)) return;
    if (problem) failed(problem, go);
    else session.drop('archive-reloaded');
  } finally {
    // A later screen has taken it over, and removes it.
    if (mine === drawn) {
      own.remove();
      swap();
    }
  }
}

// opts.spinner: the one the first load put up, if it did.
export function start(opts) {
  started = opts;
  spinner = opts.spinner;
  // Signing out leaves nothing of the page behind.
  addEventListener('archive:signout', swap);
  steps.watch({
    // Back on the page already showing: a refused or abandoned move, not a reason to draw it again.
    moved: () => { if (active && location.hash === active.hash) token++; else go(); },
    redraw: go,
  });
  return go();
}
