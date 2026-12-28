// What can stand in the pile's place besides papers and envelopes, and the instruction's note that lies on the pile.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { openPicker } from '../upload.js';
import { keepClear } from './pile.js';
import { cup } from './things.js';
import { A, guarded, rulesOf } from './ui.js';

// A clash of two instructions, or an instruction or rule that can't work: what it is called and where it is put right.
const RULES = {
  filing: (r) => [r.numbers.length > 1 ? `Instructions ${r.numbers[0]} and ${r.numbers[1]} clash` : `Instruction ${r.numbers[0]} can’t work`, `#/settings/rules/${r.id}`],
  collection: (r) => [`Collection rule ${r.numbers[0]} can’t work`, `#/settings/collections/${r.numbers[0]}`],
  attribute: (r) => [`The rule for ${r.name} can’t work`, `#/settings/attributes/${r.id}`],
};

// What names the first of them, so that the next one is another note, even under the keyboard.
const keyOf = ([r]) => `rule ${r.list} ${r.id || r.numbers[0]}`;

// The first of them, and how many more wait behind it.
function noteOf(cls) {
  const [r, ...more] = rulesOf(A.st);
  const [title, page] = RULES[r.list](r);
  const clash = r.numbers.length > 1;
  const act = clash ? 'Settle' : 'Fix';
  // A press this soon after the note came was meant for what lay there before.
  const go = (e) => {
    if (e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    guarded(() => A.st.ctx.navigate(page))(e);
  };
  return h('article', { class: ['dk-note', 'rule-need', cls], 'data-key': keyOf([r]) },
    h('b', null, h('bdi', null, title)),
    h('p', null, h('bdi', null, r.reason)),
    clash && h('small', null, `For now, instruction ${r.numbers[0]} wins.`),
    h('a', { class: ['dk-nb', cls !== 'dk-clash' && 'strong'], href: page, 'data-f': 'rule', 'aria-label': `${act}: ${title}`, onclick: go }, act),
    more.length > 0 && h('small', { class: 'rv-rest' }, `and ${more.length} more`));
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
  if (what === 'rule') return h('section', { class: 'dk-alone', 'data-key': keyOf(rulesOf(A.st)) }, noteOf());
  return what === 'new' ? firstPaper() : nothing();
}

// The instruction's note, lying on the pile.
export function pinned() {
  // Where it lies is settled once it is on screen.
  requestAnimationFrame(keepClear);
  return noteOf('dk-clash');
}
