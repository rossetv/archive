// Mail from senders not on the allow-list, and what an admin does with it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { when } from '../common.js';
import { act } from '../activity.js';
import { A, count } from './ui.js';

export function held() {
  const rows = A.st.data.held;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Held mail ', count(rows.length ? 'From senders not on the allow-list' : 'None')),
    rows.length > 0 && h('div', { class: 'card list-card' }, rows.map((m) => h('div', { class: 'li col' },
      h('span', { class: 'avatar small' }, icon('mail', 's')),
      h('div', { class: 'grow' }, h('div', { class: 't' }, m.subject),
        h('div', { class: 's' }, `${m.from} · ${m.files} ${m.files === 1 ? 'attachment' : 'attachments'} · ${when(m.received_at)}`)),
      h('div', { class: 'acts' },
        h('button', { type: 'button', class: 'btn small', onclick: () => holdSheet(m, true) }, 'Allow sender…'),
        h('button', { type: 'button', class: 'btn small', onclick: () => holdSheet(m, false) }, 'File once'),
        h('button', { type: 'button', class: 'btn ghost small', onclick: () => act(A.st.ctx.api.post(`/api/held/${m.id}/drop`), 'Message dropped') }, 'Drop'))))),
    rows.length > 0 && h('p', { class: 'hint held-hint' }, 'Held mail is not read by the AI until you file it.'));
}

// The user list needs a permission an admin may lack; then the admin can only file as themselves.
async function people() {
  try {
    return (await A.st.ctx.api.get('/api/users')).users.filter((u) => !u.invited);
  } catch {
    const u = A.st.ctx.me().user;
    return [{ id: u.id, name: u.name }];
  }
}

// allow: add the sender to the allow-list as well as filing the message; otherwise file it just this once.
async function holdSheet(m, allow) {
  const { ctx } = A.st;
  const users = await people();
  if (!A.st) return;
  const select = h('select', { class: 'field', 'aria-label': 'File as' }, users.map((u) => h('option', { value: u.id }, u.name)));
  const attach = `${m.files} ${m.files === 1 ? 'attachment' : 'attachments'}`;
  let sheet;
  const go = h('button', { type: 'button', class: 'btn primary', onclick: () => {
    sheet.close();
    act(ctx.api.post(`/api/held/${m.id}/${allow ? 'allow' : 'accept'}`, { user_id: Number(select.value) }),
      allow ? `${m.from} allowed, ${attach} sent for filing` : `${attach} sent for filing`);
  } }, allow ? 'Allow and file' : 'File once');
  const heading = allow ? 'Allow this sender?' : 'File this mail once?';
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, heading),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'))),
    h('p', { class: 'desc' }, allow
      ? `Mail from ${m.from} is filed with the permissions of the person you choose, and later mail from them is filed the same way.`
      : `Mail from ${m.from} is filed with the permissions of the person you choose. The sender stays off the allow-list.`),
    h('div', { class: 'panel-body' }, h('label', null, h('span', { class: 'label' }, 'File as'), select)),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel'), go));
  sheet = ctx.sheet(content, { label: heading });
}
