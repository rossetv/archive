// Held mail on the desk, as envelopes: beside the pile, or in its place when no paper waits.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { when } from '../common.js';
import { ask, drop, forged, fullWhy, infected, shortWhy } from './held.js';
import { away } from './motion.js';
import { envelope } from './things.js';
import { A, guarded, lettersOf } from './ui.js';

// How each of the three on top lies: its angle, and how far up from the foot of the stack.
const SMALL = { turns: [-1, 3, -4], up: [0, 24, 40] };
const LARGE = { turns: [-1.2, 3.2, -4.5], up: [0, 46, 82] };

const open = (m) => A.st.ctx.navigate(`#/activity/${m.id}`);

const spoken = (m) => `Open “${m.subject || '(no subject)'}” from ${m.from || 'Unknown sender'}${forged(m) ? ', may be forged' : ''}${infected(m) ? ', holds a virus' : ''}`;

// The first is the top one, so that the keyboard reaches it first.
const stack = (letters, { turns, up }) => h('div', { class: 'dk-envs', 'data-box': '', 'data-key': 'envs' }, letters.slice(0, 3).map((m, i) => h('button', {
  type: 'button', 'data-k': `env-${m.id}`, 'data-f': `env-${m.id}`, 'data-key': `env-${m.id}`, 'data-r': String(turns[i]), 'data-as': JSON.stringify([m, i]),
  style: `bottom:${up[i]}px;z-index:${3 - i}`, 'aria-label': spoken(m), onclick: () => open(m),
}, h('span', { class: 'dk-turn', style: `rotate:${turns[i]}deg` }, envelope(m)))));

const discard = (m) => guarded((e) => {
  const button = e.currentTarget;
  const shown = button.closest('.dk-post, .dk-post-large')?.querySelector(`[data-k="env-${m.id}"] .dk-env`);
  return busy(button, async () => {
    try {
      await drop(m, () => away(shown));
    } catch (err) {
      A.st?.ctx.toast(err.message || 'Something went wrong', { kind: 'bad' });
    }
  });
});

// A held key would discard one letter after another.
const once = (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); };

const file = (m, kind, main) => h('button', { type: 'button', class: kind, 'data-f': 'mfile', 'data-main': main, onclick: guarded(() => open(m)) }, 'File…');
const dropIt = (m, kind, main) => h('button', { type: 'button', class: kind, 'data-f': 'mdrop', 'data-main': main, onclick: discard(m) }, 'Discard');

export function strangers() {
  const letters = lettersOf(A.st);
  const [m] = letters;
  const why = forged(m) ? 'The sender couldn’t be checked' : shortWhy(m);
  return h('section', { class: 'dk-post', 'data-box': '', 'data-key': 'post', onkeydown: once },
    h('div', { class: 'dk-line', 'data-key': 'line' }, h('h2', null, 'From strangers'), h('span', { class: 'dk-waiting-n' }, `${letters.length} waiting`)),
    stack(letters, SMALL),
    h('p', { class: ['dk-under', (forged(m) || infected(m)) && 'dk-bad'], 'data-key': 'why', title: shortWhy(m) }, why),
    h('div', { class: 'dk-pair', 'data-key': 'pair', 'data-as': JSON.stringify(m) }, infected(m) ? dropIt(m, 'btn small') : [file(m, 'btn small'), dropIt(m, 'btn small ghost')]));
}

// In the pile's place. What the envelope on top asks, as a card with its two answers.
export function strangersLarge() {
  const letters = lettersOf(A.st);
  const [m] = letters;
  const virus = infected(m);
  const bad = virus || forged(m) || m.reason === 'no_document';
  return h('section', { class: 'dk-post-large', 'data-box': '', 'data-key': 'letters', onkeydown: once },
    stack(letters, LARGE),
    h('section', { class: 'dk-ask', 'data-key': 'ask', 'data-as': JSON.stringify([m, letters.length]), 'aria-label': 'Needs you' },
      h('div', { class: 'dk-ask-top' }, h('span', null, `${when(m.received_at)} · ${m.files} ${m.files === 1 ? 'file' : 'files'}`),
        h('span', { class: 'dk-waiting-n' }, `${letters.length} left`)),
      h('h2', { class: 'dk-q' }, virus ? ask(m) : 'Do you want this one?'),
      h('p', { class: ['dk-why', (virus || forged(m)) && 'dk-bad'] }, virus ? fullWhy(m) : shortWhy(m)),
      h('div', { class: 'dk-acts' },
        !virus && file(m, bad ? 'btn' : 'btn primary', !bad),
        dropIt(m, bad ? 'btn primary' : 'btn', bad))));
}
