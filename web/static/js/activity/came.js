// What came in: the letterbox with what is on its way, and the newest papers. Names in them come from documents,
// so they are only ever set as text.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { showFirstPage } from '../common.js';
import { announce, toast } from '../toast.js';
import { openLately } from '../activity.js';
import { opened } from '../review/unlock.js';
import { fly, rect, slide } from './motion.js';
import { card, folder, letterbox, stepLetterbox, stepSays } from './things.js';
import * as trouble from './trouble.js';
import { A, middle, narrow } from './ui.js';

// How many papers lie in the row, and in the second one: without the letterbox, and with it.
const ROOM = () => (narrow.matches ? [6, 5, 6] : middle.matches ? [4, 3, 4] : [5, 4, 5]);

const nameOf = (d) => d.title || d.file;

// A paper's card. One already in this row keeps its picture, so the fresh one is drawn without and asks for none.
function lying(doc, row) {
  const there = A.st.desk.querySelector(`[data-key="${row}"] [data-k="doc-${doc.id}"] .dk-pg`);
  // A picture that could not be fetched is asked for again.
  if (there?.dataset.lost) showFirstPage(there, doc, 240);
  const el = card(there ? { ...doc, id: 0 } : doc, () => A.st.ctx.navigate(`#/activity/paper/${doc.id}`));
  Object.assign(el.dataset, { key: `doc-${doc.id}`, k: `doc-${doc.id}`, f: `doc-${doc.id}`, box: '' });
  const picture = el.querySelector('.dk-pg');
  Object.assign(picture.dataset, { key: 'pg', own: '' });
  const caption = el.querySelector('.dk-cap');
  Object.assign(caption.dataset, { key: 'cap', as: JSON.stringify([caption.textContent, caption.querySelector('.dk-tab')?.className]) });
  return el;
}

// The paper furthest on, one that only waits coming behind any being read; of several, the one the box shows already,
// else the oldest.
function furthest(processing, shown) {
  const at = (d) => (d.queued ? -1 : d.step ?? 1);
  const most = Math.max(...processing.map(at));
  const first = processing.filter((d) => at(d) === most);
  return first.find((d) => String(d.id) === shown) ?? first.at(-1);
}

function box(mail) {
  const { data, desk, checking } = A.st;
  const live = desk.querySelector('.dk-box');
  const paper = data.processing.length ? furthest(data.processing, live?.dataset.paper) : null;
  let el;
  if (paper) {
    const step = paper.step ?? 1;
    const more = data.processing_total - 1;
    // Words that end on "it" would have the count after them count its questions, so there it goes first.
    const counted = paper.waits ? `${more} more · ${stepSays(paper)}` : `${stepSays(paper)}, ${more} more`;
    const says = { text: more > 0 ? counted : stepSays(paper), step };
    el = letterbox(paper, { ...says, bad: Boolean(mail) });
    // Kept, so that the paper slides on to its new step.
    Object.assign(el.dataset, { key: `box-${paper.id}${mail ? '-bad' : ''}`, own: '', paper: paper.id });
    if (live?.dataset.key === el.dataset.key) stepLetterbox(live, says);
    return el;
  }
  el = mail ? letterbox(null, { text: 'Email can’t connect', under: 'Nothing is lost', bad: true }) : letterbox(null, { text: 'Nothing has come in yet' });
  Object.assign(el.dataset, { key: mail ? 'box-bad' : 'box-still', box: '' });
  const acts = mail && trouble.mailActs?.();
  if (acts) {
    const under = h('div', { class: 'dk-boxacts', 'data-key': 'acts' }, acts);
    under.dataset.as = JSON.stringify([under.textContent, Boolean(checking)]);
    el.append(under);
  }
  if (mail && checking) el.classList.add('checking');
  [...el.children].forEach((child) => { child.dataset.key ??= child.className; });
  return el;
}

// What has left the letterbox since the last drawing goes where it now is, and is said. To be called while the
// old drawing is still on the page.
function arrivals(shown) {
  const mine = A.st;
  const { data, ctx, desk } = mine;
  const was = mine.onWay;
  mine.onWay = new Map(data.processing.map((d) => [d.id, d]));
  // Papers beyond the end of a cut list are being read too.
  const whole = data.processing.length >= data.processing_total;
  if (!was) {
    // What was read out of sight is news when it is read again.
    if (whole) for (const id of opened) if (!mine.onWay.has(id)) opened.delete(id);
    return;
  }
  const gone = [...was.keys()].filter((id) => !mine.onWay.has(id));
  if (!gone.length) return;
  const page = desk.querySelector('.dk-box .dk-in .dk-pg');
  const at = page && rect(page);
  const slid = [];
  const said = [];
  for (const id of gone) {
    const filed = data.came.find((d) => d.id === id);
    // Nothing more is said of what a password opened: a message here would take the place of the one that counted them.
    // Only this once: read again, it is news.
    const told = opened.has(id);
    if (whole) opened.delete(id);
    if (filed && shown.includes(id)) {
      slid.push(id);
      if (!told) said.push(`${nameOf(filed)} has arrived`);
    } else if (filed) {
      if (told) continue;
      const mark = folder(filed.collection);
      toast(`Filed: ${nameOf(filed)}`, { mark });
      fly(page, mark);
    } else if (ctx.can('edit')) {
      const needs = data.needs_look.find((d) => d.id === id);
      if (!needs) continue;
      if (!told) toast(`${needs.file} needs you`);
      fly(page, desk.querySelector('.dk-main'));
    }
  }
  if (said.length) announce(said.join('. '), false);
  if (!at || !slid.length) return;
  // Once the new drawing is in place.
  queueMicrotask(() => {
    for (const id of slid) {
      const el = mine.desk.querySelector(`[data-k="doc-${id}"]`);
      if (!el) continue;
      el.getAnimations().forEach((a) => a.cancel());
      slide(el, at, 700);
    }
  });
}

const row = (key, extra, ...children) => h('div', { class: ['dk-row', extra], 'data-box': '', 'data-key': key }, children);

export function came() {
  const { data } = A.st;
  const fresh = Boolean(data.new);
  const mail = data.warnings.find((w) => w.key === 'mail' && w.state === 'bad');
  const busy = data.processing.length > 0 || Boolean(mail) || fresh;
  const [alone, beside, second] = ROOM();
  const first = fresh ? [] : data.came.slice(0, busy ? beside : alone);
  // Who is shown no changes has no notes below, and room for more papers.
  const next = !fresh && !data.lately.changes ? data.came.slice(first.length, first.length + second) : [];
  arrivals([...first, ...next].map((d) => d.id));
  return h('section', { class: ['dk-came', busy && 'busy', fresh && 'fresh'], 'data-box': '', 'data-key': 'came' },
    h('div', { class: 'dk-line', 'data-box': '', 'data-key': 'line' }, h('h2', { 'data-key': 'name' }, 'Came in'),
      !fresh && h('button', { type: 'button', class: 'btn small ghost', 'data-key': 'lately', 'data-f': 'lately', onclick: () => openLately() }, 'Everything lately', icon('chevron-right', 's'))),
    busy || first.length
      ? row('row', null, busy && box(mail), first.map((d) => lying(d, 'row')))
      : h('p', { class: 'dk-none-yet', 'data-key': 'none' }, 'Nothing has come in yet.'),
    next.length > 0 && row('row2', 'dk-row2', next.map((d) => lying(d, 'row2'))));
}
