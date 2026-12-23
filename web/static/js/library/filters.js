// The chosen filters: the query they make, and what a change of them does.
import { FACETS, S, T } from './state.js';
import { drawBar } from './bar.js';
import { load } from './data.js';
import { getSort } from './context.js';

export function filterParams() {
  const p = new URLSearchParams();
  if (S.q) p.set('q', S.q);
  for (const k of FACETS) for (const v of S.f[k]) p.append(k, v);
  if (S.from) p.set('from', S.from);
  if (S.to) p.set('to', S.to);
  if (S.noDate) p.set('date', 'none');
  return p;
}

export function toggle(k, v) {
  const s = S.f[k];
  if (s.has(v)) s.delete(v); else s.add(v);
  changed();
}
export function clearFacet(k) { S.f[k].clear(); changed(); }
export function clearAll() { T.cleared = (T.cleared || 0) + 1; for (const k of FACETS) S.f[k].clear(); S.from = ''; S.to = ''; S.noDate = false; changed(); }

export function changed() {
  if (S.shown && !S.f.status.size) {
    S.sort = getSort();
    S.shown = false;
  }
  T.current = null;
  drawBar();
  load().then(() => { if (T.onFilters) T.onFilters(); });
}
