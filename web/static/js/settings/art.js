// The things Settings is drawn with. Each is a picture and hidden from a screen reader, so what can be pressed says
// its name itself. What is drawn with a `fly` name on a tile and in its panel travels between the two; pass
// fly: false where the same thing stands there twice.
//   colour(id)                              the class of a person's or a collection's colour, given by the id
//   face(person, size, { fly })             person: { id, name, initials, invited }; size: 's' 'm' 'l' 'xl'
//   others(n), inviteFace()                 "+13", and the plus of an invitation, as faces
//   folder(collection, size, { fly })       collection: { id, name, documents }; size: '' 'small' 'mid' 'big'
//   heap(n)                                 "+196" as a pile of folders
//   letter({ from, title, lines }), letterbox(letter or null)
//   note({ name, text }), blankNote(text), pile(note, how many there are)
//   claudeMark(), bubble(text, small, { last }), talk(...bubbles)
//   finger(), print(huge), devices(n), moon()
import { h, svg } from '../dom.js';
import { icon } from '../icons.js';

export const colour = (id) => (id > 0 ? `c${1 + ((id - 1) % 6)}` : '');

function initials(name) {
  const words = String(name || '?').trim().split(/\s+/);
  const letters = [words[0], ...(words.length > 1 ? [words[words.length - 1]] : [])].map((w) => Array.from(w)[0] || '');
  return letters.join('').toUpperCase();
}

export function face(p, size = 'm', { fly = true } = {}) {
  // Someone invited is no person yet, so nothing tells their colour.
  const tint = p.invited ? 'c4' : colour(p.id);
  return h('span', { class: ['sb-face', size, tint, p.invited && 'waiting'], 'aria-hidden': 'true', 'data-fly': fly && `face-${p.invited ? 'invited-' : ''}${p.id}` },
    p.initials || initials(p.name));
}
export const others = (n) => h('span', { class: 'sb-face l rest', 'aria-hidden': 'true' }, `+${n}`);
export const inviteFace = (size = 'l') => h('span', { class: ['sb-face', size, 'plus'], 'aria-hidden': 'true', 'data-fly': 'face-new' }, icon('plus'));

export function folder(f, size = '', { fly = true } = {}) {
  const n = f.documents || 0;
  const sheets = (n > 0) + (n > 15) + (n > 50);
  return h('span', { class: ['folder', size, colour(f.id)], 'aria-hidden': 'true', 'data-fly': fly && `folder-${f.id}` },
    h('span', { class: 'back' }),
    Array.from({ length: sheets }, (_, i) => h('span', { class: `sheet s${i + 1}` })),
    h('span', { class: 'front' }));
}
export const heap = (n) => h('span', { class: 'folder heap', 'aria-hidden': 'true' }, h('i'), h('i'), h('b', null, `+${n}`));

export const letter = (l) => h('div', { class: 'sb-letter', 'aria-hidden': 'true' },
  h('b', null, l.from), h('strong', null, l.title), (l.lines || []).map((t) => h('span', null, t)),
  h('i'), h('i'), h('i', { class: 'short' }));

// Its classes `taking`, `arriving` and `waiting` drop the letter, bring the next and have the slot pulse.
export const letterbox = (l) => h('div', { class: ['letterbox', !l && 'sb-empty'], 'data-fly': 'letterbox' },
  h('div', { class: 'mouth' }, l && letter(l)),
  h('div', { class: 'plate', 'aria-hidden': 'true' }, h('span', { class: 'sb-slot' }), h('span', { class: 'flap' }, 'Letters')));

export const note = (n) => h('div', { class: 'note', 'data-fly': 'note' }, n.name && h('b', null, n.name), h('p', null, n.text));
export const blankNote = (text) => h('div', { class: 'note blank-note' }, h('p', null, text));
export const pile = (top, n) => h('div', { class: 'sb-pile' },
  n > 2 && h('span', { class: 'under two', 'aria-hidden': 'true' }), n > 1 && h('span', { class: 'under one', 'aria-hidden': 'true' }), top);

export const claudeMark = () => h('span', { class: 'sb-face s claude', 'aria-hidden': 'true' }, icon('sparkle', 's'));
export const bubble = (text, small, { last = true } = {}) => h('div', { class: ['bubble', last && 'last'], 'data-fly': last && 'bubble' }, h('p', null, text), small && h('small', null, small));
export const talk = (...bubbles) => h('div', { class: 'talk' }, claudeMark(), h('div', { class: 'said' }, bubbles));

const RIDGES = ['M12 11.2v2.6c0 2.3-.6 4.4-1.8 6.2', 'M8.6 18.6c.7-1.4 1-3 1-4.8v-2.4a2.4 2.4 0 0 1 4.8 0v2.4c0 2.1-.4 4.2-1.2 6.1',
  'M6 17c.8-1.3 1.2-2.8 1.2-4.4v-1.2a4.8 4.8 0 0 1 9.6 0v2.2c0 1.8-.2 3.5-.7 5.1', 'M4.6 13.8c.1-.6.2-1.2.2-1.8v-.6a7.2 7.2 0 0 1 12.6-4.8',
  'M18.7 8.8c.3.8.5 1.7.5 2.6v2.2c0 1-.1 2-.2 3', 'M6.3 4.5A9.6 9.6 0 0 1 17.8 4.6'];
export const finger = () => svg('svg', { class: 'finger', viewBox: '3 1.5 18 20', 'aria-hidden': 'true' }, RIDGES.map((d) => svg('path', { d })));
export const print = (huge = false) => h('span', { class: ['print', huge && 'huge'], 'data-fly': 'print' }, finger());

export const devices = (n) => h('span', { class: 'devices', 'aria-hidden': 'true', 'data-fly': 'devices' }, h('span', { class: 'laptop' }, h('i')), n > 1 && h('span', { class: 'phone' }));

export const moon = () => svg('svg', { class: 'i', viewBox: '0 0 24 24', 'aria-hidden': 'true' }, svg('path', { d: 'M19 14.2A7.6 7.6 0 0 1 9.8 5a7.6 7.6 0 1 0 9.2 9.2z' }));
