// "Everything lately": what happened, by day, grown over the desk. Names in it come from documents, so they are
// only ever set as text.
import { busy } from '../api.js';
import { h, clear } from '../dom.js';
import { showFirstPage, viaText, when } from '../common.js';
import { load } from '../activity.js';
import { days, noteOf, stack } from './changed.js';
import { card } from './things.js';
import { A, hold, narrow, newlyThere, PAGE, patch, REACHABLE } from './ui.js';

const KINDS = [['all', 'All'], ['documents', 'Papers'], ['changes', 'Changes']];
const TILTS = [-0.8, 1, -1.2, 0.7];

// The panel's body, what of the list it was last drawn with, and the group whose button was last pressed.
let box = null;
let drawnAs;
let folded;

const clock = (iso) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
const midnight = (at) => new Date(at).setHours(0, 0, 0, 0);
// A note keeps its angle whatever arrives above it, so that it is not drawn anew.
const tilt = (id) => TILTS[[...String(id)].reduce((sum, ch) => sum + ch.charCodeAt(0), 0) % TILTS.length];

function dayOf(date, now = new Date()) {
  const at = new Date(date);
  const ago = Math.round((midnight(now) - midnight(at)) / 86400000);
  const name = ago === 0 ? 'Today' : ago === 1 ? 'Yesterday' : at.toLocaleDateString('en-GB', { weekday: 'long' });
  return [name, at.toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: at.getFullYear() === now.getFullYear() ? undefined : 'numeric' })];
}

// A paper's card. One already listed keeps its picture, so the fresh one is drawn without and asks for none.
function paper(doc, key, press) {
  const there = box.querySelector(`[data-key="${key}"] .dk-pg`);
  // A picture that could not be fetched is asked for again.
  if (there?.dataset.lost) showFirstPage(there, doc, 240);
  const el = card(there ? { ...doc, id: 0 } : doc, press, { when: clock(doc.added_at) });
  Object.assign(el.dataset, { key, k: key, f: key, box: '' });
  Object.assign(el.querySelector('.dk-pg').dataset, { key: 'pg', own: '' });
  const caption = el.querySelector('.dk-cap');
  // A paper on its way says how it came and when: its card has no folder or time to say yet.
  const via = doc.status === 'processing' && [viaText(doc.via), when(doc.added_at)].filter(Boolean).join(' · ');
  if (via) caption.append(h('small', { class: 'dk-via', title: via }, h('bdi', null, via)));
  Object.assign(caption.dataset, { key: 'cap', as: JSON.stringify([caption.textContent, caption.querySelector('.dk-tab')?.className]) });
  return el;
}

const filed = (doc) => paper(doc, `doc-${doc.id}`, () => A.st.ctx.navigate(`#/activity/paper/${doc.id}`));

function lineOf(line) {
  if (line.document) return filed(line.document);
  const { changes } = line;
  if (changes.length === 1) return noteOf(changes[0], tilt(changes[0].id));
  const el = stack(changes, { tilt: tilt(changes.at(-1).id) });
  // Spread out it is another thing than the pile it was, which a redraw must not keep in its place.
  if (el.classList.contains('dk-unstacked')) el.dataset.key = `u-${el.dataset.key}`;
  return el;
}

function sections() {
  const { data, shown } = A.st;
  const grouped = days(data.lately.entries);
  const arriving = shown.show === 'changes' ? [] : data.processing;
  const today = new Date().toDateString();
  if (arriving.length && grouped[0]?.date !== today) grouped.unshift({ date: today, lines: [] });
  return grouped.map(({ date, lines }) => {
    const coming = date === today ? arriving : [];
    const more = coming.length ? data.processing_total - coming.length : 0;
    // In one column a day's papers come before its notes, so that the rows stay whole.
    const order = narrow.matches ? [...lines].sort((a, b) => Boolean(b.document) - Boolean(a.document)) : lines;
    const [name, long] = dayOf(date);
    return h('section', { class: 'dk-day', 'data-box': '', 'data-key': date },
      h('h3', { 'data-key': 'day', 'data-as': `${name} ${long}` }, name, ' ', h('small', null, long)),
      h('div', { class: 'dk-things', 'data-box': '', 'data-key': 'things' },
        coming.map((d) => paper(d, `a-${d.id}`)),
        more > 0 && h('p', { class: 'dk-rest', 'data-key': 'rest' }, `And ${more} more are arriving`),
        order.map(lineOf)));
  });
}

async function choose(show) {
  const mine = A.st;
  if (show === mine.show) return;
  // Another list: there is no reading place in it to hold.
  Object.assign(mine, { show, count: PAGE, from: null, plain: true });
  await load();
}

async function older(button) {
  const mine = A.st;
  const names = () => [...box.querySelectorAll('.dk-days [data-k]')];
  const had = new Set(names().map((el) => el.dataset.k));
  const pressed = document.activeElement === button;
  await busy(button, async () => {
    // A group is given whole, so there can be more in the list than was asked for.
    mine.count = Math.max(mine.shown.count, mine.data.lately.entries.length) + PAGE;
    await load();
    // What it brought lies where the button was.
    newlyThere();
  });
  // The button has gone with the last of them: the keyboard moves on to what it brought.
  if (!pressed || A.st !== mine || !box || button.isConnected) return;
  let to = names().filter((el) => !had.has(el.dataset.k))
    .map((el) => (el.matches(REACHABLE) ? el : el.querySelector(REACHABLE))).find(Boolean);
  if (!to) {
    to = box.querySelector('h2');
    to.tabIndex = -1;
  }
  to.focus({ preventScroll: true });
}

function build() {
  const { data, shown, stale } = A.st;
  const { changes, more } = data.lately;
  const head = h('header', { class: 'dk-lhead lately-head', 'data-key': 'head' }, h('h2', null, 'Lately'),
    changes && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' }, KINDS.map(([kind, label]) => h('button', {
      type: 'button', 'aria-pressed': String(kind === shown.show), 'data-act': `show-${kind}`, 'data-f': `show-${kind}`, onclick: () => choose(kind),
    }, label))),
    stale && h('p', { class: 'dk-hint', role: 'status' }, 'Couldn’t refresh. This may be out of date. ',
      h('button', { type: 'button', class: 'btn ghost small', 'data-f': 'reload', onclick: load }, 'Try again')));
  head.dataset.as = JSON.stringify([shown.show, changes, stale]);
  const all = sections();
  return [head, h('div', { class: 'dk-days', 'data-box': '', 'data-key': 'days' },
    all,
    !all.length && h('p', { class: 'dk-none-yet', 'data-key': 'none' }, shown.show === 'changes' ? 'Nothing has been changed yet.' : 'Nothing has been filed yet.'),
    more && h('button', { type: 'button', class: 'btn dk-older', 'data-key': 'older', 'data-f': 'older', onclick: (e) => older(e.currentTarget) }, 'Show older'))];
}

function pressed(e) {
  const at = e.target.closest('[data-act="fold"]');
  if (at) folded = at.dataset.f;
}

// The keyboard follows what it was on into a group spread out or shut again.
function follow(name) {
  if (!name || document.activeElement?.dataset.f === name) return;
  const find = (f) => box.querySelector(`[data-f="${CSS.escape(f)}"]`);
  // After "Show more" it goes to "Hide", not on to the Undo of a note nobody has read.
  // "Try again" goes once the list is read, and the keyboard to the filter.
  const to = find(name) ?? (name.startsWith('m-') ? find(`f-${name.slice(2)}`) : name === 'reload' ? find(`show-${A.st.shown.show}`) : null);
  to?.focus({ preventScroll: true });
}

export const part = {
  label: 'Lately',
  draw(body) {
    box = body;
    drawnAs = A.st.shown.show;
    body.addEventListener('click', pressed, true);
    clear(body).append(...build());
  },
  move() {},
  refresh() {
    if (!box) return;
    const list = box.querySelector('.dk-days');
    const name = box.contains(document.activeElement) ? document.activeElement.dataset.f : null;
    const { plain } = A.st;
    const other = A.st.shown.show !== drawnAs;
    A.st.plain = false;
    drawnAs = A.st.shown.show;
    const change = () => patch(box, h('div', null, build()));
    // What was pressed stays where the list's own flow has it, whatever stands in the middle.
    if (plain || other) change();
    else hold(list, change, list);
    if (other) list.scrollTop = 0;
    // A long group shut from its end leaves its note out of sight above.
    else if (plain && folded) list.querySelector(`.dk-pack [data-f="${CSS.escape(folded)}"]`)?.closest('.dk-pack').scrollIntoView({ block: 'nearest' });
    follow(name);
  },
  closed() { box = null; },
  // What scrolls in it: the place in it is kept and found again.
  scroller: () => box?.querySelector('.dk-days'),
  from: ({ group }, within) => (group && within.querySelector(`[data-k="n-g-${CSS.escape(group)}"]`)) || within.querySelector('.dk-came'),
};
