// The notice above the details: trashed, needs a look or still processing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { reasonText, stepLabel, steps } from '../common.js';
import { st, url, can, value, patch } from './state.js';
import { draw } from '../document.js';
import { takeDate, unsaved, keepPlace } from './side.js';
import { answer, rerun, restore, deleteForever, noDate, looksRight } from './actions.js';
import { answerButtons, ASK } from '../review/answers.js';
import { needsKey, openReview } from '../review/pile.js';
import { current, onScreen, read } from '../review/step.js';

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
const after = (act) => keepPlace(act, () => st.root.querySelector('.callout :is(input, .c-actions button)'));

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
  if (old && (old.about === about || old.hand.size || (old.typing && old.typed))) return old;
  const ask = mine.ask = { about, at: 0, picks: {}, seen: {}, hand: new Set() };
  // Without it, the notice offers what it can by itself.
  read(d.id).catch(() => null).then((data) => {
    // A page nobody could read is no question about a field.
    ask.data = data && data.doubts.every((q) => ASK[q.field]) ? data : null;
    ask.since = performance.now();
    if (st === mine && mine.ask === ask) draw();
  });
  return ask;
}

// Whether something of the person's about this document is typed and not sent.
export function halfAnswered() {
  const { ask, doc } = st;
  if (!ask || st.confirming || doc?.status !== 'needs' || doc.in_trash) return false;
  // A date half filled in has no value, only bad input.
  return !!(ask.hand.size || (ask.typing && (ask.typed || st.root.querySelector('.callout input')?.validity.badInput)));
}

// A press this soon after a question appears was meant for the one before it, as was the second of a double click.
function early(e) {
  const age = e.timeStamp - st.ask.since;
  return st.confirming || age < 350 || (e.detail > 1 && age < 1000);
}

// Takes one answer; the last one files the document with them all. The buttons outlive a redraw, so what is asked
// is looked up when one is pressed.
function take(value, byHand) {
  const { ask } = st;
  const { field } = ask.data.doubts[ask.at];
  // Chosen alone it is only the collection that is answered: confirming would settle doubts never asked.
  if (field === 'collection' && ask.data.doubts.length === 1) {
    const mine = st;
    return patch({ collection: value }, 'collection', String(value)).then((ok) => ok && mine.ctx.refreshMe());
  }
  ask.hand[byHand ? 'add' : 'delete'](field);
  ask.picks[field] = value;
  ask.seen[field] = current(ask.data.doc, field) ?? '';
  if (ask.at === ask.data.doubts.length - 1) return answer(ask.picks, ask.seen);
  Object.assign(ask, { at: ask.at + 1, since: performance.now(), typing: false, typed: '' });
  draw();
  return undefined;
}

function typedAnswer(field) {
  const mine = st;
  const { ask } = mine;
  const list = h('datalist', { id: 'answers-known' });
  const input = h('input', { class: 'field compact auto', 'aria-label': ASK[field], 'data-field': 'answer', maxlength: '300', autocomplete: 'off',
    ...(field === 'date' ? { type: 'date' } : { type: 'text', list: list.id, placeholder: field === 'title' ? 'Title' : 'Name' }) });
  input.value = ask.typed || '';
  // On its way: a redraw need not keep the box for the typing in it.
  if (mine.confirming) input.dataset.done = 'true';
  const suggest = () => {
    if (field === 'date' || field === 'title') return;
    mine.ctx.api.get(`/api/values/${field}?q=${encodeURIComponent(input.value.trim())}`)
      .then(({ values }) => document.getElementById(list.id)?.replaceChildren(...values.map((v) => h('option', { value: v.name }))), () => {});
  };
  const send = (e) => {
    if (early(e)) return;
    const box = e.target.closest('.c-actions').querySelector('input');
    const value = box.value.trim();
    if (!value || !box.validity.valid) { box.setAttribute('aria-invalid', 'true'); box.focus(); return; }
    box.dataset.done = 'true';
    after(() => take(value, true));
  };
  const cancel = () => after(() => {
    input.dataset.done = 'true';
    st.ask.hand.delete(field);
    Object.assign(st.ask, { typing: false, typed: '' });
    draw();
  });
  // Looked up anew: the box outlives a redraw.
  input.addEventListener('input', () => { st.ask.typed = input.value; suggest(); });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); if (!e.repeat) send(e); }
    if (e.key === 'Escape') { e.preventDefault(); cancel(); }
  });
  suggest();
  return [input, list, h('button', { type: 'button', class: 'btn primary small', onclick: send }, 'File it'),
    h('button', { type: 'button', class: 'btn ghost small', onclick: cancel }, 'Cancel')];
}

// The question the review asks, with the same answers.
function question({ data, at, typing }) {
  const q = data.doubts[at];
  const type = (e) => {
    if (early(e)) return;
    st.ask.typing = true;
    draw();
    st.root.querySelector('.callout input')?.focus();
  };
  return h('div', { class: 'callout', role: 'status', 'data-key': 'callout' }, icon('warning'), h('div', null,
    h('strong', null, `Needs a look${data.doubts.length > 1 ? `, ${at + 1} of ${data.doubts.length}` : ''}.`), ' ', q.why.replace(/[.!?]?$/, (end) => end || '.'),
    h('p', { class: 'c-ask' }, ASK[q.field]),
    h('div', { class: 'c-actions answers', 'data-key': `ask-${at}-${!!typing}`, 'aria-busy': st.confirming && 'true',
      // A key held down would answer the next question too.
      onkeydown: (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); } }, typing ? typedAnswer(q.field)
      : [answerButtons(data, q, { collections: st.ctx.me()?.collections || [], pick: (value, e) => { if (!early(e)) after(() => take(value)); }, other: type, small: true }),
        h('button', { type: 'button', class: 'btn ghost small', onclick: (e) => { if (!early(e)) openReview(st.ctx.navigate, st.doc.id); } }, 'Review')])));
}

export function callout() {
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
    if (ask?.data && !(d.fix === 'date' && ask.data.doubts.length === 1 && !ask.data.doubts[0].others.length)) return question(ask);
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
      if (why) why = why.replace(/[.!?]?$/, (end) => end || '.') + ' ';
      why += '“Looks right” keeps it as it is.';
      if (d.fix === 'retry' && textless()) why += ' It has no text yet: if the AI stopped it, it is still read once the AI works again.';
    }
    if (can('edit') && (st.ctx.can('manage_settings') || !needsKey(d))) {
      fix = [fix, h('button', { type: 'button', class: 'btn ghost small', onclick: () => openReview(st.ctx.navigate, d.id) }, 'Review')];
    }
    // What there is to press waits for the question, which may take its place.
    const any = !(ask && ask.data === undefined) && [fix].flat().some(Boolean);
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
