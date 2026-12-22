// Hash routes. A screen module exports render(root, params, ctx) and, optionally, destroy() and canLeave()
// (a boolean or a promise of one, asked before another page replaces it).
import { h } from './dom.js';
import { lost, session } from './api.js';
import { loadFresh, updated, updatedCard } from './update.js';
import * as steps from './steps.js';

const routes = [];
const modules = new Map();
let active = null;
let token = 0;
let drawn = 0;
let drawnHash = null;
// The history index of the entry on screen, so a refused move can be undone.
let shown = 0;
let spinner = null;
let started = null;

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

// Rewrites the address of the screen on show: the entry keeps its place in history, and Back knows where to return.
export function replace(hash) {
  history.replaceState(history.state, '', hash);
  // Or a link back to the address as it was before would look like no change.
  steps.heard();
  if (active?.name === parse(hash).name) active.hash = location.hash;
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
  if (entry === undefined) {
    entry = shown + 1;
    history.replaceState({ ...history.state, n: entry }, '');
  }
  if (!allow(next)) return;
  // Signed out, nothing can be saved, so there is nothing to ask.
  if (active?.mod.canLeave && ctx.me()) {
    const move = steps.deciding(entry - shown);
    let ok = false;
    try { ok = await active.mod.canLeave(); } catch (e) { console.error(e); }
    if (mine !== token) return move.drop();
    if (!ok) return move.stay();
    await move.leave();
    if (mine !== token) return;
    entry = history.state?.n ?? entry;
  }
  shown = entry;
  show(next);
}

function leaveScreen() {
  try { active?.mod.destroy?.(); } catch (e) { console.error(e); }
  active = null;
}

function show(next) {
  const left = active?.mod;
  leaveScreen();
  started.onChange(next);
  const root = started.root(next);
  root.replaceChildren();
  // A move to another screen fades it in: not the first load, nor the same address drawn again. Taking the
  // class off and reading a size starts the animation afresh.
  root.classList.remove('screen-in');
  if (drawnHash !== null && drawnHash !== next.hash) {
    void root.offsetWidth;
    root.classList.add('screen-in');
  }
  drawnHash = next.hash;
  fill(next, root, left);
}

// Whether an update is behind what failed, which has then been seen to.
async function outdated(mine, root) {
  if (!await updated()) return false;
  if (mine === drawn && !loadFresh()) {
    leaveScreen();
    root.replaceChildren(updatedCard());
  }
  return true;
}

async function fill(next, root, left) {
  const mine = ++drawn;
  const { ctx, unavailable } = started;
  const failed = (problem, retry) => {
    leaveScreen();
    root.replaceChildren(unavailable(problem, retry));
  };
  // One already showing carries on: a new one would be hidden again for a moment.
  const own = spinner = spinner?.isConnected ? spinner : waiting();
  if (!own.isConnected) document.body.append(own);
  try {
    if (!next.route) return failed('unknown');
    let mod = modules.get(next.route);
    if (!mod) {
      const src = next.route.source;
      try {
        mod = typeof src === 'function' ? await src() : src;
      } catch (e) {
        console.error(e);
        if (await outdated(mine, root) || mine !== drawn) return;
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
      active = { name: next.name, params: next.params, hash: next.hash, mod };
      await mod.render(root, next.params, ctx);
    } catch (e) {
      console.error(e);
      problem = 'broken';
    }
    if (mine !== drawn) return;
    // Screens show their own message for a failed read; the unreachable one, which retries, replaces it.
    if (lost() !== before) problem = 'unreachable';
    if (problem === 'broken' && (await outdated(mine, root) || mine !== drawn)) return;
    if (problem) failed(problem, go);
    else session.drop('archive-reloaded');
  } finally {
    // A later screen has taken it over, and removes it.
    if (mine === drawn) own.remove();
  }
}

// opts.spinner: the one the first load put up, if it did.
export function start(opts) {
  started = opts;
  spinner = opts.spinner;
  steps.watch({
    // Back on the page already showing: a refused or abandoned move, not a reason to draw it again.
    moved: () => { if (active && location.hash === active.hash) token++; else go(); },
    redraw: go,
  });
  return go();
}
