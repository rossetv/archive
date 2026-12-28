// What every panel and tile of Settings is put together from. All return an element, unless they say otherwise.
//   tileHead(name, aside)                       the head of a tile; aside(tone, ...text): what stands at its right
//   quiet(...text), dot(tone)                   a small grey line; a dot: 'ok' 'warn' 'bad' 'busy'
//   part(cls, draw)                             an element with .draw(): drawn again, it keeps the keyboard's place, by name, and the caret
//   button(label, press, kind, glyph), iconButton(label, glyph, press, cls), textButton(label, press, cls)
//   toggle(label, on, change, { form })         the switch; .set(on) puts it back without calling change
//   choice(label, [[value, text]], now, change, { form })   some words side by side; .set(value)
//   menu(label, [[value, text]], now, change, cls, { form })   a select; .set(value)
//     These three save as they are pressed, so the frame does not count them as unsaved. Pass form: true where a
//     button saves them.
//   labelled(text, control, hint)               a field under its name
//   nameField(label, value, attrs)              a name that looks like a heading, for p.words()
//   switchRow(title, hint, control)             a question with its switch at the right
//   standing(glyph, text, hint, act)            a sentence with its button
//   item(front, title, hint, ...acts)           a row: a glyph's name, a face or nothing, then a name over a grey line
//   offer(title, text, ...acts), trouble(title, text, act, tone)   what Archive suggests; what is wrong, 'bad' or 'warn'
//   fold(summary, ...inside)                    a part that folds out
//   copyButton(ctx, text, label)                copies text, and says so
//   sure(p, label, { title, desc, yes, keep, kind }, act)   a button that turns into its question, and does act on a yes
//   pickFolder(collection, on, press)           a folder to press
//   folderPicker(collections, isOn, flip, { disabled })   folders to choose from: isOn(id), flip(id). Over twelve, only
//                                               the chosen ones stand there, with a search. .draw() draws it again
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { confirmDialog, say } from './ui.js';
import { folder } from '../art.js';

export const dot = (tone) => h('span', { class: ['dot', tone] });
export const tileHead = (name, ...aside) => h('header', null, h('h2', null, name), aside);
export const aside = (tone, ...text) => h('span', { class: ['aside', tone === 'bad' && 'bad'] }, tone && dot(tone), text);
export const quiet = (...text) => h('p', { class: 'sb-quiet' }, text);

const named = (el) => el?.getAttribute('aria-label') || el?.textContent;

export function part(cls, draw) {
  const el = h('div', { class: cls });
  el.draw = () => {
    const was = document.activeElement;
    const held = el.contains(was) && named(was);
    // Null for what has no caret, such as a number or an email address.
    const { selectionStart: from, selectionEnd: to, selectionDirection: way } = was || {};
    el.replaceChildren(h('div', null, draw()));
    el.replaceChildren(...el.firstChild.childNodes);
    const now = held && [...el.querySelectorAll('button, input, select, textarea, a[href], summary')].find((x) => named(x) === held);
    if (!now) return;
    now.focus({ preventScroll: true });
    if (typeof from === 'number' && typeof now.selectionStart === 'number') now.setSelectionRange(from, to, way);
  };
  el.draw();
  return el;
}

export const button = (label, press, kind = '', glyph) => h('button', { type: 'button', class: ['btn', kind], onclick: press }, glyph && icon(glyph, 's'), label);
export const iconButton = (label, glyph, press, cls = '') => h('button', { type: 'button', class: ['round', cls], 'aria-label': label, title: label, onclick: press }, icon(glyph, 's'));
export const textButton = (label, press, cls = '') => h('button', { type: 'button', class: ['sb-words', cls], onclick: press }, label);

export function toggle(label, on, change, { form = false } = {}) {
  const el = h('button', { type: 'button', class: 'toggle', role: 'switch', 'aria-label': label, 'data-now': !form });
  el.set = (now) => el.setAttribute('aria-checked', String(Boolean(now)));
  el.set(on);
  el.addEventListener('click', () => {
    const now = el.getAttribute('aria-checked') !== 'true';
    el.set(now);
    change(now);
  });
  return el;
}

export function choice(label, options, now, change, { form = false } = {}) {
  const el = h('div', { class: 'seg', role: 'group', 'aria-label': label, 'data-now': !form });
  el.set = (value) => { [...el.children].forEach((b, i) => b.setAttribute('aria-pressed', String(options[i][0] === value))); };
  el.append(...options.map(([value, text]) => h('button', {
    type: 'button',
    // Pressed again it changes nothing, and must not save as if it had.
    onclick: (e) => { if (e.currentTarget.getAttribute('aria-pressed') !== 'true') { el.set(value); change(value); } },
  }, text)));
  el.set(now);
  return el;
}

export function menu(label, options, now, change, cls = '', { form = false } = {}) {
  const el = h('select', { class: ['field', cls], 'aria-label': label, 'data-now': !form, onchange: () => change(el.value) },
    options.map(([value, text]) => h('option', { value }, text)));
  el.set = (value) => { el.value = String(value); };
  el.set(now);
  return el;
}

export const labelled = (text, control, hint) => h('label', { class: 'labelled' }, h('span', null, text), control, hint && h('small', null, hint));
export const nameField = (label, value, attrs) => h('input', { class: 'title-field', value, title: value, maxlength: 200, 'aria-label': label, spellcheck: 'false', autocomplete: 'off', ...attrs });

export const switchRow = (title, hint, control) => h('div', { class: 'ask-row' }, h('div', null, h('h3', null, title), hint && h('p', null, hint)), control);
export const standing = (glyph, text, hint, act) => h('section', { class: 'standing' }, icon(glyph), h('p', null, text, hint && h('small', null, hint)), act);
export const item = (front, title, hint, ...acts) => h('div', { class: 'item' },
  typeof front === 'string' ? h('span', { class: 'glyph' }, icon(front)) : front,
  h('div', null, h('b', { class: 'cut', title }, title), hint && h('span', null, hint)), acts);

export const offer = (title, text, ...acts) => h('div', { class: 'offer' }, h('p', null, h('b', null, title), h('br'), text), acts.length > 0 && h('div', { class: 'acts' }, acts));
export const trouble = (title, text, act, tone = 'bad') => h('div', { class: ['trouble', tone], role: 'status' }, icon('warning'), h('p', null, h('b', null, title), ' ', text), act);
export const fold = (summary, ...inside) => h('details', { class: 'sb-fold' }, h('summary', null, summary), inside);

export function copyButton(ctx, text, label = 'Copy') {
  const el = h('button', { type: 'button', class: 'btn small copy', 'aria-label': `${label} ${text}` });
  const show = (done) => el.replaceChildren(icon(done ? 'check' : 'copy', 's'), h('span', null, done ? 'Copied' : label));
  let back;
  el.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
      return;
    }
    clearTimeout(back);
    show(true);
    say('Copied');
    back = setTimeout(show, 1600, false);
  });
  show(false);
  return el;
}

export function sure(p, label, { title, desc, yes = label, keep = 'Cancel', kind = 'ghost small' }, act) {
  const el = button(label, () => {
    // Safari leaves a pressed button unfocused, and the keyboard goes back to whatever had it.
    el.focus({ preventScroll: true });
    confirmDialog(p.ctx, { title, desc, label: yes, keep, at: el }, act);
  }, kind);
  return el;
}

export const pickFolder = (f, on, press) => h('button', { type: 'button', class: 'pick-folder', 'aria-pressed': String(on), 'aria-label': f.name, title: f.name, onclick: press },
  folder(f, 'mid', { fly: false }), h('span', null, f.name));

const FEW = 12;

export function folderPicker(collections, isOn, flip, { disabled = false } = {}) {
  let sought = '';
  const many = collections.length > FEW;
  const list = part('keys', () => {
    const word = sought.trim().toLowerCase();
    const found = collections.filter((f) => !many || (word ? f.name.toLowerCase().includes(word) : isOn(f.id)));
    return [
      found.slice(0, FEW).map((f) => {
        const el = pickFolder(f, isOn(f.id), () => { flip(f.id); list.draw(); });
        el.disabled = disabled;
        return el;
      }),
      many && !found.length && h('p', { class: 'hint' }, word ? 'Nothing matches.' : 'None yet. Find one to add it.'),
      found.length > FEW && h('p', { class: 'hint more' }, `and ${found.length - FEW} more`),
    ];
  });
  const el = h('div', { class: 'folder-picker' },
    many && h('input', {
      class: 'field compact find', type: 'search', placeholder: `Find in ${collections.length} collections`, 'aria-label': 'Find a collection',
      oninput: (e) => { sought = e.target.value; list.draw(); },
    }), list);
  el.draw = list.draw;
  return el;
}
