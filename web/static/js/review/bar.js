// What the bar at the foot says about the step on show, and the answers it offers.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { looksRightButton } from '../document/callout.js';
import { answerButtons, askOf, labelOf, valueOf } from './answers.js';
import { attributeOf, current, isAdded, labelFor, plural, shown } from './step.js';

// Why nothing could be asked about one field.
const HEADLINE = {
  no_text: 'No text could be read', locked: 'This file is locked', unreadable: 'This file can’t be read', too_large: 'Too large to read',
  ai_down: 'The AI didn’t answer', ai_refused: 'The AI wouldn’t read it', no_credit: 'The AI account has no credit', failed: 'Filing it failed',
};

const chip = (text, onclick, more) => h('button', { type: 'button', class: ['chip', more?.outline && 'outline', more?.now && 'on'], onclick, 'aria-current': more?.now && 'true', 'data-value': more?.value },
  h('span', { class: 't' }, text));
const button = (text, onclick, kind, more) => h('button', { type: 'button', class: ['btn', kind], onclick, ...more }, text);
const primary = (text, onclick) => button(text, onclick, 'primary', { 'data-main': true });
const why = (label, text) => [label && h('b', null, label + ' '), text];

// The end of the pile; rest is how many still wait.
export function endScreen({ rest, did, where, again, leave }) {
  return h('div', { class: 'rv-end' },
    !rest && h('div', { class: 'passkey-ring ok pop-in' }, icon('check', 'xl')),
    h('h2', { class: 'title-1', tabindex: '-1' }, rest ? 'That’s all for now' : 'Nothing needs a look'),
    h('p', { class: 't2' }, rest ? `${did ? did + '. ' : ''}${plural(rest, 'document')} still ${rest === 1 ? 'needs' : 'need'} a look.` : did || 'Everything has been filed.'),
    h('div', { class: 'actions' },
      rest > 0 && button('Look again', again, 'large'),
      button(`Back to ${where}`, leave, 'primary large')));
}

export const chips = (values, pick, now) => values.map((v) => chip(v, (e) => pick(v, e), { value: v, now: v === now }));

// The other values the document itself suggests for the field in doubt. Of IDs the likeliest is one of them: a paper
// prints it as much as the rest, and it is not yet the document's.
export const others = (q, pick) => [isAdded(q.field) && attributeOf(q.field).kind === 'id' && q.guess, ...q.others].filter(Boolean).map((c) => {
  // An account is written with its provider, and answered by its ID.
  const text = c.id ? c.value : shown(q.field, c.value);
  return chip(text, (e) => pick(valueOf(c), e), { value: valueOf(c) });
});

// Which document is being asked about, with what has been answered for it.
function nameLine({ step, data }) {
  if (step.key || !data) return null;
  const sender = data.doubts[step.at].field !== 'sender' || step.done ? step.picks.sender ?? data.doc.sender?.name : '';
  return h('p', { class: 'rv-name' }, h('span', null, step.picks.title || data.doc.title || data.doc.file), sender && ` · ${sender}`);
}

// The parts of the bar: name, why, value, chips, actions. on holds what each answer does.
export const barParts = (args) => ({ name: nameLine(args), ...answers(args) });

function answers({ step, data, edit, previous, on, me }) {
  const back = previous && h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Previous document', onclick: on.back }, icon('chevron-left'));
  const skip = button('Skip', on.skip, 'ghost rv-skip');
  if (step.done) {
    const again = step.done === 'again';
    const gone = step.done === 'gone';
    return {
      why: gone ? 'Sorted out' : again ? 'On its way' : 'Filed',
      value: gone ? 'Nothing left to settle' : again ? 'Being read again' : step.summary,
      chips: [],
      actions: [back, step.undo?.length > 0 && button('Undo', on.undo), primary('Next', on.skip)],
    };
  }
  if (step.key) {
    const n = step.docs.length;
    const refused = step.docs.every((d) => d.cause === 'key_refused');
    return {
      why: why('AI key', refused ? 'The provider refused the one saved' : 'There isn’t one, so nothing can read them'),
      value: `${plural(n, 'document')} ${n === 1 ? 'is' : 'are'} waiting`,
      chips: [primary(refused ? 'Replace the key' : 'Add the key', on.key)],
      actions: [back, skip],
    };
  }
  const { doc, review } = data;
  const q = data.doubts[step.at];
  const field = q.field;
  // Doubted, with nothing kept about what: the question is only whether it is right.
  if (field === 'none' && review.cause === 'doubt' && step.accepts) {
    const look = looksRightButton(on.asIs, { small: false });
    look.dataset.main = 'true';
    return { why: q.why, value: shown('title', doc.title), chips: [look, chip('Change something…', on.open, { outline: true })], actions: [back, skip] };
  }
  if (field === 'read' || field === 'none') {
    const accept = step.accepts;
    const retry = review.can_retry;
    return {
      why: q.why,
      value: field === 'read' ? `Page ${q.page} can’t be read` : HEADLINE[review.cause] || 'It needs a look',
      chips: [
        retry ? primary('Try again', on.retry) : accept ? primary('File it as it is', on.asIs) : primary('Open the document', on.open),
        retry && accept && chip('File it as it is', on.asIs)],
      actions: [back, skip],
    };
  }
  if (edit) {
    const kind = isAdded(field) ? attributeOf(field).kind : null;
    const named = ['sender', 'person', 'tag'].includes(field) || ['one', 'several', 'id'].includes(kind);
    const date = field === 'date' || kind === 'date';
    let value = '';
    if (field !== 'type') {
      value = h('input', {
        class: 'field', id: 'rv-input', 'aria-label': labelFor(field),
        ...(date ? { type: 'date' } : { type: 'text', autocomplete: 'off', enterkeyhint: 'done', inputmode: kind === 'amount' && 'decimal' }),
        ...(kind === 'date' && { min: '1900-01-01', max: '2199-12-31' }),
        value: named ? '' : step.picks[field] ?? current(doc, field) ?? '',
        placeholder: named ? (kind === 'id' ? 'Type an ID' : step.how[field]?.adds ? 'Add a name' : 'Type a name') : null,
        oninput: named ? on.suggest : null,
      });
    }
    return {
      why: why(labelFor(field), askOf(field)),
      value: step.kept[field] === undefined ? value : [value, h('div', { class: 'rv-why' }, `Saved now: ${shown(field, current(doc, field))}`)],
      chips: named && step.kept[field] === undefined ? others(q, on.pick) : [],
      actions: [button('Cancel', on.cancel, 'ghost'), field !== 'type' && primary('File it', on.save)],
    };
  }
  return {
    why: why(labelOf(q, step.at, data.doubts.length), q.why),
    value: askOf(field),
    chips: answerButtons(data, q, { collections: me.collections || [], pick: on.pick, other: on.edit }),
    actions: [back, skip],
  };
}
