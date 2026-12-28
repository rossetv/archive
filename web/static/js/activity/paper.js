// A paper that came in, opened: its page large, and its details. What it says comes from the document, so it is
// only ever set as text.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, pageSrc, pageWidth, viaText } from '../common.js';
import { waiting } from '../router.js';
import { toast } from '../toast.js';
import { close } from '../activity.js';
import { mark } from './place.js';
import { folder, sheet, shortWhen } from './things.js';
import { A } from './ui.js';

// What is open: its box, the paper's row as a list gave it, its details once read, and why they could not be.
let open = null;

const rowOf = (id) => {
  const { came, processing, lately } = A.st.data;
  return [...came, ...processing, ...lately.entries.map((e) => e.document).filter(Boolean)].find((d) => d.id === id);
};

// The small picture that the card has already, with the page at the size it is shown laid over it.
function page(doc) {
  const picture = sheet(doc);
  if (doc.status !== 'processing' && doc.cause !== 'locked') {
    const img = h('img', { class: 'dk-page', alt: '', decoding: 'async', src: pageSrc(doc.id, 1, pageWidth(Math.min(640, innerWidth - 32))) });
    img.onload = () => {
      picture.classList.add('has-image');
      // Last, so that it lies over the small one however late that comes.
      picture.append(img);
    };
  }
  return h('div', { class: 'dk-big', 'data-big': '' }, picture);
}

function facts(doc) {
  const name = (ref) => ref && h('bdi', null, ref.name);
  const all = [
    ['From', name(doc.sender)],
    ['Type', name(doc.type)],
    ['Collection', doc.collection && [folder(doc.collection, 'mark'), name(doc.collection)]],
    ['Dated', fmtDate(doc.date)],
    ['About', doc.people?.length && h('bdi', null, doc.people.map((p) => p.name).join(', '))],
    ['Came in', cameIn(doc.added_at)],
    ['How', doc.via && h('bdi', null, viaText(doc.via))],
  ];
  return h('dl', { class: 'dk-facts' }, all.filter(([, value]) => value).map(([term, value]) => [h('dt', null, term), h('dd', null, value)]));
}

// The day and the time, as in "Today 13:52".
function cameIn(iso) {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return '';
  const day = at.toDateString() === new Date().toDateString() ? 'Today' : shortWhen(iso);
  return `${day} ${at.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}`;
}

// The right side, drawn anew as more is known; the page beside it stays as it is.
function write() {
  const { col, id, row, doc, problem, listed } = open;
  const shown = doc ?? row;
  const at = col.contains(document.activeElement) && document.activeElement.dataset.f;
  const title = shown && (shown.title || shown.file);
  if (title) col.closest('[role="dialog"]').setAttribute('aria-label', title);
  clear(col).append(...[
    shown ? h('h2', null, h('bdi', null, title)) : !problem && waiting(),
    doc?.note && h('p', { class: 'dk-why' }, h('bdi', null, doc.note)),
    problem && h('p', { class: 'dk-why', role: 'alert' }, `The details couldn’t be loaded. ${problem}`),
    h('div', { class: 'dk-acts tall' },
      problem && h('button', { type: 'button', class: 'btn', 'data-f': 'again', onclick: read }, 'Try again'),
      h('a', { class: 'btn primary', href: `#/doc/${id}`, 'data-f': 'open', 'data-main': '' }, 'Open the document'),
      listed && h('button', { type: 'button', class: 'btn ghost', 'data-f': 'back', onclick: close }, icon('chevron-left', 's'), 'Back to lately')),
    shown && facts(shown),
  ].filter(Boolean));
  if (at) (col.querySelector(`[data-f="${at}"]`) ?? col.querySelector('[data-main]')).focus({ preventScroll: true });
}

async function read() {
  const mine = open;
  Object.assign(mine, { problem: null });
  write();
  let doc;
  try {
    doc = await A.st.ctx.api.get(`/api/documents/${mine.id}`);
  } catch (e) {
    if (open !== mine) return;
    if (e.status === 404 || e.status === 403) {
      toast('That document isn’t here. It may have moved to a collection you can’t see, or been deleted.');
      close();
      return;
    }
    mine.problem = e.message;
    write();
    return;
  }
  if (open !== mine) return;
  mine.doc = doc;
  // Opened by its address, nothing said which paper it is until now.
  if (!mine.row) mine.well.replaceChildren(page(doc));
  write();
}

function draw(box, { id }) {
  // Over "Everything lately", which the step in history remembers for Back and a reload.
  if (A.st.grown.at(-2)?.kind === 'lately') mark({ desk: true, lately: true });
  const row = rowOf(id);
  const well = h('div', { class: 'dk-well', tabindex: '-1' }, row && page(row));
  const col = h('div', { class: 'dk-col' });
  open = { box, well, col, id, row, listed: Boolean(history.state?.lately) };
  clear(box).append(well, col);
  read();
}

export const part = {
  label: 'Paper',
  draw,
  move(params) { draw(open.box, params); },
  refresh() {
    const row = open?.row && rowOf(open.id);
    if (!row || JSON.stringify(row) === JSON.stringify(open.row)) return;
    open.row = row;
    read();
  },
  closed() { open = null; },
  from: ({ id }, within) => within.querySelector(`[data-k="doc-${id}"]`),
};
