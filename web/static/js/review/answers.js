// What is asked about a field in doubt and the answers it offers, for the review and the document's own page.
import { h } from '../dom.js';
import { alike, attributeOf, current, isAdded, isMany, labelFor, namesIn, shown, wordFor } from './step.js';

const ASK = {
  type: 'What kind of paper is it?', date: 'What date should it be filed under?', sender: 'Who is it from?',
  title: 'What should it be called?', person: 'Who is it about?', collection: 'Where does it belong?',
};
const OTHER = { sender: 'Someone else…', person: 'Someone else…' };
const ADD = { date: 'Add a date…', title: 'Add a title…' };
// Per kind of attribute: what opens the box, beside other answers and where there are none.
const TYPE_ONE = {
  id: ['Another ID…', 'Type an ID…'], date: ['Another date…', 'Add a date…'], amount: ['Another amount…', 'Type an amount…'],
  text: ['Something else…', 'Type it…'],
};
// With more than this to choose from, looking takes longer than typing.
const MOST = 4;

export function askOf(field) {
  if (ASK[field]) return ASK[field];
  if (field === 'tag') return `What are the ${labelFor(field)}?`;
  if (isAdded(field) && attributeOf(field).kind === 'id') return `Which ${wordFor(field)} is it for?`;
  // The household may call it anything, several things included, so no word here agrees with the name.
  return `What goes under “${labelFor(field)}”?`;
}

// The field in a word, and which question this is where there are several.
export const labelOf = (q, at, of) => labelFor(q.field) + (of > 1 ? `, ${at + 1} of ${of}` : '');

// What an answer is sent as: an account goes by its ID, though it is written with its provider.
export const valueOf = (c) => c.id ?? c.value;

const candidates = (q) => [q.guess, ...q.others].filter(Boolean);

// The likeliest answer: what the document has, else, of an attribute, what was read on it.
export function likeliest(doc, q) {
  const kind = isAdded(q.field) ? attributeOf(q.field).kind : null;
  // An account is offered before the document holds it.
  if (kind === 'id') return q.guess ? valueOf(q.guess) : null;
  return current(doc, q.field) ?? (kind && q.guess ? q.guess.value : null);
}

// The value it has, what else the document suggests, and for a field with few values those most used here.
export function choices({ doc, known }, q) {
  if (isAdded(q.field) && attributeOf(q.field).kind === 'id') return candidates(q).map(valueOf);
  const now = current(doc, q.field);
  const all = [];
  const add = (value) => { if (value && !all.some((v) => alike(q.field, v, value))) all.push(value); };
  add(now);
  // Several are offered together first, then each alone.
  if (isMany(q.field) && namesIn(now).length > 1) namesIn(now).forEach(add);
  candidates(q).forEach((c) => add(c.value));
  for (const name of known[q.field] || []) if (all.length < MOST) add(name);
  return all;
}

// The two IDs a document prints, which may be of one account unless each already has its own.
function printedIds(q) {
  if (q.apart || !isAdded(q.field) || attributeOf(q.field).kind !== 'id') return [];
  const printed = [...new Set(candidates(q).filter((c) => c.page).map(valueOf))];
  return printed.length === 2 ? printed : [];
}

// The answers as buttons, the likeliest first. Only the likeliest stands out and is what Enter gives: of the rest
// nobody has said which is right. pick(value, event) takes one; other() asks for one that is not here.
export function answerButtons(data, q, { collections, pick, other, small }) {
  const chip = (text, value, more, onclick = (e) => pick(value, e)) => h('button', { type: 'button', class: ['chip', small && 'small', more && 'outline'], onclick, 'data-value': more ? null : value }, h('span', { class: 't' }, text));
  const main = (text, onclick, value) => h('button', { type: 'button', class: ['btn primary', small && 'small'], onclick, 'data-main': true, 'data-value': value }, text);
  const [field, now] = [q.field, current(data.doc, q.field)];
  if (field === 'collection') {
    const mine = collections.find((c) => c.id === now);
    return [mine && main(`Keep in ${mine.name}`, (e) => pick(now, e)), ...collections.filter((c) => c !== mine).map((c) => chip(c.name, c.id))];
  }
  const kind = isAdded(field) ? attributeOf(field).kind : null;
  const [another, first] = isAdded(field) ? TYPE_ONE[kind] || ['Something else…', 'Type a name…']
    : [OTHER[field] || 'Something else…', ADD[field] || 'Type a name…'];
  const all = choices(data, q);
  const likely = likeliest(data.doc, q);
  const written = (v) => (kind === 'id' ? candidates(q).find((c) => valueOf(c) === v).value : shown(field, v));
  const both = printedIds(q);
  const none = chip(`No ${wordFor(field)}`, null, true);
  none.dataset.none = '';
  return [
    // An amount may be written two ways, and is one answer.
    ...all.map((v) => (likely !== null && (v === likely || isAdded(field) && alike(field, v, likely)) ? main(written(v), (e) => pick(v, e), v) : chip(written(v), v))),
    both.length > 0 && chip(`Both, it is one ${wordFor(field)}`, both.join('\n')),
    !all.length ? main(first, other) : chip(another, null, true, other),
    (field === 'date' || isMany(field) || !now || isAdded(field)) && none,
  ];
}
