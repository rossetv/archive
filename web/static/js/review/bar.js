// What the pile asks about the step on top, and the answers it offers.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { reasonText } from '../common.js';
import { looksRightButton } from '../document/callout.js';
import { S as library } from '../library/state.js';
import { folder } from '../activity/things.js';
import { answerButtons, askOf, labelOf, likeliest, notPrinted, placeOfValue, unplaced, valueOf } from './answers.js';
import { ANSWER, KEPT, outcome, reason, smallPrint, warning, WENT } from './pair.js';
import { dayOf, longDay } from '../trash/words.js';
import { attributeOf, current, isAdded, labelFor, othersBack, plural, said, saidWithOthers, shown, unpaidTitle } from './step.js';
import { isAnother, passwordField, passwordForm, whyReview } from './unlock.js';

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

export const lockedWhy = (step, lockedOthers) => whyReview(lockedOthers, isAnother(step.docs[0].id));

// A locked file's password and the button that sends it. press gets the event.
export const unlockBox = (press) => passwordForm({ class: 'rv-unlock' },
  passwordField({ class: 'field', placeholder: 'Password', 'aria-label': 'Password of this file' }), primary('Unlock', press));

// What is asked: title (of the paper), label, ask, why, given (answered already), now (what is saved already), field,
// answers (or, while something else is typed or picked, chips and the extras that stay under them), shelf (the other
// collections) and acts. on holds what each answer does.
export function barParts(args) {
  const { step, data, on } = args;
  if (step.done) return settledParts(args);
  if (step.key || step.group) return groupParts(step, on);
  if (data.copy) return copyParts(args);
  const name = step.picks.title || nameOf(data.doc);
  const q = data.doubts[step.at];
  const of = data.doubts.length;
  // Which page is on show stands on the paper itself.
  const title = of > 1 ? `${name} · question ${step.at + 1} of ${of}` : name;
  return { title, why: q.why, given: [...given(args), before(args, q)].filter(Boolean), ...asked(args, q) };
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

// What was answered here before, where Back or an Undo has it asked again.
function before({ step, me }, q) {
  const value = step.was[q.field];
  if (value === undefined && !(step.back && q.field === 'none')) return null;
  const what = value === undefined ? '' : q.field === 'copy' ? ANSWER[value] : q.field === 'collection' ? me.collections?.find((c) => c.id === value)?.name : shown(q.field, value);
  const words = [step.back && 'Taken back, so it waits again.', step.back && othersBack(step.along, true), what && `You had answered “${what}”.`].filter(Boolean).join(' ');
  return h('div', { class: 'rv-given was' }, icon('undo', 's'), h('span', null, words));
}

function copyParts(args) {
  const { step, data: { copy }, on, me } = args;
  const { suggest } = copy.look;
  // The suggested one comes first, and is the one Enter gives.
  const answers = ['new', 'old', 'both'].sort((a, b) => (b === suggest) - (a === suggest)).map((a) => button(
    [step.was.copy === a && icon('check', 's'), h('span', { class: 't' }, ANSWER[a])], (e) => on.keep(a, e), a === suggest && 'primary', { 'data-answer': a, 'data-main': a === suggest && 'true' }));
  const lost = warning(copy);
  return {
    title: copy.title, label: 'Second copy', ask: 'Which scan do you want to keep?', why: reason(copy), answers,
    warn: lost && h('div', { class: 'callout rv-only' }, icon('warning', 's'), h('div', null, h('strong', null, lost.title), h('p', null, lost.text))),
    now: smallPrint(me.trash_days), given: [before(args, { field: 'copy' })].filter(Boolean),
  };
}

// An answer about two scans, looked back at.
function keptParts({ step, on }) {
  const { answer, goes, left, question } = step.copy;
  const said = `${outcome(answer, goes && longDay(dayOf(goes)))}.${left ? ` ${WENT}` : ''}`;
  return {
    title: question.title, label: 'Done', ask: KEPT[answer], why: step.refused || said, told: Boolean(step.refused),
    answers: [primary('Next', on.skip), step.undo.length > 0 && !step.refused && h('button', { type: 'button', class: 'btn', onclick: on.undo }, icon('undo', 's'), 'Undo'),
      step.refused && link('Open the document', '#/doc/' + step.docs[0].id)],
  };
}

function settledParts(args) {
  const { step, data, on, by } = args;
  // With questions of its own answered since, it says how it was filed.
  if (step.done === 'filed' && step.copy && !Object.keys(step.picks).length) return keptParts(args);
  const next = primary('Next', on.skip);
  const { id } = step.docs[0];
  if (step.done === 'gone') {
    const yours = step.saved ? 'Your answer was saved.' : 'Your answer was not needed.';
    return { title: nameOf(step.docs[0]), label: 'Settled', ask: by ? `${by.who} settled this one` : 'This one is already sorted out',
      why: by?.how ? `${by.how}. ${yours}` : yours,
      answers: [next, !step.group && !step.key && link('Open the document', '#/doc/' + id)] };
  }
  const title = step.group || step.key ? plural(step.docs.length, 'paper') : nameOf(data?.doc ?? step.docs[0]);
  const why = step.done === 'again' ? 'This can’t be taken back. It comes back here if it still needs you.' : step.refused || (step.order ? saidWithOthers('', {}, step.order) : title);
  return { title, label: 'Done', ask: step.done === 'again' ? 'Being read again' : filedAs(title, step.picks, data.doc), why, told: Boolean(step.refused),
    answers: [next, step.undo.length > 0 && !step.refused && h('button', { type: 'button', class: 'btn', onclick: on.undo }, icon('undo', 's'), 'Undo'),
      step.refused && !step.group && link('Open the document', '#/doc/' + id)] };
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

// The answers that stand on the card, and those that wait in the box: no title, both, and one more name beside those
// there. Where nothing else opens the box, adding one does.
function parts(data, q, me, on, step) {
  const all = answerButtons(data, q, { collections: me.collections || [], pick: on.pick, other: on.edit, was: step.was[q.field] }).filter(Boolean);
  const none = (b) => 'none' in b.dataset;
  const both = (b) => b.textContent.startsWith('Both, it is one');
  const opens = (b) => !b.hasAttribute('data-value') && !none(b) && b.textContent !== ADD_ANOTHER;
  const inBox = (b) => none(b) && q.field === 'title' || both(b) || b.textContent === ADD_ANOTHER && all.some(opens);
  let others = 0;
  const answers = all.filter((b) => !inBox(b) && (q.field === 'collection' || !b.hasAttribute('data-value') || 'main' in b.dataset || ++others <= OTHERS));
  // What opens the box stays last.
  const opener = answers.findIndex((b) => opens(b) && !('main' in b.dataset));
  if (opener >= 0) answers.push(...answers.splice(opener, 1));
  for (const b of answers) if (step.was[q.field] !== undefined && (none(b) ? null : b.dataset.value) === was(step, q)) b.prepend(icon('check', 's'));
  return { answers, extras: all.filter((b) => inBox(b) || none(b)) };
}

const was = (step, q) => (step.was[q.field] === null ? null : String(step.was[q.field]));

const NOT_PRINTED = 'Not printed on the paper: worked out from the whole of it.';
const UNPLACED = 'Archive can’t show where it read this.';

// Said once under the answers, of those that no page can be shown for. Each says so itself to whoever can't see that.
function unshown(answers, q) {
  const all = answers.filter((b) => b.dataset.value !== undefined);
  const say = (is, alone, of) => {
    const some = all.filter((b) => is(q, b.dataset.value));
    if (!some.length || some.length === all.length) return some.length && alone;
    const names = some.map((b) => `“${b.querySelector('.t')?.textContent ?? b.textContent}”`);
    const last = names.pop();
    return of(names.length ? `${names.join(', ')} and ${last}` : last, names.length > 0);
  };
  return [
    say(notPrinted, NOT_PRINTED, (names, many) => `${names} ${many ? 'are' : 'is'} not printed on the paper: worked out from the whole of it.`),
    say(unplaced, UNPLACED, (names, many) => `${names}: Archive can’t show where it read ${many ? 'these' : 'this'}.`),
  ].filter(Boolean).join(' ');
}

let told = 0;

// An answer with where it was read: hovered or focused it shows that on the paper (pile.js), and says so to whoever
// can't see it. A finger, which answers with a tap, has a button of its own for that beside it. One that no page
// can be shown for says why.
function placed(b, data, q, on) {
  const value = b.dataset.value;
  if (value === undefined) return b;
  // The words of the answer, before anything is put beside them.
  const name = b.textContent;
  const place = placeOfValue(q, value);
  const { pages } = data.doc;
  const best = value === String(likeliest(data.doc, q));
  const id = `rv-t${told = (told + 1) % 1000}`;
  const words = [best && 'Archive’s suggestion.', place && (place.box ? `Read on page ${place.page}.` : `Read on page ${place.page}, the exact place isn’t known.`), !place && notPrinted(q, value) && NOT_PRINTED, unplaced(q, value) && UNPLACED].filter(Boolean).join(' ');
  if (words) b.setAttribute('aria-describedby', id);
  const note = words && h('span', { class: 'vh', id, 'aria-hidden': 'true' }, words);
  if (!place || !pages) return note ? h('span', { class: 'rv-ans' }, b, note) : b;
  if (pages > 1) b.append(h('span', { class: 'rv-p', 'aria-hidden': 'true' }, `p. ${place.page}`));
  return h('span', { class: 'rv-ans has-place' }, b, note,
    h('button', { type: 'button', class: 'rv-see', 'aria-pressed': 'false', 'data-see': value, 'aria-label': `Show ${name} on page ${place.page}`, onclick: () => on.see(value) }, pages > 1 ? `Page ${place.page}` : 'Show'));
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

function asked({ step, data, edit, on, me, lockedOthers }, q) {
  const { doc, review } = data;
  const { field } = q;
  // Doubted, with nothing kept about what: the question is only whether it is right.
  if (field === 'none' && review.cause === 'doubt' && step.accepts) {
    const look = looksRightButton(on.asIs, { small: false });
    look.dataset.main = 'true';
    return { ask: 'Does it look right?', answers: [look, button('Change something…', on.open)] };
  }
  if (field === 'none' && review.cause === 'locked') {
    return {
      ask: HEADLINE.locked,
      why: lockedWhy(step, lockedOthers),
      answers: [on.lock(), step.accepts && button('File it as it is', on.asIs), button('Open the document', on.open)],
    };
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
    const named = ['type', 'sender', 'person', 'tag'].includes(field) || ['one', 'several', 'id'].includes(kind);
    const date = field === 'date' || kind === 'date';
    const input = h('input', {
      class: 'field', id: 'rv-input', 'aria-label': labelFor(field),
      ...(date ? { type: 'date' } : { type: 'text', autocomplete: 'off', enterkeyhint: 'done', inputmode: kind === 'amount' && 'decimal' }),
      ...(kind === 'date' && { min: '1900-01-01', max: '2199-12-31' }),
      value: named ? '' : step.picks[field] ?? current(doc, field) ?? '',
      placeholder: named ? (field === 'type' ? 'A kind of paper' : kind === 'id' ? 'An ID' : step.how[field]?.adds ? 'Another name' : 'A name') : null,
      oninput: named ? on.suggest : null, 'data-named': named ? '' : null,
    });
    const kept = step.kept[field] !== undefined;
    const { extras } = parts(data, q, me, on, step);
    return {
      label, ask: askOf(field), field: input, now: kept && `Saved now: ${shown(field, current(doc, field))}`,
      chips: named && !kept ? others(q, on.pick) : [], extras: extras.filter((b) => b.textContent !== ADD_ANOTHER || !step.how[field]?.adds),
      acts: [primary(step.at < data.doubts.length - 1 ? 'Next' : 'File it', on.save), button('Cancel', on.cancel, 'ghost')],
    };
  }
  const { answers } = parts(data, q, me, on, step);
  for (const b of answers) if (b.matches('.chip')) b.className = 'btn';
  if (field !== 'collection') return { label, ask: askOf(field), now: unshown(answers, q), answers: answers.map((b) => placed(b, data, q, on)) };
  const [keep, folders] = [answers.filter((b) => 'main' in b.dataset), answers.filter((b) => !('main' in b.dataset))];
  const said = keep.map((b) => placed(b, data, q, on));
  // One that may read better a second time is not left with a folder as its only way on.
  if (review.can_retry) said.push(button('Try again', on.retry));
  return { label, ask: askOf(field), answers: said, shelf: shelfOf(folders, me.collections) };
}
