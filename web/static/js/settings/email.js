import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { date, when, plural, srow, sgroup, head, status, input, select, toggle, dialog, savebar, reload } from './ui.js';

export async function email(c, ctx) {
  const m = await api.get('/api/settings/mail');
  let people = [];
  if (ctx.can('manage_users')) people = (await api.get('/api/users')).users.filter((p) => !p.invited);
  const f = {
    server: m.server, port: m.port || 993, security: m.security || 'tls', interval_minutes: m.interval_minutes || 10, login: m.login, accept_for: m.accept_for, read_folder: m.read_folder, processed_folder: m.processed_folder,
    require_authenticated_sender: m.require_authenticated_sender, trusted_authserv_id: m.trusted_authserv_id,
  };
  let secret; // undefined keeps the saved password, null removes it, a string replaces it
  const senders = m.senders.map((x) => ({ address: x.address, user_id: x.user.id, name: x.user.name }));
  const bar = savebar(ctx, async () => {
    const body = { ...f, port: Number(f.port) || 993, interval_minutes: Number(f.interval_minutes) || 10, senders: senders.filter((x) => x.address.trim()).map((x) => ({ address: x.address.trim(), user_id: x.user_id })) };
    if (secret !== undefined) body.password = secret;
    await api.put('/api/settings/mail', body);
    reload(ctx);
  }, () => reload(ctx));
  const text = (key, label, hint, attrs) => srow(label, input({ value: f[key], 'aria-label': label, oninput: (e) => { f[key] = e.target.value; bar.mark(); }, ...attrs }), hint);

  const s = m.status;
  const checked = m.last_check_at ? ` · last checked ${when(m.last_check_at)}` : '';
  let state;
  if (m.password.needs_reentry) state = status('bad', 'The saved password can’t be read any more. Enter it again to start checking.');
  else if (!m.server) state = status('', 'Not set up yet.');
  else if (s.state === 'error') state = status('bad', `${s.message || 'Can’t connect.'}${checked}`);
  else if (s.state === 'ok' && m.last_check_at) state = status('ok', `Connected${checked} · ${s.message || `${plural(s.messages_today, 'message', 'messages')} read today`}`);
  else state = status('', 'Not checked yet.');
  const result = h('span', { role: 'status' });
  const passwordRow = h('div', { class: 'srow' });
  const drawPassword = () => {
    const word = secret === undefined ? (m.password.set ? `Saved ${date(m.password.set_at)}` : 'No password saved') : secret === null ? 'Will be removed when you save' : 'Will be replaced when you save';
    passwordRow.replaceChildren(h('div', { class: 'head' }, h('span', null, 'Password')),
      h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, word)),
        h('button', { type: 'button', class: 'btn small', onclick: () => dialog(ctx, { title: 'Set the mailbox password', desc: 'It is stored encrypted and never shown again.' }, (close) => {
          const pw = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', 'aria-label': 'Password' });
          return { body: [h('label', null, h('span', { class: 'label' }, 'New password'), pw)], foot: [
            h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'),
            h('button', { type: 'button', class: 'btn primary', onclick: () => { if (pw.value) { secret = pw.value; bar.mark(); drawPassword(); close(); } } }, 'Use this password')] };
        }) }, m.password.set ? 'Replace' : 'Set'),
        m.password.set && secret !== null && h('button', { type: 'button', class: 'btn ghost small', onclick: () => { secret = null; bar.mark(); drawPassword(); } }, 'Remove')),
      h('p', { class: 'hint' }, m.password.needs_reentry ? 'It needs to be entered again.' : 'Never shown again. Replace it if your provider asked for an app password.'));
  };
  drawPassword();

  const drawSenders = () => {
    wrap.replaceChildren(h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, h('th', null, 'Sender address'), h('th', null, 'Files as'), h('th'))),
      h('tbody', null, senders.length ? senders.map((x, i) => h('tr', null,
        h('td', null, input({ class: 'field compact mono', value: x.address, 'aria-label': 'Sender address', oninput: (e) => { x.address = e.target.value; bar.mark(); } })),
        h('td', null, people.length ? select(people.map((p) => [p.id, p.name]), x.user_id, { 'aria-label': 'Files as', onchange: (e) => { x.user_id = Number(e.target.value); bar.mark(); } }) : h('span', { class: 't2' }, x.name)),
        h('td', { class: 'num' }, h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Remove ${x.address}`, onclick: () => { senders.splice(i, 1); bar.mark(); drawSenders(); } }, icon('close', 's'))))) :
        h('tr', null, h('td', { class: 't2', colspan: '3' }, 'No one is allowed yet, so all mail is held.')))));
  };
  const wrap = h('div');
  const skipped = m.recent_skipped || [];
  drawSenders();

  c.append(head('Email inbox', 'Archive reads attachments from this mailbox. Mail from senders not on the allow-list is held for you.'),
    sgroup('Connection', '', [
      srow('Status', state),
      srow('', [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
        result.replaceChildren();
        try { const r = await api.post('/api/settings/mail/test'); result.append(status(r.ok ? 'ok' : 'bad', r.message)); } catch (err) { result.append(status('bad', err.message)); }
      }) }, icon('refresh', 's'), 'Test connection'),
      h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
        result.replaceChildren();
        try { await api.post('/api/settings/mail/poll'); result.append(status('ok', 'Checking the mailbox now.')); } catch (err) { result.append(status('bad', err.message)); }
      }) }, 'Check now'), result], 'Tests the saved settings, so save first. Check now reads new mail without waiting for the next check.'),
      text('server', 'Server'),
      srow('Security', select([['tls', 'TLS'], ['starttls', 'STARTTLS'], ['none', 'None (not secure)']], f.security, {
        'aria-label': 'Security', onchange: (e) => { f.security = e.target.value; bar.mark(); },
      }), 'TLS usually uses port 993, STARTTLS 143.'),
      text('port', 'Port', '', { type: 'number', inputmode: 'numeric', class: 'field compact narrow' }),
      text('interval_minutes', 'Check every (minutes)', 'Between 5 and 1440.', { type: 'number', inputmode: 'numeric', min: '5', max: '1440', class: 'field compact narrow' }),
      text('login', 'Login'),
      passwordRow,
      text('accept_for', 'Accept mail for'),
      text('read_folder', 'Read folder'),
      text('processed_folder', 'Move processed mail to', 'Leave empty to keep it in the read folder. Archive remembers what it has read either way.'),
    ]),
    sgroup('Trust', '', [
      srow('Require authenticated sender', toggle(f.require_authenticated_sender, 'Require authenticated sender', (v) => { f.require_authenticated_sender = v; bar.mark(); }),
        'Only accept mail your mail server vouches for (SPF, DKIM or DMARC pass). Turn off only if your server adds no such results.', 'inline'),
      text('trusted_authserv_id', 'Trusted authserv-id', 'Optional. Left empty, Archive believes the topmost sender check on each message. Set it to believe only this server: the first word of the Authentication-Results header.'),
    ]),
    sgroup('Recently skipped', 'Mail from the last 7 days that was held, dropped or skipped.', skipped.length ? skipped.map((x) => h('div', { class: 'rule' },
      h('div', { class: 'body' }, x.subject || '(no subject)', h('div', { class: 's' }, `${x.from} · ${when(x.at)} · ${x.outcome}`)))) : h('div', { class: 'rule t2' }, 'Nothing skipped.')),
    sgroup('Who may send in', 'Each address files as an Archive user, with that person’s collections and permissions. Use *@example.com for everyone at a domain.', wrap,
      h('button', { type: 'button', class: 'btn small', disabled: !people.length && !senders.length, onclick: () => {
        senders.push({ address: '', user_id: (people[0] || { id: 0 }).id, name: '' });
        bar.mark(); drawSenders(); wrap.querySelector('tbody tr:last-child input')?.focus();
      } }, icon('plus', 's'), 'Add sender')));
}
