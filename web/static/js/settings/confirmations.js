// The emails that say what was filed: their switch on the Email panel, and the page that sets how they are sent.
import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { midSentence, say } from './ui.js';
import * as parts from './parts.js';
import { saveNow, serverForm } from './save.js';
import { secretField } from './secret.js';
import { step, note } from './connect.js';

const PORTS = { tls: 465, starttls: 587, none: 25 };
const said = (...text) => h('p', { class: 'sb-said' }, ...text);
const failed = (problem) => `Not sent ${midSentence(problem.at)} · ${problem.message}`;

// data.conf is kept up to date as things are saved and tested. toSend(wantOn) turns to the page below.
export function confirmations(p, data, toSend) {
  const toggle = parts.toggle('Email us once it’s filed', data.conf.on, async (on) => {
    const c = data.conf;
    // Nothing can be sent yet, so say how first; the switch goes on once that is saved.
    if (on && (!c.server || !c.from)) {
      toggle.set(false);
      toSend(true);
      return;
    }
    const done = (answer) => {
      data.conf = answer;
      if (p.open) draw();
    };
    await saveNow(p, 'confirmations', (copy) => { copy.on = on; }, { done, undo: () => toggle.set(!on) });
  });

  function test(button) {
    return busy(button, async () => {
      line.textContent = '';
      let result;
      try {
        result = await api.post('/api/settings/confirmations/test');
      } catch (e) {
        result = { ok: false, message: e.message };
      }
      if (!p.open || !button.isConnected) return;
      if (!result.ok) {
        line.textContent = result.message;
        say(result.message);
      } else {
        button.textContent = result.message;
        say(result.message);
        setTimeout(() => { button.textContent = 'Send me a test'; }, 2600);
      }
      // A test of the saved settings that got through ends the last problem.
      const now = await api.get('/api/settings/confirmations').catch(() => null);
      if (!now) return;
      data.conf = now;
      if (!now.problem) below.querySelector('.problem')?.remove();
      p.changed('email');
    });
  }

  const line = h('p', { class: 'warn-line', role: 'alert' });
  const below = h('div', { class: 'reply' });
  function draw() {
    const c = data.conf;
    toggle.set(c.on);
    toggle.disabled = !c.public_address;
    const change = () => toSend(false);
    let body = null;
    if (!c.public_address) {
      body = said(c.on ? 'Paused. ' : '', 'The emails link to your documents, so Archive needs its address first. ',
        parts.textButton('Set it', () => p.go('signin', 'address')));
    } else if (c.on || (c.server && c.from)) {
      body = [
        c.on && c.problem && h('p', { class: 'sb-said problem bad' }, failed(c.problem), h('small', null, 'This goes once an email, or a test, gets through.')),
        c.server && c.from
          ? said(c.on ? `Sent from ${c.from}.` : `Set up to send from ${c.from}.`,' ', parts.textButton('Send me a test', (e) => test(e.currentTarget)), parts.textButton('Change how they’re sent', change))
          : said('Say how they are sent, and they start. ', parts.textButton('Set it up', () => toSend(true))),
      ];
    }
    below.replaceChildren(...[body, line].flat().filter(Boolean));
  }
  draw();
  return { row: h('div', null, parts.switchRow('Email us once it’s filed', 'To the person it’s filed as, never back to the sender.', toggle), below), draw };
}

// wantOn: the emails were asked for, so saving these settings starts them. done() is told the server's answer.
export function sendingPage(p, data, wantOn, done) {
  const c = data.conf;
  const field = (label, value, hint, attrs) => {
    const input = h('input', { class: 'field', value, 'aria-label': label, autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', ...attrs });
    return { input, el: parts.labelled(label, input, hint) };
  };
  const from = field('They come from', c.from, 'One your provider lets you send as, and not one the inbox accepts.', { type: 'email', placeholder: 'archive@example.com' });
  const server = field('Server', c.server, 'smtp.gmail.com, smtp.fastmail.com', { placeholder: 'smtp.example.com' });
  const login = field('Login', c.login, 'Usually your full email address.');
  const port = field('Port', String(c.port || PORTS[c.security]), '', { inputmode: 'numeric' });
  const moved = () => (server.input.value.trim() !== c.server && c.server
    ? `New server: enter the password again. The saved one is only for ${c.server} and is removed when you save.` : '');
  const password = secretField({ label: 'App password', saved: c.password, moved, hint: 'Not your own password: an app password, made in your mail account’s security settings.' });
  server.input.addEventListener('input', password.check);
  const security = parts.menu('Security', [['tls', 'TLS'], ['starttls', 'STARTTLS'], ['none', 'None (not secure)']], c.security, (v) => {
    // A port that is nobody's usual one was chosen on purpose.
    if (!port.input.value || Object.values(PORTS).includes(Number(port.input.value))) port.input.value = String(PORTS[v]);
  }, '', { form: true });
  const ses = parts.fold('Using Amazon SES?',
    step(1, 'In AWS, open Amazon SES, then SMTP settings, and choose Create SMTP credentials.',
      note('The user name and password it shows are the login and password here. They are not the access key of your inbox.')),
    step(2, 'Copy the SMTP endpoint from the same page into Server.'),
    step(3, 'New AWS accounts can only send to addresses they have verified. Under Identities, add the address of everyone who is to get these emails.',
      note('Or ask AWS for production access, and Archive can write to everyone.'),
      note('The address you send from has to be verified too. If your inbox is with Amazon SES in the same region, every address at its domain already is.')));
  ses.classList.add('wide', 'how');
  const form = h('div', { class: 'form' }, from.el, server.el, login.el, password.el, parts.labelled('Security', security), port.el, ses);

  const me = p.ctx.me().user.email;
  const inbox = () => String((data.mail.kind === 'ses' ? data.mail.ses_accept_for : data.mail.accept_for) || '').toLowerCase().split(/[\s,;]+/);
  const bar = serverForm(p, 'confirmations', {
    fields: (copy) => {
      copy.server = server.input.value.trim();
      copy.login = login.input.value.trim();
      copy.from = from.input.value.trim();
      copy.security = security.value;
      copy.port = Number(port.input.value) || PORTS[security.value];
      if (wantOn) copy.on = true;
      const secret = password.value();
      if (secret !== undefined) copy.password = secret;
      if (copy.on && (!copy.server || !copy.from)) return { missing: 'Enter the server and the address to send from.', at: copy.server ? from.input : server.input };
      if (inbox().includes(copy.from.toLowerCase()) && copy.from) return { missing: 'Choose another address: the inbox accepts this one.', at: from.input };
      return {};
    },
    test: (body) => api.post('/api/settings/confirmations/test', body),
    anyway: () => true,
    ask: (result, { anyway }) => (moved() && password.value() === undefined && c.password.set ? {
      title: 'Save without the password?',
      text: `The saved one is only for ${c.server} and is removed. Archive cannot sign in until a new one is typed.`,
      yes: anyway ? 'Save anyway' : 'Save', no: 'Cancel', danger: true,
    } : undefined),
    put: (body) => api.put('/api/settings/confirmations', body).then((answer) => {
      password.reset();
      return answer;
    }),
    label: 'Send me a test and save', busy: `Sending to ${me}…`, done: 'Sent, and saved.',
    then: (answer) => {
      data.conf = answer;
      p.back();
      done();
    },
  });
  // A saved password that is to be removed is not told by any field.
  p.dirty(() => password.value() === null);
  return [h('h3', { class: 'big' }, 'How are the confirmation emails sent?'), form, bar];
}
