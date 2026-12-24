// What is asked about a field in doubt and the answers it offers, for the review and the document's own page.
import { h } from '../dom.js';
import { sameName } from '../common.js';
import { current, LABEL, namesIn, shown } from './step.js';

export const ASK = {
  type: 'What kind of paper is it?', date: 'What date should it be filed under?', sender: 'Who is it from?',
  title: 'What should it be called?', person: 'Who is it about?', collection: 'Where does it belong?',
};
const OTHER = { sender: 'Someone else…', person: 'Someone else…' };
const ADD = { date: 'Add a date…', title: 'Add a title…' };
// With more than this to choose from, looking takes longer than typing.
const MOST = 4;

// The field in a word, and which question this is where there are several.
export const labelOf = (q, at, of) => LABEL[q.field] + (of > 1 ? `, ${at + 1} of ${of}` : '');

// The value it has, what else the document suggests, and for a field with few values those most used here.
export function choices({ doc, known }, q) {
  const now = current(doc, q.field);
  const all = [];
  const add = (value) => { if (value && !all.some((v) => sameName(v, value))) all.push(value); };
  add(now);
  // Several people are offered together first, then each alone.
  if (q.field === 'person' && namesIn(now).length > 1) namesIn(now).forEach(add);
  q.others.forEach((c) => add(c.value));
  for (const name of known[q.field] || []) if (all.length < MOST) add(name);
  return all;
}

// The answers as buttons, the likeliest first. Only the value it already has stands out and is what Enter gives: of
// the rest nobody has said which is right. pick(value, event) takes one; other() asks for one that is not here.
export function answerButtons(data, q, { collections, pick, other, small }) {
  const chip = (text, value, more, onclick = (e) => pick(value, e)) => h('button', { type: 'button', class: ['chip', small && 'small', more && 'outline'], onclick, 'data-value': more ? null : value }, h('span', { class: 't' }, text));
  const main = (text, onclick, value) => h('button', { type: 'button', class: ['btn primary', small && 'small'], onclick, 'data-main': true, 'data-value': value }, text);
  const [field, now] = [q.field, current(data.doc, q.field)];
  if (field === 'collection') {
    const mine = collections.find((c) => c.id === now);
    return [mine && main(`Keep in ${mine.name}`, (e) => pick(now, e)), ...collections.filter((c) => c !== mine).map((c) => chip(c.name, c.id))];
  }
  const all = choices(data, q);
  return [
    ...all.map((v) => (v === now ? main(shown(field, v), (e) => pick(v, e), v) : chip(shown(field, v), v))),
    !all.length ? main(ADD[field] || 'Type a name…', other) : chip(OTHER[field] || 'Something else…', null, true, other),
    (field === 'date' || field === 'person' || !now) && chip(`No ${field}`, null, true),
  ];
}
