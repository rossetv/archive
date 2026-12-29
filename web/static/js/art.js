// The things Archive is drawn with, on any screen that loads css/art.css. Each is a picture and hidden from a screen
// reader, so what can be pressed says its name itself. Every class here starts with art-; where a thing stands, and what
// it does under a pointer, is the screen's own. What has a `data-fly` name travels between a tile of Settings and its
// panel; pass fly: false where the same thing stands on a screen twice.
//   colour(id)                              the class of a person's or a collection's colour, worked out from the id
//   face(person, size, { fly, removed })    person: { id, name, initials, invited }; size: 's' 'm' 'l' 'xl', or 'xxs' 'xs' 'sm' (22, 24, 32px); removed: plain grey
//   others(n), inviteFace(size)             "+13", and the plus of an invitation, as faces
//   folder(collection, size, { fly })       collection: { id, name, documents }; size: '' 'small' 'mid' 'big', or 'xs' 'sm' (34 by 25, 44 by 32) and the flat 'mark'
//   heap(n)                                 "+196" as a pile of folders
//   letter({ from, title, lines })          a letter on paper
//   letterbox(letter or null, { size })     380 by 246, or 184 by 172 when 'small'; empty without a letter
//   note({ name, text }, { size })          a note by hand, filling what it stands in; size: '' 'small'
//   blankNote(text)
//   pile(note, how many there are)          the note with others under it; its place gives it a height
//   claudeMark(), bubble(text, small, { last }), talk(...bubbles)
//   finger(), print(huge), devices(n), moon()
//   tray(papers, { size, behind, front, say })
//   leaf(date, { tone, size, turn })
//   bigFolder(f, { label, count, pages, size, grey, stacked })
import { h, svg } from './dom.js';
import { icon } from './icons.js';

export const colour = (id) => (id > 0 ? `art-c${1 + ((id - 1) % 6)}` : '');

function initials(name) {
  // The first two words, as the server does for the faces it names itself.
  const words = String(name || '?').trim().split(/\s+/).slice(0, 2);
  return words.map((w) => Array.from(w)[0] || '').join('').toUpperCase();
}

export function face(p, size = 'm', { fly = true, removed = false } = {}) {
  // Someone invited is no person yet, so nothing tells their colour.
  const tint = removed ? 'art-removed' : p.invited ? 'art-c4' : colour(p.id);
  return h('span', { class: ['art-face', `art-${size}`, tint, p.invited && 'art-waiting'], 'aria-hidden': 'true', 'data-fly': fly && !removed && `face-${p.invited ? 'invited-' : ''}${p.id}` },
    removed ? null : p.initials || initials(p.name));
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
export const letterbox = (l, { size } = {}) => h('div', { class: ['art-letterbox', size && `art-${size}`], 'data-fly': 'letterbox' },
  h('div', { class: 'art-mouth' }, l && letter(l)),
  h('div', { class: 'art-plate', 'aria-hidden': 'true' }, h('span', { class: 'art-slot' }), h('span', { class: 'art-flap' }, 'Letters')));

export const note = (n, { size } = {}) => h('div', { class: ['art-note', size && `art-${size}`], 'data-fly': 'note' }, n.name && h('b', null, n.name), h('p', null, n.text));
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

// A dark box with a front that carries the titles. In this order: `behind`, the papers and `front`, all placed by the
// caller from the tray's own corner; what comes as `front` lies over the board. Only the box and the board are hidden
// from a screen reader. size: '' 'long' 'low'. say: { title, text, button } stands in the middle of the front.
export function tray(papers, { size = '', behind, front, say } = {}) {
  return h('div', { class: ['art-tray', ...size.split(' ').map((s) => s && `art-${s}`)] },
    h('span', { class: 'art-well', 'aria-hidden': 'true' }), behind, papers, h('span', { class: 'art-lip', 'aria-hidden': 'true' }), front,
    say && h('div', { class: ['art-say', !say.title && 'art-line'] }, say.title && h('h2', null, say.title), say.text && h('p', null, say.text), say.button));
}

const MONTH = new Intl.DateTimeFormat('en-GB', { month: 'long', timeZone: 'UTC' });
const WEEKDAY = new Intl.DateTimeFormat('en-GB', { weekday: 'long', timeZone: 'UTC' });

// A leaf off a calendar for a day written YYYY-MM-DD; the caller says the date in words beside it, or in its button's
// name. tone: 'soon' 'quiet'; size: '' 'small'; turn: degrees.
export function leaf(date, { tone = 'soon', size = '', turn = 0 } = {}) {
  const day = new Date(date);
  const month = MONTH.format(day);
  return h('span', { class: ['art-leaf', `art-${tone}`, size && `art-${size}`], 'aria-hidden': 'true', style: turn ? { '--art-turn': `${turn}deg` } : null },
    h('em', null, size === 'small' ? month.slice(0, 3) : month), h('strong', null, day.getUTCDate()),
    size !== 'small' && h('small', null, WEEKDAY.format(day)));
}

// A folder with its name and count on the front and up to three pages standing in it, `pages[0]` in front; each is an
// element of the caller's, such as an img. The caller puts it alone in its button or link and names that ("Car, 17
// papers"), which gets it the pointed, pressed, focused and chosen (aria-pressed, aria-current) looks; the class
// art-open leans it to take a paper. size: '' 'main' 'spread'. stacked: more folders behind a grey one.
export function bigFolder(f, { label = f.name, count = '', pages = [], size = '', grey = false, stacked = false } = {}) {
  return h('span', { class: ['art-bigfold', size && `art-${size}`, colour(f.id), grey && 'art-grey', stacked && 'art-stacked'], 'aria-hidden': 'true' },
    h('span', { class: 'art-rear' }),
    h('span', { class: 'art-held' }, pages.slice(0, 3).map((page, i) => h('span', { class: `art-page art-page-${i + 1}` }, page)).reverse()),
    h('span', { class: 'art-cover' }, h('b', null, label), count && h('small', null, count)));
}
