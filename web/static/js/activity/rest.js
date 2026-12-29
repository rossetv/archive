// What can stand in the pile's place besides papers and envelopes, and the instruction's note that lies on the pile.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { redraw } from '../activity.js';
import { openPicker } from '../upload.js';
import { keepClear } from './pile.js';
import { cup } from './things.js';
import { A, guarded, newlyThere, rulesOf } from './ui.js';

// A clash of two instructions, or an instruction or rule that can't work: what it is called and where it is put right.
const RULES = {
  filing: (r) => [r.numbers.length > 1 ? `Instructions ${r.numbers[0]} and ${r.numbers[1]} clash` : `Instruction ${r.numbers[0]} can’t work`, `#/settings/rules/${r.id}`],
  collection: (r) => [`Collection rule ${r.numbers[0]} can’t work`, `#/settings/collections/${r.numbers[0]}`],
  attribute: (r) => [`The rule for ${r.name} can’t work`, `#/settings/attributes/${r.id}`],
};

// What names one of them, so that the next one is another note, even under the keyboard.
const keyOf = (r) => `rule ${r.list} ${r.id || r.numbers[0]}`;

// The one on show: the one turned to while it still waits, else the first.
function shown() {
  const rules = rulesOf(A.st);
  const at = Math.max(0, rules.findIndex((r) => keyOf(r) === A.st.rule));
  A.st.rule = keyOf(rules[at]);
  return { rules, at, r: rules[at] };
}

// What a note was built from: it is drawn again when that changes, under the keyboard too.
const builtFrom = (look) => { const { rules, r } = shown(); return JSON.stringify([look, rules.length, r]); };

// Turns the note to the next one, round and round.
function turn() {
  const { rules, at } = shown();
  A.st.rule = keyOf(rules[(at + 1) % rules.length]);
  // What was meant for this note is not to land on the next.
  newlyThere();
  redraw();
  document.querySelector('.rule-need [data-f="more"]')?.focus({ preventScroll: true });
}

// One of them, and how many more wait behind it.
function noteOf(cls) {
  const { rules, r } = shown();
  const more = rules.length - 1;
  const [title, page] = RULES[r.list](r);
  const clash = r.numbers.length > 1;
  const act = clash ? 'Settle' : 'Fix';
  // A press this soon after the note came was meant for what lay there before.
  const go = (e) => {
    if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    guarded(() => A.st.ctx.navigate(page))(e);
  };
  return h('article', { class: ['dk-note', 'rule-need', cls], 'data-key': keyOf(r), 'data-as': builtFrom(cls) },
    h('b', null, h('bdi', null, title)),
    h('p', null, h('bdi', null, r.reason)),
    clash && h('small', null, `For now, instruction ${r.numbers[0]} wins.`),
    h('a', { class: ['dk-nb', cls !== 'dk-clash' && 'strong'], href: page, 'data-f': 'rule', 'aria-label': `${act}: ${title}`, onclick: go }, act),
    more > 0 && h('small', { class: 'rv-rest' }, h('button', { type: 'button', 'data-f': 'more', onclick: turn }, `and ${more} more`)));
}

const clear = (what, look, ...inside) => h('section', { class: ['dk-clear', look], 'data-key': what }, inside);

function nothing() {
  const n = A.st.settled;
  return clear('cup', 'dk-tea', cup(), h('h2', null, 'Nothing needs you'),
    h('p', null, n ? `${n} ${n === 1 ? 'thing' : 'things'} settled. New papers file themselves.` : 'New papers file themselves.'));
}

function firstPaper() {
  const may = A.st.ctx.can('upload');
  return clear('new', 'dk-first', h('div', { class: 'dk-space', 'aria-hidden': 'true' }, icon('upload')),
    h('h2', null, may ? 'Put your first paper here' : 'Nothing here yet'),
    may && h('p', null, 'Drop a file, or take a photo. It files itself.'),
    may && h('button', { type: 'button', class: 'btn primary', 'data-f': 'first', onclick: openPicker }, 'Upload'));
}

// what: 'rule', an instruction alone; 'new', an Archive nothing has come into; 'cup', nothing needs anybody.
export function rest(what) {
  if (what === 'rule') return h('section', { class: 'dk-alone', 'data-key': keyOf(shown().r), 'data-as': builtFrom('alone') }, noteOf());
  return what === 'new' ? firstPaper() : nothing();
}

// The instruction's note, lying on the pile.
export function pinned() {
  // Where it lies is settled once it is on screen.
  requestAnimationFrame(keepClear);
  return noteOf('dk-clash');
}
