// What a change of the chosen filters does.
import { S, T, M, clearPicks, valuesOf } from './state.js';
import { drawBand } from './band.js';
import { getSort } from './context.js';
import { changedByHand } from './find.js';

export { filterParams } from './state.js';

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
  const loaded = M.commit();
  drawBand();
  loaded.then(() => { if (T.onFilters) T.onFilters(); });
  return loaded;
}
