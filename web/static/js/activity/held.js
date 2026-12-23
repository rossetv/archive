// Mail held back from filing, and what an admin does with it.
import { busy as whileBusy } from '../api.js';
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { fmtSize, when } from '../common.js';
import { act, load } from '../activity.js';
import { A, count, focusNear } from './ui.js';

// Why a message is held: in a few words for its row, and in full.
const WHY = {
  unknown: ['Not an allowed sender', 'The sender is not listed under Who may send in.'],
  auth: ['May be forged: the sender couldn’t be checked', 'It could not be checked that this sender really sent it, so it may be forged.'],
  no_upload: ['Its person may not upload', 'The person this sender’s mail is filed for may not upload documents.'],
  failed: ['Filing it failed', 'Filing it failed.'],
  no_document: ['Nothing in it can be filed', 'It has nothing Archive can file.'],
};

// Messages with a request on its way, so a row drawn again meanwhile stays busy.
const busy = new Set();

const attachments = (n) => `${n} ${n === 1 ? 'attachment' : 'attachments'}`;

const mayAllow = (m) => m.can_allow !== false && m.reason !== 'auth' && !!m.from && !m.from.includes('*');

export function held() {
  const rows = A.st.data.held;
  if (!rows.length) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Held mail ', count(`${rows.length} waiting`)),
    h('div', { class: 'card list-card' }, rows.map(row)),
    h('p', { class: 'hint held-hint' }, 'Held mail is not read by the AI until you file it.'));
}

function row(m) {
  const button = (act, label, onclick, kind) => h('button', { type: 'button', class: ['btn small', kind], 'data-act': act, disabled: busy.has(m.id), onclick }, label);
  return h('div', { class: 'li col held-row', 'data-id': m.id },
    h('span', { class: 'avatar small' }, icon('mail', 's')),
    h('div', { class: 'grow' }, h('div', { class: 't' }, h('bdi', null, m.subject || '(no subject)')),
      h('div', { class: 's' }, h('bdi', null, m.from || 'Unknown sender'), ' · ', h('span', { class: 'nowrap' }, attachments(m.files)), ' · ', h('span', { class: 'nowrap' }, when(m.received_at))),
      WHY[m.reason] && h('div', { class: ['s held-why', m.reason] },
        h('span', { 'aria-hidden': 'true' }, WHY[m.reason][0]), h('span', { class: 'vh' }, WHY[m.reason][1])),
      m.filed > 0 && h('div', { class: 's held-why' }, `Partly filed: ${m.filed} ${m.filed === 1 ? 'document is' : 'documents are'} in the archive.`)),
    h('div', { class: 'acts' },
      // Only a server that can say whether a sender may be allowed also serves the attachments.
      typeof m.can_allow === 'boolean' && m.files > 0 && button('preview', 'Preview', () => previewSheet(m)),
      mayAllow(m) && button('allow', 'Allow sender…', (e) => whileBusy(e.currentTarget, () => holdSheet(m, true))),
      button('file', 'File once', (e) => whileBusy(e.currentTarget, () => holdSheet(m, false))),
      button('drop', 'Discard', () => drop(m), 'ghost')));
}

const buttonsOf = (id) => A.st?.root.querySelectorAll(`.held-row[data-id="${id}"] button`) ?? [];

// One request per message at a time: a second tap would find it already gone.
async function run(m, send) {
  if (busy.has(m.id)) return;
  const { ctx } = A.st;
  const focused = [...buttonsOf(m.id)].find((b) => b === document.activeElement);
  // The row may be built anew meanwhile, so the button is found again by what it does.
  const action = focused?.dataset.act;
  // Where the row stood, in case it is gone afterwards and perhaps its whole section with it.
  const line = focused?.closest('.held-row');
  const section = line?.closest('.sect');
  const column = section?.parentElement;
  const places = line && [[line.parentElement, [...line.parentElement.children].indexOf(line)], [column, [...column.children].indexOf(section)]];
  focused?.blur();
  busy.add(m.id);
  buttonsOf(m.id).forEach((b) => { b.disabled = true; });
  // Someone else may have dealt with it since the list was drawn; act() then reads the list again.
  const ok = await act(send().catch((e) => {
    if (e.status !== 404) throw e;
    ctx.toast('That message is already gone');
  }));
  // Filing that fails may still have filed part of the message, which its row then says.
  if (!ok) await load();
  busy.delete(m.id);
  buttonsOf(m.id).forEach((b) => { b.disabled = false; });
  if (!action || document.activeElement !== document.body) return;
  const again = [...buttonsOf(m.id)];
  if (again.length) return again.find((b) => b.dataset.act === action)?.focus();
  const place = places.find(([el]) => el.isConnected);
  if (place) focusNear(...place);
}

// The Undo message and the drops it speaks of: a later drop joins them while it is still shown.
let note;
let dropped;

function drop(m) {
  const { ctx } = A.st;
  run(m, async () => {
    const r = await ctx.api.post(`/api/held/${m.id}/drop`);
    if (!r?.undo) {
      ctx.toast('Message discarded', { kind: 'ok' });
      return;
    }
    if (!note?.shown()) dropped = new Set();
    dropped.add(m.id);
    offerUndo(ctx, dropped);
  });
}

function offerUndo(ctx, ids) {
  note = ctx.toast(ids.size === 1 ? 'Message discarded' : `${ids.size} messages discarded`, { kind: 'ok', undo: () => undrop(ctx, ids) });
}

// One that cannot come back does not stop the rest.
async function undrop(ctx, ids) {
  const all = [...ids];
  let back = 0;
  let gone = 0;
  let problem;
  for (const id of all) {
    try {
      await ctx.api.post(`/api/held/${id}/undrop`);
      back++;
    } catch (e) {
      // 404: it is no longer dropped, so there is nothing left to undo.
      if (e.status !== 404) {
        problem = e;
        continue;
      }
      gone++;
    }
    ids.delete(id);
  }
  if (A.st) await load();
  if (gone) ctx.toast(back ? `Brought back ${back} of ${all.length} messages. The rest were no longer discarded.` : 'There was nothing left to bring back.');
  if (problem) {
    offerUndo(ctx, ids);
    throw problem;
  }
}

// The server says who may add files. The user list needs a permission an admin may lack; then the admin can only
// file as themselves.
async function people() {
  const { ctx } = A.st;
  try {
    return (await ctx.api.get('/api/users')).users.filter((u) => u.may_upload && !u.invited);
  } catch (e) {
    if (e.status !== 403) throw e;
    const { id, name } = ctx.me().user;
    return ctx.can('upload') ? [{ id, name }] : [];
  }
}

const sheetHead = (heading, close) => h('div', { class: 'panel-head' }, h('h2', null, heading),
  h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close')));

const sent = (n) => `${n} ${n === 1 ? 'document' : 'documents'} sent for filing`;
const stay = (n) => `${n} ${n === 1 ? 'message stays' : 'messages stay'} held`;

// Allowing a sender files their other held mail too, so this says all that happened.
function allowed(m, r) {
  const filed = r?.documents_filed || 0;
  const mails = r?.mails_filed || 0;
  const unverified = r?.held_unverified || 0;
  const kept = r?.held_kept || 0;
  return [
    `${m.from} allowed`,
    filed ? `${sent(filed)}${mails > 1 ? ` from ${mails} messages` : ''}` : 'No document was sent for filing',
    unverified && `${stay(unverified)}, not verified`,
    kept && `${stay(kept)}; ${kept === 1 ? 'its row says' : 'their rows say'} why`,
  ].filter(Boolean).join('. ') + '.';
}

// allow: add the sender to the allow-list as well as filing the message; otherwise file it just this once.
async function holdSheet(m, allow) {
  const { ctx } = A.st;
  let users;
  try {
    users = await people();
  } catch (e) {
    if (A.st) ctx.toast(`The list of people could not be loaded. ${e.message}`, { kind: 'bad' });
    return;
  }
  if (!A.st) return;
  const select = h('select', { class: 'field', 'aria-label': 'File as' }, users.map((u) => h('option', { value: u.id }, u.name)));
  const mail = m.from ? `Mail from ${m.from}` : 'This mail';
  let sheet;
  const go = h('button', { type: 'button', class: 'btn primary', disabled: !users.length, onclick: () => {
    sheet.close();
    const body = { user_id: Number(select.value) };
    run(m, async () => {
      const r = await ctx.api.post(`/api/held/${m.id}/${allow ? 'allow' : 'accept'}`, body);
      const filed = r?.documents_filed;
      ctx.toast(allow ? allowed(m, r) : filed ? sent(filed) : 'The message gave no document to file, so it stays held', { kind: 'ok' });
    });
  } }, allow ? 'Allow and file' : 'File once');
  const heading = allow ? 'Allow this sender?' : 'File this mail once?';
  const content = document.createDocumentFragment();
  content.append(
    sheetHead(heading, () => sheet.close()),
    h('p', { class: 'strong held-text' }, h('bdi', null, m.subject || '(no subject)')),
    ...(WHY[m.reason] ? [h('p', { class: 'desc held-text' }, WHY[m.reason][1])] : []),
    h('p', { class: 'desc held-text' }, allow
      ? `${mail} is filed with the permissions of the person you choose, and so is their other held mail and what they send later. Mail that fails the sender check stays held, as does held mail with nothing to file.`
      : `${mail} is filed with the permissions of the person you choose.${m.from ? ' The sender is not added to Who may send in.' : ''}`),
    h('div', { class: 'panel-body' }, users.length
      ? h('label', null, h('span', { class: 'label' }, 'File as'), select)
      : h('p', { class: 'hint' }, 'Nobody you can choose may add documents.')),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel'), go));
  sheet = ctx.sheet(content, { label: heading });
}

// The first page of each attachment, as a picture the server draws: the file itself never reaches the browser.
function previewSheet(m) {
  const { ctx } = A.st;
  const body = h('div', { class: 'panel-body' });
  const list = async () => {
    clear(body).append(h('p', { class: 't2', role: 'status' }, 'Loading…'));
    let files;
    try {
      ({ files } = await ctx.api.get(`/api/held/${m.id}/files`));
    } catch (e) {
      if (e.status === 404) {
        clear(body).append(h('p', { role: 'alert' }, 'That message is already gone.'));
        if (A.st) load();
      } else {
        clear(body).append(h('p', { role: 'alert' }, e.message),
          h('button', { type: 'button', class: 'btn', onclick: list }, 'Try again'));
      }
      return;
    }
    clear(body).append(...files.map((f, n) => {
      const name = f.name || 'Unnamed file';
      const image = h('img', { class: 'held-page', src: `/api/held/${m.id}/files/${n}/preview`, alt: `First page of ${name}`, loading: 'lazy',
        onerror: () => image.replaceWith(h('p', { class: 'hint' }, 'No preview of this file')) });
      return h('figure', null, h('figcaption', { class: 'held-text' }, h('bdi', null, name), h('span', { class: 't3' }, ` · ${fmtSize(f.size)}`)), image);
    }));
    if (!files.length) body.append(h('p', { class: 't2' }, 'No attachments to show.'));
  };
  let sheet;
  const content = document.createDocumentFragment();
  content.append(
    sheetHead('Attachments', () => sheet.close()),
    h('p', { class: 'desc held-text' }, `${m.subject || '(no subject)'}. Only first pages are shown; nothing is filed.`),
    body);
  sheet = ctx.sheet(content, { label: 'Attachments' });
  list();
}
