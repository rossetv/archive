import { h, radios } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { midSentence, when, plural, say, holdHere, srow, sgroup, head, status, input, select, toggle, savebar, reload } from './ui.js';
import { secretRow } from './secret.js';
import { step, note } from './connect.js';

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
    kind: m.kind, region: m.region, bucket: m.bucket, folder: m.folder, access_key_id: m.access_key_id,
    server: m.server, port: m.port || PORTS[m.security || 'tls'], security: m.security || 'tls', interval_minutes: m.interval_minutes || 10, login: m.login, accept_for: m.accept_for, ses_accept_for: m.ses_accept_for, read_folder: m.read_folder, processed_folder: m.processed_folder,
    require_authenticated_sender: m.require_authenticated_sender, trusted_authserv_id: m.trusted_authserv_id,
  };
  const senders = m.senders.map((x) => ({ address: x.address, user_id: x.user.id, name: x.user.name }));
  // A saved secret is for the server, or the bucket and region, it was saved with: saving others without one removes it.
  const password = secretRow(ctx, {
    label: 'Password', noun: 'password', dialogTitle: 'Set the mailbox password', field: 'New password', button: 'Use this password', saved: m.password,
    hint: 'Never shown again. iCloud, Gmail and most providers want an app password, made in your account’s security settings (Gmail: turn on 2-Step Verification first). Outlook.com and Microsoft 365 mailboxes don’t work: they need a sign-in Archive doesn’t support.',
    moved: () => (f.server.trim() !== m.server ? `New server: enter the password again. The saved one is only for ${m.server} and is removed when you save.` : ''),
    onchange: () => bar.mark(),
  });
  const secretKey = secretRow(ctx, {
    label: 'Secret access key', noun: 'secret access key', dialogTitle: 'Set the secret access key', field: 'Secret access key', button: 'Use this key', saved: m.secret_key,
    hint: 'AWS shows it once, when you make the key. Archive never shows it again.',
    moved: () => {
      const again = (what) => `New ${what}: enter the secret access key again. The saved one is only for ${m.bucket}`;
      if (f.bucket.trim() !== m.bucket) return `${again('bucket')} and is removed when you save.`;
      return f.region.trim() !== m.region ? `${again('region')} in ${m.region} and is removed when you save.` : '';
    },
    onchange: () => bar.mark(),
  });
  // Only the chosen kind's fields go: the server leaves the other's as they are, so they are no change to save.
  const values = () => {
    const ses = f.kind === 'ses';
    const own = ses ? ['region', 'bucket', 'folder', 'access_key_id'] : ['server', 'security', 'login', 'read_folder', 'processed_folder', 'trusted_authserv_id'];
    const body = {
      ...Object.fromEntries(['kind', 'require_authenticated_sender', ...own].map((k) => [k, f[k]])),
      accept_for: ses ? f.ses_accept_for : f.accept_for,
      version: m.version, interval_minutes: Number(f.interval_minutes) || 10,
      senders: senders.filter((x) => x.address.trim()).map((x) => ({ address: x.address.trim(), user_id: x.user_id })),
    };
    if (!ses) body.port = Number(f.port) || PORTS[f.security];
    const secret = (ses ? secretKey : password).value();
    if (secret !== undefined) body[ses ? 'secret_key' : 'password'] = secret;
    return body;
  };
  // The banner and the health pill say how the inbox is doing, which the calls here change.
  // Never waited for: an answer that does not come must not hold the page.
  const refresh = () => { ctx.refreshMe().catch(() => {}); };
  let saved; // the form as it opened, to tell whether a test has anything new to try
  const bar = savebar(ctx, async () => {
    await api.put('/api/settings/mail', values());
    refresh();
  }, () => reload(ctx), values);
  const text = (key, label, hint, attrs) => srow(label, input({ value: f[key], 'aria-label': label, oninput: (e) => { f[key] = e.target.value; bar.mark(); }, ...attrs }), hint);

  // What the top line says of the saved inbox, as last read.
  const stateOf = (now) => {
    const s = now.status;
    const checked = now.last_check_at ? ` · last checked ${midSentence(now.last_check_at)}` : '';
    const ses = now.kind === 'ses';
    if ((ses ? now.secret_key : now.password).needs_reentry) return status('bad', `The saved ${ses ? 'secret access key' : 'password'} can’t be read any more. Enter it again to start checking.`);
    if (!(ses ? now.bucket && now.region && now.access_key_id : now.server)) return status('', 'Not set up yet.');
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
    result.replaceChildren(status('busy', `Checking the ${m.kind === 'ses' ? 'inbox' : 'mailbox'}…`));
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
  const serverRow = text('server', 'Server', 'Your provider’s incoming (IMAP) server: imap.mail.me.com for iCloud, imap.gmail.com for Gmail, imap.fastmail.com for Fastmail.', { placeholder: 'imap.example.com' });
  serverRow.addEventListener('input', password.draw);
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

  const securityRow = srow('Security', select([['tls', 'TLS'], ['starttls', 'STARTTLS'], ['none', 'None (not secure)']], f.security, {
    'aria-label': 'Security', onchange: (e) => {
      // A port that is nobody's usual one was chosen on purpose.
      if (!f.port || Object.values(PORTS).includes(Number(f.port))) {
        f.port = PORTS[e.target.value];
        portRow.querySelector('input').value = f.port;
      }
      f.security = e.target.value;
      bar.mark();
    },
  }), 'Use what your provider says, usually TLS.');
  const intervalRow = text('interval_minutes', 'Check every (minutes)', 'Between 5 and 1440.', { type: 'number', inputmode: 'numeric', min: '5', max: '1440', class: 'field compact narrow' });
  const acceptRow = (key, placeholder) => text(key, 'Addresses to accept', 'The address people send documents to. Separate several with commas.', { placeholder });
  const mailboxRows = [
    serverRow,
    securityRow,
    intervalRow,
    text('login', 'Email address or login', 'Usually the full email address of the mailbox.'),
    password.row,
    acceptRow('accept_for', 'docs@example.com'),
    text('processed_folder', 'Move processed mail to', 'Leave empty to keep it in “Folder to read”. Archive remembers what it has read either way.'),
    h('details', { class: 'tech', open: unusual }, h('summary', null, 'Technical details'),
      portRow,
      text('read_folder', 'Folder to read', 'Where new mail arrives, usually INBOX.', { placeholder: 'INBOX' }),
      text('trusted_authserv_id', 'Mail server whose sender check counts', 'Optional. Left empty, Archive believes the topmost sender check on each message. Set it to believe only this server: the first word of the Authentication-Results header.'),
    ),
  ];

  const typed = { spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off' };
  const regionRow = text('region', 'AWS region', 'Where you made the stack, in AWS’s short form: eu-west-1 is Ireland.', { ...typed, placeholder: 'eu-west-1' });
  const bucketRow = text('bucket', 'Bucket', 'Where Amazon saves each message. Archive deletes it from there once it is dealt with.', { ...typed, placeholder: 'example-archive-inbox' });
  regionRow.addEventListener('input', secretKey.draw);
  bucketRow.addEventListener('input', secretKey.draw);
  const amazonRows = [
    h('details', { class: 'how', open: !(m.kind === 'ses' && m.bucket) }, h('summary', null, 'Set up the inbox in AWS'),
      step(1, 'Download the template. It makes what Archive needs in your AWS account.',
        note('A private bucket for the messages, a mail rule that saves them there, and a user that can reach nothing else.'),
        h('div', { class: 'value' }, h('div', null, h('a', { class: 'btn small', href: '/archive-inbox.yaml', download: true }, icon('download', 's'), 'Download the template')))),
      step(2, 'In AWS, pick a region where Amazon SES can receive mail, such as Ireland. Open CloudFormation, choose Create stack and upload the template. Before you create it, tick that it may create IAM resources.',
        note('Address: where people will send documents, such as docs@inbox.example.com. Use a new subdomain, so the mail you have at example.com is not touched. The stack fails if Amazon SES in this region already has the domain of that address (here inbox.example.com).'),
        note('ExistingRuleSet: leave it empty. Only if Amazon SES already receives mail for you, give the name of its active rule set.')),
      step(3, 'When the stack is ready, open its Outputs. Add Dns1 to Dns4 as records where you manage your domain.',
        note('Dns1 brings the mail to Amazon, the others prove the domain is yours. AWS often sees them within minutes, but it can take a few hours.')),
      step(4, 'Open Amazon SES, then Email receiving, and set the rule set named after your stack as active.',
        note('Skip this if you filled in ExistingRuleSet.')),
      step(5, 'Open IAM, then Users, and choose the user named in the Outputs. Under Security credentials, create an access key.',
        note('AWS shows the secret access key only once. Keep that page open until you have entered it here.')),
      step(6, 'Fill in the fields below: Region, Bucket and Folder from the Outputs, and the access key you just made. Under Addresses to accept, put the Address you gave in step 2. Then test and save.'),
      step(7, 'Try it: send a PDF to your new address from one listed under Who may send in, wait a minute and press Check now.')),
    regionRow,
    bucketRow,
    text('folder', 'Folder in the bucket', 'Optional. Leave empty if the messages are not in a folder.', { ...typed, placeholder: 'inbox/' }),
    text('access_key_id', 'Access key ID', 'Of the access key you made for the user in the Outputs. Not your own AWS sign-in.', { ...typed, class: 'field compact mono', placeholder: 'AKIA…' }),
    secretKey.row,
    intervalRow,
    acceptRow('ses_accept_for', 'docs@inbox.example.com'),
  ];

  const page = head('Email inbox', ' ');
  const stateRow = srow('Mailbox', state, '', 'mail-status');
  const forgedRow = srow('Turn away forged senders', toggle(f.require_authenticated_sender, 'Turn away forged senders', (v) => { f.require_authenticated_sender = v; bar.mark(); }), ' ', 'inline');
  const kindRows = h('div', { class: 'kind' });
  const choice = (kind, title, sub) => h('button', {
    type: 'button', class: 'choice', role: 'radio', 'data-kind': kind,
    onclick: () => {
      f.kind = kind;
      // What a test or a check last answered was about the other kind.
      result.replaceChildren();
      drawKind();
      bar.mark();
    },
  }, h('span', { class: 'radio' }), h('span', null, h('span', { class: 't' }, title), h('span', { class: 's' }, sub)));
  const choices = h('div', { class: 'choices pad', role: 'radiogroup', 'aria-label': 'Kind of inbox' },
    choice('imap', 'Mailbox (IMAP)', 'An ordinary mailbox, such as iCloud, Gmail or Fastmail. The quickest to set up.'),
    choice('ses', 'Amazon SES', 'An address at your own domain, received by your own AWS account. You need both.'));
  const paintChoices = radios(choices);
  // Everything that reads differently for the kind chosen, saved or not.
  const drawKind = () => {
    const ses = f.kind === 'ses';
    page.querySelector('.sub').textContent = `Archive reads attachments from this ${ses ? 'inbox' : 'mailbox'}. Mail from anyone not listed under Who may send in is held for you.`;
    // The status is the saved inbox's. With none saved there is nothing to credit, so the pick names the row.
    const stated = (m.kind === 'ses' ? m.bucket : m.server) ? m.kind : f.kind;
    stateRow.querySelector('.head span').textContent = stated === 'ses' ? 'Inbox' : 'Mailbox';
    forgedRow.querySelector('.hint').textContent = ses ? 'Files a message only when Amazon confirms who sent it (SPF, DKIM or DMARC).'
      : 'Files a message only when your mail provider confirms who sent it (SPF, DKIM or DMARC). Turn off only if it adds no such results.';
    for (const b of choices.children) b.setAttribute('aria-checked', String(b.dataset.kind === f.kind));
    paintChoices();
    kindRows.replaceChildren(...(ses ? amazonRows : mailboxRows));
  };
  drawKind();

  saved = JSON.stringify(values());

  c.append(page,
    sgroup('Status', '', [
      stateRow,
      srow('', [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
        result.replaceChildren();
        const typed = values();
        // Picking the other kind meanwhile makes the answer one about the inbox no longer shown.
        const show = (tone, message) => { if (f.kind === typed.kind) result.append(status(tone, message)); };
        try { const r = await api.post('/api/settings/mail/test', JSON.stringify(typed) === saved ? undefined : typed); show(r.ok ? 'ok' : 'bad', r.message); } catch (err) { show('bad', err.message); }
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
    sgroup('Connection', '', [choices, kindRows]),
    sgroup('Trust', '', forgedRow),
    skipped.length ? sgroup('Recently skipped', 'Mail from the last 7 days that was not filed. Mail still held for you is under Activity.', skipped.map((x) => h('div', { class: 'rule mail-skipped' },
      h('div', { class: 'body' }, x.subject || '(no subject)', h('div', { class: 's' }, `${x.from} · ${when(x.at)} · ${x.outcome}`))))
      .concat(m.recent_skipped_more ? h('div', { class: 'rule t2' }, `${m.recent_skipped_more} more not shown.`) : [])) : '',
    sgroup('Confirmation emails', '', srow('An email once a document is filed', [
      h('span', { class: 't2' }, m.confirmations ? 'On' : 'Off'),
      h('a', { class: 'btn small', href: '#/settings/confirmations' }, m.confirmations ? 'Change' : 'Set up'),
    ], '', 'inline')));
}
