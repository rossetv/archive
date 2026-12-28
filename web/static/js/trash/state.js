// What the Trash page knows: its list, and what is searched, picked and narrowed to.
import { fmtDate, fold } from '../common.js';
import { dayOf, daysTo } from './words.js';

// Kept over a look at a document. folder: a collection's id, 0 for one hidden from the reader, or null.
// at: the last address in the Trash that a document was opened from.
export const kept = { query: '', folder: null, picked: new Set(), picking: false, at: '' };
addEventListener('archive:signout', () => {
  kept.query = '';
  kept.folder = null;
  kept.picked.clear();
  kept.picking = false;
  kept.at = '';
});

// The screen on show, or null. phase: 'loading', 'failed', 'empty', 'nothing' (found) or 'ready'.
export let st = null;

export function open(ctx, draw) {
  st = { ctx, draw, rows: [], total: 0, waiting: 0, seen: '', phase: 'loading', error: '', asking: false, pictures: new Map() };
}
export function close() {
  st = null;
}

export const key = (d) => (d.collection ? d.collection.id ?? 0 : null);

export async function load() {
  const mine = st;
  try {
    const r = await mine.ctx.api.get('/api/trash');
    if (st !== mine) return;
    const rows = r.documents;
    const total = r.total || rows.length;
    const waiting = r.waiting ?? rows.filter((d) => d.by_claude && !d.agreed_at).length;
    mine.seen = r.seen;
    // Listing what is already on the screen redraws nothing, so that a paper in motion is left to finish.
    if (mine.phase !== 'loading' && mine.phase !== 'failed' && total === mine.total && waiting === mine.waiting
      && JSON.stringify(rows) === JSON.stringify(mine.rows)) return true;
    Object.assign(mine, { rows, total, waiting, phase: 'ready' });
    const ids = new Set(rows.map((d) => d.id));
    for (const id of kept.picked) if (!ids.has(id)) kept.picked.delete(id);
    if (!rows.length) Object.assign(kept, { query: '', folder: null, picking: false });
    redraw();
    return true;
  } catch (e) {
    if (st !== mine) return;
    // Once it is drawn, the page stays.
    if (mine.phase !== 'loading') return void mine.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
    mine.phase = 'failed';
    mine.error = e.message;
    redraw();
  }
}

export function redraw() {
  if (!st) return;
  if (st.phase !== 'loading' && st.phase !== 'failed') st.phase = !st.rows.length ? 'empty' : !shown().length ? 'nothing' : 'ready';
  st.draw();
}

export const searching = () => Boolean(kept.query.trim()) || kept.folder !== null;

function text(d) {
  return fold([d.title, d.sender?.name, d.type?.name, d.date && fmtDate(d.date), d.date, d.collection?.name,
    d.moved_by, d.agreed_by, d.by_claude && 'Claude'].filter(Boolean).join(' '));
}

// The listed papers that the search and the folder pressed leave.
export function shown() {
  const words = fold(kept.query).split(/\s+/).filter(Boolean);
  return st.rows.filter((d) => {
    if (kept.folder !== null && key(d) !== kept.folder) return false;
    const all = text(d);
    return words.every((w) => all.includes(w));
  });
}

// A paper past its day goes today, so that it is one of today's papers wherever they are counted or laid out.
export const goingDay = (iso) => dayOf(daysTo(iso) ? iso : new Date().toISOString());

// The papers that have a day to go, those with most days left first.
export function days() {
  const by = new Map();
  for (const d of shown()) {
    if (!d.goes_at) continue;
    const day = goingDay(d.goes_at);
    if (!by.has(day)) by.set(day, { day, left: daysTo(d.goes_at), papers: [] });
    by.get(day).papers.push(d);
  }
  return [...by.values()].sort((a, b) => b.day.localeCompare(a.day));
}

// Claude's papers nobody has decided on, narrowed as the rest.
export const asked = () => shown().filter((d) => d.by_claude && !d.agreed_at);

const PERMS = { restore: 'restore', trash: 'trash', empty: 'empty_trash', view: 'view' };
export const may = (action, ctx = st?.ctx) => Boolean(ctx?.can(PERMS[action]));

export const unlisted = () => Math.max(0, st.total - st.rows.length);

export function toggle(id) {
  if (!kept.picked.delete(id)) kept.picked.add(id);
  if (kept.picked.size) kept.picking = true;
  redraw();
}
