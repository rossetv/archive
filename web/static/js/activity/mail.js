// An envelope opened: the email, what came with it, and what is done with them. The email's words, sender, subject
// and file names are a stranger's: only ever put in as text, and its files only ever shown as pictures drawn here.
import { busy } from '../api.js';
import { clear, h, radios } from '../dom.js';
import { icon } from '../icons.js';
import { fmtSize, when } from '../common.js';
import { close, load, turnTo } from '../activity.js';
import { ask, deciding, drop, file, forged, fullWhy, mayAllow, people } from './held.js';
import { away, fly, spring, still } from './motion.js';
import { envelope, face } from './things.js';
import { A, lettersOf, newlyThere, guarded } from './ui.js';

// How many people stand as faces to press; more are chosen from a list.
const FACES = 4;

// What is open: null once closed.
let view = null;

const found = (id) => lettersOf(A.st).find((m) => m.id === id);

export const part = {
  label: 'Held mail',
  // Whether there is one to open; where not, says why.
  opens({ id }) {
    if (found(id)) return true;
    const { ctx } = A.st;
    const may = ctx.isAdmin() && ctx.me().all_collections !== false;
    ctx.toast(may ? 'That message is no longer held. It has been filed or discarded.' : 'Held mail isn’t available to you. Only an admin who sees every collection can open it.');
    return false;
  },
  draw(body, { id }) {
    const well = h('div', { class: 'dk-well' });
    const col = h('div', { class: 'dk-col' });
    // The envelope pressed is nowhere in here as it lay on the desk, so nothing slides out of it.
    body.append(h('i', { hidden: true, 'data-big': '' }), well, col);
    body.addEventListener('keydown', (e) => { if (e.key === 'Enter' && e.repeat) e.preventDefault(); });
    // The two buttons are drawn once, so that one at work stays so however often what stands around it is redrawn.
    const press = (f, fn) => h('button', { type: 'button', 'data-f': f, onclick: guarded(fn) });
    view = { body, well, col, users: undefined, send: press('file', sendIt), bin: press('discard', discardIt) };
    show(id);
    asked();
  },
  move({ id }) {
    if (!view || view.id === id) return;
    newlyThere();
    show(id);
    view.well.scrollTop = 0;
    view.body.scrollTop = 0;
    if (!still.matches) view.mail.animate([{ opacity: 0, transform: 'translateY(16px)' }, { opacity: 1, transform: 'none' }], { duration: 300, easing: spring() });
    (view.col.querySelector('[data-main]') ?? view.body.closest('.dk-open')).focus({ preventScroll: true });
  },
  // Not while a decision here is on its way: that says for itself what happened.
  refresh() {
    if (!view || deciding(view.id)) return;
    const m = found(view.id);
    if (m) {
      view.m = m;
      paint();
      return;
    }
    A.st.ctx.toast('That message is already gone');
    next();
  },
  closed() { view = null; },
  from: ({ id }, within) => within.querySelector(`[data-k="env-${id}"]`),
};

function show(id) {
  Object.assign(view, { id, m: found(id), way: 'once', as: undefined, error: '', painted: undefined });
  const { m } = view;
  const words = h('div', { class: 'dk-words' });
  const letter = h('article', { class: 'dk-letter', 'aria-label': 'The email' },
    h('h3', null, h('bdi', null, m.subject || '(no subject)')),
    h('small', null, h('bdi', null, m.from || 'Unknown sender'), h('br'), when(m.received_at)),
    words);
  const files = h('section', { class: ['dk-with', m.files > 2 && 'many'], 'aria-label': 'Attachments' });
  view.letter = letter;
  view.mail = h('div', { class: 'dk-mail' }, letter, files);
  clear(view.well).append(view.mail);
  paint();
  fetched(words, `/api/held/${m.id}/text`, ({ text, cut }) => (text
    ? [h('p', { dir: 'auto', tabindex: '0', role: 'group', 'aria-label': 'Words of the email' }, text),
      cut && h('p', { class: 'dk-note-under' }, 'Only the beginning of the email is shown.')]
    : [h('p', { class: 'dk-note-under' }, 'This email has no words.')]));
  fetched(files, `/api/held/${m.id}/files`, ({ files: list }) => (list.length
    ? list.map((f, n) => attachment(m, f, n))
    : [h('p', { class: 'dk-empty' }, 'Nothing came with this email.')]));
}

function attachment(m, f, n) {
  const name = f.name || 'Unnamed file';
  // loading comes before src: set after it, WebKit asks for the picture at once, and some versions then once more.
  const image = h('img', { loading: 'lazy', src: `/api/held/${m.id}/files/${n}/preview`, alt: `First page of ${name}`,
    onerror: () => image.parentNode.replaceWith(h('div', { class: 'dk-none' }, icon('document', 'l'), 'No preview of this file')) });
  return h('figure', null, h('span', { class: 'dk-att' }, image), h('figcaption', null, h('bdi', null, name), h('span', null, ` · ${fmtSize(f.size)}`)));
}

// Fills box from the server, saying so while it waits and offering another go when it fails.
async function fetched(box, path, shown) {
  clear(box).append(h('p', { class: 'dk-note-under', role: 'status' }, 'Loading…'));
  let answer;
  try {
    answer = await A.st.ctx.api.get(path);
  } catch (e) {
    if (e.status === 404) {
      clear(box).append(h('p', { class: 'dk-note-under', role: 'alert' }, 'That message is already gone.'));
      load();
      return;
    }
    clear(box).append(h('p', { class: 'dk-note-under', role: 'alert' }, e.message));
    // 422: what is stored cannot be read, however often it is asked for.
    if (e.status !== 422) {
      box.append(h('button', { type: 'button', class: 'btn small', onclick: () => {
        // The button goes, so the keyboard stays with what it was for.
        box.tabIndex = -1;
        box.focus({ preventScroll: true });
        fetched(box, path, shown);
      } }, 'Try again'));
    }
    return;
  }
  clear(box).append(...shown(answer).filter(Boolean));
}

// Who may be chosen, asked for once for all the envelopes turned to.
async function asked() {
  const mine = view;
  mine.users = undefined;
  try {
    const users = await people();
    mine.users = users;
  } catch (e) {
    mine.users = e;
  }
  if (view === mine) paint();
}

// The next one waiting, or back to the desk.
function next() {
  const [m] = lettersOf(A.st);
  if (m) turnTo(`#/activity/${m.id}`);
  else close();
}

const choose = (value) => { view.way = value; paint(); };

function radio(checked, f, onclick, ...children) {
  return h('button', { type: 'button', role: 'radio', 'aria-checked': String(checked), 'data-f': f, onclick }, ...children);
}

function group(cls, label, children) {
  const el = h('div', { class: cls, role: 'radiogroup', 'aria-label': label }, children);
  radios(el);
  return el;
}

function whom() {
  const { users } = view;
  if (users === undefined) return h('p', { class: 'dk-hint', role: 'status' }, 'Loading…');
  if (users instanceof Error) {
    return [h('p', { class: 'dk-hint dk-bad', role: 'alert' }, `The list of people could not be loaded. ${users.message}`),
      h('button', { type: 'button', class: 'btn small', 'data-f': 'people', onclick: () => { asked(); paint(); } }, 'Try again')];
  }
  if (!users.length) return h('p', { class: 'dk-hint' }, 'Nobody you can choose may add documents.');
  if (!users.some((u) => u.id === view.as)) view.as = users[0].id;
  if (users.length > FACES) {
    const select = h('select', { class: 'field', 'aria-label': 'File as', 'data-f': 'as', onchange: (e) => { view.as = Number(e.target.value); } },
      users.map((u) => h('option', { value: u.id }, u.name)));
    select.value = String(view.as);
    return select;
  }
  return group('dk-who', 'File as', users.map((u) => radio(u.id === view.as, `as-${u.id}`, () => { view.as = u.id; paint(); },
    face(u, 'l'), h('bdi', null, u.name))));
}

const WAYS = [
  ['once', 'Only this email', 'Ask again if they write again.'],
  ['always', 'This sender from now on', 'Also files their other held mail and what they send later.'],
];

// The right side, drawn anew only when what it says changes, so that a read leaves the keyboard alone.
function paint() {
  const { col, m, users, way, error } = view;
  const letters = lettersOf(A.st);
  const { stale } = A.st;
  const painted = JSON.stringify([m, letters.map((x) => x.id), users instanceof Error ? users.message : users, way, view.as, error, stale]);
  if (painted === view.painted) return;
  view.painted = painted;
  const f = col.contains(document.activeElement) ? document.activeElement.dataset.f : undefined;
  const top = col.scrollTop;

  const always = mayAllow(m) && way === 'always';
  const bad = forged(m) || m.reason === 'no_document';
  const nobody = !Array.isArray(users) || !users.length;
  const strip = h('nav', { class: 'dk-minis', 'aria-label': 'Letters waiting' }, letters.map((x) => h('button', {
    type: 'button', class: 'dk-mini', 'data-f': `mini-${x.id}`, 'aria-label': x.subject || '(no subject)', 'aria-current': x.id === m.id ? 'true' : null,
    onclick: () => turnTo(`#/activity/${x.id}`),
  }, envelope(x))));
  const { send, bin } = view;
  send.className = bad ? 'btn' : 'btn primary';
  send.textContent = always ? 'Allow and file' : 'File once';
  send.disabled = nobody;
  bin.className = bad ? 'btn primary' : 'btn';
  bin.textContent = 'Discard';
  send.toggleAttribute('data-main', !bad);
  bin.toggleAttribute('data-main', bad);
  // Where the choices lie out of sight under the two buttons, which is on a phone.
  const will = () => {
    const as = Array.isArray(users) && users.find((u) => u.id === view.as);
    return as && h('button', { type: 'button', class: 'dk-will', 'data-f': 'will', onclick: showChoices },
      'Will be filed as ', h('bdi', null, as.name), always ? ', and this sender from now on' : ', only this email');
  };
  clear(col).append(...[
    strip,
    h('h2', null, ask(m)),
    h('p', { class: ['dk-why', forged(m) && 'dk-bad'] }, fullWhy(m)),
    h('p', { class: 'dk-set' }, 'File as'),
    whom(),
    mayAllow(m) && [h('p', { class: 'dk-set' }, 'Next time'), group('dk-way', 'Next time', WAYS.map(([value, title, words]) =>
      radio((value === 'always') === always, `way-${value}`, () => choose(value), title, h('small', null, words))))],
    stale && h('p', { class: 'dk-hint', role: 'status' }, 'Couldn’t refresh. This may be out of date. ',
      h('button', { type: 'button', class: 'btn ghost small', 'data-f': 'reload', onclick: load }, 'Try again')),
    h('div', { class: 'dk-mail-foot' },
      error && h('p', { class: 'dk-error', role: 'alert' }, error),
      will(),
      h('div', { class: 'dk-acts tall dk-mailacts' }, send, bin)),
    h('p', { class: 'dk-hint dk-final' }, 'Filing can’t be undone. Discarding can, for a few seconds.'),
  ].flat().filter(Boolean));
  col.scrollTop = top;
  strip.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  if (f) col.querySelector(`[data-f="${CSS.escape(f)}"]`)?.focus({ preventScroll: true });
}

// Brings "File as" and what follows it to the top, the keyboard on who is chosen.
function showChoices() {
  view.col.querySelector('.dk-set').scrollIntoView({ block: 'start' });
  view.col.querySelector('.dk-who [aria-checked="true"], select')?.focus({ preventScroll: true });
}

// One request at a time; then the next, where this one has gone. A refusal is said over the buttons, which stay.
function decide(e, send) {
  const mine = view;
  const { id } = mine;
  return busy(e.currentTarget, async () => {
    mine.error = '';
    paint();
    let left;
    try {
      left = await send();
    } catch (err) {
      if (view !== mine || mine.id !== id) {
        A.st?.ctx.toast(err.message || 'Something went wrong', { kind: 'bad' });
        return;
      }
      mine.error = err.message || 'Something went wrong';
      paint();
      return;
    }
    if (view !== mine || mine.id !== id) return;
    if (left) next();
    else if (left === false) {
      mine.m = found(id);
      paint();
    }
  });
}

function sendIt(e) {
  const { m, as, way } = view;
  const letter = view.letter;
  return decide(e, async () => {
    const left = await file(m, as, mayAllow(m) && way === 'always');
    if (left) fly(letter, document.querySelector('#page .dk-desk .dk-letters'));
    return left;
  });
}

function discardIt(e) {
  const { m, letter } = view;
  return decide(e, () => drop(m, () => away(letter)));
}
