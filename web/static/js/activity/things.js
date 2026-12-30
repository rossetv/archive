// What the desk is drawn with, and nothing that happens to it. Every name and word in here may come from a
// stranger or a document, so it is only ever set as text.
import { h, svg } from '../dom.js';
import { icon } from '../icons.js';
import { showFirstPage, WAITS } from '../common.js';
import { colour, face as drawnFace, folder as drawnFolder } from '../art.js';

export { colour };

// What the letterbox says at each step the server counts.
export const STEPS = ['Just arrived', 'Reading it', 'Working out what it is', 'Putting it away'];
const OUT = ['62%', '38%', '16%', '3%'];
// The words for a paper still on its way.
export const stepSays = (d) => (d.waits ? WAITS : d.queued ? 'Waiting its turn' : STEPS[d.step ?? 1]);

// A time of today, else the day: "Yesterday", a weekday, or the date.
export function shortWhen(iso, now = new Date()) {
  const at = new Date(iso);
  if (Number.isNaN(at.getTime())) return '';
  if (at.toDateString() === now.toDateString()) return at.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  const days = Math.round((new Date(now).setHours(0, 0, 0, 0) - new Date(at).setHours(0, 0, 0, 0)) / 86400000);
  if (days === 1) return 'Yesterday';
  if (days > 1 && days < 7) return at.toLocaleDateString('en-GB', { weekday: 'long' });
  return at.toLocaleDateString('en-GB', { day: 'numeric', month: 'long', year: at.getFullYear() === now.getFullYear() ? undefined : 'numeric' });
}

const FACES = { s: 'xxs', m: 'xs', l: 'sm' };
const FOLDERS = { small: 'xs', mid: 'sm', mark: 'mark' };

// size: 's' on a note, 'm' in a button, 'l' under "File as". A picture: what is pressed says the name itself.
export function face(person, size = 'm') {
  if (person.claude) return h('span', { class: ['art-face', `art-${FACES[size]}`, 'art-claude', 'dk-face'], 'aria-hidden': 'true' }, icon('sparkle', 's'));
  const el = drawnFace(person, FACES[size], { fly: false });
  el.classList.add('dk-face');
  return el;
}

// size: 'small' in a message, 'mid' to press in a question, 'mark' the flat one before a time. It shows no paper.
export function folder(collection, size = 'small') {
  const el = drawnFolder({ id: collection?.id }, FOLDERS[size], { fly: false });
  el.classList.add(size === 'mark' ? 'dk-tab' : 'dk-folder');
  return el;
}

const lock = () => svg('svg', { class: 'i l', viewBox: '0 0 24 24', 'aria-hidden': 'true' },
  svg('path', { d: 'M6.5 11h11a1.5 1.5 0 0 1 1.5 1.5v6a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 5 18.5v-6A1.5 1.5 0 0 1 6.5 11z' }),
  svg('path', { d: 'M8 11V8a4 4 0 0 1 8 0v3' }));

// The page's picture, or the blank paper while there is none: plain for one still being read, else with a lock or
// a page on it. width is how wide it is shown, in CSS pixels.
export function sheet(doc, { width = 240 } = {}) {
  if (doc.status === 'processing') return h('span', { class: 'dk-pg dk-reading', 'aria-hidden': 'true' });
  const el = h('span', { class: 'dk-pg', 'aria-hidden': 'true' }, doc.cause === 'locked' ? lock() : icon('document', 'l'));
  return showFirstPage(el, doc, width > 240 ? 480 : 240);
}

// A paper in a row. Pressing it calls press; without press it is only shown. A paper still being read says its
// step in place of a folder and a time.
export function card(doc, press, { when = shortWhen(doc.added_at) } = {}) {
  const coming = doc.status === 'processing';
  const attrs = { class: ['dk-doc', coming && 'coming'], 'data-k': `doc-${doc.id}`, 'data-f': `doc-${doc.id}` };
  const inside = [sheet(doc),
    h('span', { class: 'dk-cap' },
      h('b', null, h('bdi', null, (!coming && doc.title) || doc.file)),
      h('small', null, coming ? stepSays(doc) : [folder(doc.collection, 'mark'), when]))];
  return press ? h('button', { type: 'button', ...attrs, onclick: press }, inside) : h('div', attrs, inside);
}

// Moves the paper in the box on to a step, so that it slides there.
export function stepLetterbox(box, { text, step }) {
  const at = Math.min(Math.max(step, 0), STEPS.length - 1);
  box.querySelector('.dk-in').style.setProperty('--out', OUT[at]);
  box.querySelector('.dk-step').textContent = text ?? STEPS[at];
  box.querySelectorAll('.dk-steps i').forEach((i, n) => i.classList.toggle('on', n <= at));
  return box;
}

// With a paper on its way in (letter, a document) it comes out of the slot and `text` is what the box says of it.
// Without one the box lies still: `text` and `under` are its two lines, `bad` adds the warning sign. Buttons
// under it go in a `dk-boxacts` the caller appends.
export function letterbox(letter, { text, step = letter?.step ?? 1, under = '', bad = false } = {}) {
  const box = h('div', { class: ['dk-box', !letter && 'still', bad && 'bad'], 'data-k': 'box' },
    h('div', { class: 'dk-chute', 'aria-hidden': 'true' }, letter && h('div', { class: 'dk-in' }, sheet({ id: letter.id, status: 'processing' }))),
    h('div', { class: 'dk-letters' }, h('span', { 'aria-hidden': 'true' }, 'Letters'), bad && h('span', { class: 'dk-stop', 'aria-hidden': 'true' }, icon('warning', 's'))),
    h('div', { class: 'dk-cap' },
      h('b', null, h('bdi', null, letter ? letter.file : text)),
      h('small', { class: 'dk-step' }, letter ? null : under)),
    letter && h('div', { class: 'dk-steps', 'aria-hidden': 'true' }, STEPS.map(() => h('i'))));
  return letter ? stepLetterbox(box, { text, step }) : box;
}

// A handwritten note. by: { claude, id, name } where name is the words to show, such as "Claude, for Sam".
// tone, 'claude', 'instruction' or a colour(id), follows from by unless given. stop is a warning in the by-line,
// more a further remark in it. act is what stands at the foot: the buttons (button.dk-nb, .strong for the dark
// one) or a div.dk-gone.
export function note({ text, by, when, tone, stop, more, undone }, act) {
  const shade = tone || (by?.claude ? 'claude' : colour(by?.id) || 'instruction');
  return h('article', { class: ['dk-note', `dk-tone-${shade}`, undone && 'undone'] },
    h('p', { title: text }, h('bdi', null, text)),
    by && h('div', { class: 'dk-by' }, face(by, 's'),
      h('span', null, h('bdi', { class: 'dk-who', title: by.name }, by.name), h('br'), when, stop && [' ', h('em', null, stop)], more && ` · ${more}`)),
    act || (undone && h('div', { class: 'dk-gone' }, 'Undone')));
}

// A note with more of them under it, n in all.
export function stackOf(el, n) {
  if (n < 2) return el;
  const tone = [...el.classList].find((c) => c.startsWith('dk-tone-'));
  return h('div', { class: ['dk-pack', tone] }, el);
}

const STAMPS = ['#7e9fc4', '#cf8168', '#86ab8b'];

// mail: an item of held. A picture, as wide as its container; what is pressed says its sender and subject itself.
export function envelope(mail) {
  const kind = mail.id % 3;
  return h('span', { class: ['dk-env', `dk-kind-${kind}`], 'aria-hidden': 'true' },
    h('span', { class: 'fr' }, h('bdi', null, mail.from || 'Unknown sender')),
    h('span', { class: 'pm' }),
    h('span', { class: 'st' }, svg('svg', { viewBox: '0 0 24 30', preserveAspectRatio: 'none' },
      svg('path', { d: 'M0 0h24v30H0z', fill: STAMPS[kind] }),
      svg('circle', { cx: 12, cy: 12, r: 5, fill: '#f8f4ea', opacity: '.85' }),
      svg('path', { d: 'M0 24q12-9 24 0v6H0z', fill: '#f8f4ea', opacity: '.45' }))),
    mail.reason === 'auth' && h('span', { class: 'fg' }, 'May be forged'),
    h('span', { class: 'su' }, h('bdi', null, mail.subject || '(no subject)')));
}

// The cup of tea, seen from above.
export function cup() {
  const round = (r, fill, more = {}) => svg('circle', { cx: 150, cy: 150, r, fill, ...more });
  return svg('svg', { class: 'dk-cup', viewBox: '0 0 300 300', 'aria-hidden': 'true' },
    round(138, '#e9e2d2'),
    round(137, 'none', { stroke: '#fff', 'stroke-opacity': '.6', 'stroke-width': 2 }),
    round(104, '#ddd4c1'),
    round(100, '#e6decd'),
    svg('rect', { x: 214, y: 132, width: 62, height: 36, rx: 17, transform: 'rotate(-32 150 150)', fill: 'none', stroke: '#c98a2f', 'stroke-width': 13 }),
    svg('circle', { cx: 156, cy: 160, r: 86, fill: '#000', opacity: '.16' }),
    round(84, '#f0b04a'),
    round(75, '#c98a2f'),
    round(72, '#7d3f17'),
    round(64, '#93501f'),
    svg('path', { d: 'M104 128a52 52 0 0 1 44-32', fill: 'none', stroke: '#fff', 'stroke-opacity': '.34', 'stroke-width': 7, 'stroke-linecap': 'round' }));
}
