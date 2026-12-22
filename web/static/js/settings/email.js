import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { date, midSentence, when, plural, say, holdHere, srow, sgroup, head, status, input, select, toggle, dialog, savebar, reload } from './ui.js';

const PORTS = { tls: 993, starttls: 143, none: 143 };

export async function email(c, ctx) {
  const m = await api.get('/api/settings/mail');
  // Unfiled mail belongs to no collection yet, so only someone who sees every file hears of it.
  const seesAll = ctx.me().all_collections && ctx.can('view');
  // A new sender takes the list of people, and every collection.
  const mayAdd = ctx.can('manage_users') && ctx.me().all_collections;
  let people = [];
  if (ctx.can('manage_users')) people = (await api.get('/api/users')).users.filter((p) => !p.invited);
  const f = {
    server: m.server, port: m.port || PORTS[m.security || 'tls'], security: m.security || 'tls', interval_minutes: m.interval_minutes || 10, login: m.login, accept_for: m.accept_for, read_folder: m.read_folder, processed_folder: m.processed_folder,
    require_authenticated_sender: m.require_authenticated_sender, trusted_authserv_id: m.trusted_authserv_id,
  };
  let secret; // undefined keeps the saved password, null removes it, a string replaces it
  const senders = m.senders.map((x) => ({ address: x.address, user_id: x.user.id, name: x.user.name }));
  const values = () => {
    const body = { ...f, version: m.version, port: Number(f.port) || PORTS[f.security], interval_minutes: Number(f.interval_minutes) || 10, senders: senders.filter((x) => x.address.trim()).map((x) => ({ address: x.address.trim(), user_id: x.user_id })) };
    if (secret !== undefined) body.password = secret;
    return body;
  };
  // The banner and the health pill say how the mailbox is doing, which the calls here change.
  // Never waited for: an answer that does not come must not hold the page.
  const refresh = () => { ctx.refreshMe().catch(() => {}); };
  let saved; // the form as it opened, to tell whether a test has anything new to try
  const bar = savebar(ctx, async () => {
    await api.put('/api/settings/mail', values());
    refresh();
  }, () => reload(ctx), values);
  const text = (key, label, hint, attrs) => srow(label, input({ value: f[key], 'aria-label': label, oninput: (e) => { f[key] = e.target.value; bar.mark(); }, ...attrs }), hint);

  // What the top line says of the saved mailbox, as last read.
  const stateOf = (now) => {
    const s = now.status;
    const checked = now.last_check_at ? ` · last checked ${midSentence(now.last_check_at)}` : '';
    if (now.password.needs_reentry) return status('bad', 'The saved password can’t be read any more. Enter it again to start checking.');
    if (!now.server) return status('', 'Not set up yet.');
    if (s.state === 'error') return status('bad', `${s.message || 'Can’t connect.'}${checked}`);
    if (s.state === 'ok' && now.last_check_at) return status('ok', ['Connected' + checked, s.message || (seesAll && `${plural(s.messages_today, 'message', 'messages')} read today`)].filter(Boolean).join(' · '));
    return status('', 'Not checked yet.');
  };
  const state = h('span', null, stateOf(m));
  const result = h('span', { role: 'status' });
  // Asks for a check, then reads the status until that one has ended.
  const checkNow = async () => {
    const read = () => api.get('/api/settings/mail');
    const before = (await read()).status.checks_begun || 0;
    await api.post('/api/settings/mail/poll');
    result.replaceChildren(status('busy', 'Checking the mailbox…'));
    for (let tries = 0; tries < 90 && result.isConnected; tries++) {
      await new Promise((r) => setTimeout(r, 1000));
      const now = await read();
      if ((now.status.checks_done || 0) <= before) continue;
      state.replaceChildren(stateOf(now));
      const s = now.status;
      if (s.state === 'error') result.replaceChildren(status('bad', s.message));
      else if (!seesAll) result.replaceChildren(status('ok', 'Checked.'));
      else result.replaceChildren(status('ok', s.message || (s.read ? `${plural(s.read, 'new message', 'new messages')} read.` : 'Nothing new.')));
      return;
    }
    result.replaceChildren(status('', 'Still checking. Look again in a few minutes.'));
  };
  const passwordRow = h('div', { class: 'srow' });
  const drawPassword = () => {
    // A saved password is for one server, and saving another server without one removes it.
    const moved = m.password.set && secret === undefined && f.server.trim() !== m.server;
    const word = secret === undefined ? (m.password.set ? `Saved ${date(m.password.set_at)}` : 'No password saved') : secret === null ? 'Will be removed when you save' : 'Will be replaced when you save';
    passwordRow.replaceChildren(h('div', { class: 'head' }, h('span', null, 'Password')),
      h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, word)),
        h('button', { type: 'button', class: 'btn small', onclick: () => dialog(ctx, { title: 'Set the mailbox password', desc: 'It is used once you save this page, stored encrypted and never shown again.' }, (close) => {
          const pw = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', 'aria-label': 'Password' });
          return { body: [h('label', null, h('span', { class: 'label' }, 'New password'), pw)], foot: [
            h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'),
            h('button', { type: 'button', class: 'btn primary', onclick: () => { if (pw.value) { secret = pw.value; bar.mark(); drawPassword(); close(); } } }, 'Use this password')] };
        }) }, m.password.set ? 'Replace' : 'Set'),
        m.password.set && secret !== null && h('button', { type: 'button', class: 'btn ghost small', onclick: () => { secret = null; bar.mark(); drawPassword(); } }, 'Remove')),
      h('p', { class: 'hint', role: moved ? 'alert' : null }, moved ? `New server: enter the password again. The saved one is only for ${m.server} and is removed when you save.`
        : m.password.needs_reentry ? 'It needs to be entered again.'
          : 'Never shown again. iCloud, Gmail and most providers want an app password, made in your account’s security settings (Gmail: turn on 2-Step Verification first). Outlook.com and Microsoft 365 mailboxes don’t work: they need a sign-in Archive doesn’t support.'));
  };
  drawPassword();
  const serverRow = text('server', 'Server', 'Your provider’s incoming (IMAP) server: imap.mail.me.com for iCloud, imap.gmail.com for Gmail, imap.fastmail.com for Fastmail.', { placeholder: 'imap.example.com' });
  serverRow.addEventListener('input', drawPassword);
  const portRow = text('port', 'Port', 'Follows the security choice. Change it only if your provider says so.', { type: 'number', inputmode: 'numeric', class: 'field compact narrow' });

  const drawSenders = () => {
    wrap.replaceChildren(h('table', { class: 'tbl senders' },
      h('thead', null, h('tr', null, h('th', null, 'Sender address'), h('th', null, 'Files as'), h('th'))),
      h('tbody', null, senders.length ? senders.map((x, i) => h('tr', null,
        h('td', null, input({ class: 'field compact mono', value: x.address, 'aria-label': 'Sender address', oninput: (e) => { x.address = e.target.value; bar.mark(); } })),
        h('td', { class: 'as' }, people.length ? select(people.map((p) => [p.id, p.name]), x.user_id, { 'aria-label': 'Files as', onchange: (e) => { x.user_id = Number(e.target.value); bar.mark(); } }) : h('span', { class: 't2' }, x.name)),
        h('td', { class: 'num' }, h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Remove ${x.address}`, onclick: () => { senders.splice(i, 1); bar.mark(); holdHere(); drawSenders(); say(`${x.address || 'Sender'} removed`); } }, icon('close', 's'))))) :
        h('tr', null, h('td', { class: 't2', colspan: '3' }, 'No one is allowed yet, so all mail is held.')))));
  };
  const wrap = h('div');
  const skipped = (seesAll && m.recent_skipped) || [];
  drawSenders();
  // Folded fields must not hide a value that matters.
  const unusual = f.port !== PORTS[f.security] || !['', 'INBOX'].includes(f.read_folder.toUpperCase()) || Boolean(f.trusted_authserv_id);

  saved = JSON.stringify(values());

  c.append(head('Email inbox', 'Archive reads attachments from this mailbox. Mail from anyone not listed under Who may send in is held for you.'),
    sgroup('Status', '', [
      srow('Mailbox', state, '', 'mail-status'),
      srow('', [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
        result.replaceChildren();
        const typed = values();
        try { const r = await api.post('/api/settings/mail/test', JSON.stringify(typed) === saved ? undefined : typed); result.append(status(r.ok ? 'ok' : 'bad', r.message)); } catch (err) { result.append(status('bad', err.message)); }
        refresh();
      }) }, icon('refresh', 's'), 'Test connection'),
      h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
        result.replaceChildren();
        try { await checkNow(); } catch (err) { result.replaceChildren(status('bad', err.message)); }
        refresh();
      }) }, 'Check now'), result], 'Test connection tries what is on this page, saved or not. Check now reads new mail with the saved settings.', 'mail-status'),
    ]),
    sgroup('Who may send in', 'Each address files as an Archive user, with that person’s collections and permissions. Use *@example.com for everyone at a domain.'
      + (mayAdd ? '' : ' Only someone who manages users and sees every collection can add a sender.'), wrap,
      h('button', { type: 'button', class: 'btn small', disabled: !mayAdd || !people.length, onclick: () => {
        senders.push({ address: '', user_id: people[0].id, name: '' });
        bar.mark(); drawSenders(); wrap.querySelector('tbody tr:last-child input')?.focus();
      } }, icon('plus', 's'), 'Add sender')),
    sgroup('Connection', '', [
      serverRow,
      srow('Security', select([['tls', 'TLS'], ['starttls', 'STARTTLS'], ['none', 'None (not secure)']], f.security, {
        'aria-label': 'Security', onchange: (e) => {
          // A port that is nobody's usual one was chosen on purpose.
          if (!f.port || Object.values(PORTS).includes(Number(f.port))) {
            f.port = PORTS[e.target.value];
            portRow.querySelector('input').value = f.port;
          }
          f.security = e.target.value;
          bar.mark();
        },
      }), 'Use what your provider says, usually TLS.'),
      text('interval_minutes', 'Check every (minutes)', 'Between 5 and 1440.', { type: 'number', inputmode: 'numeric', min: '5', max: '1440', class: 'field compact narrow' }),
      text('login', 'Email address or login', 'Usually the full email address of the mailbox.'),
      passwordRow,
      text('accept_for', 'Addresses to accept', 'The address people send documents to. Separate several with commas.', { placeholder: 'docs@example.com' }),
      text('processed_folder', 'Move processed mail to', 'Leave empty to keep it in “Folder to read”. Archive remembers what it has read either way.'),
      h('details', { class: 'tech', open: unusual }, h('summary', null, 'Technical details'),
        portRow,
        text('read_folder', 'Folder to read', 'Where new mail arrives, usually INBOX.', { placeholder: 'INBOX' }),
        text('trusted_authserv_id', 'Mail server whose sender check counts', 'Optional. Left empty, Archive believes the topmost sender check on each message. Set it to believe only this server: the first word of the Authentication-Results header.'),
      ),
    ]),
    sgroup('Trust', '', [
      srow('Turn away forged senders', toggle(f.require_authenticated_sender, 'Turn away forged senders', (v) => { f.require_authenticated_sender = v; bar.mark(); }),
        'Files a message only when your mail provider confirms who sent it (SPF, DKIM or DMARC). Turn off only if it adds no such results.', 'inline'),
    ]),
    skipped.length ? sgroup('Recently skipped', 'Mail from the last 7 days that was not filed. Mail still held for you is under Activity.', skipped.map((x) => h('div', { class: 'rule mail-skipped' },
      h('div', { class: 'body' }, x.subject || '(no subject)', h('div', { class: 's' }, `${x.from} · ${when(x.at)} · ${x.outcome}`))))
      .concat(m.recent_skipped_more ? h('div', { class: 'rule t2' }, `${m.recent_skipped_more} more not shown.`) : [])) : '');
}
