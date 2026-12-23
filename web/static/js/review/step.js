// One step of the review: what has to be settled, and how an answer is saved and taken back.
import { api } from '../api.js';
import { reasonText } from '../common.js';

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
export const longDate = (iso) => `${Number(iso.slice(8, 10))} ${MONTHS[Number(iso.slice(5, 7)) - 1]} ${iso.slice(0, 4)}`;
export const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;

export const LABEL = { date: 'Date', sender: 'Sender', title: 'Title', type: 'Type', person: 'Person', collection: 'Collection' };

const url = (id, suffix = '') => `/api/documents/${id}${suffix}`;
const ids = (doc) => new Set(doc.history.map((e) => e.id));

// Whether there is nothing left here for this person: settled, trashed, out of reach or no longer theirs to change.
const settled = (doc) => doc.status !== 'needs' || doc.in_trash || !doc.actions.includes('edit');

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
  return { doc, review, doubts };
}

// The value a document has now, in the shape an answer takes.
export function current(doc, field) {
  if (field === 'title') return doc.title || null;
  if (field === 'date') return doc.date || null;
  if (field === 'collection') return doc.collection.id;
  return doc[field]?.name || null;
}

// Everything about a document that was on screen, which a save that only accepts it must still find.
export const onScreen = (doc) => Object.fromEntries(['title', 'date', 'sender', 'type', 'person', 'collection'].map((f) => [f, current(doc, f) ?? '']));

// What a step asks and shows: the same for two readings that look no different.
export const asAsked = ({ doc, review, doubts }) => JSON.stringify([onScreen(doc), doc.waiting, doc.fix, doc.pages, review, doubts]);

export function shown(field, value) {
  if (field === 'date') return value ? longDate(value) : 'No date';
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

function changes(doc, picks) {
  const body = {};
  for (const [field, value] of Object.entries(picks)) {
    // Naming the collection it is already in answers a rule that may still claim it.
    if (value === current(doc, field) && !(field === 'collection' && (doc.waiting || doc.fix === 'collection'))) continue;
    if (field === 'title' || field === 'collection') body[field] = value;
    else if (field === 'date') body.date = value || '';
    else body[field] = { name: value || '' };
  }
  return body;
}

const alike = (field, a, b) => (field === 'title' || typeof a !== 'string' || typeof b !== 'string' ? a === b : a.toLowerCase() === b.toLowerCase());

// Whether a save of these answers has reached the document. had names the history from before it.
export function made(doc, picks, had) {
  if (!Object.entries(picks).every(([field, value]) => alike(field, current(doc, field), value))) return false;
  // Holding what was picked is not enough where that was already there: the save also has to have left a mark.
  return doc.status !== 'needs' || (Object.keys(picks).length > 0 && doc.history.some((e) => !had.has(e.id)));
}

// Saves the answers, all or none. seen holds the values that were on screen: the server refuses with 409
// when one has changed. done says whether the document is filed, or has one more thing to ask; undo names
// the history entries that take it all back. null when somebody else settled it first. A save whose answer was
// lost throws with had, which the next try is given, so that what went through is not sent again.
export async function file(id, picks, seen, had) {
  const before = await api.get(url(id)).catch((e) => { throw had ? Object.assign(e, { unanswered: true, had }) : e; });
  const result = (doc, since) => ({ done: doc.status !== 'needs', doc, undo: doc.history.filter((e) => !since.has(e.id) && e.can_undo).map((e) => e.id) });
  if (had && made(before, picks, had)) return result(before, had);
  if (settled(before)) return null;
  const since = had || ids(before);
  const body = changes(before, picks);
  // Sent even for a document with no date, which says that it has none.
  if ('date' in picks && !picks.date) body.date = '';
  try {
    return result(await api.patch(url(id), { ...body, seen, confirm: true }), since);
  } catch (e) {
    if (!e.unanswered) throw e;
    const now = await api.get(url(id)).catch(() => null);
    if (now && made(now, picks, since)) return result(now, since);
    // Read and not there, it was not saved; not read, nobody knows yet.
    throw Object.assign(e, { unanswered: !now, had: now ? null : since });
  }
}

// Newest first, so that each entry is still the latest of its field when it is undone.
export async function takeBack(entries) {
  for (const id of [...entries].sort((a, b) => b - a)) {
    await api.post(`/api/history/${id}/undo`);
    entries.splice(entries.indexOf(id), 1);
  }
}
