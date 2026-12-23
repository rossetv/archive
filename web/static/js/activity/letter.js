// One held email as a page: who sent it, why it waits, what came with it, and what to do about it.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtSize, when } from '../common.js';
import { decisions, whyHeld } from './held.js';
import { A } from './ui.js';

const back = () => h('a', { class: 'btn ghost small letter-back', href: '#/activity' }, icon('chevron-left', 's'), 'Activity');

// Drawn anew only when what the server says of it changes, so that a refresh leaves the pictures and the keyboard alone.
export function letter() {
  const { ctx, data, root, mail } = A.st;
  // As in the list: held mail is in no collection yet, so only someone who sees them all is shown it.
  const m = ctx.isAdmin() && ctx.me().all_collections !== false && data.held.find((x) => String(x.id) === mail.id);
  // Decided here: the list is where the next one waits.
  if (!m && mail.shown) { location.replace('#/activity'); return; }
  const shown = JSON.stringify(m || null);
  if (mail.shown === shown) return;
  mail.shown = m && shown;
  if (!m) {
    clear(root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('mail', 'xl'),
      h('h2', null, 'That message is no longer held'), h('p', null, 'It has been filed or discarded.'),
      h('div', { class: 'actions' }, h('a', { class: 'btn', href: '#/activity' }, 'Back to Activity')))));
    return;
  }
  const subject = m.subject || '(no subject)';
  const pages = root.querySelector('.letter-pages') || h('section', { class: 'reader letter-pages', 'aria-label': 'Attachments' });
  if (!pages.isConnected) files(m, pages);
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
      h('p', { class: 'hint' }, 'Each attachment shows its first page. The words of the email itself are not shown. The AI reads nothing until you file it.'))));
}

// The first page of each attachment, as a picture the server draws: the file itself never reaches the browser.
async function files(m, box) {
  clear(box).append(h('p', { class: 't2', role: 'status' }, 'Loading…'));
  let list;
  try {
    list = (await A.st.ctx.api.get(`/api/held/${m.id}/files`)).files;
  } catch (e) {
    clear(box).append(h('p', { role: 'alert' }, e.message), h('button', { type: 'button', class: 'btn', onclick: () => files(m, box) }, 'Try again'));
    return;
  }
  clear(box).append(...list.map((f, n) => {
    const name = f.name || 'Unnamed file';
    const image = h('img', { class: 'letter-page', src: `/api/held/${m.id}/files/${n}/preview`, alt: `First page of ${name}`, loading: 'lazy',
      onerror: () => image.replaceWith(h('p', { class: 'card pad t2' }, 'No preview of this file')) });
    return h('figure', null, h('figcaption', { class: 'held-text' }, h('bdi', null, name), h('span', { class: 't3' }, ` · ${fmtSize(f.size)}`)), image);
  }));
  if (!list.length) box.append(h('p', { class: 'card pad t2' }, 'Nothing came with this email.'));
}
