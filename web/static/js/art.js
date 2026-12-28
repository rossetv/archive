// The things Archive is drawn with, on any screen that loads css/art.css. Each is a picture and hidden from a screen
// reader, so what can be pressed says its name itself. Every class here starts with art-; where a thing stands, and what
// it does under a pointer, is the screen's own. What has a `data-fly` name travels between a tile of Settings and its
// panel; pass fly: false where the same thing stands on a screen twice.
//   colour(id)                              the class of a person's or a collection's colour, worked out from the id
//   face(person, size, { fly })             person: { id, name, initials, invited }; size: 's' 'm' 'l' 'xl'
//   others(n), inviteFace(size)             "+13", and the plus of an invitation, as faces
//   folder(collection, size, { fly })       collection: { id, name, documents }; size: '' 'small' 'mid' 'big'
//   heap(n)                                 "+196" as a pile of folders
//   letter({ from, title, lines })          a letter on paper
//   letterbox(letter or null)               380 by 246; empty without a letter
//   note({ name, text }), blankNote(text)   a note by hand, filling what it stands in
//   pile(note, how many there are)          the note with others under it; its place gives it a height
//   claudeMark(), bubble(text, small, { last }), talk(...bubbles)
//   finger(), print(huge), devices(n), moon()
import { h, svg } from './dom.js';
import { icon } from './icons.js';

export const colour = (id) => (id > 0 ? `art-c${1 + ((id - 1) % 6)}` : '');

function initials(name) {
  const words = String(name || '?').trim().split(/\s+/);
  const letters = [words[0], ...(words.length > 1 ? [words[words.length - 1]] : [])].map((w) => Array.from(w)[0] || '');
  return letters.join('').toUpperCase();
}

export function face(p, size = 'm', { fly = true } = {}) {
  // Someone invited is no person yet, so nothing tells their colour.
  const tint = p.invited ? 'art-c4' : colour(p.id);
  return h('span', { class: ['art-face', `art-${size}`, tint, p.invited && 'art-waiting'], 'aria-hidden': 'true', 'data-fly': fly && `face-${p.invited ? 'invited-' : ''}${p.id}` },
    p.initials || initials(p.name));
}
export const others = (n) => h('span', { class: 'art-face art-l art-rest', 'aria-hidden': 'true' }, `+${n}`);
export const inviteFace = (size = 'l') => h('span', { class: ['art-face', `art-${size}`, 'art-plus'], 'aria-hidden': 'true', 'data-fly': 'face-new' }, icon('plus'));

export function folder(f, size = '', { fly = true } = {}) {
  const n = f.documents || 0;
  const sheets = (n > 0) + (n > 15) + (n > 50);
  return h('span', { class: ['art-folder', size && `art-${size}`, colour(f.id)], 'aria-hidden': 'true', 'data-fly': fly && `folder-${f.id}` },
    h('span', { class: 'art-back' }),
    Array.from({ length: sheets }, (_, i) => h('span', { class: `art-sheet art-sheet-${i + 1}` })),
    h('span', { class: 'art-front' }));
}
export const heap = (n) => h('span', { class: 'art-folder art-heap', 'aria-hidden': 'true' }, h('i'), h('i'), h('b', null, `+${n}`));

export const letter = (l) => h('div', { class: 'art-letter', 'aria-hidden': 'true' },
  h('b', null, l.from), h('strong', null, l.title), (l.lines || []).map((t) => h('span', null, t)),
  h('i'), h('i'), h('i', { class: 'art-short' }));

// Its classes `art-taking`, `art-arriving` and `art-waiting` drop the letter, bring the next and have the slot pulse.
export const letterbox = (l) => h('div', { class: 'art-letterbox', 'data-fly': 'letterbox' },
  h('div', { class: 'art-mouth' }, l && letter(l)),
  h('div', { class: 'art-plate', 'aria-hidden': 'true' }, h('span', { class: 'art-slot' }), h('span', { class: 'art-flap' }, 'Letters')));

export const note = (n) => h('div', { class: 'art-note', 'data-fly': 'note' }, n.name && h('b', null, n.name), h('p', null, n.text));
export const blankNote = (text) => h('div', { class: 'art-note' }, h('p', null, text));
export const pile = (top, n) => h('div', { class: 'art-pile' },
  n > 2 && h('span', { class: 'art-under art-under-2', 'aria-hidden': 'true' }), n > 1 && h('span', { class: 'art-under art-under-1', 'aria-hidden': 'true' }), top);

export const claudeMark = () => h('span', { class: 'art-face art-s art-claude', 'aria-hidden': 'true' }, icon('sparkle', 's'));
export const bubble = (text, small, { last = true } = {}) => h('div', { class: ['art-bubble', last && 'art-last'], 'data-fly': last && 'bubble' }, h('p', null, text), small && h('small', null, small));
export const talk = (...bubbles) => h('div', { class: 'art-talk' }, claudeMark(), h('div', { class: 'art-said' }, bubbles));

const RIDGES = ['M12 11.2v2.6c0 2.3-.6 4.4-1.8 6.2', 'M8.6 18.6c.7-1.4 1-3 1-4.8v-2.4a2.4 2.4 0 0 1 4.8 0v2.4c0 2.1-.4 4.2-1.2 6.1',
  'M6 17c.8-1.3 1.2-2.8 1.2-4.4v-1.2a4.8 4.8 0 0 1 9.6 0v2.2c0 1.8-.2 3.5-.7 5.1', 'M4.6 13.8c.1-.6.2-1.2.2-1.8v-.6a7.2 7.2 0 0 1 12.6-4.8',
  'M18.7 8.8c.3.8.5 1.7.5 2.6v2.2c0 1-.1 2-.2 3', 'M6.3 4.5A9.6 9.6 0 0 1 17.8 4.6'];
export const finger = () => svg('svg', { class: 'art-finger', viewBox: '3 1.5 18 20', 'aria-hidden': 'true' }, RIDGES.map((d) => svg('path', { d })));
export const print = (huge = false) => h('span', { class: ['art-print', huge && 'art-huge'], 'data-fly': 'print' }, finger());

export const devices = (n) => h('span', { class: 'art-devices', 'aria-hidden': 'true', 'data-fly': 'devices' }, h('span', { class: 'art-laptop' }, h('i')), n > 1 && h('span', { class: 'art-phone' }));

export const moon = () => svg('svg', { class: 'i', viewBox: '0 0 24 24', 'aria-hidden': 'true' }, svg('path', { d: 'M19 14.2A7.6 7.6 0 0 1 9.8 5a7.6 7.6 0 1 0 9.2 9.2z' }));
