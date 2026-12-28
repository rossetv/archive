// What the pile asks about the step on top, and the answers it offers.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { reasonText } from '../common.js';
import { looksRightButton } from '../document/callout.js';
import { answerButtons, askOf, labelOf, valueOf } from './answers.js';
import { attributeOf, current, isAdded, labelFor, plural, said, shown } from './step.js';

// Why nothing could be asked about one field: of a single paper, and of several.
const HEADLINE = {
  no_text: 'No text could be read', locked: 'This file is locked', unreadable: 'This file can’t be read', too_large: 'Too large to read',
  ai_down: 'The AI didn’t answer', ai_refused: 'The AI wouldn’t read it', no_credit: 'The AI account has no credit', failed: 'Filing it failed',
};
const TOGETHER = { ...HEADLINE, ai_refused: 'The AI wouldn’t read them', failed: 'Filing them failed', unread_pages: 'Some pages can’t be read' };

const chip = (text, onclick, more) => h('button', { type: 'button', class: ['chip', more?.now && 'on'], onclick, 'aria-current': more?.now && 'true', 'data-value': more?.value },
  h('span', { class: 't' }, text));
const button = (text, onclick, kind, more) => h('button', { type: 'button', class: ['btn', kind], onclick, ...more }, text);
const primary = (text, onclick) => button(text, onclick, 'primary', { 'data-main': true });
const link = (text, href, kind) => h('a', { class: ['btn', kind], href }, text);
export const inLibrary = () => link('Show in the Library', '#/library?status=needs');

export const chips = (values, pick, now) => values.map((v) => chip(v, (e) => pick(v, e), { value: v, now: v === now }));

// The other values the document itself suggests for the field in doubt. Of IDs the likeliest is one of them: a paper
// prints it as much as the rest, and it is not yet the document's.
export const others = (q, pick) => [isAdded(q.field) && attributeOf(q.field).kind === 'id' && q.guess, ...q.others].filter(Boolean).map((c) => {
  // An account is written with its provider, and answered by its ID.
  const text = c.id ? c.value : shown(q.field, c.value);
  return chip(text, (e) => pick(valueOf(c), e), { value: valueOf(c) });
});

// How a paper was filed, in words: by the answer where there was one.
export function filedAs(title, picks, doc) {
  const [field, ...more] = Object.keys(picks);
  if (!more.length && field === 'collection' && doc?.collection?.name) return `Filed in ${doc.collection.name}`;
  if (!more.length && field === 'person' && picks.person) return `Filed for ${shown('person', picks.person)}`;
  return said(title, picks);
}

const nameOf = (d) => d.title || d.file;

// The page asked about and which question it is, where there are several.
const where = (doc, q, at, of) => [doc.pages > 1 && q.page && `page ${q.page} of ${doc.pages}`, of > 1 && `question ${at + 1} of ${of}`];

// What is asked: title (of the paper), label, ask, why, now (what is saved already), field, answers (or, while
// something else is typed or picked, chips) and acts. on holds what each answer does.
export function barParts(args) {
  const { step, data, on } = args;
  if (step.done) return settledParts(args);
  if (step.key || step.group) return groupParts(step, on);
  const name = step.picks.title || nameOf(data.doc);
  const q = data.doubts[step.at];
  const page = q.page || q.guess?.page || q.others?.find((c) => c.page)?.page;
  return { title: [name, ...where(data.doc, { page }, step.at, data.doubts.length)].filter(Boolean).join(' · '), why: q.why, ...asked(args, q) };
}

function settledParts({ step, data, on }) {
  const next = primary('Next', on.skip);
  const { id } = step.docs[0];
  if (step.done === 'gone') {
    return { title: nameOf(step.docs[0]), label: 'Settled', ask: 'This one is already sorted out', why: 'Your answer was not needed.',
      answers: [next, !step.group && !step.key && link('Open the document', '#/doc/' + id)] };
  }
  const title = step.group || step.key ? plural(step.docs.length, 'paper') : nameOf(data?.doc ?? step.docs[0]);
  return { title, label: 'Done', ask: step.done === 'again' ? 'Being read again' : filedAs(title, step.picks, data.doc), why: title,
    answers: [next, step.undo.length > 0 && h('button', { type: 'button', class: 'btn', onclick: on.undo }, icon('undo', 's'), 'Undo')] };
}

// Papers that wait for one same thing.
function groupParts({ docs, key, group, others }, on) {
  const n = docs.length;
  const papers = plural(n, 'paper');
  const [title, apart] = [papers, group && button('One by one', on.apart)];
  if (others) return { title: 'Waiting', ask: `${papers} ${n === 1 ? 'waits' : 'wait'} for an admin`, why: 'An admin can add the AI key in Settings.', answers: [inLibrary()] };
  if (key) {
    const refused = docs.every((d) => d.cause === 'key_refused');
    const provider = ['OpenAI', 'Anthropic'].find((name) => docs[0].reason?.includes(name)) ?? 'The provider';
    return {
      title, ask: refused ? 'The AI key was refused' : 'There is no AI key',
      why: `${refused ? `${provider} refused the key, so ${papers} can’t be read. One new key files` : `${papers} can’t be read without one. One key files`} ${n === 1 ? 'it' : 'them all'}.`,
      answers: [primary(refused ? 'Replace the key' : 'Add the key', on.key), apart],
    };
  }
  const credit = group === 'no_credit';
  return {
    title, ask: TOGETHER[group], why: credit ? reasonText(docs[0].reason) : `It happened to ${papers}. Nothing is lost.`,
    answers: [primary(`Retry all ${n}`, on.retryAll), credit && link('Open AI providers', '#/settings/ai'), apart],
  };
}

function asked({ step, data, edit, on, me }, q) {
  const { doc, review } = data;
  const { field } = q;
  // Doubted, with nothing kept about what: the question is only whether it is right.
  if (field === 'none' && review.cause === 'doubt' && step.accepts) {
    const look = looksRightButton(on.asIs, { small: false });
    look.dataset.main = 'true';
    return { ask: 'Does it look right?', answers: [look, button('Change something…', on.open)] };
  }
  if (field === 'read' || field === 'none') {
    const accept = step.accepts;
    const retry = review.can_retry;
    return {
      ask: field === 'read' ? `Page ${q.page} can’t be read` : HEADLINE[review.cause] || 'It needs a look',
      answers: [
        retry ? primary('Try again', on.retry) : accept ? primary('File it as it is', on.asIs) : primary('Open the document', on.open),
        retry && accept && button('File it as it is', on.asIs)],
    };
  }
  const label = labelOf(q, step.at, data.doubts.length);
  if (edit) {
    const kind = isAdded(field) ? attributeOf(field).kind : null;
    const named = ['sender', 'person', 'tag'].includes(field) || ['one', 'several', 'id'].includes(kind);
    const date = field === 'date' || kind === 'date';
    const input = field !== 'type' && h('input', {
      class: 'field', id: 'rv-input', 'aria-label': labelFor(field),
      ...(date ? { type: 'date' } : { type: 'text', autocomplete: 'off', enterkeyhint: 'done', inputmode: kind === 'amount' && 'decimal' }),
      ...(kind === 'date' && { min: '1900-01-01', max: '2199-12-31' }),
      value: named ? '' : step.picks[field] ?? current(doc, field) ?? '',
      placeholder: named ? (kind === 'id' ? 'Type an ID' : step.how[field]?.adds ? 'Add a name' : 'Type a name') : null,
      oninput: named ? on.suggest : null,
    });
    const kept = step.kept[field] !== undefined;
    return {
      label, ask: askOf(field), field: input, now: kept && `Saved now: ${shown(field, current(doc, field))}`,
      chips: named && !kept ? others(q, on.pick) : [],
      acts: [field !== 'type' && primary('File it', on.save), button('Cancel', on.cancel, 'ghost')],
    };
  }
  const answers = answerButtons(data, q, { collections: me.collections || [], pick: on.pick, other: on.edit });
  for (const b of answers) if (b?.matches?.('.chip')) b.className = 'btn';
  return { label, ask: askOf(field), answers };
}
