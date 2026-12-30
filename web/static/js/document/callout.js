// The notice above the details: trashed, needs a look or still processing.
import { h, onceSeen } from '../dom.js';
import { icon } from '../icons.js';
import { firstSentence, pageSrc, pageWidth, reasonText, sameName, stepLabel, steps } from '../common.js';
import { reason } from '../review/pair.js';
import { attributes } from '../attributes.js';
import { st, url, can, value, patch, SET_KEY } from './state.js';
import { draw } from '../document.js';
import { takeDate, unsaved, keepPlace } from './side.js';
import { lookUp, offers } from './names.js';
import { answer, chooseCollection, rerun, restore, noDate, looksRight } from './actions.js';
import { answerButtons, askOf, composed, joinable, pressed, settles, valueOf } from '../review/answers.js';
import { needsKey, openReview } from '../review/pile.js';
import { alike, attributeOf, changes, current, isAdded, isMany, isOn, namesIn, onScreen, read, shown, wire } from '../review/step.js';
import { framesOf, setQuestions } from './marks.js';
import { openQuestion } from './head.js';
import { setMode } from './reader.js';
import { closeSheet } from '../sheet.js';
import * as words from '../trash/words.js';
import { question as claudeQuestion, goes } from '../trash/ask.js';
import { folderCard } from '../trash/folders.js';
import * as folderCounts from '../trash/filed.js';

export const looksRightButton = (onclick, { busy, small = true } = {}) => h('button', {
  type: 'button', class: ['btn primary confirm', small && 'small'], 'aria-busy': busy && 'true', 'aria-disabled': busy && 'true', onclick,
}, busy ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : small && icon('check', 's'), 'Looks right');

// Whether no text has been read from it; asked once, and drawn when the answer comes.
function textless() {
  const mine = st;
  if (mine.textless === undefined) {
    mine.textless = false;
    mine.ctx.api.get(url('/text?page=1')).then((t) => {
      mine.textless = !t.text.trim();
      if (st === mine && mine.textless) draw();
    }, () => {});
  }
  return mine.textless;
}

// A document the AI refused or could not read: it has no details to say "Looks right" about.
function unread(d) {
  const busy = st.confirming ? 'true' : null;
  const file = can('edit') && settles(d);
  const said = needsKey(d) ? keyNotice(d.cause === 'no_key') : reasonText(d.reason);
  return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
    h('strong', null, 'The AI couldn’t read this one.'),
    h('p', null, 'The file is safe. Try again, or add the details yourself.'),
    said && h('p', { class: 'said' }, said),
    h('div', { class: 'c-actions' },
      h('button', { type: 'button', class: 'btn primary small', onclick: () => after(() => rerun('retry', 'Trying again')) }, icon('refresh', 's'), 'Try again'),
      file && h('button', { type: 'button', class: 'btn ghost small confirm', 'aria-busy': busy, 'aria-disabled': busy, onclick: looksRight },
        busy && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'File as it is'))));
}

// Where the keyboard goes once a button here has done its work: to the next thing asked, else the page.
const after = (act) => keepPlace(act, () => find('.callout :is(input, .answers button, .c-actions button)'));

// One question at a time where there is room for no more.
const phone = () => matchMedia('(width < 700px)').matches;

function keyNotice(missing) {
  const what = missing ? 'No AI key is set yet.' : 'The AI key was refused.';
  if (!st.ctx.can('manage_settings')) return `${what} An admin needs to set it up. `;
  return [`${what} Set it up in `, h('a', { href: '#/settings/ai' }, 'Settings, AI'), '. '];
}

const CHANGED = 'Not saved: this document was changed meanwhile.';
const UNCHECKED = 'Not saved: the name couldn’t be looked up. Try again.';

// What the review would ask about the document as it now is; its data comes a moment later, and what was asked
// before stands until then. data.doc is the document as the person knows it: as it was read for the questions, and
// moved on by this page's own saves alone, so that a save checked against it is refused over a change of someone else's.
function asked(d) {
  const mine = st;
  const about = JSON.stringify([onScreen(d), d.reason, d.fix, d.waiting, d.tags, d.note, attributes(mine.ctx).map((a) => [a.key, a.name])]);
  const ask = mine.ask ??= { at: 0, picks: {}, hand: new Set(), how: {}, open: new Set(), typed: {} };
  ask.filed = false;
  // What was typed stays with its question; a save over a change made meanwhile is refused.
  if (ask.about === about || (ask.about && (ask.hand.size || typed(ask)))) return ask;
  ask.about = about;
  read(d.id, mine.ctx).catch(() => null).then((data) => {
    // Without an answer, what was asked before stands.
    if (mine.ask !== ask || ask.about !== about || (!data && ask.data)) return;
    // A page nobody could read is no question about a field; the notice then offers what it can by itself.
    const next = data && data.doubts.every((q) => q.field !== 'none' && q.field !== 'read') ? data : null;
    if (JSON.stringify(next?.doubts) !== JSON.stringify(ask.data?.doubts)) newlyAsked(ask);
    renew(mine, ask, next);
    if (st === mine) draw();
  });
  return ask;
}

// What is answered and not saved yet: what is typed in an open box goes before what was picked.
const typedIn = (ask) => Object.fromEntries([...ask.open].map((field) => [field, ask.typed[field]?.trim()]).filter(([, text]) => text)
  .map(([field, text]) => [field, withTyped(ask, field, text)]));
const questionOf = (ask, field) => ask.data.doubts.find((q) => q.field === field) ?? { field, others: [] };
const withTyped = (ask, field, text) => (ask.how[field] ? composed(ask.data.doc, questionOf(ask, field), ask.how[field], text) : text);
export const answers = (ask) => ({ ...ask.picks, ...typedIn(ask) });

// Whether the document says what was answered. A title in other capitals is another title.
const says = (doc, field, answer) => {
  if (isAdded(field) || field === 'tag') return alike(field, current(doc, field), answer);
  const [is, wanted] = [current(doc, field), answer].map((v) => String(v ?? ''));
  return field === 'title' ? is === wanted : sameName(is, wanted);
};

function drop(ask, field) {
  delete ask.picks[field];
  delete ask.typed[field];
  ask.open.delete(field);
  ask.hand.delete(field);
  delete ask.how[field];
}

// Whether this name was on the document and is no longer: renamed, merged, deleted or taken off, so that sending it
// could make it anew.
function gone(old, now, field, name) {
  const on = (doc) => {
    if (field === 'person') return doc.people;
    if (field === 'tag') return doc.tags;
    if (isAdded(field)) return doc.attributes?.find((v) => v.key === field)?.refs || [];
    return ['sender', 'type'].includes(field) && doc[field] ? [doc[field]] : [];
  };
  const was = on(old).find((ref) => sameName(ref.name, name));
  return !!was && !on(now).some((ref) => ref.id === was.id && sameName(ref.name, was.name));
}

// Asks anew. An answer to a value that someone else has changed goes back into its box, to be given again over what
// the document now says; one that no box can hold, such as several people's names, is told of.
function renew(mine, ask, data) {
  const lost = [];
  const left = [];
  let back;
  for (const [field, answer] of Object.entries(answers(ask))) {
    const still = data?.doubts.some((q) => q.field === field);
    if (still && current(ask.data.doc, field) === current(data.doc, field)) continue;
    // Of names typed to join others, only the typed one is the person's to give again.
    const own = isMany(field) && (ask.hand.has(field) || ask.open.has(field)) ? namesIn(answer).at(-1) ?? answer : answer;
    const how = ask.how[field];
    drop(ask, field);
    // Turned off or deleted since: the question is gone, and there is nothing to say of the answer.
    if (!isOn(field) || data && says(data.doc, field, answer)) continue;
    const again = still && own && field !== 'collection' && namesIn(own).length < 2;
    if (again && gone(ask.data.doc, data.doc, field, own)) left.push(`“${own}”`);
    else if (again) {
      ask.open.add(field);
      ask.typed[field] = own;
      // Given again, it still does what its button said, over what the document holds now.
      if (how) ask.how[field] = { ...how, base: undefined, pressed: false };
      back ??= field;
      ask.failed = CHANGED;
    } else lost.push(field === 'collection' ? 'the collection' : `“${shown(field, own)}”`);
  }
  for (const field of ask.open) if (!data?.doubts.some((q) => q.field === field)) drop(ask, field);
  // Nothing is left of which to say that it is still here.
  if (!Object.keys(answers(ask)).length) ask.failed = false;
  ask.data = data;
  if (data) ask.at = Math.min(ask.at, data.doubts.length - 1);
  // A phone shows one question: turned to the answer given back, unless a box is open on the one shown.
  if (back && !ask.open.has(data.doubts[ask.at].field)) ask.at = data.doubts.findIndex((q) => q.field === back);
  if (lost.length) mine.ctx.toast(`${CHANGED} Your answer was ${lost.join(', ')}.`, { kind: 'bad' });
  if (left.length) {
    const [are, answers] = left.length > 1 ? ['are', 'answers were'] : ['is', 'answer was'];
    mine.ctx.toast(`${left.join(' and ')} ${are} no longer on this document, so your ${answers} dropped.`, { kind: 'bad' });
  }
}

// A save of this page's own has brought doc. was holds, for each field it set, the answer held when it was sent:
// that one is done with, and one given since is still to be sent. open names the boxes open then: one opened since
// is waiting for its answer.
export function landed(ask, doc, was, open = ask.open) {
  // Read again, there may be nothing left to ask.
  if (!ask.data) return;
  for (const field of Object.keys(was)) {
    const since = ask.open.has(field) && !open.has(field);
    const how = ask.how[field];
    if (answers(ask)[field] === was[field]) {
      drop(ask, field);
      // The box still does what its button said, over what the save has brought.
      if (since && how) ask.how[field] = { ...how, base: undefined, under: undefined };
    }
    if (since) ask.open.add(field);
    const at = { person: 'people', tag: 'tags' }[field] || (isAdded(field) ? 'attributes' : field);
    // Of the added attributes only this one: a change to another, made elsewhere, has not been seen.
    const now = isAdded(field) ? [...(ask.data.doc.attributes || []).filter((v) => v.key !== field), ...(doc.attributes || []).filter((v) => v.key === field)] : doc[at];
    ask.data.doc = { ...ask.data.doc, [at]: now };
  }
  ask.filed = doc.status !== 'needs';
}

// Takes in the last save of the details, once it has ended.
export function land({ ask, doc, drafts, writes }) {
  if (!ask?.sent) return;
  const { key, after, was, open } = ask.sent;
  if (writes >= after) landed(ask, doc, was, open);
  else if (!drafts[key]?.failed) return;
  // What someone else changed may be why.
  else ask.about = null;
  ask.sent = null;
}

// Whether an answer is one of the names there are, which the box for it lists.
const isListed = (field) => ['sender', 'type', 'person', 'tag'].includes(field) || (isAdded(field) && !['date', 'text', 'amount'].includes(attributeOf(field)?.kind));
const look = (mine, field, typed) => lookUp(mine.ctx.api, field, typed, { ids: isAdded(field) && attributeOf(field)?.kind === 'id' });

// Looks up each name typed as an answer, before a save that takes the answers along: that of key in the details, or
// all kept as it is. ask.looked has what was found, with near where it is only part of a name; a look-up that fails
// is said.
export async function lookAnswers(mine, key, typed) {
  const { ask, doc } = mine;
  if (!ask?.data || (key && !files(doc, key, typed))) return;
  if (ask.failed === UNCHECKED) ask.failed = false;
  await Promise.all([...ask.open].filter(isListed).map(async (field) => {
    const text = ask.typed[field]?.trim();
    if (!text) return;
    const { found, sure } = await look(mine, field, text).catch(() => {
      ask.failed = UNCHECKED;
      return { found: [], sure: false };
    });
    (ask.looked ??= {})[field] = { text, sure, near: !sure && found[0] };
    // A phone shows one question: turned to the one that asks.
    if (!sure) ask.at = Math.max(0, ask.data.doubts.findIndex((q) => q.field === field));
  }));
}

// Whether the server files a document that needs a look for this value alone.
function files(d, key, typed) {
  if (d.status !== 'needs' || d.in_trash || !typed) return false;
  if (d.fix === key && ['date', 'sender', 'collection'].includes(key)) return true;
  if (d.cause !== 'doubt') return false;
  // Correcting any added attribute settles it too.
  if (isAdded(key) && !SET_KEY.test(key)) return !alike(key, current(d, key), typed);
  if (!['title', 'date', 'sender', 'type'].includes(key)) return false;
  // A title or date in other capitals is a change to the server; a sender or type is the same name.
  return key === 'title' || key === 'date' ? typed.trim() !== (d[key] || '') : !sameName(typed, d[key]?.name || '');
}

// The answers' box holding something that is no date yet, which has no value to send.
const half = (mine) => all(mine, '.callout .answers input').find((el) => el.validity.badInput);

// The card stands on the page, or in the sheet a phone's line opens, which is outside it.
const all = (mine, selector) => [mine.asking?.panel, mine.root].flatMap((el) => (el ? [...el.querySelectorAll(selector)] : []));
export const find = (selector) => all(st, selector)[0] ?? null;

// A save in the details, with the answers held where it files the document, all or none. What was set by hand wins
// over what was answered for the same field. unseen is given what the person knows the held tags and note to say,
// which the server does not compare.
export function withPicks(mine, body, key, typed, unseen) {
  const { ask, doc } = mine;
  if (!ask?.data) return body;
  // Someone added or removed there answers who it is about, or which tags or names it has.
  let set = SET_KEY.exec(key)?.[2] ?? key;
  if (body.add_people || body.remove_people) set = 'person';
  else if (body.add_tags || body.remove_tags) set = 'tag';
  const { [set]: own, ...rest } = answers(ask);
  // Still being typed: its box stays open for the rest of it.
  delete rest[all(mine, '.callout .answers input:focus')[0]?.dataset.field.replace('answer-', '')];
  // Nor does a name go that may be only part of one: its box asks which is meant.
  for (const field of [...ask.open].filter(isListed)) if (!ask.looked?.[field]?.sure || ask.looked[field].text !== ask.typed[field]?.trim()) delete rest[field];
  const fields = files(doc, key, typed) ? Object.keys(rest) : [];
  if (files(doc, key, typed) && half(mine)) throw new Error('The date typed as an answer is not a real date');
  ask.sent = { key, after: mine.writes + 1, was: { [set]: own, ...(fields.length && rest) }, open: new Set(ask.open) };
  if (!fields.length) return body;
  const theirs = changes(doc, rest);
  const knew = known(ask, fields);
  for (const field of ['tag', 'note']) if (field in knew) unseen[field] = knew[field];
  const seen = wire(knew);
  // Both may change an attribute, and both say what was seen of theirs.
  const attributeChanges = { ...theirs.attributes, ...body.attributes };
  const seenAttributes = { ...seen.attributes, ...body.seen?.attributes };
  return {
    ...theirs, ...body, ...(Object.keys(attributeChanges).length && { attributes: attributeChanges }),
    seen: { ...seen, ...(Object.keys(seenAttributes).length && { attributes: seenAttributes }) }, confirm: true,
  };
}

// What the person knows these fields to say.
export function known(ask, fields) {
  return Object.fromEntries(fields.map((field) => [field, current(ask.data.doc, field) ?? '']));
}

const typed = (ask) => [...ask.open].some((field) => ask.typed[field]);

// Whether something of the person's about this document is typed or picked and not sent.
export function halfAnswered() {
  const { ask, doc } = st;
  if (!ask || st.confirming || !doc || doc.in_trash) return false;
  return !!(Object.keys(answers(ask)).length || half(st));
}

// Whether the questions still stand on a document that is filed: as long as an answer to them is not saved, or a box
// is open for one.
function unfinished(d) {
  const mine = st;
  const { ask } = mine;
  if (!ask?.data) return false;
  if (mine.confirming) return true;
  Object.keys(answers(ask)).filter((field) => !isOn(field)).forEach((field) => drop(ask, field));
  ask.data = { ...ask.data, doubts: ask.data.doubts.filter((q) => isOn(q.field)) };
  if (!ask.data.doubts.length) return false;
  const waits = Object.entries(answers(ask)).some(([field, answer]) => !says(d, field, answer));
  if (!waits && !ask.open.size) return false;
  if (!ask.filed) {
    // Someone else's doing: nothing is written over it unless the person says so.
    ask.filed = true;
    renew(mine, ask, { ...ask.data, doc: d });
    if (Object.keys(answers(ask)).length) ask.failed = CHANGED;
    else if (!ask.open.size) return false;
  } else if (!ask.failed && !ask.open.size) {
    queueMicrotask(() => { if (st === mine && mine.ask === ask && !mine.confirming) send(ask); });
  }
  return true;
}

// What is pressed stays where it is until it is let go: leaving a box saves it, and that may end the question.
function press(e) {
  const mine = st;
  const { ask } = mine;
  if (e.button || !ask) return;
  ask.pressed = true;
  // The click comes after.
  addEventListener('mouseup', () => setTimeout(() => {
    ask.pressed = false;
    if (ask.behind && st === mine) draw();
    ask.behind = false;
  }), { once: true });
}

// A question counts from when it is seen: until then every press is meant for what stood there before.
export function newlyAsked(ask) {
  // Of two calls before a paint, only the later one says when.
  const call = ask.newly = {};
  ask.since = Infinity;
  onceSeen(() => { if (ask.newly === call) ask.since = performance.now(); });
}

// A press this soon after a question appears was meant for the one before it, as was the second of a double click.
function early(e) {
  if (!st.ask?.data) return true;
  const age = e.timeStamp - st.ask.since;
  return st.confirming || age < 350 || (e.detail > 1 && age < 1000);
}

// To where an answer is printed, from beside it or from the piece of the page.
const seeOnPage = (place, at, cls) => h('button', {
  type: 'button', class: cls, 'aria-label': `Show it on page ${place.page}`, title: 'Show it on the paper',
  onclick: () => {
    st.asking?.close();
    goTo(place, at);
  },
}, `Page ${place.page}`);

// Takes one answer; once every question has one they are saved together. The buttons outlive a redraw, so what is
// asked is looked up when one is pressed.
function take(field, value, byHand) {
  const { ask } = st;
  const { doubts } = ask.data;
  // Chosen alone it is only the collection that is answered: confirming would settle doubts never asked.
  if (field === 'collection' && doubts.length === 1) return chooseCollection(value);
  ask.hand[byHand ? 'add' : 'delete'](field);
  if (!byHand) delete ask.how[field];
  else if (ask.how[field]) ask.how[field].pressed = false;
  ask.picks[field] = value;
  ask.pointed = null;
  ask.failed = false;
  const left = doubts.filter((q) => !(q.field in ask.picks));
  // A box opened to correct an answer and not yet sent holds the others back.
  if ((ask.filed || !left.length) && ![...ask.open].some((other) => other !== field)) return send(ask);
  ask.open.delete(field);
  delete ask.typed[field];
  if (phone() && left.length) {
    const from = doubts.findIndex((q) => q.field === field);
    ask.at = doubts.indexOf(left.find((q) => doubts.indexOf(q) > from) ?? left[0]);
    newlyAsked(ask);
  }
  draw();
  return undefined;
}

// keep also accepts everything that was not asked or not answered.
async function send(ask, keep) {
  const mine = st;
  ask.failed = false;
  if (await answer(ask, keep) || st !== mine || mine.ask !== ask) return;
  ask.failed ||= 'Not saved.';
  draw();
  // Refused because what was asked about has been turned off or deleted: the question then goes.
  mine.ctx.refreshMe().then(() => { if (st === mine) draw(); });
}

// What is typed in an open box goes before what is picked, so the box's words become those given.
const giveName = (field, value) => after(() => {
  st.ask.typed[field] = value;
  return take(field, withTyped(st.ask, field, value), true);
});

// Once a box has been looked up and not filed. Says that its name was not saved because it could not be looked up, or
// takes that back.
function tellUnchecked(box) {
  // The box was filed, cancelled or left while its name was looked up.
  if (!box.isConnected || box.dataset.done) return;
  const { ask } = st;
  // Which name is meant is a new question, and its list moves what is on the card: the second press of a double one
  // was meant for neither.
  if (box.lit()) newlyAsked(ask);
  const said = box.unanswered() ? UNCHECKED : ask.failed === UNCHECKED ? false : ask.failed;
  if (said === ask.failed) return;
  ask.failed = said;
  draw();
}

function typedAnswer(field) {
  const mine = st;
  const { ask } = mine;
  const kind = isAdded(field) ? attributeOf(field).kind : null;
  const date = field === 'date' || kind === 'date';
  const placeholder = ({ title: 'Title', note: 'Note' }[field] ?? { id: 'ID', amount: 'Amount', text: '' }[kind]) ?? (ask.how[field]?.adds ? 'Add a name' : 'Name');
  // Two joined notes, given back into it, can be over the note's limit, where any maxlength cuts what is typed without
  // a word: the server refuses a longer one and says by how much.
  const maxlength = field !== 'note' ? '300' : (ask.typed.note?.length ?? 0) <= 2000 && '2000';
  const input = h('input', { class: 'field compact auto', 'aria-label': askOf(field), 'data-field': `answer-${field}`, maxlength, autocomplete: 'off',
    ...(date ? { type: 'date', ...(kind && { min: '1900-01-01', max: '2199-12-31' }) } : { type: 'text', placeholder, inputmode: kind === 'amount' && 'decimal' }) });
  if (ask.typed[field]) input.value = ask.typed[field];
  // On its way: a redraw need not keep the box for the typing in it.
  if (mine.confirming) input.dataset.done = 'true';
  const given = (value) => {
    input.dataset.done = 'true';
    giveName(field, value);
  };
  // An account is answered by one of its IDs, not by its name.
  const names = isListed(field) ? offers(input, `answers-${field}`, { look: (typed) => look(mine, field, typed), take: (value, ref, e) => { if (!e || !early(e)) given(value); }, retry: true }) : null;
  Object.assign(input, { enter: names?.enter, settle: names?.settle, lit: names?.lit, unanswered: names?.unanswered });
  const file = (e) => {
    if (early(e)) return;
    const box = e.target.closest('.answers').querySelector('input');
    const value = box.value.trim();
    if (!box.lit?.() && (!value || !box.validity.valid)) { box.setAttribute('aria-invalid', 'true'); box.focus(); return; }
    if (box.enter) box.enter().then(() => tellUnchecked(box));
    else given(value);
  };
  const cancel = () => after(() => {
    input.dataset.done = 'true';
    st.ask.open.delete(field);
    delete st.ask.typed[field];
    const how = st.ask.how[field];
    // Opened by a button and not filed: the answer under it stands, with what was asked for then.
    if (how?.pressed) st.ask.how[field] = how.under;
    else if (st.ask.hand.delete(field)) {
      delete st.ask.picks[field];
      delete st.ask.how[field];
    }
    if (st.ask.failed === UNCHECKED || !Object.keys(answers(st.ask)).length) st.ask.failed = false;
    draw();
  });
  // Looked up anew: the box outlives a redraw, and the button beside it may be of a later one.
  input.addEventListener('input', () => { st.ask.typed[field] = input.value; });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); if (!e.repeat) file(e); }
    if (e.key === 'Escape') { e.preventDefault(); cancel(); }
  });
  return [input, names && names.list, h('button', { type: 'button', class: 'btn primary small', onclick: file }, 'File it'),
    h('button', { type: 'button', class: 'btn ghost small', onclick: cancel }, 'Cancel')];
}

// What was typed is only part of a name: which is meant is asked under its box.
function whichIsIt(field) {
  const { text, near } = st.ask.looked?.[field] ?? {};
  if (!near || st.confirming || st.ask.typed[field]?.trim() !== text) return null;
  const choice = (name, label) => h('button', { type: 'button', class: 'btn ghost small', onmousedown: (e) => e.preventDefault(),
    onclick: (e) => { if (!early(e)) giveName(field, name); } }, label);
  return h('p', { class: 'unsaved', role: 'alert' }, h('span', null, `Not saved: “${text}” is part of “${near.name}”. Which is it?`),
    choice(near.name, near.name), choice(text, `Add “${text}”`));
}

// Where an answer is printed, as far as is known.
const printed = (q) => [q.guess, ...q.people ?? [], ...q.others ?? []].filter(Boolean);

// To the words an answer is printed in, from the text too.
function goTo({ page, box }, at) {
  if (st.mode === 'text') {
    setMode('page');
    draw();
  }
  const scroll = st.scroll.pages;
  const bars = parseFloat(getComputedStyle(st.root.querySelector('.reader')).scrollMarginTop) || 0;
  // With some paper above them.
  scroll.go(page, box ? { fy: box.y, y: bars + innerHeight * 0.15 } : {}).then((there) => {
    const el = there && scroll.el.querySelector(`.asked-box[data-at="${at}"]`);
    if (!el) return;
    el.classList.remove('look');
    // Or the animation does not start over.
    void el.offsetWidth;
    el.classList.add('look');
  });
}

// A box pressed on the paper: its answer is brought into view and given the keyboard.
export function showAnswer(i, j) {
  if (!st?.ask?.data) return;
  // A phone has the question in a sheet, and the page stays where it is.
  if (phone()) return openQuestion(i, j);
  // The box may have been pressed in the close-up.
  closeSheet();
  const answer = () => st.root.querySelector(`.callout [data-answer="${i}-${j}"] > button`)
    ?? st.root.querySelector(`.callout [data-q="${i}"] :is(input, button)`);
  const el = answer();
  if (!el) return;
  const panel = el.closest('.doc-side');
  const r = el.getBoundingClientRect();
  if (panel && getComputedStyle(panel).overflowY === 'auto') {
    const p = panel.getBoundingClientRect();
    if (r.top < p.top || r.bottom > p.bottom - 40) panel.scrollTop += r.top - p.top - panel.clientHeight / 3;
  } else if (r.top < 80 || r.bottom > innerHeight - 100) st.scroll.pages.go(st.scroll.pages.now, { el: answer, y: innerHeight * 0.35 });
  el.focus({ preventScroll: true });
}

// One question, why it is asked, and its answers.
function question(q, i, number) {
  const { ask } = st;
  const { data, picks } = ask;
  const { field } = q;
  const picked = field in picks;
  const open = ask.open.has(field);
  const places = printed(q);
  const piece = phone() && pieceOf(q);
  const type = (e, replace) => {
    if (early(e)) return;
    if (joinable(field)) {
      const under = st.ask.how[field];
      const typed = st.ask.hand.has(field) ? under : undefined;
      st.ask.how[field] = { ...pressed(data.doc, q, st.ask.picks[field], typed, replace), under, pressed: true };
    }
    st.ask.open.add(field);
    draw();
    find(`.callout [data-q="${i}"] input`)?.focus();
  };
  const rows = () => {
    let chosen = false;
    const list = answerButtons(data, q, { collections: st.ctx.me()?.collections || [], small: true, other: type,
      pick: (value, e) => { if (!early(e)) after(() => take(field, value)); } }).filter(Boolean).map((button) => {
      // What the button answers: a collection to keep and "No …" carry no value of their own.
      let answers = button.dataset.value;
      if (answers === undefined && field === 'collection' && button.dataset.main) answers = current(data.doc, field);
      if (answers === undefined && 'none' in button.dataset) answers = null;
      if (answers === undefined) return button;
      const on = picked && String(picks[field]) === String(answers);
      chosen ||= on;
      button.setAttribute('aria-pressed', String(on));
      if (on) button.prepend(icon('check', 's'));
      const j = places.findIndex((c) => answers !== null && sameName(String(valueOf(c)), String(answers)));
      const place = places[j];
      return h('div', { class: ['ask-c', on && 'on', ask.pointed === `${i}-${j}` && 'pointed'], 'data-answer': j >= 0 && `${i}-${j}` }, button,
        place?.page > 0 && st.doc.pages > 0 && !(piece && piece.shows(place)) && seeOnPage(place, `${i}-${j}`, 'ask-see'));
    });
    // Typed by hand, and none of those offered.
    if (picked && !chosen) {
      list.unshift(h('div', { class: 'ask-c on' }, h('button', { type: 'button', class: 'chip small', 'aria-pressed': 'true', onclick: (e) => { if (!early(e)) after(() => take(field, st.ask.picks[field], true)); } },
        icon('check', 's'), h('span', { class: 't' }, shown(field, picks[field])))));
    }
    return list;
  };
  const asks = askOf(field);
  return h('div', { class: 'ask-q', role: 'group', 'aria-label': asks, 'data-q': i, 'data-key': `q-${field}` },
    h('div', { class: 'ask-t' },
      h('p', { class: 'c-ask' }, number > 0 && h('span', { class: 'asked-n', 'aria-hidden': 'true' }, String(number)), asks),
      // The server leaves the reason out where it would tell of what this reader may not see.
      q.why && h('p', { class: 'ask-why' }, q.why.replace(/[.!?…]?$/, (end) => end || '.'))),
    h('div', { class: 'answers', 'data-key': `ask-${field}-${open}`, 'aria-busy': st.confirming && 'true',
      // A key held down would answer the next question too.
      onkeydown: (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); } }, open ? typedAnswer(field) : rows()),
    open && whichIsIt(field));
}

// Turns to the question before or after the one shown.
function turn(by) {
  const { ask } = st;
  ask.at = (ask.at + by + ask.data.doubts.length) % ask.data.doubts.length;
  ask.pointed = null;
  newlyAsked(ask);
  draw();
}

// Whether nothing typed is only half a date, which is pointed at.
function whole() {
  const box = half(st);
  box?.setAttribute('aria-invalid', 'true');
  box?.focus();
  return !box;
}

// Accepts what is on screen, and with it the answers given, those still in their boxes too.
async function keepIt() {
  const mine = st;
  const { ask } = mine;
  if (!whole()) return;
  // Part of a name there is waits to be told which is meant.
  for (const box of all(mine, '.callout .answers input')) {
    if (box.settle && box.value.trim() && !(await box.settle())) {
      if (st === mine && mine.ask === ask) tellUnchecked(box);
      return;
    }
    if (st !== mine || mine.ask !== ask || mine.confirming) return;
  }
  // So does that in a question a phone does not show.
  await lookAnswers(mine);
  if (st !== mine || mine.ask !== ask || mine.confirming) return;
  if ([...ask.open].some((field) => isListed(field) && ask.typed[field]?.trim() && !ask.looked?.[field]?.sure)) { draw(); return; }
  for (const [field, text] of Object.entries(typedIn(ask))) {
    ask.picks[field] = text;
    ask.hand.add(field);
  }
  if (Object.keys(ask.picks).length) after(() => send(ask, true));
  else if (st.doc.status === 'needs') looksRight();
}

function giveUp() {
  delete st.ask;
  draw();
}

// How many are asked, or left.
function counted(ask) {
  const of = ask.data.doubts.length;
  const left = ask.data.doubts.filter((q) => !(q.field in ask.picks)).length;
  if (ask.filed) return 'Not saved yet';
  if (left < of) return left ? `${left} left` : 'Not saved yet';
  return of > 1 ? `${of} questions` : 'One question';
}

const arrow = (by, name, glyph) => h('button', { type: 'button', class: 'icon-btn', 'aria-label': name, onclick: () => turn(by) }, icon(glyph));
const turns = () => h('span', { class: 'ask-turn' }, arrow(-1, 'Previous question', 'chevron-left'), arrow(1, 'Next question', 'chevron-right'));

// The questions the review asks, with the same answers.
function questions(d, marked) {
  const { ask } = st;
  const { doubts } = ask.data;
  const of = doubts.length;
  const one = phone() && of > 1;
  const at = Math.min(ask.at, of - 1);
  const left = doubts.filter((q) => !(q.field in ask.picks)).length;
  const heading = one ? `Question ${at + 1} of ${of}` : counted(ask);
  doubts.forEach((q, i) => marked.push({
    at: i, number: of > 1 ? i + 1 : 0, ask: askOf(q.field),
    answers: printed(q).map((c, j) => ({ at: j, page: c.page, box: c.box, value: shown(q.field, c.value) })),
  }));
  // As the server takes "Looks right": a collection still to be chosen is not kept by saying so.
  const keep = can('edit') && settles(d) && d.fix !== 'collection';
  const save = (ask.filed ? Object.keys(ask.picks).length > 0 : !left) && !typed(ask);
  return h('div', { class: 'callout questions', 'data-key': 'callout', onmousedown: press }, h('div', { class: 'ask-in' },
    h('div', { class: 'ask-head' }, h('span', { class: 'dot warn' }),
      h('strong', { role: 'status' }, h('span', { class: 'vh' }, 'Needs a look. '), heading),
      one && turns()),
    doubts.map((q, i) => (!one || i === at) && question(q, i, of > 1 ? i + 1 : 0)),
    (save || ask.failed) && !st.confirming && h('div', { class: 'ask-unsaved', 'data-key': 'unsaved' }, ask.failed && h('p', { role: 'alert' }, `${ask.failed} Your answers are still here.`),
      save && h('button', { type: 'button', class: 'btn primary small', onclick: () => { if (whole()) after(() => send(st.ask)); } }, 'Save answers')),
    h('div', { class: 'ask-foot c-actions', 'data-key': 'foot' },
      ask.filed ? h('button', { type: 'button', class: 'btn ghost small', onclick: () => after(giveUp) }, 'Discard')
        : keep && h('button', { type: 'button', class: 'btn ghost small confirm', 'aria-disabled': st.confirming && 'true', onclick: (e) => { if (!early(e)) keepIt(); } }, 'Keep it as it is'),
      h('button', { type: 'button', class: 'btn ghost small', onclick: (e) => { if (!early(e)) openReview(st.ctx.navigate, st.doc.id); } }, 'Review'))));
}

// The piece of a page that a phone's sheet shows: enlarged, round the value the document has or else the first
// answer with a place, at most as far as the answers around it go into it.
const PIECE = { high: 140, middle: 63, scale: 1.9, edge: 0.085, ring: 8, badge: 14, sides: 40, head: 14, fade: 44, blank: 28 };
function pieceOf(q) {
  const places = printed(q).filter((c) => c.box && c.page);
  const now = current(st.ask.data.doc, q.field);
  const first = places.find((c) => now != null && sameName(String(valueOf(c)), String(now))) ?? places[0];
  if (!first) return null;
  const leaf = st.root.querySelectorAll('.reader .leaf')[first.page - 1];
  const paper = leaf?.offsetWidth || st.root.querySelector('.reader').clientWidth;
  const ratio = leaf?.offsetWidth ? leaf.offsetHeight / leaf.offsetWidth : Math.SQRT2;
  const room = document.documentElement.clientWidth - PIECE.sides;
  // Where there are several questions a frame has its number at its left.
  const before = PIECE.ring + (st.ask.data.doubts.length > 1 ? PIECE.badge : 0);
  let width = paper * PIECE.scale;
  let [left, right, top, foot] = [first.box.x, first.box.x + first.box.w, first.box.y, first.box.y + first.box.h];
  const near = (c) => Math.abs(c.box.y - first.box.y);
  for (const { box, page } of [...places].sort((a, b) => near(a) - near(b))) {
    const [from, to] = [Math.min(top, box.y), Math.max(foot, box.y + box.h)];
    if (page !== first.page || (to - from) * width * ratio > PIECE.high - 3 * PIECE.ring) continue;
    [left, right, top, foot] = [Math.min(left, box.x), Math.max(right, box.x + box.w), from, to];
  }
  const space = room - before - PIECE.ring;
  if ((right - left) * width > space) width = Math.max(paper, space / (right - left));
  // The empty margin is cut off, unless a frame would run out at the other side.
  let x = Math.min(-PIECE.edge * width, room - PIECE.ring - right * width);
  x = Math.max(x, before - left * width);
  const middle = (top + foot) / 2;
  const down = (y) => PIECE.middle + (y - middle) * width * ratio;
  const visible = (box) => down(box.y) >= 0 && down(box.y + box.h) <= PIECE.high;
  const framed = places.filter((c) => c.page === first.page && visible(c.box)).map((c) => c.box);
  return {
    page: first.page, width, x: Math.min(0, Math.max(room - width, x)), middle, visible, first,
    // Where the highest of its frames starts and the lowest ends, from the piece's top, and whether the page
    // starts above that.
    high: Math.min(PIECE.high, ...framed.map((box) => down(box.y))),
    low: Math.max(0, ...framed.map((box) => down(box.y + box.h))),
    cut: down(0) < 0,
    shows: (c) => c.page === first.page && !!c.box && visible(c.box),
  };
}

function cutout(q, i) {
  const piece = st.scroll && pieceOf(q);
  if (!piece) return null;
  const { page, width, x, middle, first, high, low, cut } = piece;
  // The picture runs in below the piece's top and runs out above its foot, so that no line of it is cut through;
  // frames stay clear of both, and at the foot only what reaches the page link fades.
  const clear = cut ? Math.max(0, Math.min(PIECE.head, high - PIECE.ring / 2)) : 0;
  const from = Math.max(PIECE.high - PIECE.fade, low + PIECE.ring / 2);
  const to = Math.min(PIECE.high, Math.max(PIECE.high - PIECE.blank, from + PIECE.ring * 2));
  // The picture is moved by its own height, which the mask is told in the same terms.
  const inPicture = (y) => `calc(${middle * 100}% + ${y - PIECE.middle}px)`;
  const layer = h('div', { class: 'layer' });
  framesOf(page, layer, piece.visible);
  return h('div', { class: 'cutout', 'data-key': 'cutout' },
    h('div', { class: 'cut-page', style: { width: `${width}px`, left: `${x}px`, top: `${PIECE.middle}px`, translate: `0 ${-middle * 100}%`, '--fade-top': inPicture(0), '--fade-clear': inPicture(clear), '--fade-from': inPicture(from), '--fade-to': inPicture(to) } },
      h('img', { src: pageSrc(st.doc.id, page, pageWidth(width)), alt: `The part of page ${page} the question is about` }), layer),
    seeOnPage(first, `${i}-${printed(q).indexOf(first)}`, 'ask-see on-page'));
}

const IN_TRASH = 'This document is in the Trash.';
const claudeAsks = (d) => Boolean(d.trash?.by_claude && !d.trash.agreed_at);
export const inTrashWords = (d) => `In Trash, goes ${words.inDays(words.daysTo(d.trash.goes_at))}`;

const putItBack = (kind) => h('button', { type: 'button', class: kind, 'aria-busy': st.ringing && 'true', 'aria-disabled': st.restoring && 'true', onclick: () => after(restore) },
  st.ringing && h('span', { class: 'spinner', 'aria-hidden': 'true' }), 'Put it back');

// The paper as the Trash's own parts take it.
const row = (d) => ({ ...d.trash, id: d.id, title: d.title || d.file, collection: d.collection });

// Claude's question. Answering it from here is remembered, so that the keyboard goes on to what stands there next.
function claudeNote(d) {
  const paper = row(d);
  const el = claudeQuestion([paper], { size: 'page', by: true, from: { ctx: st.ctx, papers: [paper], putBack: restore } });
  return h('div', { class: 'td-say-note', 'data-key': 'note', onclick: (e) => { if (e.target.closest('button')) st.answered = 'asks'; } }, el);
}

function leafRow(d) {
  const when = goes(row(d), { size: 'large', from: { ctx: st.ctx, papers: [row(d)] } });
  // Can take the focus after a yes.
  when.tabIndex = -1;
  return h('div', { class: 'td-say-goes', 'data-key': 'goes', onclick: (e) => { if (e.target.closest('button')) st.answered = 'agreed'; } }, when);
}

// The folder it was filed in, a picture here and not a way to narrow anything.
function folderHome(d) {
  const mine = st;
  const c = d.collection;
  if (!mine.home || mine.home.of !== c.id) {
    mine.home = { of: c.id };
    const home = mine.home;
    const read = c.id == null ? folderCounts.folderOf(mine.ctx, c) : folderCounts.folders(mine.ctx, [c.id])
      .then((list) => list.find((f) => f.id === c.id) || { id: c.id, name: c.name, count: null, papers: [] });
    read.then((f) => {
      home.folder = f;
      if (st === mine && mine.home === home) draw();
    }, () => {});
  }
  const f = mine.home.folder;
  // Named by what it shows, so that a redraw with another count draws it anew.
  return f && h('div', { class: 'td-home-fold', 'data-key': `home-${f.id}-${f.count}-${f.papers.length}` }, folderCard(f, { size: 'small' }));
}

// On a scan dropped as the second of two. "Put it back" keeps both: the answer itself is undone on the kept scan's page.
export const otherKept = (d) => Boolean(d.kept) && h('p', { class: 'td-say', 'data-key': 'kept' }, 'The other scan was kept. ', h('a', { href: `#/doc/${d.kept}` }, 'Open the kept scan'));

// In the Trash: when it goes, or Claude's question, then its folder and the way back.
function keptHere(d) {
  const mine = st;
  const asks = claudeAsks(d);
  if (mine.answered && mine.answered !== (asks ? 'asks' : 'agreed')) {
    mine.answered = null;
    queueMicrotask(() => {
      const at = document.activeElement;
      // The redraw may have handed the keyboard to whatever stands where the answer was.
      if (st !== mine || !(at === document.body || at.id === 'page' || at.closest('.td-kept'))) return;
      // No button: a second Enter would take back what was just done.
      find(asks ? '.td-kept .td-note' : '.td-kept .td-goes')?.focus({ preventScroll: true });
    });
  }
  return h('div', { class: 'td-kept', role: 'status', 'data-key': 'callout' },
    h('span', { class: 'vh' }, IN_TRASH),
    asks ? claudeNote(d) : leafRow(d),
    d.status === 'processing' && h('p', { class: 'td-say' }, 'Filing paused while in the Trash.'),
    otherKept(d),
    h('div', { class: 'td-home' }, folderHome(d), !asks && (can('restore')
      ? putItBack('btn primary')
      : h('p', { class: 'td-say' }, 'Someone allowed to put papers back can bring it back.'))));
}

// A paper being read says that first, and the question after.
const asksWhichScan = (d) => Boolean(d.second_copy) && d.status !== 'processing';

// The question of which of two scans to keep is answered with both in sight, so the card only leads there.
function secondCopy(d) {
  const mine = st;
  const { asks, twice, judged } = d.second_copy;
  const key = JSON.stringify(d.second_copy);
  if (mine.twin?.key !== key) {
    const twin = mine.twin = { key, why: firstSentence(reason({ twice, look: { suggest: judged ? 'both' : '', new: {}, old: {} } })) };
    // Only the question itself says that a number differs.
    if (judged) {
      mine.ctx.api.get(`/api/documents/${asks}/review`).then(({ copy }) => {
        // The asking paper's first question may be about another scan than this one.
        if (!copy || ![copy.new.id, copy.old.id].includes(d.id)) return;
        twin.why = firstSentence(reason(copy));
        if (st === mine && mine.twin === twin) draw();
      }, () => {});
    }
  }
  return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
    h('strong', null, 'Second copy.'), ' ', mine.twin.why,
    h('div', { class: 'c-actions' }, h('button', { type: 'button', class: 'btn primary small', onclick: () => openReview(mine.ctx.navigate, asks) }, 'See both'))));
}

// What a phone's page asks, of what stands there: 'trash', 'questions', 'look', or null for a notice that asks nothing.
export function kindOf(card) {
  if (!card) return null;
  if (st.doc.in_trash) return claudeAsks(st.doc) ? 'claude' : 'trash';
  if (card.matches('.questions')) return 'questions';
  return st.doc.status === 'needs' || asksWhichScan(st.doc) ? 'look' : null;
}

const noticeTitle = (card) => card.querySelector('strong').textContent.replace(/\.$/, '');

const SHORT_DATE = 'Which date is it?';

// The line a phone has on its tabs for the card, and what a screen reader is told of it.
export function askLine(card) {
  const kind = kindOf(card);
  if (!kind) return null;
  const d = st.doc;
  if (kind === 'trash') {
    const left = words.daysTo(d.trash.goes_at);
    return [h('div', { class: 'ask-line', 'data-key': 'trash' }, icon('trash', 's'), h('span', { class: ['t in-trash', left <= 7 && 'td-soon'] }, inTrashWords(d)),
      can('restore') && putItBack('btn primary small')),
    h('span', { class: 'vh', role: 'status' }, IN_TRASH)];
  }
  if (kind === 'claude') {
    return [h('button', { type: 'button', class: 'ask-line', 'data-key': 'ask', 'aria-haspopup': 'dialog', onclick: () => openQuestion() },
      h('span', { class: 'dot warn', 'aria-hidden': 'true' }), h('span', { class: 't' }, 'Can this one go?'),
      (st.ctx.can('restore') || st.ctx.can('trash')) && [' ', h('span', { class: 'go-ask' }, 'Answer')]),
    h('span', { class: 'vh', role: 'status' }, IN_TRASH)];
  }
  let text;
  let word = 'Answer';
  let said = 'Needs a look.';
  if (kind === 'questions') {
    const { ask } = st;
    const { doubts } = ask.data;
    const heading = counted(ask);
    const { field } = doubts[Math.min(ask.at, doubts.length - 1)];
    // A phone's line has no room for the date's question in full.
    text = field === 'date' ? SHORT_DATE : askOf(field);
    // While it is being saved the line says what it said before.
    if (!st.confirming && (doubts.length > 1 || heading === 'Not saved yet')) text = heading;
    said = `Needs a look. ${heading}`;
  } else if (d.fix === 'date' && !d.date && can('edit') && !asksWhichScan(d)) {
    text = SHORT_DATE;
  } else {
    text = noticeTitle(card);
    word = 'Open';
  }
  return [h('button', { type: 'button', class: 'ask-line', 'data-key': 'ask', 'aria-haspopup': 'dialog', onclick: () => openQuestion() },
    h('span', { class: 'dot warn', 'aria-hidden': 'true' }), h('span', { class: 't' }, text), ' ', h('span', { class: 'go-ask' }, word)),
  h('span', { class: 'vh', role: 'status' }, said)];
}

// What the sheet behind the line holds, or null where nothing is asked.
export function askSheet(card) {
  const kind = kindOf(card);
  if (kind !== 'questions' && kind !== 'look' && kind !== 'claude') return null;
  const close = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => st.asking.close() }, icon('close'));
  if (kind === 'claude') {
    return h('div', { class: 'ask-sheet td-asks' }, h('div', { class: 'panel-head', 'data-key': 'head' }, h('h2', null, 'Claude asks'), close), claudeNote(st.doc));
  }
  if (kind === 'look') {
    return h('div', { class: 'ask-sheet' }, h('div', { class: 'panel-head', 'data-key': 'head' }, h('h2', null, noticeTitle(card)), close), card);
  }
  const { ask } = st;
  const { doubts } = ask.data;
  const of = doubts.length;
  const at = Math.min(ask.at, of - 1);
  const q = doubts[at];
  const title = h('h2', { 'data-key': 'title' }, of > 1 && h('span', { class: 'asked-n', 'aria-hidden': 'true' }, String(at + 1)), askOf(q.field));
  const head = of > 1
    ? [h('div', { class: 'panel-head ask-nav', 'data-key': 'nav' }, h('span', null, `Question ${at + 1} of ${of}`), turns(), close), title]
    : h('div', { class: 'panel-head', 'data-key': 'head' }, title, close);
  // Turning from question to question, the sheet keeps the height of the tallest so far, so the arrows stay put.
  const shown = of > 1 && st.asking?.panel.querySelector('.ask-sheet');
  return h('div', { class: 'ask-sheet', style: shown && { minHeight: `${shown.getBoundingClientRect().height}px` } }, head,
    q.why && h('p', { class: 'ask-why', 'data-key': 'why' }, q.why.replace(/[.!?…]?$/, (end) => end || '.')),
    cutout(q, at), card);
}

export function callout() {
  const marked = [];
  if (!st.ask?.pressed) land(st);
  const el = notice(marked);
  if (!marked.keep) setQuestions(marked);
  return el;
}

// marked is filled with the questions whose answers are to be framed on the paper.
function notice(marked) {
  const d = st.doc;
  if (d.in_trash) return keptHere(d);
  // It comes before the paper's other questions, which are asked of one that is kept.
  if (asksWhichScan(d)) {
    delete st.ask;
    return secondCopy(d);
  }
  if (st.ask?.pressed && st.ask.data) {
    st.ask.behind = true;
    return questions(d, marked);
  }
  if (d.status !== 'needs') {
    delete st.textless;
    // Read again, it may ask the same.
    if (d.status === 'processing') { if (st.ask) st.ask.about = null; }
    else if (unfinished(d)) return questions(d, marked);
    else delete st.ask;
  }
  // One filed in doubt, or with pages left out, was read: it keeps "Looks right".
  else if (d.fix === 'retry' && d.cause !== 'doubt' && d.cause !== 'unread_pages' && can('rerun')) return unread(d);
  else {
    const ask = can('edit') && asked(d);
    if (ask && ask.data === undefined) {
      // Until it is read, what stood there stands, and nothing comes to grow a moment later.
      const was = find('.callout:not(.neutral)');
      marked.keep = was?.matches('.questions');
      return was?.cloneNode(true) ?? null;
    }
    if (ask?.data && !(d.fix === 'date' && ask.data.doubts.length === 1 && !ask.data.doubts[0].others.length)) return questions(d, marked);
    // Reading a locked file again cannot open it.
    const retry = (kind) => can('rerun') && d.cause !== 'locked' && h('button', { type: 'button', class: ['btn', kind, 'small'], onclick: () => after(() => rerun('retry', 'Trying again')) }, icon('refresh', 's'), 'Retry now');
    // The collection picker cannot confirm the one already chosen, and is not offered to someone with only one.
    const keep = d.fix === 'collection' && can('edit') && ((st.ctx.me() || {}).collections || []).find((c) => c.id === d.collection.id);
    const accept = can('edit') && !keep && settles(d) && looksRightButton(looksRight, { busy: st.confirming });
    let fix;
    if (d.fix === 'date' && can('edit')) {
      const input = h('input', { class: 'field compact auto', type: 'date', 'data-field': 'date', 'aria-label': 'Date of the document' });
      // Kept in st, so that a redraw does not empty the field; set as the value, not the default, so that
      // it counts as typed until it is saved.
      input.value = value('date', st.needsDate || '');
      // The date already saved is nothing waiting to be sent.
      if (input.value === d.date) input.defaultValue = input.value;
      const take = (box) => {
        const mine = st;
        const saved = takeDate(box).then((ok) => ok && mine.ctx.refreshMe());
        draw();
        return saved;
      };
      // Also asked on leaving the page, where the button has not been pressed.
      input.commit = () => { if (input.value || input.validity.badInput) take(input); };
      // Looked up by where the event came from: a redraw may swap the field and keep the button beside it.
      const set = (e) => {
        const box = e.target.closest('.c-actions').querySelector('input');
        if (!box.value && !box.validity.badInput) { box.setAttribute('aria-invalid', 'true'); box.focus(); return; }
        after(() => take(box));
      };
      input.addEventListener('input', () => { st.needsDate = input.value; delete input.dataset.done; delete input.dataset.held; });
      input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); set(e); } });
      fix = [accept, input, h('button', { type: 'button', class: ['btn', !accept && 'primary', 'small'], onclick: set }, 'Set date'),
        !d.date && h('button', { type: 'button', class: 'btn small', onclick: () => after(noDate) }, 'It has no date')];
    } else fix = [accept, retry(!accept && 'primary')];
    if (keep) {
      const file = () => { const mine = st; return patch({ collection: keep.id }, 'collection', String(keep.id)).then((ok) => ok && mine.ctx.refreshMe()); };
      fix = [h('button', { type: 'button', class: 'btn primary small keep', onclick: () => after(file) }, icon('check', 's'), h('span', null, `Keep in ${keep.name}`)),
        retry()];
    }
    // For a missing or refused key, what the reader can do about it stands in place of the server's sentence.
    const key = needsKey(d) && keyNotice(d.cause === 'no_key');
    let why = key ? '' : reasonText(d.reason);
    if (accept) {
      if (why) why = why.replace(/[.!?…]?$/, (end) => end || '.') + ' ';
      why += '“Looks right” keeps it as it is.';
      if (d.fix === 'retry' && textless()) why += ' It has no text yet: if the AI stopped it, it is still read once the AI works again.';
    }
    if (can('edit') && (st.ctx.can('manage_settings') || !needsKey(d))) {
      fix = [fix, h('button', { type: 'button', class: 'btn ghost small', onclick: () => openReview(st.ctx.navigate, d.id) }, 'Review')];
    }
    const any = [fix].flat().some(Boolean);
    return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
      h('strong', null, 'Needs a look.'), ' ', key, why, any && h('div', { class: 'c-actions' }, fix),
      d.fix === 'date' && can('edit') && unsaved('date')));
  }
  if (d.status === 'processing') {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('clock'), h('div', null,
      h('strong', null, stepLabel(d) + '.'), d.queued ? ' You can leave this page.' : ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d))));
  }
  if (d.text_cut) {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('paragraph'), h('div', null,
      h('strong', null, 'This document has more text than Archive keeps.'), ' The rest is not searchable.'));
  }
  return null;
}
