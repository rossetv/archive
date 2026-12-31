// One step of the review: what has to be settled, and how an answer is saved and taken back.
import { api } from '../api.js';
import { DOUBT, late } from './pile.js';
import { reasonText, sameName, spelled } from '../common.js';
import { amountText, attributes } from '../attributes.js';

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
export const longDate = (iso) => `${Number(iso.slice(8, 10))} ${MONTHS[Number(iso.slice(5, 7)) - 1]} ${iso.slice(0, 4)}`;
export const plural = (n, word) => `${n} ${word}${n === 1 ? '' : 's'}`;
// An empty account and a spend limit share the cause no_credit, and only the server's reason tells them apart.
export const unpaidTitle = (reason = '') => `The AI account ${reason.includes('has reached a spend limit') ? 'has reached a spend limit' : 'has no credit'}`;

export const LABEL = { date: 'Date', sender: 'Sender', title: 'Title', type: 'Type', person: 'Person', collection: 'Collection', tag: 'Tags', note: 'Note' };

// The fields a question can be about that are no attribute the household added.
const BUILT_IN = new Set([...Object.keys(LABEL), 'none', 'read', 'copy']);
export const isAdded = (field) => !BUILT_IN.has(field);
// The names the attributes of the five fixed places come with.
const DEFAULTS = { sender: 'Sender', type: 'Type', person: 'People', tag: 'Tags', note: 'Note' };

// Set by read(). The last word on one that has since gone is kept, so that what is on screen can still name it.
let ctx;
const remembered = new Map();
const household = () => (ctx ? attributes(ctx) : []);
export const isOn = (field) => ['title', 'date', 'collection', 'none', 'read'].includes(field) || household().some((a) => a.key === field);

export function attributeOf(field) {
  const live = household().find((a) => a.key === field);
  if (live) remembered.set(field, live);
  return live || remembered.get(field) || { key: field, name: 'Attribute', kind: 'text' };
}

// The name the household gave it, where that is not the one it came with.
const renamed = (field) => {
  const name = household().find((a) => a.key === field)?.name;
  return name && name !== DEFAULTS[field] ? name : '';
};
export const labelFor = (field) => (isAdded(field) ? attributeOf(field).name : renamed(field) || LABEL[field]);

// The name as a sentence about one value has it.
export function wordFor(field) {
  if (isAdded(field)) {
    const a = attributeOf(field);
    return a.builtin === 'account' && a.name === 'Account' ? 'account' : a.name;
  }
  return renamed(field) || (field === 'tag' ? 'tags' : field);
}

const kindOf = (field) => (isAdded(field) ? attributeOf(field).kind : null);
export const isMany = (field) => field === 'person' || field === 'tag' || kindOf(field) === 'several';

const url = (id, suffix = '') => `/api/documents/${id}${suffix}`;
const ids = (doc) => new Set(doc.history.map((e) => e.id));

// Whether there is nothing left here for this person: settled, trashed, out of reach or no longer theirs to change.
export const settled = (doc) => doc.status !== 'needs' || doc.in_trash || !doc.actions.includes('edit');

// The document and its doubts as they are now; null when there is nothing left to settle, false when it is
// gone or out of this person's sight.
export async function read(id, context) {
  ctx = context;
  let doc, review;
  try {
    [doc, review] = await Promise.all([api.get(url(id)), api.get(url(id, '/review'))]);
  } catch (e) {
    if (e.status === 404) return false;
    throw e;
  }
  if (settled(doc)) return null;
  // Which of two scans to keep comes first: the paper's other questions are asked only of one that is kept.
  if (review.copy) return { doc, review, doubts: [{ field: 'copy' }], known: {}, copy: review.copy };
  // A document a collection rule may still claim takes no other answer until it has one.
  const first = doc.waiting || doc.fix === 'collection' ? [{ field: 'collection', why: reasonText(doc.reason) }] : [];
  const doubts = first.concat(review.doubts.filter((q) => q.field !== 'collection'));
  if (!doubts.length) doubts.push({ field: 'none', why: reasonText(review.reason) });
  // Asked about one this page has not heard of, such as one turned on since: the names are read again.
  if (doubts.some((q) => isAdded(q.field) && !isOn(q.field))) await ctx.refreshMe();
  // What a save that answers these has to have seen, though it holds nothing yet.
  doc.asked = doubts.map((q) => q.field).filter((f) => isAdded(f) || f === 'tag' || f === 'note');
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

// What was seen, as the server takes it. Tags and the note are not compared there.
export function wire({ person, tag, note, ...seen }) {
  const out = {};
  for (const [field, value] of Object.entries(seen)) {
    if (isAdded(field)) (out.attributes ??= {})[field] = namesIn(value).join(', ');
    else out[field] = value;
  }
  if (person !== undefined) out.people = namesIn(person);
  return out;
}

// An added attribute's value: names a line each, the ID alone, a date, or the words.
function held(doc, key) {
  const v = doc.attributes?.find((x) => x.key === key);
  if (!v) return null;
  if (v.refs) return v.refs.map((r) => r.name).join('\n') || null;
  return v.account?.id || v.date || (v.amount && amountText(v.amount)) || v.text || null;
}

// The value a document has now, in the shape an answer takes.
export function current(doc, field) {
  if (isAdded(field)) return held(doc, field);
  if (field === 'tag') return doc.tags.map((t) => t.name).join('\n') || null;
  if (field === 'note') return doc.note || null;
  if (field === 'title') return doc.title || null;
  if (field === 'date') return doc.date || null;
  if (field === 'collection') return doc.collection.id;
  if (field === 'person') return doc.people.map((p) => p.name).join('\n') || null;
  return doc[field]?.name || null;
}

// Everything about a document that was on screen, which a save that only accepts it must still find.
export function onScreen(doc) {
  const fields = new Set(['title', 'date', 'sender', 'type', 'person', 'collection', ...(doc.attributes || []).map((v) => v.key), ...(doc.asked || [])]);
  // What is off or deleted cannot be seen, and naming it refuses the save. Before read(), nothing is known to be.
  return Object.fromEntries([...fields].filter((f) => !ctx || isOn(f)).map((f) => [f, current(doc, f) ?? '']));
}

// What a step asks and shows: the same for two readings that look no different.
// Clearer words for a rule are no part of what is asked: they come when they are ready.
export const asPaper = ({ doc }) => [onScreen(doc), doc.waiting, doc.fix, doc.pages];
export const asAsked = ({ doc, review, doubts }) => JSON.stringify([...asPaper({ doc }), review, doubts], (key, value) => (key === 'clearer' ? undefined : value));

export function shown(field, value) {
  if (field === 'date' || kindOf(field) === 'date') return value ? longDate(value) : field === 'date' ? 'No date' : `No ${wordFor(field)}`;
  if (value) {
    const names = namesIn(value);
    const last = names.pop();
    return names.length ? `${names.join(', ')} and ${last}` : last;
  }
  return field === 'title' ? 'Untitled' : `No ${wordFor(field)}`;
}

// By its first letter, but for those that sound as “you” and “one” do.
const withArticle = (word) => `${/^[aeiou]/i.test(word) && !/^(uni([^nm]|$)|use|usu|eu|one\b)/i.test(word) ? 'an' : 'a'} ${word}`;

export function said(title, picks) {
  const fields = Object.keys(picks);
  const [field] = fields;
  const value = picks[field];
  const named = `Filed as “${picks.title || title}”`;
  if (fields.length !== 1) return fields.length ? named : 'Filed as it is';
  if (field === 'date') return value ? `Filed under ${longDate(value)}` : 'Filed without a date';
  if (field === 'sender') return value ? `Filed from ${value}` : 'Filed without a sender';
  if (field === 'type' && value) return `Filed as ${withArticle(value.toLowerCase())}`;
  return named;
}

// How a paper was filed, with what its answer about a date or an account filed along.
export function saidWithOthers(text, picks, { others, sender, day_first: dayFirst }) {
  const filed = Object.keys(picks).join() === 'date' ? `Filed as ${longDate(picks.date)}` : text;
  return `${filed ? `${filed}. ` : ''}${plural(others, 'other paper')} from ${sender} filed${filed ? ' too' : ''}${dayFirst === undefined ? '' : `, ${dayFirst ? 'day' : 'month'} first`}.`;
}

// What became of those papers as the answer was taken back. too: the paper it was given on waits again as well. Empty
// where there were none.
export function othersBack(along, too) {
  if (!along) return '';
  if (along.unsure) return `The papers filed with it wait again${too ? ' too' : ''}, but for any changed since.`;
  const { others, stay } = along;
  return [others && `${plural(others, 'other paper')} ${others === 1 ? 'waits' : 'wait'} again${too ? ' too' : ''}.`,
    stay && `${others ? stay : plural(stay, 'other paper')} ${stay === 1 ? 'was changed since, so it stays as it is' : 'were changed since, so they stay as they are'}.`].filter(Boolean).join(' ');
}

// An answer about an added attribute, as a change of it.
function change(kind, value) {
  if (!value) return { clear: true };
  const lines = namesIn(value);
  if (kind === 'one') return { ref: { name: value } };
  if (kind === 'several') return { refs: lines.map((name) => ({ name })) };
  if (kind === 'id') return lines.length > 1 ? { ids: lines } : { id: value };
  if (kind === 'date') return { date: value };
  if (kind === 'amount') return { amount: { figure: value, currency: '' } };
  return { text: value };
}

// The answer as whole sets of tags, which the server takes one at a time.
function tagChanges(doc, value) {
  const names = namesIn(value);
  const add = names.filter((name) => !doc.tags.some((t) => sameName(t.name, name))).map((name) => ({ name }));
  const remove = doc.tags.filter((t) => !names.some((name) => sameName(t.name, name))).map((t) => t.id);
  return { ...(add.length && { add_tags: add }), ...(remove.length && { remove_tags: remove }) };
}

export function changes(doc, picks) {
  const body = {};
  for (const [field, value] of Object.entries(picks)) {
    // Sent though unchanged, so that filing it again leaves it be.
    if (isAdded(field)) {
      (body.attributes ??= {})[field] = change(attributeOf(field).kind, value);
      continue;
    }
    if (field === 'tag') { Object.assign(body, tagChanges(doc, value)); continue; }
    if (field === 'note') { if (value !== current(doc, field)) body.note = value || ''; continue; }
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

const bare = (text) => text.toLowerCase().replace(/[^\p{L}\p{N}]/gu, '');
const figure = (text) => Number(text.replace(/[^\d.-]/g, ''));

// Whether a value the document has is the one an answer gave.
export function alike(field, is, wanted, strict) {
  const kind = kindOf(field);
  // Of two IDs the document shows one.
  if (kind === 'id' && is && wanted) return namesIn(wanted).some((id) => bare(id) === bare(is));
  if (kind === 'amount' && is && wanted) return figure(is) === figure(wanted);
  if (field === 'tag' || kind === 'several') {
    const [a, b] = [is, wanted].map((v) => namesIn(v).map((n) => n.toLowerCase()).sort().join('\n'));
    return a === b;
  }
  if (field === 'title' || typeof is !== 'string' || typeof wanted !== 'string') return (is ?? null) === (wanted || null);
  return (strict?.has(field) ? spelled : sameName)(is, wanted);
}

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
  // Holding what was picked is not enough where that was already there: the save also has to have left a mark. The way
  // to the Trash and back is not one of its marks.
  return doc.status !== 'needs' || (Object.keys(picks).length > 0 && doc.history.some((e) => !had.has(e.id) && !['trash', 'restored'].includes(e.field)));
}

// Whether a history entry is this person's own doing, not Claude's and not somebody else's. context is for a page that
// may not have called read().
export const isOwn = (e, context = ctx) => {
  const user = context.me()?.user;
  return !e.by_claude && e.who === (user?.name || user?.email);
};

// The entries of this person's newer than had that can be undone. Somebody else's may be as new to the page.
export const entriesSince = (doc, had, context) => doc.history.filter((e) => !had.has(e.id) && e.can_undo && isOwn(e, context)).map((e) => e.id);

// What takes an answer back: this person's entries since had that can be undone, in any of the readings given. One that a
// later try has replaced can be undone once that one is, so it is taken from the reading where it still could.
export const undoable = (had, earlier, doc) => [...new Set([...(earlier || []), ...entriesSince(doc, had)])];

// Which try, among those whose answers were lost, has reached the document.
export const arrived = (doc, lost) => lost?.tries.findLast((picks) => made(doc, picks, lost.had, lost.strict));

// Whether an answer about the field may have filed other papers along.
export const teaches = (field) => field === 'date' || kindOf(field) === 'id';

// What such an answer filed along with its document, to be taken back with it, or null. batch is the one the
// document told of before: that was another answer's. last is the newest of the answer's own entries.
export function filedAlong(doc, batch, undo) {
  const order = doc.filed_along;
  return order && order.batch !== batch ? { ...order, sender: doc.sender?.name, last: Math.max(0, ...undo) } : null;
}

// The server compares neither tags nor the note, so a change to one of them made since it was seen is refused here,
// as the server refuses the others.
export function refuseMoved(doc, seen) {
  const moved = (seen.tag !== undefined && !alike('tag', current(doc, 'tag'), seen.tag))
    || (seen.note !== undefined && (current(doc, 'note') ?? '') !== seen.note);
  if (moved) throw Object.assign(new Error('This document was changed meanwhile'), { status: 409 });
}

// Saves the answers, all or none. seen holds the values that were on screen: the server refuses with 409
// when one has changed. done says whether the document is filed, or has one more thing to ask; undo names
// the history entries that take it all back. null when somebody else settled it first. A save whose answer was
// lost throws with lost, which the next try is given: what went through is not sent again, and a correction
// of it is sent as one. filed says that this person's own save has settled the document since it was asked about. order is
// as filedAlong() has it.
export async function file(id, picks, seen, lost, filed) {
  const before = await api.get(url(id)).catch((e) => { throw lost ? Object.assign(e, { unanswered: true, lost }) : e; });
  const since = lost?.had || ids(before);
  const sent = arrived(before, lost);
  const earlier = sent ? undoable(since, lost.undo, before) : lost?.undo;
  const batch = lost ? lost.batch : before.filed_along?.batch;
  const result = (doc) => {
    const undo = undoable(since, earlier, doc);
    return { done: doc.status !== 'needs', doc, undo, order: filedAlong(doc, batch, undo) };
  };
  if (!sent && (filed ? before.in_trash : settled(before))) return null;
  const body = changes(before, picks);
  // Sent even for a document with no date, which says that it has none.
  if ('date' in picks && !picks.date && !(sent && !before.date)) body.date = '';
  if (sent) {
    // Sent whether changed or not, so what went through is taken out here.
    if ('person' in sent && picks.person === current(before, 'person')) delete body.people;
    for (const field of Object.keys(sent).filter(isAdded)) {
      if (picks[field] === sent[field] && alike(field, current(before, field), picks[field])) delete body.attributes?.[field];
    }
    if (body.attributes && !Object.keys(body.attributes).length) delete body.attributes;
    if (!Object.keys(body).length) return result(before);
    // A correction is made from what went through.
    seen = { ...seen, ...Object.fromEntries(Object.entries(sent).map(([field, value]) => [field, value ?? ''])) };
  }
  refuseMoved(before, seen);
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
    throw Object.assign(e, { unanswered: open, lost: tries.length ? { had: since, batch, tries, strict, undo: earlier, late: late(e) } : null });
  }
}

// Newest first, so that each entry is still the latest of its field when it is undone. after: only those newer than it.
// Answers the scan that stays in the other one's collection, where the server says so of an answer about two.
export async function takeBack(entries, after = 0) {
  let stayed;
  for (const id of entries.filter((entry) => entry > after).sort((a, b) => b - a)) {
    const doc = await api.post(`/api/history/${id}/undo`);
    if (doc?.stayed) stayed = doc;
    entries.splice(entries.indexOf(id), 1);
  }
  return stayed;
}

const undoneIn = (doc) => new Set(doc.history.filter((entry) => entry.undone).map((entry) => entry.id));

// Such an answer is taken back in one with the papers it filed along and what was learnt of it: neither may be
// left behind. answer holds its order, as filedAlong() has it, and its entries on the document id in undo; along then
// says what became of the others, for othersBack(). Where that document was changed since, its entries stay in undo.
export async function takeOrder(answer, id) {
  const { order, undo: entries } = answer;
  const open = async () => {
    const undone = undoneIn(await api.get(url(id)));
    return entries.filter((entry) => !undone.has(entry));
  };
  await takeBack(entries, order.last);
  order.open = null;
  const before = await open();
  order.open = before;
  const { count, skipped = [] } = await api.post(`/api/bulk/${order.batch}/undo`);
  Object.assign(answer, { order: null, along: { unsure: true } });
  const after = await open();
  const stay = new Set(skipped.map((s) => s.id));
  stay.delete(id);
  answer.along = { others: count - (after.length < before.length ? 1 : 0), stay: stay.size };
  entries.splice(0, entries.length, ...after);
}

// Whether such an answer whose taking back got no reply has been taken back after all: all of it is or nothing.
export function orderGone(answer, doc) {
  const { order } = answer;
  if (!order?.open) return false;
  const undone = undoneIn(doc);
  if (doc.filed_along?.batch === order.batch && !order.open.some((id) => undone.has(id))) return false;
  Object.assign(answer, { order: null, along: { unsure: true } });
  return true;
}

// A date or an account put right after its answer leaves those the answer filed along as they are: says so, and
// offers to take those back, and nothing of the document itself. then is called once they are.
export function offerOthers({ toast, refreshMe }, doc, then) {
  const order = doc.filed_along;
  if (!order?.against) return;
  const now = () => api.get(url(doc.id));
  const fn = async () => {
    let along;
    try {
      // The date may have been put back since, and then they stand.
      const is = (await now()).filed_along;
      if (!is?.against || is.batch !== order.batch) return toast('Nothing left to undo');
      const { count, skipped = [] } = await api.post(`/api/bulk/${order.batch}/undo?except=${doc.id}`);
      along = { others: count, stay: new Set(skipped.map((s) => s.id)).size };
    } catch (e) {
      // With its answer lost, the document tells whether they were taken back.
      const after = e.unanswered && await now().catch(() => null);
      if (!after || after.filed_along?.batch === order.batch) return toast(`Not undone: ${e.unanswered ? DOUBT : e.message || 'something went wrong'}`, { kind: 'bad' });
      along = { unsure: true };
    }
    refreshMe();
    toast(othersBack(along, false) || 'Nothing left to undo');
    return then();
  };
  toast(`${plural(order.others, 'other paper')} ${order.others === 1 ? 'was' : 'were'} filed ${order.day_first === undefined ? 'by the earlier answer' : `the other way, ${order.day_first ? 'day' : 'month'} first`}.`, { action: { label: 'Take them back', fn } });
}
