// One held email as a page: who sent it, why it waits, what came with it, and what to do about it.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtSize, when } from '../common.js';
import { load } from '../activity.js';
import { deciding, decisions, whyHeld } from './held.js';
import { wayBack } from './place.js';
import { A } from './ui.js';

const back = () => h('a', { class: 'btn ghost small letter-back', href: '#/activity' }, icon('chevron-left', 's'), 'Activity');

const gone = (title, words) => h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('mail', 'xl'),
  h('h2', null, title), h('p', null, words),
  h('div', { class: 'actions' }, h('a', { class: 'btn', href: '#/activity' }, 'Back to Activity'))));

// Drawn anew only when what the server says of it changes, so that a refresh leaves the pictures and the keyboard alone.
export function letter() {
  const { ctx, data, root, mail } = A.st;
  // As in the list: held mail is in no collection yet, so only someone who sees them all is shown it.
  const may = ctx.isAdmin() && ctx.me().all_collections !== false;
  const m = may && data.held.find((x) => String(x.id) === mail.id);
  // The list is where the next one waits. A decision made here says for itself what happened.
  if (!m && mail.seen) {
    if (!deciding(Number(mail.id))) ctx.toast('That message is already gone');
    wayBack();
    location.replace('#/activity');
    return;
  }
  mail.seen = !!m;
  const shown = JSON.stringify(m || may);
  if (mail.shown === shown) { outOfDate(); return; }
  mail.shown = shown;
  if (!m) {
    clear(root).append(may ? gone('That message is no longer held', 'It has been filed or discarded.')
      : gone('Held mail isn’t available to you', 'Only an admin who sees every collection can open it.'));
    return;
  }
  const subject = m.subject || '(no subject)';
  // What was fetched once is carried over to the page drawn anew.
  const kept = (selector, make, fill) => root.querySelector(selector) || fill(make());
  const pages = kept('.letter-pages', () => h('section', { class: 'reader letter-pages', 'aria-label': 'Attachments' }), (box) => files(m, box));
  const text = kept('.letter-words', () => h('section', { class: 'letter-words', 'aria-label': 'The email' }), (box) => words(m, box));
  const fact = (label, value) => h('div', { class: 'drow' }, h('span', { class: 'k' }, label), h('span', { class: 'v' }, value));
  document.title = `${subject} · Archive`;
  clear(root).append(h('div', { class: 'docframe letter' }, pages,
    h('aside', { class: 'doc-side', 'aria-label': 'Message' },
      h('div', { class: 'doc-head' }, back(), h('h1', { class: 'doc-title readonly' }, h('bdi', null, subject))),
      h('div', { class: ['callout', m.reason === 'auth' && 'bad'], role: 'status' }, icon('warning'), h('div', null,
        h('strong', null, 'Held, not filed.'), ' ', whyHeld(m),
        h('div', { class: 'c-actions', 'data-id': m.id }, decisions(m)))),
      h('section', { 'aria-label': 'Details' },
        fact('From', h('bdi', null, m.from || 'Unknown sender')), fact('Came in', when(m.received_at)), fact('Attachments', m.files || 'None')),
      text,
      h('p', { class: 'hint' }, 'Each attachment shows its first page. The AI reads nothing until you file it.'))));
  outOfDate();
}

// Said beside what is shown rather than by drawing it anew, which would take the keyboard.
function outOfDate() {
  const { root, stale } = A.st;
  const said = root.querySelector('.stale');
  if (!stale) said?.remove();
  else if (!said) root.querySelector('.letter .doc-head')?.after(h('p', { class: 'fn t2 stale', role: 'status' }, 'Couldn’t refresh. This may be out of date.',
    h('button', { type: 'button', class: 'btn ghost small', onclick: load }, 'Try again')));
}

// Fills box from the server, saying so while it waits and offering another go when it fails.
async function fetched(box, path, show) {
  clear(box).append(h('p', { class: 't2', role: 'status' }, 'Loading…'));
  let answer;
  try {
    answer = await A.st.ctx.api.get(path);
  } catch (e) {
    if (e.status === 404) {
      clear(box).append(h('p', { role: 'alert' }, 'That message is already gone.'));
      load();
      return;
    }
    clear(box).append(h('p', { role: 'alert' }, e.message));
    // 422: what is stored cannot be read, however often it is asked for.
    if (e.status !== 422) {
      box.append(h('button', { type: 'button', class: 'btn', onclick: () => {
        // The button goes, so the keyboard stays with what it was for.
        box.tabIndex = -1;
        box.focus({ preventScroll: true });
        fetched(box, path, show);
      } }, 'Try again'));
    }
    return;
  }
  clear(box).append(...show(answer).filter(Boolean));
}

// The email's own words are a stranger's: only ever put in as text, so that nothing in them is a link or loads.
function words(m, box) {
  fetched(box, `/api/held/${m.id}/text`, ({ text, cut }) => (text
    ? [h('div', { class: 'letter-text card pad', tabindex: '0', role: 'group', 'aria-label': 'Words of the email', dir: 'auto' }, text),
      cut && h('p', { class: 'hint' }, 'Only the beginning of the email is shown.')]
    : [h('p', { class: 't2' }, 'This email has no words.')]));
  return box;
}

// The first page of each attachment, as a picture the server draws: the file itself never reaches the browser.
function files(m, box) {
  fetched(box, `/api/held/${m.id}/files`, ({ files: list }) => (list.length ? list.map((f, n) => {
    const name = f.name || 'Unnamed file';
    // loading comes before src: set after it, WebKit asks for the picture at once, and some versions then once more.
    const image = h('img', { class: 'letter-page', loading: 'lazy', src: `/api/held/${m.id}/files/${n}/preview`, alt: `First page of ${name}`,
      onerror: () => image.replaceWith(h('p', { class: 'card pad t2' }, 'No preview of this file')) });
    return h('figure', null, h('figcaption', { class: 'held-text' }, h('bdi', null, name), h('span', { class: 't3' }, ` · ${fmtSize(f.size)}`)), image);
  }) : [h('p', { class: 'card pad t2' }, 'Nothing came with this email.')]));
  return box;
}
