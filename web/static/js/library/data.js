// Fetching the documents.
import { drawAll } from '../library.js';
import { PAGE, S, T, M, plain } from './state.js';
import { filterParams } from './filters.js';

const NO_ACCESS = 'You haven’t been given access to any documents yet. Ask an admin to add you to a group.';

export async function load({ more = false } = {}) {
  const mine = ++M.seq;
  clearTimeout(M.timers.poll);
  const docsQ = filterParams();
  docsQ.set('limit', String(PAGE));
  if (S.sort) docsQ.set('sort', S.sort);
  if (more) docsQ.set('cursor', T.next);
  const get = (path) => M.ctx.api.get(path);
  try {
    if (more) {
      const dr = await get('/api/documents?' + docsQ);
      if (mine !== M.seq) return;
      T.docs = T.docs.concat(dr.documents);
      T.next = dr.next_cursor;
    } else {
      const isPlain = plain();
      const [dr, fr, ar, base] = await Promise.all([
        get('/api/documents?' + docsQ),
        get('/api/facets?' + filterParams()),
        isPlain ? get('/api/arrivals') : null,
        !isPlain && T.base == null ? get('/api/facets') : null,
      ]);
      if (mine !== M.seq) return;
      T.docs = dr.documents;
      T.matches = dr.total;
      T.next = dr.next_cursor;
      T.facets = fr;
      T.arrivals = ar;
      if (isPlain) T.base = fr.total;
      else if (base) T.base = base.total;
    }
    T.error = '';
  } catch (e) {
    if (mine !== M.seq) return;
    T.error = e.status === 403 ? NO_ACCESS : e.message;
    T.noAccess = e.status === 403;
  }
  T.loaded = true;
  drawAll();
  if (T.arrivals && T.arrivals.processing.length) M.timers.poll = setTimeout(() => load(), 5000);
}
