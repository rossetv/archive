// Every sentence of the Trash, as functions without state, and the days they count in.
import { fmtDate } from '../common.js';

export const TITLE_MAX = 60;
export const cut = (title) => {
  const signs = [...title];
  return signs.length > TITLE_MAX ? `${signs.slice(0, TITLE_MAX - 1).join('').trimEnd()}…` : title;
};
const quoted = (title) => `“${cut(title)}”`;
export const num = (n) => n.toLocaleString('en-GB');
export const papers = (n) => `${num(n)} ${n === 1 ? 'paper' : 'papers'}`;

/* ---------- days ---------- */

const two = (n) => String(n).padStart(2, '0');
const local = (date) => `${date.getFullYear()}-${two(date.getMonth() + 1)}-${two(date.getDate())}`;
const parts = (day) => day.split('-').map(Number);
const noon = (day) => { const [y, m, d] = parts(day); return new Date(y, m - 1, d, 12); };

// The day of a time, in the reader's own zone, as 2027-01-27.
export const dayOf = (iso) => local(new Date(iso));

// Days from the reader's today to the day of iso, never below 0.
export function daysTo(iso) {
  const at = (day) => { const [y, m, d] = parts(day); return Date.UTC(y, m - 1, d); };
  return Math.max(0, Math.round((at(dayOf(iso)) - at(local(new Date()))) / 86_400_000));
}

// "27 January", from a day.
export const longDay = (day) => noon(day).toLocaleDateString('en-GB', { day: 'numeric', month: 'long' });
// "26 Dec", from a time.
export const shortDay = (iso) => fmtDate(dayOf(iso)).replace(/ \d{4}$/, '');

export const inDays = (left) => (left === 0 ? 'today' : left === 1 ? 'tomorrow' : `in ${left} days`);
export const daysLeft = (left) => (left === 0 ? 'goes today' : left === 1 ? '1 day left' : `${left} days left`);
export const sectionOf = (left) => (left >= 22 ? 'A month left' : left >= 15 ? '3 weeks' : left >= 8 ? '2 weeks' : 'Last week');

// "today at 21:10", "yesterday at 21:10" or "26 Dec at 21:10".
export function since(iso) {
  const at = new Date(iso);
  const yesterday = new Date();
  yesterday.setDate(yesterday.getDate() - 1);
  const day = dayOf(iso);
  const which = day === local(new Date()) ? 'today' : day === local(yesterday) ? 'yesterday' : shortDay(iso);
  return `${which} at ${at.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}`;
}

/* ---------- a paper ---------- */

const claudeFor = (d) => (d.moved_by_id ? `Claude for ${d.moved_by}` : 'Claude');
const person = (d) => (d.moved_by_id ? d.moved_by : 'a removed user');

// Who it is named after: "Alex", "Claude for Sam" (agreed), "Claude is asking".
export const whom = (d) => (!d.by_claude ? person(d) : d.agreed_at ? claudeFor(d) : 'Claude is asking');

export const paperName = (d) => [d.title, whom(d), d.goes_at ? daysLeft(daysTo(d.goes_at)) : null].filter(Boolean).join(', ');

export const pileName = (n, left) => `${papers(n)}, ${daysLeft(left)}`;

// The line under a title on the tray.
export function under(d) {
  if (d.by_claude) return d.agreed_at ? (d.moved_by_id ? `Claude, for ${d.moved_by}` : 'Claude') : 'Claude is asking';
  const name = d.moved_by_id ? d.moved_by : 'A removed user';
  return `${name}, ${dayOf(d.moved_at) === local(new Date()) ? 'today' : shortDay(d.moved_at)}`;
}

export function agreedBy(d) {
  const moved = d.moved_by_id ? `Claude moved it, for ${d.moved_by}.` : 'Claude moved it.';
  return `${moved} ${d.agreed_by || 'Somebody'} said yes on ${shortDay(d.agreed_at)}.`;
}

export const folderName = (name, count) => `${name}, ${count === 0 ? 'Empty' : papers(count)}`;

/* ---------- messages ---------- */

const join = (a, b) => `${a.replace(/\.$/, '')}. ${b}`;

// d: a paper as the list has it. A collection without an id is one hidden from the reader.
export function backOne(d) {
  const to = !d.collection ? '' : d.collection.id == null ? ' in its collection' : ` in ${d.collection.name}`;
  return `${quoted(d.title)} is back${to}`;
}
export function backMany(list) {
  const first = list[0].collection;
  const one = first?.id != null && list.every((d) => d.collection?.id === first.id);
  return `${papers(list.length)} are back ${one ? `in ${first.name}` : 'in their folders'}`;
}
export const UNREACHABLE = 'Archive couldn’t be reached.';
// reason: the server's own sentence, or none where nothing was heard from it.
export const failedPutBack = (title, reason) => `Couldn’t put back ${quoted(title)}. ${reason || UNREACHABLE}`;
export const someBack = (done, all, reason) => (done
  ? `${done} of ${papers(all)} ${done === 1 ? 'is' : 'are'} back. ${reason || 'Archive couldn’t be reached for the rest.'}`
  : `Couldn’t put back ${papers(all)}. ${reason || UNREACHABLE}`);
export const wasGone = (titles) => (titles.length === 1 ? `${quoted(titles[0])} was` : `${titles.length} were`) + ' no longer in the Trash';
export const withGone = (message, gone) => (gone.length ? `${join(message, wasGone(gone))}.` : message);

export const goesOn = (list, iso) => (list.length === 1 ? `${quoted(list[0].title)} goes on ${longDay(dayOf(iso))}` : `${papers(list.length)} go on ${longDay(dayOf(iso))}`);
export const goesSome = (n, iso) => `${papers(n)} ${n === 1 ? 'goes' : 'go'} on ${longDay(dayOf(iso))}`;
export const decidedOn = (n) => `${n} ${n === 1 ? 'was' : 'were'} already decided on.`;
export const stillGoes = (iso) => `No answer came back. It still goes on ${longDay(dayOf(iso))}.`;
export const STILL_ASKS = 'No answer came back. Claude’s question still stands.';
export const QUESTION_BACK = 'Claude’s question is back';
export const yesUnheard = () => 'No answer came back, so your yes may or may not have counted.';
export const mayStillGo = (n) => `No answer came back, so the ${n === 1 ? 'paper' : 'papers'} may still go.`;

export const thrownAway = (title, iso) => `${quoted(title)} is in the Trash until ${longDay(dayOf(iso))}`;
export const deleted = (n) => (n == null ? 'Deleted for good' : n === 0 ? 'The Trash is empty now' : `${papers(n)} deleted for good`);
export const NO_PAPER = 'This paper is no longer here';
export const NOT_THERE = 'That paper is no longer in the Trash';

/* ---------- the page ---------- */

export const count = (total, shown) => (shown === total ? papers(total) : `${num(shown)} of ${papers(total)}`);
export const waitingFor = (n, mayAnswer) => `${num(n)} ${n === 1 ? 'waits' : 'wait'} for ${mayAnswer ? 'you' : 'an answer'}`;
export const more = (n) => [`${num(n)} more`, 'not listed here'];
export const searchHint = (n) => `Search ${papers(n)}`;
export const onlyNewest = (n) => `Only the newest ${num(n)} were searched.`;
export const nothingFor = (words) => `Nothing here for “${words}”`;

/* ---------- the question of deleting for good ---------- */

export const deleteTitle = (title) => `Delete ${quoted(title)} for good?`;
export const deleteAllTitle = (n) => `Delete ${papers(n)} for good?`;
export const ONE_LINE = 'This can’t be undone.';
// listed: how many the list holds, which may be fewer than all there are.
export function emptyLine(total, listed, waiting) {
  const asked = waiting && `the ${waiting === 1 ? 'one' : num(waiting)} Claude asks about`;
  if (total > listed) return `This empties the Trash, also the ${papers(total - listed)} not listed here${asked ? ` and ${asked}` : ''}. It can’t be undone.`;
  if (asked) return `This empties the Trash, ${asked} too. It can’t be undone.`;
  return 'This empties the Trash. It can’t be undone.';
}
export const NOTHING_DELETED = 'The Trash changed since you were asked, so nothing was deleted.';
export const NOTHING_MORE = 'The Trash has changed, so nothing more was deleted.';
