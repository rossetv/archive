// One step of the review: what has to be settled, and how an answer is saved and taken back.
import { api } from '../api.js';
import { late } from './pile.js';
import { reasonText, sameName, spelled } from '../common.js';

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
export const longDate = (iso) => `${Number(iso.slice(8, 10))} ${MONTHS[Number(iso.slice(5, 7)) - 1]} ${iso.slice(0, 4)}`;
export const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

export const LABEL = { date: 'Date', sender: 'Sender', title: 'Title', type: 'Type', person: 'Person', collection: 'Collection' };

const url = (id, suffix = '') => `/api/documents/${id}${suffix}`;
const ids = (doc) => new Set(doc.history.map((e) => e.id));

// Whether there is nothing left here for this person: settled, trashed, out of reach or no longer theirs to change.
export const settled = (doc) => doc.status !== 'needs' || doc.in_trash || !doc.actions.includes('edit');

// The document and its doubts as they are now; null when there is nothing left to settle, false when it is
// gone or out of this person's sight.
export async function read(id) {
  let doc, review;
  try {
    [doc, review] = await Promise.all([api.get(url(id)), api.get(url(id, '/review'))]);
  } catch (e) {
    if (e.status === 404) return false;
    throw e;
  }
  if (settled(doc)) return null;
  // A document a collection rule may still claim takes no other answer until it has one.
  const first = doc.waiting || doc.fix === 'collection' ? [{ field: 'collection', why: reasonText(doc.reason) }] : [];
  const doubts = first.concat(review.doubts.filter((q) => q.field !== 'collection'));
  if (!doubts.length) doubts.push({ field: 'none', why: reasonText(review.reason) });
  return { doc, review, doubts, known: await usual(doubts) };
}

// The names in use, most used first, for the doubts that come with no other answer and have few values to choose from.
async function usual(doubts) {
  const bare = doubts.filter((q) => (q.field === 'type' || q.field === 'person') && !q.others.length && !(q.people?.length > 1));
  // Without them the answer can still be typed.
  const names = await Promise.all(bare.map((q) => api.get(`/api/values/${q.field}?q=`).then((r) => r.values.map((v) => v.name), () => [])));
  return Object.fromEntries(bare.map((q, i) => [q.field, names[i]]));
}

// Who a document names is one value like any other: the names, a line each, which no name can hold.
export const namesIn = (value) => (value ? value.split('\n') : []);

// What was seen, as the server takes it.
export function wire({ person, ...seen }) {
  return person === undefined ? seen : { ...seen, people: namesIn(person) };
}

// The value a document has now, in the shape an answer takes.
export function current(doc, field) {
  if (field === 'title') return doc.title || null;
  if (field === 'date') return doc.date || null;
  if (field === 'collection') return doc.collection.id;
  if (field === 'person') return doc.people.map((p) => p.name).join('\n') || null;
  return doc[field]?.name || null;
}

// Everything about a document that was on screen, which a save that only accepts it must still find.
export const onScreen = (doc) => Object.fromEntries(['title', 'date', 'sender', 'type', 'person', 'collection'].map((f) => [f, current(doc, f) ?? '']));

// What a step asks and shows: the same for two readings that look no different.
export const asAsked = ({ doc, review, doubts }) => JSON.stringify([onScreen(doc), doc.waiting, doc.fix, doc.pages, review, doubts]);

export function shown(field, value) {
  if (field === 'date') return value ? longDate(value) : 'No date';
  if (field === 'person' && value) {
    const names = namesIn(value);
    const last = names.pop();
    return names.length ? `${names.join(', ')} and ${last}` : last;
  }
  if (value) return value;
  return field === 'title' ? 'Untitled' : `No ${field}`;
}

export function said(title, picks) {
  const fields = Object.keys(picks);
  const [field] = fields;
  const value = picks[field];
  const named = `Filed as “${picks.title || title}”`;
  if (fields.length !== 1) return fields.length ? named : 'Filed as it is';
  if (field === 'date') return value ? `Filed under ${longDate(value)}` : 'Filed without a date';
  if (field === 'sender') return value ? `Filed from ${value}` : 'Filed without a sender';
  if (field === 'type' && value) return `Filed as a ${value.toLowerCase()}`;
  return named;
}

export function changes(doc, picks) {
  const body = {};
  for (const [field, value] of Object.entries(picks)) {
    // Who it is about, once answered, is sent though unchanged: filing it again then leaves them be. Naming the
    // collection it is already in likewise answers a rule that may still claim it.
    if (value === current(doc, field) && field !== 'person' && !(field === 'collection' && (doc.waiting || doc.fix === 'collection'))) continue;
    if (field === 'title' || field === 'collection') body[field] = value;
    else if (field === 'date') body.date = value || '';
    else if (field === 'person') body.people = namesIn(value).map((name) => ({ name }));
    else body[field] = { name: value || '' };
  }
  return body;
}

const alike = (field, a, b, strict) => (field === 'title' || typeof a !== 'string' || typeof b !== 'string' ? a === b
  : (strict?.has(field) ? spelled : sameName)(a, b));

// The fields in which these answers change only the apostrophe of a name that is stored both ways: there, only the
// very spelling shows that a save has arrived. names holds what each field said before.
async function twins(picks, names, known) {
  const strict = new Set(known);
  for (const field of ['sender', 'type', 'person']) {
    // Name by name: several are stored apart, and only one that is written anew is in question.
    for (const to of namesIn(picks[field])) {
      const anew = names.some((was) => {
        const old = namesIn(was[field]);
        return old.some((name) => sameName(name, to)) && !old.some((name) => spelled(name, to));
      });
      if (!anew) continue;
      // Unread, it is taken to be there: better said unsaved than saved.
      const stored = await api.get(`/api/values/${field}?q=${encodeURIComponent(to)}`).catch(() => null);
      if (!stored || stored.values.some((v) => spelled(v.name, to))) strict.add(field);
    }
  }
  return strict;
}

// Whether a save of these answers has reached the document. had names the history from before it.
export function made(doc, picks, had, strict) {
  if (!Object.entries(picks).every(([field, value]) => alike(field, current(doc, field), value, strict))) return false;
  // Holding what was picked is not enough where that was already there: the save also has to have left a mark.
  return doc.status !== 'needs' || (Object.keys(picks).length > 0 && doc.history.some((e) => !had.has(e.id)));
}

// The history entries newer than had that can be undone.
export const entriesSince = (doc, had) => doc.history.filter((e) => !had.has(e.id) && e.can_undo).map((e) => e.id);

// What takes an answer back: the entries since had that can be undone, in any of the readings given. One that a
// later try has replaced can be undone once that one is, so it is taken from the reading where it still could.
export const undoable = (had, earlier, doc) => [...new Set([...(earlier || []), ...entriesSince(doc, had)])];

// Which try, among those whose answers were lost, has reached the document.
export const arrived = (doc, lost) => lost?.tries.findLast((picks) => made(doc, picks, lost.had, lost.strict));

// Saves the answers, all or none. seen holds the values that were on screen: the server refuses with 409
// when one has changed. done says whether the document is filed, or has one more thing to ask; undo names
// the history entries that take it all back. null when somebody else settled it first. A save whose answer was
// lost throws with lost, which the next try is given: what went through is not sent again, and a correction
// of it is sent as one. filed says that this person's own save has settled the document since it was asked about.
export async function file(id, picks, seen, lost, filed) {
  const before = await api.get(url(id)).catch((e) => { throw lost ? Object.assign(e, { unanswered: true, lost }) : e; });
  const since = lost?.had || ids(before);
  const sent = arrived(before, lost);
  const earlier = sent ? undoable(since, lost.undo, before) : lost?.undo;
  const result = (doc) => ({ done: doc.status !== 'needs', doc, undo: undoable(since, earlier, doc) });
  if (!sent && (filed ? before.in_trash : settled(before))) return null;
  const body = changes(before, picks);
  // Sent even for a document with no date, which says that it has none.
  if ('date' in picks && !picks.date && !(sent && !before.date)) body.date = '';
  if (sent) {
    // Sent whether changed or not, so what went through is taken out here.
    if ('person' in sent && picks.person === current(before, 'person')) delete body.people;
    if (!Object.keys(body).length) return result(before);
    // A correction is made from what went through.
    seen = { ...seen, ...Object.fromEntries(Object.entries(sent).map(([field, value]) => [field, value ?? ''])) };
  }
  const names = [onScreen(before), ...(lost?.tries || [])];
  const strict = await twins(picks, names, lost?.strict);
  try {
    return result(await api.patch(url(id), { ...body, seen: wire(seen), confirm: before.status === 'needs' }));
  } catch (e) {
    if (!e.unanswered) throw e;
    const now = await api.get(url(id)).catch(() => null);
    if (now && made(now, picks, since, strict)) return result(now);
    // Read and not there, it was not saved, unless a gateway answered before the server had; not read, nobody
    // knows yet.
    const open = !now || late(e);
    const tries = [...(lost?.tries || []), ...(open ? [{ ...picks }] : [])];
    throw Object.assign(e, { unanswered: open, lost: tries.length ? { had: since, tries, strict, undo: earlier, late: late(e) } : null });
  }
}

// Newest first, so that each entry is still the latest of its field when it is undone.
export async function takeBack(entries) {
  for (const id of [...entries].sort((a, b) => b - a)) {
    await api.post(`/api/history/${id}/undo`);
    entries.splice(entries.indexOf(id), 1);
  }
}
