// What the pile asks about the step on top, and the answers it offers.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { reasonText } from '../common.js';
import { looksRightButton } from '../document/callout.js';
import { S as library } from '../library/state.js';
import { folder } from '../activity/things.js';
import { answerButtons, askOf, labelOf, valueOf } from './answers.js';
import { attributeOf, current, isAdded, labelFor, plural, said, shown, unpaidTitle } from './step.js';

// Why nothing could be asked about one field: of a single paper, and of several.
const HEADLINE = {
  no_text: 'No text could be read', locked: 'This file is locked', unreadable: 'This file can’t be read', too_large: 'Too large to read',
  ai_down: 'The AI didn’t answer', ai_refused: 'The AI wouldn’t read it', failed: 'Filing it failed',
};
const TOGETHER = { ...HEADLINE, ai_refused: 'The AI wouldn’t read them', failed: 'Filing them failed', unread_pages: 'Some pages can’t be read' };

const chip = (text, onclick, more) => h('button', { type: 'button', class: ['chip', more?.now && 'on'], onclick, 'aria-current': more?.now && 'true', 'data-value': more?.value },
  h('span', { class: 't' }, text));
const button = (text, onclick, kind, more) => h('button', { type: 'button', class: ['btn', kind], onclick, ...more }, text);
const primary = (text, onclick) => button(text, onclick, 'primary', { 'data-main': true });
const link = (text, href, kind) => h('a', { class: ['btn', kind], href }, text);
export const inLibrary = () => h('a', { class: 'btn', href: '#/library?status=needs', onclick: showInLibrary }, 'Show in the Library');

// The address carries the filter and the order chosen, so that both outlast a reload made on the way there.
function showInLibrary(e) {
  if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  e.preventDefault();
  import('../library.js').then((lib) => {
    lib.showNeedsLook();
    const q = new URLSearchParams({ status: 'needs' });
    if (library.sort) q.set('sort', library.sort);
    if (library.view === 'grid') q.set('view', 'grid');
    location.hash = `#/library?${q}`;
  });
}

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

// What is asked: title (of the paper), label, ask, why, given (answered already), now (what is saved already), field,
// answers (or, while something else is typed or picked, chips and the extras that stay under them), shelf (the other
// collections) and acts. on holds what each answer does.
export function barParts(args) {
  const { step, data, on } = args;
  if (step.done) return settledParts(args);
  if (step.key || step.group) return groupParts(step, on);
  const name = step.picks.title || nameOf(data.doc);
  const q = data.doubts[step.at];
  const page = q.page || q.guess?.page || q.others?.find((c) => c.page)?.page;
  return { title: [name, ...where(data.doc, { page }, step.at, data.doubts.length)].filter(Boolean).join(' · '), why: q.why, given: given(args), ...asked(args, q) };
}

// What this paper has been asked already, each with a way back to it.
function given({ step, data, on, me }) {
  return data.doubts.slice(0, step.at).flatMap((q, i) => {
    const value = step.picks[q.field];
    if (value === undefined) return [];
    const what = q.field === 'collection' ? me.collections?.find((c) => c.id === value)?.name ?? '' : shown(q.field, value);
    const label = `${labelFor(q.field)}: ${what}`;
    return [h('div', { class: 'rv-given' }, icon('check', 's'), h('span', null, label),
      h('button', { type: 'button', class: 'btn ghost small', 'aria-label': `Change ${label}`, onclick: () => on.change(i) }, 'Change'))];
  });
}

function settledParts({ step, data, on, by }) {
  const next = primary('Next', on.skip);
  const { id } = step.docs[0];
  if (step.done === 'gone') {
    return { title: nameOf(step.docs[0]), label: 'Settled', ask: by ? `${by.who} settled this one` : 'This one is already sorted out',
      why: by?.how ? `${by.how}. Your answer was not needed.` : 'Your answer was not needed.',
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
  if (others) return { title: 'Waiting', label: 'Waiting', ask: `${papers} ${n === 1 ? 'waits' : 'wait'} for an admin`, why: 'An admin can add the AI key in Settings.', answers: [inLibrary()] };
  if (key) {
    const refused = docs.every((d) => d.cause === 'key_refused');
    const provider = ['OpenAI', 'Anthropic'].find((name) => docs[0].reason?.includes(name)) ?? 'The provider';
    return {
      title, label: 'AI key', ask: refused ? 'The AI key was refused' : 'There is no AI key',
      why: `${refused ? `${provider} refused the key, so ${papers} can’t be read. One new key files` : `${papers} can’t be read without one. One key files`} ${n === 1 ? 'it' : 'them all'}.`,
      answers: [primary(refused ? 'Replace the key' : 'Add the key', on.key), apart],
    };
  }
  const credit = group === 'no_credit';
  return {
    title, label: 'Not finished', ask: credit ? unpaidTitle(docs[0].reason) : TOGETHER[group], why: credit ? reasonText(docs[0].reason) : `It happened to ${papers}. Nothing is lost.`,
    answers: [primary(`Retry all ${n}`, on.retryAll), credit && link('Open AI', '#/settings/ai'), apart],
  };
}

const ADD_ANOTHER = 'Add another…';
// So many other candidates beside the likeliest.
const OTHERS = 3;
// More collections than this are looked through by name.
const SHELF = 12;

// The answers that stand on the card, and those that wait in the box: none, both, and one more name beside those
// there. Where nothing else opens the box, adding one does.
function parts(data, q, me, on) {
  const all = answerButtons(data, q, { collections: me.collections || [], pick: on.pick, other: on.edit }).filter(Boolean);
  const none = (b) => 'none' in b.dataset;
  const both = (b) => b.textContent.startsWith('Both, it is one');
  const opens = (b) => !b.hasAttribute('data-value') && !none(b) && b.textContent !== ADD_ANOTHER;
  const inBox = (b) => none(b) || both(b) || b.textContent === ADD_ANOTHER && all.some(opens);
  let others = 0;
  const answers = all.filter((b) => !inBox(b) && (q.field === 'collection' || !b.hasAttribute('data-value') || 'main' in b.dataset || ++others <= OTHERS));
  return { answers, extras: all.filter(inBox) };
}

// The other collections as folders to press.
function shelfOf(buttons, collections) {
  for (const b of buttons) {
    b.className = 'rv-coll';
    b.prepend(folder(collections.find((c) => String(c.id) === b.dataset.value), 'mid'));
  }
  const shelf = h('div', { class: 'rv-shelf', role: 'group', 'aria-label': 'Another collection' }, buttons);
  if (buttons.length <= SHELF) return shelf;
  shelf.classList.add('many');
  for (const b of buttons) b.title = b.textContent;
  const find = h('input', {
    class: 'field rv-find', type: 'search', placeholder: 'Find', 'aria-label': 'Find a collection',
    oninput: () => { for (const b of buttons) b.hidden = !b.textContent.toLowerCase().includes(find.value.trim().toLowerCase()); },
  });
  return [find, shelf];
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
      ask: field === 'read' ? `Page ${q.page} can’t be read` : review.cause === 'no_credit' ? unpaidTitle(review.reason) : HEADLINE[review.cause] || 'It needs a look',
      answers: [
        retry ? primary('Try again', on.retry) : accept ? primary('File it as it is', on.asIs) : primary('Open the document', on.open),
        retry && accept && button('File it as it is', on.asIs),
        // Where nothing above opens it, the paper can still be looked at.
        (retry || accept) && button('Open the document', on.open)],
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
      placeholder: named ? (kind === 'id' ? 'An ID' : step.how[field]?.adds ? 'Another name' : 'A name') : null,
      oninput: named ? on.suggest : null,
    });
    const kept = step.kept[field] !== undefined;
    const { extras } = parts(data, q, me, on);
    return {
      label, ask: askOf(field), field: input, now: kept && `Saved now: ${shown(field, current(doc, field))}`,
      chips: named && !kept ? others(q, on.pick) : [], extras: extras.filter((b) => b.textContent !== ADD_ANOTHER || !step.how[field]?.adds),
      acts: [field !== 'type' && primary('File it', on.save), button('Cancel', on.cancel, 'ghost')],
    };
  }
  const { answers } = parts(data, q, me, on);
  for (const b of answers) if (b.matches('.chip')) b.className = 'btn';
  if (field !== 'collection') return { label, ask: askOf(field), answers };
  const [keep, folders] = [answers.filter((b) => 'main' in b.dataset), answers.filter((b) => !('main' in b.dataset))];
  // One that may read better a second time is not left with a folder as its only way on.
  if (review.can_retry) keep.push(button('Try again', on.retry));
  return { label, ask: askOf(field), answers: keep, shelf: shelfOf(folders, me.collections) };
}
