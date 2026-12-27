// The chosen filters: the query they make, and what a change of them does.
import { FACETS, S, T, clearPicks, isRange, ownFilters, valuesOf } from './state.js';
import { drawBar } from './bar.js';
import { load } from './data.js';
import { getSort } from './context.js';
import { changedByHand } from './panel.js';

export function filterParams() {
  const p = new URLSearchParams();
  if (S.q) p.set('q', S.q);
  const own = ownFilters();
  for (const k of [...FACETS, ...own.filter((a) => !isRange(a)).map((a) => a.key)]) for (const v of S.f[k] || []) p.append(k, v);
  for (const { key } of own.filter(isRange)) {
    for (const end of ['from', 'to']) if (S.r[key]?.[end]) p.set(`${key}.${end}`, S.r[key][end]);
  }
  if (S.from) p.set('from', S.from);
  if (S.to) p.set('to', S.to);
  if (S.noDate) p.set('date', 'none');
  return p;
}

export function toggle(k, v) {
  const s = valuesOf(k);
  // Picked or taken off by hand, it is no longer the search's.
  S.made = S.made.filter(([key, value]) => key !== k || value !== v);
  if (s.has(v)) s.delete(v); else s.add(v);
  changed();
}
export function clearFacet(k) { S.f[k]?.clear(); delete S.r[k]; S.made = S.made.filter(([key]) => key !== k); changed(); }
export function clearAll() { T.cleared = (T.cleared || 0) + 1; clearPicks(); changed(); }

export function changed() {
  changedByHand();
  if (S.shown && !S.f.status.size) {
    S.sort = getSort();
    S.shown = false;
  }
  T.current = null;
  drawBar();
  load().then(() => { if (T.onFilters) T.onFilters(); });
}
