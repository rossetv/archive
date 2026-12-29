// The newest changes, as handwritten notes, one for each line the server sends: a change, or a run of them by one
// maker with what they come to. Names in them come from documents, so they are only ever set as text.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { openLately } from '../activity.js';
import { acts, stops } from './claude.js';
import { colour, note, shortWhen, stackOf } from './things.js';
import { A } from './ui.js';

const TILTS = [-1.2, 1.4, -0.8, 1];

const clock = (iso) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

// The entries, newest first, by day. A line stands on the day of its newest change, however far back it reaches.
export function days(entries) {
  const out = [];
  for (const e of entries) {
    const date = new Date(e.at).toDateString();
    if (out.at(-1)?.date !== date) out.push({ date, lines: [] });
    out.at(-1).lines.push(e);
  }
  return out;
}

// The server leaves the name out where it says nothing, or may not be told.
function byOf(c) {
  const name = c.claude ? (c.who ? `Claude, for ${c.who}` : 'Claude') : c.who;
  return name ? { claude: c.claude, id: c.maker, name } : null;
}

function paper(c, { text, when, stop, more, undone }, act) {
  const by = byOf(c);
  const tone = c.claude ? 'claude' : colour(c.maker) || 'instruction';
  const el = note({ text, by, when, tone, stop, more, undone }, act);
  if (!by) el.querySelector('p').after(h('div', { class: 'dk-by' }, h('span', null, when, stop && [' ', h('em', null, stop)], more && ` · ${more}`)));
  return el;
}

// With two things to take up, a note one column wide is taller than a low desk.
const wide = (c) => c.again?.length > 1;

// A line as a note, a pile of them where it holds several changes. The time is the newest one's.
export function noteOf(c, tilt, { desk = false } = {}) {
  const when = desk ? shortWhen(c.at) : clock(c.at);
  const stop = stops(c).join(', ');
  const more = [c.tally, !c.undone && c.taken_back > 0 && `${c.taken_back} undone`].filter(Boolean).join(' · ');
  const act = acts(c);
  const el = paper(c, { text: c.what, when, stop, more, undone: c.undone }, act.els);
  const what = el.querySelector('p');
  Object.assign(what, { id: `changed-${c.id}`, className: 'what' });
  what.dataset.f = `w-${c.id}`;
  el.classList.toggle('wide', desk && wide(c));
  // A line grows at its top, so its oldest change names it.
  const out = c.changes > 1 ? stackOf(el, c.changes) : el;
  el.style.setProperty('--r', `${tilt ?? 0}deg`);
  el.dataset.change = c.id;
  Object.assign(out.dataset, { key: `n-${c.first}`, k: `n-${c.first}`, as: JSON.stringify([c, act.state, when, desk, tilt]) });
  return out;
}

// The first lines that fit n columns, as the server ordered them. A wide note takes two, and is kept before the others.
function fitting(lines, n) {
  const first = lines.slice(0, n);
  const span = (line) => (wide(line) ? 2 : 1);
  let room = n;
  const kept = new Set([...first].sort((a, b) => span(b) - span(a)).filter((line) => {
    if (span(line) > room) return false;
    room -= span(line);
    return true;
  }));
  return first.filter((line) => kept.has(line));
}

// n: how many columns of notes there is room for.
export function changed(n) {
  const { data } = A.st;
  if (!data.lately.changes) return false;
  const lines = fitting(data.changed, n);
  return h('section', { class: 'dk-notes', 'data-box': '', 'data-key': 'notes' },
    h('div', { class: 'dk-line', 'data-key': 'line' }, h('h2', null, 'Changed'),
      lines.length > 0 && h('button', { type: 'button', class: 'btn ghost small', 'data-f': 'changes', onclick: () => openLately({ show: 'changes' }) }, 'All changes', icon('chevron-right', 's'))),
    lines.length
      ? h('div', { class: `dk-spread of-${n}`, 'data-box': '', 'data-key': 'spread' }, lines.map((line, i) => noteOf(line, TILTS[i % 4], { desk: true })))
      : h('p', { class: 'dk-none-yet', 'data-key': 'none' }, 'Nothing has been changed yet.'));
}
