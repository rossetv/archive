// Mail held back from filing, and what an admin does with it.
import { busy as whileBusy } from '../api.js';
import { h, radios } from '../dom.js';
import { icon } from '../icons.js';
import { when } from '../common.js';
import { act, load } from '../activity.js';
import { A, count, focusNear } from './ui.js';

// Why a message is held: in a few words for its row, and in full.
const WHY = {
  unknown: ['Not an allowed sender', 'The sender is not listed under Who can send things in.'],
  auth: ['May be forged: the sender couldn’t be checked', 'It could not be checked that this sender really sent it, so it may be forged.'],
  no_upload: ['Its person may not upload', 'The person this sender’s mail is filed for may not upload documents.'],
  failed: ['Filing it failed', 'Filing it failed.'],
  in_part: ['Not all of it was filed', 'Not all of it was read or filed. File it once more for the next files it holds. If nothing more comes, ask for what is missing in another message.'],
  no_document: ['Nothing in it can be filed', 'It has nothing Archive can file.'],
};

// Messages with a request on its way, so a row drawn again meanwhile stays busy.
const busy = new Set();
export const deciding = (id) => busy.has(id);

const attachments = (n) => `${n} ${n === 1 ? 'attachment' : 'attachments'}`;

const mayAllow = (m) => m.can_allow !== false && m.reason !== 'auth' && !!m.from && !m.from.includes('*');

export function held() {
  const rows = A.st.data.held;
  if (!rows.length) return null;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Held mail ', count(`${rows.length} waiting`)),
    h('div', { class: 'card list-card' }, rows.map(row)),
    h('p', { class: 'hint held-hint' }, 'Held mail is not read by the AI until you file it.'));
}

const partly = (m) => m.filed > 0 && `Partly filed: ${m.filed} ${m.filed === 1 ? 'document is' : 'documents are'} in the archive.`;

export const whyHeld = (m) => [WHY[m.reason]?.[1] || 'It waits for someone to decide.', partly(m)].filter(Boolean).join(' ');

const button = (m, act, label, onclick, kind) => h('button', { type: 'button', class: ['btn small', kind], 'data-act': act, disabled: busy.has(m.id), onclick }, label);

// What can be done with a message, in its row and on its own page.
export const decisions = (m) => [
  button(m, 'file', 'File…', (e) => whileBusy(e.currentTarget, () => holdSheet(m))),
  button(m, 'drop', 'Discard', () => drop(m), 'ghost')];

function row(m) {
  const page = `#/activity/${m.id}`;
  return h('div', { class: 'li col held-row', 'data-id': m.id },
    h('span', { class: 'avatar small' }, icon('mail', 's')),
    h('div', { class: 'grow' }, h('a', { class: 't', href: page }, h('bdi', null, m.subject || '(no subject)')),
      h('div', { class: 's' }, h('bdi', null, m.from || 'Unknown sender'), ' · ', h('span', { class: 'nowrap' }, attachments(m.files)), ' · ', h('span', { class: 'nowrap' }, when(m.received_at))),
      WHY[m.reason] && h('div', { class: ['s held-why', m.reason] },
        h('span', { 'aria-hidden': 'true' }, WHY[m.reason][0]), h('span', { class: 'vh' }, WHY[m.reason][1])),
      m.filed > 0 && h('div', { class: 's held-why' }, partly(m))),
    h('div', { class: 'acts' }, decisions(m)));
}

const buttonsOf = (id) => A.st?.root.querySelectorAll(`:is(.held-row, .letter .c-actions)[data-id="${id}"] button`) ?? [];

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
  const place = places?.find(([el]) => el.isConnected);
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

// The two ways to file, for a sender who may be allowed. picked hears whether it is from now on.
function ways(picked) {
  const way = (always, title, words) => h('button', { type: 'button', class: 'choice', role: 'radio', 'aria-checked': String(!always), onclick: (e) => {
    for (const el of group.children) el.setAttribute('aria-checked', String(el === e.currentTarget));
    paint();
    picked(always);
  } }, h('span', { class: 'radio' }), h('span', null, h('span', { class: 't' }, title), h('span', { class: 's' }, words)));
  const group = h('div', { class: 'held-ways', role: 'radiogroup', 'aria-label': 'What to file' },
    way(false, 'Only this email', 'The sender is not added to Who can send things in.'),
    way(true, 'This sender from now on', 'Also files their other held mail and what they send later. Mail that fails the sender check, or cannot be filed whole, stays held.'));
  const paint = radios(group);
  return group;
}

// Files the message just this once, or also adds its sender to the allow-list.
async function holdSheet(m) {
  const { ctx } = A.st;
  let users;
  try {
    users = await people();
  } catch (e) {
    if (A.st) ctx.toast(`The list of people could not be loaded. ${e.message}`, { kind: 'bad' });
    return;
  }
  if (!A.st) return;
  const select = h('select', { class: 'field', 'aria-label': 'File as', 'aria-describedby': 'held-as-hint' }, users.map((u) => h('option', { value: u.id }, u.name)));
  let allow = false;
  let sheet;
  const whose = h('span', null, 'It');
  const go = h('button', { type: 'button', class: 'btn primary', disabled: !users.length, onclick: () => {
    sheet.close();
    const body = { user_id: Number(select.value) };
    run(m, async () => {
      const r = await ctx.api.post(`/api/held/${m.id}/${allow ? 'allow' : 'accept'}`, body);
      const filed = r?.documents_filed;
      ctx.toast(allow ? allowed(m, r) : filed ? `${sent(filed)}${r.kept ? '. Not all of the message was filed, so it stays held' : ''}` : 'The message gave no document to file, so it stays held', { kind: 'ok' });
    });
  } }, 'File once');
  const choices = mayAllow(m) && ways((always) => {
    allow = always;
    go.textContent = always ? 'Allow and file' : 'File once';
    whose.textContent = always ? 'Their mail' : 'It';
  });
  const why = WHY[m.reason]?.[1];
  const heading = 'File this email?';
  const content = document.createDocumentFragment();
  content.append(
    sheetHead(heading, () => sheet.close()),
    h('p', { class: 'strong held-text' }, h('bdi', null, m.subject || '(no subject)')),
    ...(m.from || why ? [h('p', { class: 'desc held-text' }, m.from && [h('bdi', null, m.from), '. '], why)] : []),
    h('div', { class: 'panel-body' }, choices, users.length
      ? h('div', null, h('label', null, h('span', { class: 'label' }, 'File as'), select),
        h('p', { class: 'hint held-as', id: 'held-as-hint' }, whose, ' is filed with this person’s permissions.',
          !choices && m.from && ' The sender is not added to Who can send things in.'))
      : h('p', { class: 'hint' }, 'Nobody you can choose may add documents.')),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn dlg-cancel', onclick: () => sheet.close() }, 'Cancel'), go));
  sheet = ctx.sheet(content, { label: heading });
  // The keyboard would otherwise start on "File as", past the choice to be made first.
  if (choices) choices.firstChild.focus();
}
