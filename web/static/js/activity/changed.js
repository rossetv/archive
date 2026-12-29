// The newest changes, as handwritten notes. Names in them come from documents, so they are only ever set as text.
import { h } from '../dom.js';
import { openLately, redraw } from '../activity.js';
import { acts, stops } from './claude.js';
import { colour, note, shortWhen, stackOf } from './things.js';
import { A, newlyThere } from './ui.js';

// Changes one person makes this close to each other are one line.
const TOGETHER_MS = 10 * 60 * 1000;
const TILTS = [-1.2, 1.4, -0.8, 1];
// How many of a long group are shown before "Show more".
const SHOWN = 8;

const clock = (iso) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

// The entries, newest first, as days of lines: a document is one, and so is a run of changes by one maker, at most
// ten minutes from one to the next. Only another maker's change splits a run, so it stands where its newest change does.
export function days(entries) {
  const out = [];
  let last;
  for (const e of entries) {
    const at = new Date(e.at);
    const date = at.toDateString();
    if (out.at(-1)?.date !== date) out.push({ date, lines: [] });
    const day = out.at(-1);
    if (e.document) {
      day.lines.push({ document: e.document });
      continue;
    }
    const c = e.change;
    // Claude's come with no maker where one person alone uses it. Any other two with none may not be one person's.
    const maker = c.claude || c.maker ? JSON.stringify([c.claude, c.maker]) : null;
    if (maker && last && last.maker === maker && last.date === date && last.at - at <= TOGETHER_MS) {
      last.line.changes.push(c);
      last.at = at;
      continue;
    }
    const line = { changes: [c] };
    day.lines.push(line);
    last = { maker, date, at, line };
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

const tilted = (el, tilt) => {
  el.style.setProperty('--r', `${tilt ?? 0}deg`);
  return el;
};

// With two things to take up, a note one column wide is taller than a low desk.
const wide = (c) => c.again?.length > 1;

// One change as a note. On the desk it says less than in "Everything lately".
export function noteOf(c, tilt, { desk = false } = {}) {
  const when = desk ? shortWhen(c.at) : clock(c.at);
  const stop = stops(c).join(', ');
  const more = !desk && c.documents > 1 && !c.what.includes(` ${c.documents}`) ? `${c.documents} papers` : '';
  const undone = c.undone;
  const act = acts(c);
  const el = tilted(paper(c, { text: c.what, when, stop, more, undone }, act.els), tilt);
  const what = el.querySelector('p');
  Object.assign(what, { id: `changed-${c.id}`, className: 'what' });
  what.dataset.f = `w-${c.id}`;
  el.classList.toggle('wide', desk && wide(c));
  Object.assign(el.dataset, { key: `n-${c.id}`, k: `n-${c.id}`, change: c.id, as: JSON.stringify([c, act.state, when, desk, tilt]) });
  return el;
}

// total: how many the group holds, which may be more than the changes sent.
function title(changes, total) {
  if (changes[0].claude) return `Claude made ${total} changes`;
  const rules = new Set(changes.map((c) => c.rule));
  // Attributes counted among only some of them would be too few.
  if (total === changes.length && !rules.has(undefined) && !rules.has('') && rules.size > 1) return `Changed the rules of ${rules.size} attributes`;
  return `${total} changes in Settings`;
}

// What the server says of a whole line, worked out where the changes are all of it.
const whole = (changes) => ({ changes, total: changes.length, undone: changes.filter((c) => c.undone).length, first: changes.at(-1) });

// The note on top of a group, which says what is in it. What is pressed on it is the caller's.
function pack({ changes, total, undone, first }, tilt, desk, press) {
  const newest = changes[0];
  const times = [...new Set([clock(first.at), clock(newest.at)])].join(' to ');
  // Shut, the note says what waits inside, where its button is out of sight.
  const stop = [...new Set(changes.flatMap(stops))].join(', ');
  const text = title(changes, total);
  const el = tilted(paper(newest, { text, when: desk ? shortWhen(first.at) : times, stop, more: undone ? `${undone} undone` : '' }, press), tilt);
  el.querySelector('p').className = 'what';
  return stackOf(el, total);
}

// A group of changes: shut it is a pile of notes, opened in "Everything lately" each has its own. The desk is sent
// only part of a long group, and what the server says of the whole of it as line.
export function stack(changes, { desk = false, tilt = 0, line = whole(changes) } = {}) {
  const { total: n, first } = line;
  // A group grows at the top, so its oldest change names it.
  const key = `g-${first.id}`;
  const text = title(changes, n);
  if (desk) {
    const press = h('button', { type: 'button', class: 'dk-nb', 'data-f': `n-${key}`, 'data-act': 'fold', 'aria-label': `Show ${n}: ${text}`,
      // The list splits a run that passes midnight in two, and each part is found by its own changes.
      onclick: () => openLately({ show: 'changes', group: first.id, also: changes.map((c) => c.id), from: first.at }) }, `Show ${n}`);
    const el = pack(line, tilt, desk, press);
    Object.assign(el.dataset, { key: `n-${key}`, k: `n-${key}`, as: JSON.stringify([line, shortWhen(first.at), tilt]) });
    return el;
  }
  const { open } = A.st;
  const chosen = changes.map((c) => open.get(c.id)).find((v) => v !== undefined);
  const at = document.activeElement?.closest('[data-change]')?.dataset.change;
  // A run waiting to be taken up is in view, and so is the change the keyboard is on.
  const shown = chosen ?? (changes.some((c) => c.again?.length || c.id === at) || undefined);
  if (shown !== undefined) changes.forEach((c) => open.set(c.id, shown));
  const set = (value) => () => {
    changes.forEach((c) => open.set(c.id, value));
    // What was pressed stays where it is, whatever stands in the middle of the screen.
    A.st.plain = true;
    newlyThere();
    redraw();
  };
  if (!shown) {
    const press = h('button', { type: 'button', class: 'dk-nb chg-line', 'data-f': `f-${key}`, 'data-act': 'fold', 'aria-expanded': 'false', 'aria-label': `Show ${n}: ${text}`, onclick: set(true) }, `Show ${n}`);
    const el = pack(line, tilt, desk, press);
    Object.assign(el.dataset, { key, k: key, as: JSON.stringify([changes, tilt]) });
    return el;
  }
  const listed = shown === 'all' ? changes : changes.slice(0, SHOWN);
  return h('div', { class: 'dk-unstacked', 'data-box': '', 'data-key': key },
    listed.map((c, i) => {
      const el = noteOf(c, [-0.8, 1, -1.2, 0.7][i % 4]);
      el.classList.add('chg-row');
      return el;
    }),
    n > listed.length && h('button', { type: 'button', class: 'btn dk-more', 'data-key': 'more', 'data-f': `m-${key}`, onclick: set('all') }, `Show ${n - listed.length} more`),
    // In a row of its own, so that it is not read as hiding what comes after the group.
    h('div', { class: 'dk-hiderow', 'data-box': '', 'data-key': 'hide' },
      h('button', { type: 'button', class: 'btn small ghost dk-hide chg-line', 'data-key': 'hidden', 'data-f': `f-${key}`, 'data-act': 'fold', 'aria-expanded': 'true', 'aria-label': `Hide: ${text}`, onclick: set(false) }, 'Hide')));
}

// The newest lines that fit n columns. A wide note takes two, and is kept before the others.
function fitting(lines, n) {
  const newest = lines.slice(0, n);
  const span = (line) => (line.total === 1 && wide(line.changes[0]) ? 2 : 1);
  let room = n;
  const kept = new Set([...newest].sort((a, b) => span(b) - span(a)).filter((line) => {
    if (span(line) > room) return false;
    room -= span(line);
    return true;
  }));
  return newest.filter((line) => kept.has(line));
}

// n: how many columns of notes there is room for.
export function changed(n) {
  const { data } = A.st;
  if (!data.lately.changes) return false;
  const lines = fitting(data.changed, n);
  return h('section', { class: 'dk-notes', 'data-box': '', 'data-key': 'notes' },
    h('div', { class: 'dk-line', 'data-key': 'line' }, h('h2', null, 'Changed')),
    lines.length
      ? h('div', { class: `dk-spread of-${n}`, 'data-box': '', 'data-key': 'spread' }, lines.map((line, i) => (line.total > 1
        ? stack(line.changes, { desk: true, tilt: TILTS[i % 4], line })
        : noteOf(line.changes[0], TILTS[i % 4], { desk: true }))))
      : h('p', { class: 'dk-none-yet', 'data-key': 'none' }, 'Nothing has been changed yet.'));
}
