// Hash routes. A screen module exports render(root, params, ctx) and, optionally, destroy().
const routes = [];
let active = null;
let token = 0;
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

export function navigate(hash) {
  if (location.hash === hash) go();
  else location.hash = hash;
}

export const current = () => (active ? { name: active.name, params: active.params } : null);

async function go() {
  const mine = ++token;
  const { ctx, onChange, unavailable } = started;
  const next = parse();
  if (active?.mod?.destroy) {
    try { active.mod.destroy(); } catch (e) { console.error(e); }
  }
  active = null;
  onChange(next);
  const root = started.root(next);
  root.replaceChildren();
  let mod = null;
  try {
    if (next.route) {
      const src = next.route.source;
      mod = typeof src === 'function' ? await src() : src;
    }
    if (mine !== token) return;
    if (!mod || typeof mod.render !== 'function') throw new Error('no screen');
    active = { name: next.name, params: next.params, mod };
    await mod.render(root, next.params, ctx);
  } catch (e) {
    if (mine !== token) return;
    console.error(e);
    active = null;
    root.replaceChildren(unavailable(next));
  }
}

export function start(opts) {
  started = opts;
  addEventListener('hashchange', go);
  return go();
}
