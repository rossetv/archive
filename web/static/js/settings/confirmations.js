import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { midSentence, srow, sgroup, head, status, input, select, toggle, savebar, reload } from './ui.js';
import { secretRow } from './secret.js';
import { step, note } from './connect.js';

const PORTS = { tls: 465, starttls: 587, none: 25 };

export async function confirmations(c, ctx) {
  const m = await api.get('/api/settings/confirmations');
  const me = ctx.me().user.email;
  const f = { on: m.on, server: m.server, port: m.port || PORTS[m.security], security: m.security, login: m.login, from: m.from };
  const values = () => {
    const body = { ...f, port: Number(f.port) || PORTS[f.security], version: m.version };
    const password = secret.value();
    if (password !== undefined) body.password = password;
    return body;
  };
  const text = (key, label, hint, attrs) => srow(label, input({ value: f[key], 'aria-label': label, autocomplete: 'off', spellcheck: 'false', oninput: (e) => { f[key] = e.target.value; bar.mark(); }, ...attrs }), hint);

  const secret = secretRow(ctx, {
    label: 'Password', noun: 'password', dialogTitle: 'Set the sending password', field: 'New password', button: 'Use this password',
    saved: m.password,
    hint: 'Never shown again. Gmail, iCloud and Fastmail want an app password, made in your account’s security settings.',
    moved: () => (f.server.trim() !== m.server ? `New server: enter the password again. The saved one is only for ${m.server} and is removed when you save.` : ''),
    onchange: () => bar.mark(),
  });
  // The dot in the list of settings and the banner follow what a save or a test changes.
  const refresh = () => { ctx.refreshMe().catch(() => {}); };
  const bar = savebar(ctx, async () => {
    await api.put('/api/settings/confirmations', values());
    refresh();
  }, () => reload(ctx), values);
  const serverRow = text('server', 'Server', 'Your provider’s outgoing (SMTP) server: smtp.gmail.com for Gmail, smtp.fastmail.com for Fastmail, email-smtp.eu-west-1.amazonaws.com for Amazon SES in Ireland.', { placeholder: 'smtp.example.com' });
  serverRow.addEventListener('input', secret.draw);
  const portRow = text('port', 'Port', 'Follows the security choice. Change it only if your provider says so.', { type: 'number', inputmode: 'numeric', class: 'field compact narrow' });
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

  const problem = m.on && m.problem && srow('Last problem', status('bad', `Not sent ${midSentence(m.problem.at)} · ${m.problem.message}`), 'This goes once an email, or a test of the saved settings, gets through.', 'mail-status');
  const result = h('span', { role: 'status' });
  const saved = JSON.stringify(values());
  const test = (button) => busy(button, async () => {
    result.replaceChildren();
    const typed = values();
    try {
      const r = await api.post('/api/settings/confirmations/test', JSON.stringify(typed) === saved ? undefined : typed);
      result.append(status(r.ok ? 'ok' : 'bad', r.message));
    } catch (err) { result.append(status('bad', err.message)); }
    refresh();
    // A test of the saved settings that got through ends the last problem.
    if (problem) api.get('/api/settings/confirmations').then((now) => { if (!now.problem) problem.remove(); }).catch(() => {});
  });

  const server = sgroup('Sending server', 'Archive sends through your own email provider. It need not be the one your inbox is with.', [
    h('details', { class: 'how' }, h('summary', null, 'Using Amazon SES?'),
      step(1, 'In AWS, open Amazon SES, then SMTP settings, and choose Create SMTP credentials.',
        note('The user name and password it shows are the login and password below. They are not the access key of your inbox.')),
      step(2, 'Copy the SMTP endpoint from the same page into Server.'),
      step(3, `New AWS accounts can only send to addresses they have verified. Under Identities, add the address of everyone who is to get these emails.`,
        note('Or ask AWS for production access, and Archive can write to everyone.'),
        note('The address you send from has to be verified too. If your inbox is with Amazon SES in the same region, every address at its domain already is.'))),
    serverRow,
    securityRow,
    portRow,
    text('login', 'Login', 'Usually your full email address. For Amazon SES, the SMTP user name.'),
    secret.row,
    text('from', 'Send from', 'The address the emails come from. It has to be one your provider lets you send as.', { type: 'email', placeholder: 'archive@example.com' }),
    srow('Try it', [h('button', { type: 'button', class: 'btn small', onclick: (e) => test(e.currentTarget) }, 'Send me a test'), result],
      `Goes to ${me}, with what is on this page, saved or not.`, 'mail-status'),
  ]);
  server.hidden = !f.on;

  // The emails link to the documents, so without a public address there is nothing to switch.
  const address = m.public_address;
  c.append(head('Confirmation emails', 'Archive tells you what became of a message sent to the email inbox. It writes to the Archive user the documents are filed as, never to the sender.'),
    sgroup('Confirmations', '', [
      !address && h('div', { class: ['callout', m.on && 'bad'] }, icon('warning'), h('div', null,
        h('strong', null, 'Set Archive’s public address first'),
        h('p', { class: 'fn t2' }, 'The emails link to your documents, so Archive has to know where people reach it.'),
        h('div', { class: 'c-actions' }, h('a', { class: 'btn small', href: '#/settings/signin' }, 'Open Sign-in')))),
      srow('Send confirmation emails', address ? toggle(f.on, 'Send confirmation emails', (v) => {
        f.on = v;
        // Changes to the server stay in sight, since saving applies them although the switch is off.
        server.hidden = !v && JSON.stringify({ ...values(), on: m.on }) === saved;
        bar.mark();
      })
        : h('span', { class: 't2' }, m.on ? 'Paused' : 'Off'), 'One email for each message, once its documents are filed, or to say that it held nothing Archive can file.', 'inline'),
      problem,
    ]),
    server);
}
