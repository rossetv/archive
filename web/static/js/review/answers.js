// What is asked about a field in doubt and the answers it offers, for the review and the document's own page.
import { h } from '../dom.js';
import { sameName } from '../common.js';
import { alike, attributeOf, current, isAdded, isMany, labelFor, namesIn, shown, wordFor } from './step.js';

const ASK = {
  type: 'What kind of paper is it?', date: 'What date should it be filed under?', sender: 'Who is it from?',
  title: 'What should it be called?', person: 'Who is it about?', collection: 'Where does it belong?',
};
const OTHER = { sender: 'Someone else…', person: 'Someone else…', date: 'Another date…' };
const ADD = { date: 'Add a date…', title: 'Add a title…' };
// Per kind of attribute: what opens the box, beside other answers and where there are none.
const TYPE_ONE = {
  id: ['Another ID…', 'Type an ID…'], date: ['Another date…', 'Add a date…'], amount: ['Another amount…', 'Type an amount…'],
  text: ['Something else…', 'Type it…'],
};
// What the button that opens the box says, first beside other answers and then where there are none.
export function boxLabels(field) {
  if (isAdded(field)) return TYPE_ONE[attributeOf(field).kind] || ['Something else…', 'Type a name…'];
  return [OTHER[field] || 'Something else…', ADD[field] || 'Type a name…'];
}

// With more than this to choose from, looking takes longer than typing.
const MOST = 4;

// The reason a document carries while its reading job waits to try the AI again.
const PROVIDER_DOWN = 'AI provider unavailable, will retry';

// Whether the server takes "Looks right" for a document that needs a look, and no other answer says the same.
export const settles = (d) => !d.waiting && d.reason !== PROVIDER_DOWN && !(d.fix === 'date' && !d.date);

export function askOf(field) {
  if (ASK[field]) return ASK[field];
  if (field === 'tag') return `Which ${wordFor(field)} fit it?`;
  const kind = isAdded(field) ? attributeOf(field).kind : null;
  if (kind === 'id') return `Which ${wordFor(field)} is it for?`;
  // One called by what it is says it once.
  if ((kind === 'amount' || kind === 'date') && labelFor(field).toLowerCase() === kind) return `What is the ${kind}?`;
  if (kind === 'amount' || kind === 'date') return `What ${kind} goes under “${labelFor(field)}”?`;
  // The household may call it anything, several things included, so no word here agrees with the name.
  return `What goes under “${labelFor(field)}”?`;
}

// The field in a word, and which question this is where there are several.
export const labelOf = (q, at, of) => labelFor(q.field) + (of > 1 ? `, ${at + 1} of ${of}` : '');

// What an answer is sent as: an account goes by its ID, though it is written with its provider.
export const valueOf = (c) => c.id ?? c.value;

// Where on the paper a value was read: the one with its place on the page before one of which only the page is known.
export function placeOfValue(q, value) {
  const meant = String(value ?? '').split('\n');
  const read = [q.guess, ...(q.people ?? []), ...(q.others ?? [])].filter((c) => c?.page && meant.includes(String(valueOf(c))));
  return read.find((c) => c.box) ?? read[0] ?? null;
}

// Whether an answer was worked out from the whole paper, which need not print it. One that Archive was not asked about,
// such as a name much used here, is not said to be.
export const notPrinted = (q, value) => everyOf(q, value, (c) => c.place === 'not_printed');

// Whether Archive offered an answer and knows nothing of where on the paper it was read.
export const unplaced = (q, value) => everyOf(q, value, (c) => !c.place) && !placeOfValue(q, value);

const everyOf = (q, value, is) => String(value ?? '').split('\n').every((name) => [q.guess, ...(q.people ?? []), ...(q.others ?? [])]
  .some((c) => c && String(valueOf(c)) === name && is(c)));

const candidates = (q) => [q.guess, ...(q.others ?? [])].filter(Boolean);

// What the document has, else, of an attribute, what was read on it.
function onDocument(doc, q) {
  const kind = isAdded(q.field) ? attributeOf(q.field).kind : null;
  // An account is offered before the document holds it.
  if (kind === 'id') return q.guess ? valueOf(q.guess) : null;
  return current(doc, q.field) ?? (kind && q.guess ? q.guess.value : null);
}

// The likeliest answer: that, else, with nothing in the document, the one value suggested.
export function likeliest(doc, q) {
  const has = onDocument(doc, q);
  if (has || current(doc, q.field)) return has;
  const [one, ...rest] = candidates(q).map(valueOf);
  return one !== undefined && rest.every((v) => alike(q.field, one, v)) ? one : null;
}

// Where a typed name can be added to others. People's replaces: they are most often asked about because a name is wrong.
export const joinable = (field) => isMany(field) && field !== 'person';

// What pressing a button that opens the box asks for, kept with the answer: what is typed there is added to the
// names, or replaces those on show now. picked is the answer given so far, and typed what was asked for where that
// answer was typed.
export function pressed(doc, q, picked, typed, replace) {
  const shownNow = namesIn(picked !== undefined ? picked : likeliest(doc, q));
  const { base, without, plus } = typed ?? { base: picked, without: [], plus: [] };
  if (replace) return { base, without: [...without, ...shownNow, ...namesIn(current(doc, q.field))], plus: [], adds: false };
  return { base, without, plus: typed?.name ? [...plus, typed.name] : plus, adds: shownNow.length > 0 };
}

// What the typed name stands for, over what the document holds by now; it comes last. Typed again in the same box,
// it takes the place of the one before.
export function composed(doc, q, how, name) {
  how.name = name;
  const gone = (held) => how.without.some((n) => sameName(n, held));
  const names = [...namesIn(how.base !== undefined ? how.base : likeliest(doc, q)).filter((n) => !gone(n)), ...how.plus, name];
  return names.filter((n, i) => !names.slice(i + 1).some((later) => sameName(later, n))).join('\n');
}

// The value it has, what else the document suggests, and for a field with few values those most used here.
// was: what the person had answered before, where it is asked again.
export function choices({ doc, known }, q, was) {
  if (isAdded(q.field) && attributeOf(q.field).kind === 'id') return candidates(q).map(valueOf);
  const now = current(doc, q.field);
  const all = [];
  const add = (value) => { if (value && !all.some((v) => alike(q.field, v, value))) all.push(value); };
  add(now);
  // Several are offered together first, then each alone.
  if (isMany(q.field) && namesIn(now).length > 1) namesIn(now).forEach(add);
  candidates(q).forEach((c) => add(c.value));
  if (was) add(was);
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
// nobody has said which is right. pick(value, event) takes one; other(event, replace) asks for one that is not here.
// was: the answer given before, if any, which is offered again.
export function answerButtons(data, q, { collections, pick, other, small, was }) {
  const chip = (text, value, more, onclick = (e) => pick(value, e)) => h('button', { type: 'button', class: ['chip', small && 'small', more && 'outline'], onclick, 'data-value': more ? null : value }, h('span', { class: 't' }, text));
  const main = (text, onclick, value) => h('button', { type: 'button', class: ['btn primary', small && 'small'], onclick, 'data-main': true, 'data-value': value }, text);
  const [field, now] = [q.field, current(data.doc, q.field)];
  if (field === 'collection') {
    const mine = collections.find((c) => c.id === now);
    return [mine && main(`Keep in ${mine.name}`, (e) => pick(now, e), now), ...collections.filter((c) => c !== mine).map((c) => chip(c.name, c.id))];
  }
  const kind = isAdded(field) ? attributeOf(field).kind : null;
  const [another, first] = boxLabels(field);
  // Several names can be added to, and a lone one the document holds can be replaced as well.
  const adds = joinable(field) && namesIn(likeliest(data.doc, q)).length > (now ? 0 : 1);
  const lone = adds && namesIn(now).length === 1;
  const all = choices(data, q, was);
  // A document's own page, whose buttons are small, puts forward only what is in the document.
  const likely = (small ? onDocument : likeliest)(data.doc, q);
  const written = (v) => (kind === 'id' ? candidates(q).find((c) => valueOf(c) === v).value : shown(field, v));
  const both = printedIds(q);
  const none = chip(`No ${wordFor(field)}`, null, true);
  none.dataset.none = '';
  return [
    // An amount may be written two ways, and is one answer.
    ...all.map((v) => (likely !== null && (v === likely || isAdded(field) && alike(field, v, likely)) ? main(written(v), (e) => pick(v, e), v) : chip(written(v), v))),
    both.length > 0 && chip(`Both, it is one ${wordFor(field)}`, both.join('\n')),
    adds && chip('Add another…', null, true, (e) => other(e, false)),
    (!adds || lone) && (likely === null ? main(all.length ? another : first, (e) => other(e, true)) : chip(another, null, true, (e) => other(e, true))),
    (field === 'date' || field === 'sender' || isMany(field) || !now || isAdded(field)) && none,
  ];
}
