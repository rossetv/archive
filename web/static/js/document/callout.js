// The notice above the details: trashed, needs a look or still processing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { reasonText, sameName, stepLabel, steps } from '../common.js';
import { st, url, can, value, patch } from './state.js';
import { draw } from '../document.js';
import { takeDate, unsaved, keepPlace } from './side.js';
import { answer, chooseCollection, rerun, restore, deleteForever, noDate, looksRight } from './actions.js';
import { answerButtons, ASK } from '../review/answers.js';
import { needsKey, openReview } from '../review/pile.js';
import { changes, current, onScreen, read, shown } from '../review/step.js';
import { setQuestions } from './marks.js';
import { setMode } from './reader.js';
import { closeSheet } from '../sheet.js';

// The reason a document carries while its reading job waits to try the AI again.
const PROVIDER_DOWN = 'AI provider unavailable, will retry';

// Whether the server takes "Looks right" for a document that needs a look, and no other answer says the same.
export const settles = (d) => !d.waiting && d.reason !== PROVIDER_DOWN && !(d.fix === 'date' && !d.date);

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
const after = (act) => keepPlace(act, () => st.root.querySelector('.callout :is(input, .answers button, .c-actions button)'));

// One question at a time where there is room for no more.
const phone = () => matchMedia('(width < 700px)').matches;

function keyNotice(missing) {
  const what = missing ? 'No AI key is set yet.' : 'The AI key was refused.';
  if (!st.ctx.can('manage_settings')) return `${what} An admin needs to set it up. `;
  return [`${what} Set it up in `, h('a', { href: '#/settings/ai' }, 'Settings, AI providers'), '. '];
}

// What the review would ask about the document as it now is, read once; its data comes a moment later.
function asked(d) {
  const mine = st;
  const about = JSON.stringify([onScreen(d), d.reason, d.fix, d.waiting]);
  const old = mine.ask;
  // What was typed stays with its question; a save over a change made meanwhile is refused.
  if (old && (old.about === about || old.hand.size || typed(old))) return old;
  const ask = mine.ask = { about, at: old?.at ?? 0, picks: { ...old?.picks }, seen: { ...old?.seen }, hand: new Set(), open: new Set(), typed: {} };
  // Without it, the notice offers what it can by itself.
  read(d.id).catch(() => null).then((data) => {
    // A page nobody could read is no question about a field.
    ask.data = data && data.doubts.every((q) => ASK[q.field]) ? data : null;
    ask.since = performance.now();
    if (ask.data) carry(ask);
    else ask.picks = {};
    if (st === mine && mine.ask === ask) draw();
  });
  return ask;
}

// Whether an answer was picked to what the field still says.
const stands = (ask, doc, field) => (current(doc, field) ?? '') === ask.seen[field];

// What was answered before stands, where the field is still asked about and says what it did.
function carry(ask) {
  ask.at = Math.min(ask.at, ask.data.doubts.length - 1);
  for (const field of Object.keys(ask.picks)) {
    if (ask.data.doubts.some((q) => q.field === field) && stands(ask, ask.data.doc, field)) continue;
    delete ask.picks[field];
    delete ask.seen[field];
  }
}

// Whether the server files a document that needs a look for this value alone.
function files(d, key, typed) {
  if (d.status !== 'needs' || d.in_trash || !typed) return false;
  if (d.fix === key && ['date', 'sender', 'collection'].includes(key)) return true;
  if (d.cause !== 'doubt' || !['title', 'date', 'sender', 'type'].includes(key)) return false;
  // A title or date in other capitals is a change to the server; a sender or type is the same name.
  return key === 'title' || key === 'date' ? typed.trim() !== (d[key] || '') : !sameName(typed, d[key]?.name || '');
}

// A save in the details, with the answers picked and not yet sent where it files the document: there is no asking
// after that. What was set by hand wins over what was picked for the same field.
export function withPicks({ doc, ask }, body, key, typed) {
  if (!ask || !files(doc, key, typed)) return body;
  const fields = Object.keys(ask.picks).filter((field) => field !== key && stands(ask, doc, field));
  if (!fields.length) return body;
  const only = (from) => Object.fromEntries(fields.map((field) => [field, from[field]]));
  return { ...changes(doc, only(ask.picks)), ...body, seen: only(ask.seen) };
}

const typed = (ask) => [...ask.open].some((field) => ask.typed[field]);

// Whether something of the person's about this document is typed or picked and not sent.
export function halfAnswered() {
  const { ask, doc } = st;
  if (!ask || st.confirming || doc?.status !== 'needs' || doc.in_trash) return false;
  // A date half filled in has no value, only bad input.
  return !!(Object.keys(ask.picks).length || typed(ask) || (ask.open.size && [...st.root.querySelectorAll('.callout input')].some((el) => el.validity.badInput)));
}

// A press this soon after a question appears was meant for the one before it, as was the second of a double click.
function early(e) {
  if (!st.ask?.data) return true;
  const age = e.timeStamp - st.ask.since;
  return st.confirming || age < 350 || (e.detail > 1 && age < 1000);
}

// Takes one answer; once every question has one they are saved together. The buttons outlive a redraw, so what is
// asked is looked up when one is pressed.
function take(field, value, byHand) {
  const { ask } = st;
  const { doubts, doc } = ask.data;
  // Chosen alone it is only the collection that is answered: confirming would settle doubts never asked.
  if (field === 'collection' && doubts.length === 1) return chooseCollection(value);
  ask.hand[byHand ? 'add' : 'delete'](field);
  ask.picks[field] = value;
  ask.seen[field] = current(doc, field) ?? '';
  ask.failed = false;
  const left = doubts.filter((q) => !(q.field in ask.picks));
  // A box opened to correct an answer and not yet sent holds the others back.
  if (!left.length && ![...ask.open].some((other) => other !== field && ask.typed[other])) return send(ask);
  ask.open.delete(field);
  delete ask.typed[field];
  if (phone() && left.length) {
    const from = doubts.findIndex((q) => q.field === field);
    ask.at = doubts.indexOf(left.find((q) => doubts.indexOf(q) > from) ?? left[0]);
    ask.since = performance.now();
  }
  draw();
  return undefined;
}

async function send(ask, seen = ask.seen) {
  const mine = st;
  await answer(ask.picks, seen);
  // Still asked: it did not go through.
  if (st !== mine || mine.ask !== ask || mine.doc.status !== 'needs') return;
  ask.failed = true;
  draw();
}

function typedAnswer(field) {
  const mine = st;
  const { ask } = mine;
  const list = h('datalist', { id: `answers-${field}` });
  const input = h('input', { class: 'field compact auto', 'aria-label': ASK[field], 'data-field': `answer-${field}`, maxlength: '300', autocomplete: 'off',
    ...(field === 'date' ? { type: 'date' } : { type: 'text', list: list.id, placeholder: field === 'title' ? 'Title' : 'Name' }) });
  input.value = ask.typed[field] || '';
  // On its way: a redraw need not keep the box for the typing in it.
  if (mine.confirming) input.dataset.done = 'true';
  const suggest = () => {
    if (field === 'date' || field === 'title') return;
    mine.ctx.api.get(`/api/values/${field}?q=${encodeURIComponent(input.value.trim())}`)
      .then(({ values }) => document.getElementById(list.id)?.replaceChildren(...values.map((v) => h('option', { value: v.name }))), () => {});
  };
  const file = (e) => {
    if (early(e)) return;
    const box = e.target.closest('.answers').querySelector('input');
    const value = box.value.trim();
    if (!value || !box.validity.valid) { box.setAttribute('aria-invalid', 'true'); box.focus(); return; }
    box.dataset.done = 'true';
    after(() => take(field, value, true));
  };
  const cancel = () => after(() => {
    input.dataset.done = 'true';
    st.ask.open.delete(field);
    delete st.ask.typed[field];
    if (st.ask.hand.delete(field)) delete st.ask.picks[field];
    draw();
  });
  // Looked up anew: the box outlives a redraw.
  input.addEventListener('input', () => { st.ask.typed[field] = input.value; suggest(); });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); if (!e.repeat) file(e); }
    if (e.key === 'Escape') { e.preventDefault(); cancel(); }
  });
  suggest();
  return [input, list, h('button', { type: 'button', class: 'btn primary small', onclick: file }, 'File it'),
    h('button', { type: 'button', class: 'btn ghost small', onclick: cancel }, 'Cancel')];
}

// Where an answer is printed, as far as is known.
const printed = (q) => [q.guess, ...q.others ?? []].filter(Boolean);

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
  // The box may have been pressed in the close-up.
  closeSheet();
  if (phone() && st.ask.at !== i) {
    st.ask.at = i;
    draw();
  }
  const find = () => st.root.querySelector(`.callout [data-answer="${i}-${j}"] > button`)
    ?? st.root.querySelector(`.callout [data-q="${i}"] :is(input, button)`);
  const el = find();
  if (!el) return;
  const panel = el.closest('.doc-side');
  const r = el.getBoundingClientRect();
  if (panel && getComputedStyle(panel).overflowY === 'auto') {
    const p = panel.getBoundingClientRect();
    if (r.top < p.top || r.bottom > p.bottom - 40) panel.scrollTop += r.top - p.top - panel.clientHeight / 3;
  } else if (r.top < 80 || r.bottom > innerHeight - 100) st.scroll.pages.go(st.scroll.pages.now, { el: find, y: innerHeight * 0.35 });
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
  const type = (e) => {
    if (early(e)) return;
    st.ask.open.add(field);
    draw();
    st.root.querySelector(`.callout [data-q="${i}"] input`)?.focus();
  };
  const rows = () => {
    let chosen = false;
    const list = answerButtons(data, q, { collections: st.ctx.me()?.collections || [], small: true, other: type,
      pick: (value, e) => { if (!early(e)) after(() => take(field, value)); } }).filter(Boolean).map((button) => {
      // What the button answers: a collection to keep and "No …" carry no value of their own.
      let answers = button.dataset.value;
      if (answers === undefined && field === 'collection' && button.dataset.main) answers = current(data.doc, field);
      if (answers === undefined && button.textContent === `No ${field}`) answers = null;
      if (answers === undefined) return button;
      const on = picked && String(picks[field]) === String(answers);
      chosen ||= on;
      button.setAttribute('aria-pressed', String(on));
      if (on) button.prepend(icon('check', 's'));
      const j = places.findIndex((c) => answers !== null && sameName(String(c.value), String(answers)));
      const place = places[j];
      return h('div', { class: ['ask-c', on && 'on'], 'data-answer': j >= 0 && `${i}-${j}` }, button,
        place?.page > 0 && st.doc.pages > 0 && h('button', {
          type: 'button', class: 'ask-see', 'aria-label': `Show it on page ${place.page}`, title: 'Show it on the paper',
          onclick: () => goTo(place, `${i}-${j}`),
        }, `Page ${place.page}`));
    });
    // Typed by hand, and none of those offered.
    if (picked && !chosen) {
      list.unshift(h('div', { class: 'ask-c on' }, h('button', { type: 'button', class: 'chip small', 'aria-pressed': 'true', onclick: (e) => { if (!early(e)) after(() => take(field, st.ask.picks[field], true)); } },
        icon('check', 's'), h('span', { class: 't' }, shown(field, picks[field])))));
    }
    return list;
  };
  return h('div', { class: 'ask-q', role: 'group', 'aria-label': ASK[field], 'data-q': i, 'data-key': `q-${field}` },
    h('div', { class: 'ask-t' },
      h('p', { class: 'c-ask' }, number > 0 && h('span', { class: 'asked-n', 'aria-hidden': 'true' }, String(number)), ASK[field]),
      h('p', { class: 'ask-why' }, q.why.replace(/[.!?…]?$/, (end) => end || '.'))),
    h('div', { class: 'answers', 'data-key': `ask-${field}-${open}`, 'aria-busy': st.confirming && 'true',
      // A key held down would answer the next question too.
      onkeydown: (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); } }, open ? typedAnswer(field) : rows()));
}

// Turns to the question before or after the one shown.
function turn(by) {
  const { ask } = st;
  ask.at = (ask.at + by + ask.data.doubts.length) % ask.data.doubts.length;
  ask.since = performance.now();
  draw();
}

// Accepts what is on screen, and with it the answers already picked.
function keepIt() {
  const { ask, doc } = st;
  if (!Object.keys(ask.picks).length) looksRight();
  else after(() => send(ask, { ...onScreen(doc), ...ask.seen }));
}

// The questions the review asks, with the same answers.
function questions(d, marked) {
  const { ask } = st;
  const { doubts } = ask.data;
  const of = doubts.length;
  const one = phone() && of > 1;
  const at = Math.min(ask.at, of - 1);
  const left = doubts.filter((q) => !(q.field in ask.picks)).length;
  let heading = 'One question';
  if (of > 1) heading = `${of} questions`;
  if (left < of) heading = left ? `${left} left` : 'Not saved yet';
  if (one) heading = `Question ${at + 1} of ${of}`;
  doubts.forEach((q, i) => marked.push({
    at: i, number: of > 1 ? i + 1 : 0, ask: ASK[q.field],
    answers: printed(q).map((c, j) => ({ at: j, page: c.page, box: c.box, value: shown(q.field, c.value) })),
  }));
  // As the server takes "Looks right": a collection still to be chosen is not kept by saying so.
  const keep = can('edit') && settles(d) && d.fix !== 'collection';
  const arrow = (by, name, glyph) => h('button', { type: 'button', class: 'icon-btn', 'aria-label': name, onclick: () => turn(by) }, icon(glyph));
  return h('div', { class: 'callout questions', 'data-key': 'callout' }, h('div', { class: 'ask-in' },
    h('div', { class: 'ask-head' }, h('span', { class: 'dot warn' }),
      h('strong', { role: 'status' }, h('span', { class: 'vh' }, 'Needs a look. '), heading),
      one && h('span', { class: 'ask-turn' }, arrow(-1, 'Previous question', 'chevron-left'), arrow(1, 'Next question', 'chevron-right'))),
    doubts.map((q, i) => (!one || i === at) && question(q, i, of > 1 ? i + 1 : 0)),
    !left && !st.confirming && !typed(ask) && h('div', { class: 'ask-unsaved', 'data-key': 'unsaved' }, ask.failed && h('p', { role: 'alert' }, 'Not saved. Your answers are still here.'),
      h('button', { type: 'button', class: 'btn primary small', onclick: () => after(() => { st.ask.failed = false; return send(st.ask); }) }, 'Save answers')),
    h('div', { class: 'ask-foot c-actions', 'data-key': 'foot' },
      keep && h('button', { type: 'button', class: 'btn ghost small confirm', 'aria-disabled': st.confirming && 'true', onclick: (e) => { if (!early(e)) keepIt(); } }, 'Keep it as it is'),
      h('button', { type: 'button', class: 'btn ghost small', onclick: (e) => { if (!early(e)) openReview(st.ctx.navigate, st.doc.id); } }, 'Review'))));
}

export function callout() {
  const marked = [];
  const el = notice(marked);
  if (!marked.keep) setQuestions(marked);
  return el;
}

// marked is filled with the questions whose answers are to be framed on the paper.
function notice(marked) {
  const d = st.doc;
  if (d.in_trash) {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('trash'), h('div', null,
      h('strong', null, 'This document is in the Trash.'), can('restore') ? ' Restore it to edit it again.' : ' Someone allowed to restore can bring it back.',
      d.status === 'processing' && h('p', null, 'Filing paused while in the Trash.'),
      h('div', { class: 'c-actions' },
        can('restore') && h('button', { type: 'button', class: 'btn primary small', 'aria-busy': st.restoring && 'true', 'aria-disabled': st.restoring && 'true', onclick: () => after(restore) },
          st.restoring ? h('span', { class: 'spinner', 'aria-hidden': 'true' }) : icon('restore', 's'), 'Restore'),
        can('delete_forever') && h('button', { type: 'button', class: 'btn ghost small', onclick: deleteForever }, 'Delete for good…'))));
  }
  if (d.status !== 'needs') { delete st.textless; delete st.ask; }
  // One filed in doubt, or with pages left out, was read: it keeps "Looks right".
  else if (d.fix === 'retry' && d.cause !== 'doubt' && d.cause !== 'unread_pages' && can('rerun')) return unread(d);
  else {
    const ask = can('edit') && asked(d);
    if (ask && ask.data === undefined) {
      // Until it is read, what stood there stands, and nothing comes to grow a moment later.
      const was = st.root.querySelector('.callout:not(.neutral)');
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
      h('strong', null, stepLabel(d) + '.'), ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d.step))));
  }
  if (d.text_cut) {
    return h('div', { class: 'callout neutral', role: 'status', 'data-key': 'callout' }, icon('paragraph'), h('div', null,
      h('strong', null, 'This document has more text than Archive keeps.'), ' The rest is not searchable.'));
  }
  return null;
}
