// What happened, documents and changes in one list by day. Names in it come from documents, so they are only
// ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { stepLabel, steps, thumb, viaText, when } from '../common.js';
import { load } from '../activity.js';
import { buttons, plural, states } from './claude.js';
import { recentRow } from './rows.js';
import { A, REACHABLE } from './ui.js';

export const PAGE = 30;
// Changes one person makes this close to each other are one line.
const TOGETHER_MS = 10 * 60 * 1000;

const KINDS = [['all', 'All'], ['documents', 'Documents'], ['changes', 'Changes']];

const clock = (iso) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

function dayName(at, now) {
  if (at.toDateString() === now.toDateString()) return 'Today';
  const year = at.getFullYear() === now.getFullYear() ? undefined : 'numeric';
  return at.toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year });
}

// The entries, newest first, as days of lines: a document is one, and so is a run of changes by one maker, at most
// ten minutes from one to the next. Only another maker's change splits a run, so it stands where its newest change does.
export function days(entries, now = new Date()) {
  const out = [];
  let last;
  for (const e of entries) {
    const at = new Date(e.at);
    const date = at.toDateString();
    if (out.at(-1)?.date !== date) out.push({ date, name: dayName(at, now), lines: [] });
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

export function arrivingRow(d) {
  return h('div', { class: 'entry coming' },
    h('span', { class: 'thumbwrap' }, thumb(d)),
    h('span', { class: 'text' },
      h('span', { class: 'ttl' }, d.file),
      h('span', { class: 'meta' }, h('span', null, ['Arriving', viaText(d.via), when(d.added_at)].filter(Boolean).join(' · ')))),
    h('div', { class: 'arriving-state' }, h('span', { class: 'fn t2' }, stepLabel(d)), steps(d.step)));
}

function mark(r) {
  const [kind, inside] = r.claude ? ['claude', icon('sparkle', 's')] : [null, r.who ? [...r.who][0].toUpperCase() : icon('user', 's')];
  return h('span', { class: 'chg-mark', 'aria-hidden': 'true' }, h('span', { class: ['avatar small', kind] }, inside));
}

const whoMade = (r) => (r.claude ? (r.who ? `Claude, for ${r.who}` : 'Claude') : r.who);

// One change, as a line of its own or as one inside a group, where the group says who.
function change(r, inGroup) {
  const again = r.again || [];
  const line = [!inGroup && whoMade(r), clock(r.at), r.documents > 0 && plural(r.documents), ...states(r)].filter(Boolean).join(' · ');
  const acts = buttons(r);
  // A button besides Undo takes a phone's line below the words, and two runs to take up do so anywhere.
  const layout = [acts.some((el) => el.dataset.act !== 'undo') && 'many', again.length > 1 && 'stack'];
  const words = h('div', { class: 'grow' }, h('span', { class: 'what', id: `changed-${r.id}` }, h('bdi', null, r.what)), h('span', { class: 's' }, line));
  const end = h('div', { class: 'chg-end' }, acts);
  const el = inGroup
    ? h('div', { class: ['chg-row', ...layout, r.undone && 'was-undone'] }, words, end)
    : h('div', { class: ['chg', r.undone && 'was-undone'] }, h('div', { class: ['chg-line', ...layout] }, mark(r), words, end));
  el.dataset.key = `c-${r.id}`;
  el.dataset.change = r.id;
  el.dataset.as = JSON.stringify([r.what, line, r.undo, r.undone, again, acts.length]);
  return el;
}

function title(changes) {
  if (changes[0].claude) return `Claude made ${changes.length} changes`;
  const rules = new Set(changes.map((c) => c.rule));
  if (!rules.has(undefined) && !rules.has('') && rules.size > 1) return `Changed the rules of ${rules.size} attributes`;
  return `${changes.length} changes in Settings`;
}

function group(changes, key, focused, redraw) {
  const { open } = A.st;
  const chosen = changes.map((c) => open.get(c.id)).find((v) => v !== undefined);
  // A run waiting to be taken up is in view, and so is the change the keyboard is on.
  const shown = chosen ?? (changes.some((c) => c.again?.length || c.id === focused) || undefined);
  if (shown !== undefined) changes.forEach((c) => open.set(c.id, shown));
  const newest = changes[0];
  const times = [...new Set([clock(changes.at(-1).at), clock(newest.at)])].join(' to ');
  const undone = changes.filter((c) => c.undone).length;
  const who = newest.claude && newest.who ? `For ${newest.who}` : newest.who;
  // Closed, the line says what waits inside, where Carry on is out of sight.
  const waiting = shown ? [] : ['Stopped', 'Some got no answer'].filter((w) => changes.some((c) => states(c).includes(w)));
  const line = [who, times, ...waiting, undone > 0 && `${undone} undone`].filter(Boolean).join(' · ');
  const name = title(changes);
  const rows = `rows-${key}`;
  const head = h('button', { type: 'button', class: 'chg-line', 'data-key': 'head', 'data-act': 'fold', 'aria-expanded': String(!!shown), 'aria-controls': rows, onclick: () => {
    changes.forEach((c) => open.set(c.id, !shown));
    // What was pressed stays where it is, whatever stands in the middle of the screen.
    A.st.plain = true;
    redraw();
  } },
  mark(newest),
  h('span', { class: 'grow' }, h('span', { class: 'what' }, name), h('span', { class: 's' }, line)),
  h('span', { class: 'chg-end' }, h('span', { class: 'chg-n' }, shown ? 'Hide' : `Show ${changes.length}`,
    h('span', { class: 'fold-mark', 'aria-hidden': 'true' }, icon('chevron-down', 's')))));
  head.dataset.as = JSON.stringify([name, line, !!shown, changes.map((c) => c.id)]);
  return h('div', { class: 'chg', 'data-box': true, 'data-key': key },
    head,
    h('div', { class: 'chg-rows', 'data-box': true, 'data-key': 'rows', id: rows }, shown && changes.map((c) => change(c, true))));
}

// A group keeps its key while any change it had stays in it, so that it is brought up to date and not built anew.
function groupKey(changes, taken) {
  const { keys } = A.st;
  const key = changes.map((c) => keys.get(c.id)).find((k) => k && !taken.has(k)) ?? `g-${changes.at(-1).id}`;
  taken.add(key);
  changes.forEach((c) => keys.set(c.id, key));
  return key;
}

function entries(focused, redraw) {
  const { data, shown } = A.st;
  const taken = new Set();
  const grouped = days(data.lately.entries);
  const arriving = shown.show === 'changes' ? [] : data.processing;
  if (arriving.length && grouped[0]?.name !== 'Today') grouped.unshift({ date: new Date().toDateString(), name: 'Today', lines: [] });
  return grouped.flatMap(({ date, name, lines }, i) => {
    const coming = i === 0 ? arriving.map((d) => keyed(arrivingRow(d), `a-${d.id}`)) : [];
    const more = coming.length ? data.processing_total - arriving.length : 0;
    return [
      h('h3', { class: 'lately-day', 'data-key': date }, name),
      ...coming,
      more > 0 && h('p', { class: 'fn t2 lately-rest', 'data-key': 'rest' }, `And ${more} more are arriving`),
      ...lines.map((l) => {
        if (l.document) return keyed(recentRow(l.document), `d-${l.document.id}`);
        if (l.changes.length === 1) return change(l.changes[0], false);
        return group(l.changes, groupKey(l.changes, taken), focused, redraw);
      }),
    ].filter(Boolean);
  });
}

const keyed = (el, key) => {
  el.dataset.key = key;
  return el;
};

export async function choose(show) {
  const mine = A.st;
  if (show === mine.show) return;
  // Another list: there is no reading place in it to hold.
  Object.assign(mine, { show, count: PAGE, plain: true });
  await load();
}

async function older(button) {
  const mine = A.st;
  const section = button.closest('.sect');
  const list = section.querySelector('[data-key="list"]');
  const had = new Set([...list.children].map((el) => el.dataset.key));
  const pressed = document.activeElement === button;
  await busy(button, () => {
    // A group is given whole, so there can be more in the list than was asked for.
    mine.count = Math.max(mine.shown.count, mine.data.lately.entries.length) + PAGE;
    return load();
  });
  // The button has gone with the last of them: the keyboard moves on to what it brought.
  if (!pressed || A.st !== mine || button.isConnected) return;
  let to = [...list.children].filter((el) => !had.has(el.dataset.key))
    .map((el) => (el.matches(REACHABLE) ? el : el.querySelector(REACHABLE))).find(Boolean);
  if (!to) {
    to = section.querySelector('h2');
    to.tabIndex = -1;
  }
  to.focus({ preventScroll: true });
}

// focused is the change the keyboard is on; redraw draws the screen again from what it has.
export function lately(focused, redraw) {
  const { data, shown } = A.st;
  const rows = entries(focused, redraw);
  const { changes, more } = data.lately;
  const head = h('div', { class: 'lately-head', 'data-key': 'head' }, h('h2', { class: 'section-h' }, 'Lately'),
    changes && h('div', { class: 'lately-chips', role: 'group', 'aria-label': 'Show' }, KINDS.map(([kind, label]) => h('button', {
      type: 'button', class: ['chip small', kind === shown.show && 'on'], 'aria-pressed': String(kind === shown.show), 'data-act': `show-${kind}`, onclick: () => choose(kind),
    }, label))));
  head.dataset.as = JSON.stringify([shown.show, changes]);
  return h('section', { class: 'sect', 'data-box': true, 'data-key': 'lately' },
    head,
    h('div', { 'data-box': true, 'data-key': 'list' }, rows),
    !rows.length && h('p', { class: 't2', 'data-key': 'none' }, shown.show === 'changes' ? 'Nothing has been changed yet.' : 'Nothing has been filed yet.'),
    more && h('p', { class: 'lately-more', 'data-key': 'more' },
      h('button', { type: 'button', class: 'btn small', 'data-act': 'older', onclick: (e) => older(e.currentTarget) }, 'Show older')));
}
