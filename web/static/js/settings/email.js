// Email: the tile with the last letter in its box, and the panel that says who may send and where the post arrives.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { face, letter, letterbox } from '../art.js';
import { label, valueText } from '../attributes.js';
import { shortName } from '../names.js';
import { midSentence, plural, say, when } from './ui.js';
import * as parts from './parts.js';
import * as reads from './reads.js';
import { saveNow, serverForm } from './save.js';
import { secretField } from './secret.js';
import { confirmations, sendingPage } from './confirmations.js';
import { step, note } from './connect.js';

const SERVERS = { iCloud: 'imap.mail.me.com', Gmail: 'imap.gmail.com', Fastmail: 'imap.fastmail.com', Another: '' };
const PORTS = { tls: 993, starttls: 143, none: 143 };
const WAIT_MS = 90_000;

const sleep = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });
// Everybody who may be named: the users, where this person may read them, and those who may send.
const namesOf = (data) => [...data.people, ...data.mail.senders.map((s) => s.user)].map((u) => u.name);
const providerOf = (server) => Object.keys(SERVERS).find((k) => SERVERS[k] && SERVERS[k] === server) || 'Another';
const addresses = (m) => String((m.kind === 'ses' ? m.ses_accept_for : m.accept_for) || '').split(/[\s,;]+/).filter(Boolean).join(', ');
const sentence = (text) => (/[.!?…]$/.test(text) ? text : `${text}.`);

// How the saved inbox is doing.
function health(m) {
  const ses = m.kind === 'ses';
  const set = Boolean(ses ? m.bucket && m.region && m.access_key_id : m.server);
  const secret = ses ? m.secret_key : m.password;
  const needs = Boolean(set && secret.needs_reentry);
  const failing = needs || (set && m.status.state === 'error');
  const noun = ses ? 'secret access key' : 'password';
  const title = needs ? `The saved ${noun} can’t be read any more.` : sentence(m.status.message || 'Can’t connect.');
  return { ses, set, needs, failing, title, noun, credential: needs || /password|login|access key|secret/i.test(m.status.message || '') };
}

/* ---------- the letter, and looking for a new one ---------- */

const shaped = (ctx, l) => l && {
  from: l.sender?.name || '',
  title: l.title,
  lines: l.lines.map((v) => {
    if (v.kind === 'text') return v.text;
    const name = label(ctx, v.key);
    return `${name} ${v.account ? v.account.id : valueText(v)}`.trim();
  }),
};

// One check at a time, told to every letterbox on the screen.
let looking = null;
let answered = '';
const watchers = new Set();

async function look(ctx, before) {
  const { status } = await api.get('/api/settings/mail');
  const begun = status.checks_begun || 0;
  await api.post('/api/settings/mail/poll');
  const until = Date.now() + WAIT_MS;
  let mail;
  do {
    await sleep(1000);
    mail = await reads.mail();
    if ((mail.status.checks_done || 0) > begun) break;
    mail = null;
  } while (Date.now() < until);
  if (!mail) return { late: true };
  let got = await reads.letter();
  while (got.reading && Date.now() < until) {
    await sleep(2000);
    got = await reads.letter();
  }
  const fresh = got.letter && got.letter.id !== before;
  const read = mail.status.read || (fresh ? 1 : 0);
  let text;
  if (got.reading && !fresh) text = 'Still looking. Come back in a few minutes.';
  // A fault is told where the fault stands, which is too long for the button.
  else if (mail.status.state === 'error') text = '';
  else if (read) text = plural(read, 'new letter', 'new letters');
  else text = ctx.me().all_collections && ctx.can('view') ? 'Nothing new' : 'Checked';
  return { mail, letter: got.letter, text, spoken: text || sentence(mail.status.message) };
}

function startLook(ctx, before) {
  if (looking) return;
  say('Checking for new post');
  answered = '';
  const tell = (result) => {
    for (const w of [...watchers]) if (w.el.isConnected) w.on(result); else watchers.delete(w);
  };
  looking = look(ctx, before).then((result) => {
    looking = null;
    answered = result.late ? 'Still looking. Come back in a few minutes.' : result.text;
    say(result.spoken || answered);
    tell(result);
    // The line at the top says what became of the inbox.
    ctx.refreshMe().catch(() => {});
    setTimeout(() => {
      answered = '';
      tell({});
    }, 4000);
  }, (e) => {
    looking = null;
    tell({ error: e.message });
  });
  tell({ started: true });
}

// The letterbox with its caption, and the Check now button. changed(data) after data has been read anew.
function letterPlace(ctx, data, { changed, failed }) {
  const box = letterbox(shaped(ctx, data.letter));
  const came = h('p', { class: 'came' });
  const button = parts.button('', () => startLook(ctx, data.letter?.id), '', 'refresh');
  let shown = data.letter?.id;

  const caption = () => {
    const l = data.letter;
    const set = health(data.mail).set;
    came.replaceChildren(...(l
      ? [h('b', null, l.title), h('span', null, `From ${shortName(l.by.name, namesOf(data))}, ${midSentence(l.when)} · in ${l.collection.name}`)]
      : [h('b', null, set ? 'Nothing has come in yet' : 'No letterbox yet'),
        h('span', null, set ? 'What you email to Archive shows here' : 'Give Archive a mailbox, and what you email to it is filed')]));
  };
  const press = () => {
    button.setAttribute('aria-disabled', String(Boolean(looking)));
    button.replaceChildren(icon('refresh', 's'), h('span', null, looking ? 'Checking…' : answered || 'Check now'));
    box.classList.toggle('art-waiting', Boolean(looking));
  };
  // The old letter drops into the slot, and the new one comes in.
  const post = () => {
    if (data.letter?.id === shown) return;
    shown = data.letter?.id;
    const show = () => box.querySelector('.art-mouth').replaceChildren(...(data.letter ? [letter(shaped(ctx, data.letter))] : []));
    if (matchMedia('(prefers-reduced-motion: reduce)').matches || !box.querySelector('.art-letter')) {
      show();
      return;
    }
    box.classList.add('art-taking');
    setTimeout(() => {
      show();
      box.classList.replace('art-taking', 'art-arriving');
      setTimeout(() => box.classList.remove('art-arriving'), 700);
    }, 700);
  };
  watchers.add({
    el: box,
    on(result) {
      press();
      if (result.error) failed(result.error, button);
      if (!result.mail) return;
      data.mail = result.mail;
      data.letter = result.letter;
      caption();
      post();
      changed();
    },
  });
  caption();
  press();
  return { box, came, button };
}

/* ---------- the tile ---------- */

export const tile = {
  open: 'Open Email',
  load: async (ctx) => {
    const [mail, got, users] = await Promise.all([reads.mail(), reads.letter(), ctx.can('manage_users') ? reads.users() : null]);
    return { mail, letter: got.letter, people: users?.users || [] };
  },
  draw(data, { ctx, open, state }) {
    const head = parts.part('head-line', () => {
      const m = data.mail;
      const now = health(m);
      const checked = m.last_check_at ? midSentence(m.last_check_at) : '';
      let side = null;
      if (now.failing) side = parts.aside('bad', checked ? `Last tried ${checked}` : 'Not coming in');
      else if (now.set) side = parts.aside(checked && 'ok', checked ? `Checked ${checked}` : 'Not checked yet');
      return parts.tileHead('Email', side);
    });
    const { box, came, button } = letterPlace(ctx, data, {
      changed: () => { head.draw(); foot.draw(); },
      failed: (message) => ctx.toast(message, { kind: 'bad' }),
    });
    const fault = (cls, title, text, act) => h('footer', null, h('p', { class: ['fault', cls] }, h('b', null, title), text && h('span', null, text)), act);
    const foot = parts.part('foot-line', () => {
      const m = data.mail;
      const now = health(m);
      if (!now.set) return h('footer', { class: 'centre' }, parts.button('Set up a mailbox', () => open('mailbox'), 'primary'));
      if (now.failing) {
        return fault('', now.title, 'New post waits there until it is right.',
          parts.button(now.credential ? 'Enter it again' : 'Change it', () => open(now.credential ? 'password' : 'mailbox'), 'primary'));
      }
      if (state.problem && state.problem.state === 'bad') {
        // Only the confirmation emails fail without the post being touched.
        const { key, summary } = state.problem;
        const secret = key !== 'confirmations' && /^Enter the .* again/.test(summary);
        return fault('', sentence(summary), key === 'confirmations' ? 'What you send in is filed all the same.' : '',
          parts.button(secret ? 'Enter it again' : 'See why', () => open(secret ? 'password' : key === 'confirmations' ? 'confirmations' : 'mailbox'), 'primary'));
      }
      if (!m.senders.length) return fault('todo', 'No one is allowed yet, so all mail is held.', '', parts.button('Say who', () => open(), 'primary'));
      const address = addresses(m);
      return h('footer', null, h('div', { class: 'sendto' }, h('span', null, 'Send documents to'), h('b', { title: address }, address || 'no address yet')),
        address && parts.copyButton(ctx, address), button);
    });
    return [head, box, came, foot];
  },
};

/* ---------- the panel ---------- */

export const panel = {
  title: 'Email', width: 1080, height: 730, styles: ['email'],
  async fill(p, arg) {
    const { ctx } = p;
    const me = ctx.me();
    const manages = ctx.can('manage_users');
    const [mail, conf, got, users] = await Promise.all([reads.mail(), reads.confirmations(), reads.letter(), manages ? reads.users() : null]);
    const data = { mail, conf, letter: got.letter, people: users?.users || [] };
    const people = users?.users.filter((u) => !u.invited) || [];
    // Unfiled mail belongs to no collection yet, so only someone who sees every file hears of it.
    const seesAll = me.all_collections && ctx.can('view');

    const toMailbox = async (focus) => {
      let typeSecret;
      const page = await p.turn('Email', () => {
        const made = mailboxPage(p, data, () => redraw());
        typeSecret = made.typeSecret;
        return made.nodes;
      });
      if (page && focus) typeSecret();
    };
    const toSend = (wantOn) => p.turn('Email', () => sendingPage(p, data, wantOn, () => reply.draw()));
    const reply = confirmations(p, data, toSend);
    const left = h('div', { class: 'thing' });
    const side = h('div', { class: 'side' });

    const { box, came, button } = letterPlace(ctx, data, {
      changed: () => {
        troubled();
        standing.draw();
        drawLeftOut();
        // On a phone what is wrong stands above the button that found it.
        trouble?.scrollIntoView({ block: 'nearest' });
      },
      failed: (message, at) => p.refuse(message, at),
    });
    let shownAddress;
    const address = h('div', { class: 'post' });
    const drawAddress = () => {
      const m = data.mail;
      const now = health(m);
      const text = now.set ? addresses(m) : '';
      if (text === shownAddress) return;
      shownAddress = text;
      address.replaceChildren(...[
        text && h('div', { class: 'address' }, h('span', null, 'Send or forward documents to'), h('b', { title: text }, text)),
        now.set && h('div', { class: 'acts centre' }, text && parts.copyButton(ctx, text, 'Copy address'), button),
      ].filter(Boolean));
    };
    // Drawn anew after a check, which may have left something out.
    let leftOut;
    const drawLeftOut = () => {
      const m = data.mail;
      const skipped = (seesAll && m.recent_skipped) || [];
      const open = Boolean(leftOut?.open);
      leftOut?.remove();
      leftOut = null;
      if (!skipped.length) return;
      leftOut = parts.fold(`${plural(skipped.length + (m.recent_skipped_more || 0), 'email', 'emails')} left out this week`,
        h('ul', null, skipped.map((x) => h('li', null, h('b', null, x.subject || '(no subject)'), h('span', null, `${x.from} · ${x.outcome} · ${when(x.at)}`))),
          m.recent_skipped_more ? h('li', null, h('span', null, `and ${m.recent_skipped_more} more`)) : null));
      leftOut.classList.add('skipped');
      leftOut.open = open;
      left.append(leftOut);
    };
    left.append(box, came, address);
    drawLeftOut();

    let trouble;
    const troubled = () => {
      trouble?.remove();
      trouble = null;
      const m = data.mail;
      const now = health(m);
      if (!now.failing) return;
      const where = now.ses ? 'Make a new access key in AWS' : `Make a new app password at ${providerOf(m.server) === 'Another' ? 'your provider' : providerOf(m.server)}`;
      const text = now.credential ? `No post comes in until it is entered again. ${where} and enter it here; what waits is then read.` : 'No post comes in until this is put right; what waits is then read.';
      trouble = parts.trouble(now.title, text, parts.button(now.credential ? 'Enter it' : 'Change it', () => toMailbox(now.credential), 'small'));
      side.prepend(trouble);
    };

    const senders = sendersSection(p, data, people);
    const forged = parts.toggle('Turn away forged senders', mail.require_authenticated_sender, async (on) => {
      await saveNow(p, 'mail', (copy) => { copy.require_authenticated_sender = on; }, { undo: () => forged.set(!on), done: (saved) => { data.mail = saved; } });
    });
    const standing = parts.part('standing', () => {
      const m = data.mail;
      const now = health(m);
      const change = parts.button(now.set ? 'Change' : 'Set it up', () => toMailbox(false), 'small');
      if (!now.set) return [icon('mail'), h('p', null, 'Archive has no mailbox yet.'), change];
      const provider = providerOf(m.server);
      const every = m.interval_minutes || 10;
      const words = now.ses ? `Archive collects post from Amazon every ${every} minutes.`
        : `Archive checks ${provider === 'Another' ? 'a mailbox' : `${provider === 'iCloud' ? 'an' : 'a'} ${provider} mailbox`} every ${every} minutes.`;
      const last = m.last_check_at && midSentence(m.last_check_at);
      const small = now.failing ? last && `Last tried ${last}`
        : [seesAll && m.status.messages_today > 0 && `${m.status.messages_today} read today`, m.status.state === 'ok' && m.status.message].filter(Boolean).join(' · ')
          || (!last && 'Not checked yet');
      return [icon('mail'), h('p', null, words, small && h('small', null, small)), change];
    });
    side.append(
      h('section', null, h('h3', { class: 'big' }, 'Who can send things in?'), h('p', { class: 'hint' }, 'Post from anyone else waits in Activity until you decide.'), senders),
      h('section', { class: 'lined' }, reply.row,
        parts.switchRow('Turn away forged senders', 'Only post your mail provider can vouch for.', forged)),
      standing,
    );

    const redraw = () => {
      caption();
      troubled();
      standing.draw();
      drawAddress();
      reply.draw();
    };
    // After the mailbox is saved, what shows the inbox is drawn from the answer.
    const caption = () => {
      if (data.letter) return;
      const set = health(data.mail).set;
      came.replaceChildren(h('b', null, set ? 'Nothing has come in yet' : 'No letterbox yet'),
        h('span', null, set ? 'What you email to Archive shows here' : 'Give Archive a mailbox, and what you email to it is filed'));
    };
    drawAddress();
    troubled();
    p.body.append(h('div', { class: 'two' }, left, side));

    if (arg === 'mailbox' || arg === 'password') await toMailbox(arg === 'password');
    else if (arg === 'confirmations' && data.conf.on && data.conf.problem) await toSend(false);
  },
};

/* ---------- who may send ---------- */

function sendersSection(p, data, people) {
  const me = p.ctx.me();
  const mayAdd = p.ctx.can('manage_users') && me.all_collections;
  const uploaders = people.filter((u) => u.may_upload);
  const list = parts.part('senders', () => {
    const all = data.mail.senders;
    if (!all.length) return h('p', { class: 'hint' }, 'No one is allowed yet, so all mail is held.');
    const byUser = new Map();
    for (const s of all) byUser.set(s.user.id, [...(byUser.get(s.user.id) || []), s]);
    const order = [...people.map((u) => u.id).filter((id) => byUser.has(id)), ...[...byUser.keys()].filter((id) => !people.some((u) => u.id === id))];
    return order.map((id) => {
      const mine = byUser.get(id);
      const who = people.find((u) => u.id === id) || mine[0].user;
      return h('div', { class: 'sender' }, face(who, 'm', { fly: false }), h('div', null, h('b', { title: who.name }, shortName(who.name, namesOf(data))),
        h('div', { class: 'chips' }, mine.map((s) => h('span', { class: 'chip small has-x' }, h('span', { class: 'cut', title: s.address }, s.address),
          h('button', { type: 'button', class: 'x', 'aria-label': `Remove ${s.address}`, onclick: (e) => remove(s.address, e.currentTarget) }, icon('close', 's')))))));
    });
  });

  function remove(address, at) {
    const done = (saved) => {
      data.mail = saved;
      if (!p.open) return;
      list.draw();
      say(`${address} removed`);
      if (!document.activeElement || document.activeElement === document.body) (field.isConnected ? field : list.querySelector('.x'))?.focus({ preventScroll: true });
    };
    return saveNow(p, 'mail', (copy) => { copy.senders = copy.senders.filter((x) => x.address !== address); }, { at, done });
  }

  const field = h('input', { class: 'field', placeholder: 'Another address', 'aria-label': 'Another address', inputmode: 'email', autocapitalize: 'off', autocomplete: 'off', spellcheck: 'false', title: 'An address, or *@example.com for everyone at a domain' });
  const wrong = h('p', { class: 'warn-line', role: 'alert' });
  let as = uploaders.some((u) => u.id === me.user.id) ? me.user.id : uploaders[0]?.id;
  const who = parts.menu('Files as', uploaders.map((u) => [u.id, shortName(u.name, namesOf(data))]), as, (v) => { as = Number(v); }, 'compact auto');
  const add = parts.button('Add', null);
  add.type = 'submit';
  const form = h('form', {
    class: 'add-line', novalidate: true,
    onsubmit: async (e) => {
      e.preventDefault();
      const typed = field.value;
      let address = typed.trim().toLowerCase();
      if (address.startsWith('@')) address = `*${address}`;
      const refuse = (text) => {
        field.setAttribute('aria-invalid', 'true');
        wrong.textContent = text;
        field.focus();
      };
      if (!/^(\*|[^\s@]+)@[^\s@]+\.[^\s@]+$/.test(address)) return refuse('Enter a whole address, or *@example.com for everyone at a domain.');
      if (data.mail.senders.some((s) => s.address === address)) return refuse('That address is in the list already.');
      const done = (saved) => {
        data.mail = saved;
        if (!p.open) return;
        // Something else may have been typed while the answer was missing.
        if (field.value === typed) {
          field.value = '';
          p.clean(form);
        }
        list.draw();
        say(`Let in ${address}`);
        // Not from under somebody typing elsewhere by the time a slow save lands.
        const at = document.activeElement;
        if (!at || at === document.body || form.contains(at)) field.focus({ preventScroll: true });
      };
      return saveNow(p, 'mail', (copy) => { copy.senders.push({ address, user: { id: Number(as) } }); }, { at: add, done });
    },
    oninput: () => { field.removeAttribute('aria-invalid'); wrong.textContent = ''; },
  }, field, h('span', null, 'files as'), who, add);
  let entry = form;
  if (!mayAdd) entry = h('p', { class: 'hint' }, 'Only someone who manages people and sees every collection can add an address.');
  else if (!uploaders.length) entry = h('p', { class: 'hint' }, 'Nobody here may add documents, so no address can be added.');
  return h('div', { class: 'who-sends' }, list, entry, wrong);
}

/* ---------- where the post arrives ---------- */

function mailboxPage(p, data, saved) {
  const m = data.mail;
  let kind = m.kind;
  let provider = m.server ? providerOf(m.server) : 'iCloud';
  // The name of one's own server, kept over a look at another provider.
  let own = provider === 'Another' ? m.server : '';
  const field = (name, value, hint, attrs) => {
    const input = h('input', { class: 'field', value: value ?? '', 'aria-label': name, autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', ...attrs });
    const el = parts.labelled(name, input, hint);
    return { input, el };
  };
  const security = parts.menu('Security', [['tls', 'TLS'], ['starttls', 'STARTTLS'], ['none', 'None (not secure)']], m.security || 'tls', (v) => {
    // A port that is nobody's usual one was chosen on purpose.
    if (!port.input.value || Object.values(PORTS).includes(Number(port.input.value))) port.input.value = String(PORTS[v]);
  }, '', { form: true });
  const server = field('Server', m.server || SERVERS[provider], '', { placeholder: 'imap.example.com' });
  const port = field('Port', String(m.port || PORTS[m.security || 'tls']), '', { inputmode: 'numeric' });
  const login = field('Email address or login', m.login, '');
  const interval = field('Check every … minutes', String(m.interval_minutes || 10), 'Between 5 and 1440.', { type: 'number', min: 5, max: 1440 });
  const done = field('Then move the email to', m.processed_folder, 'Empty leaves it where it is.');
  const accept = field('Addresses it accepts', m.accept_for, 'Where people send documents. Separate several with commas.', { placeholder: 'docs@example.com' });
  const folder = field('Folder to read', m.read_folder, 'Usually INBOX.', { placeholder: 'INBOX' });
  const checker = field('Mail server whose sender check counts', m.trusted_authserv_id, 'Name one only if it adds its check to every email. If empty, the topmost check counts (with Turn away forged senders off, only that of iCloud, Gmail or Fastmail), and emailed locked PDFs open by themselves only with those three.');

  const region = field('AWS region', m.region, 'Its short form: eu-west-1 is Ireland.', { placeholder: 'eu-west-1' });
  const bucket = field('Bucket', m.bucket, '', { placeholder: 'example-archive-inbox' });
  const prefix = field('Folder in the bucket', m.folder, 'Empty if there is none.', { placeholder: 'inbox/' });
  const keyId = field('Access key ID', m.access_key_id, '', { placeholder: 'AKIA…' });
  const sesAccept = field('Addresses it accepts', m.ses_accept_for, 'Separate several with commas.', { placeholder: 'docs@inbox.example.com' });

  // A saved secret is for the server, or the bucket and region, it was saved with.
  const movedPassword = () => (m.server && server.input.value.trim() !== m.server
    ? `New server: enter the password again. The saved one is only for ${m.server} and is removed when you save.` : '');
  const movedKey = () => {
    if (!m.bucket) return '';
    const again = (what) => `New ${what}: enter the secret access key again. The saved one is only for ${m.bucket}`;
    if (bucket.input.value.trim() !== m.bucket) return `${again('bucket')} and is removed when you save.`;
    return region.input.value.trim() !== m.region ? `${again('region')} in ${m.region} and is removed when you save.` : '';
  };
  const password = secretField({ label: 'App password', saved: m.password, moved: movedPassword, hint: 'Not your own password: an app password, made in your mail account’s security settings.' });
  const secretKey = secretField({ label: 'Secret access key', saved: m.secret_key, moved: movedKey, hint: 'AWS shows it once, when you make the key.' });
  server.input.addEventListener('input', password.check);
  bucket.input.addEventListener('input', secretKey.check);
  region.input.addEventListener('input', secretKey.check);

  const providers = parts.choice('Who runs it?', Object.keys(SERVERS).map((k) => [k, k]), provider, (v) => {
    if (provider === 'Another') own = server.input.value;
    provider = v;
    server.input.value = SERVERS[v] || (providerOf(server.input.value) === 'Another' ? server.input.value : own);
    password.check();
    draw();
  }, { form: true });
  const runs = h('div', { class: 'labelled wide' }, h('span', null, 'Who runs it?'), providers,
    h('small', null, 'Outlook.com and Microsoft 365 mailboxes don’t work: they need a sign-in Archive doesn’t support.'));
  const wide = (part) => h('div', { class: 'wide' }, part.el);
  const serverBox = h('div', { class: 'wide' });
  const rare = h('div', { class: 'form' });
  // Folded fields must not hide a value that matters.
  const unusual = port.input.value !== String(PORTS[security.value]) || !['', 'INBOX'].includes(String(m.read_folder || '').toUpperCase()) || Boolean(m.trusted_authserv_id);
  const rarely = parts.fold('Rarely needed', rare);
  rarely.classList.add('wide');
  rarely.open = unusual;

  const guide = parts.fold('Set up the inbox in AWS, in seven steps',
    step(1, 'Download the template. It makes what Archive needs in your AWS account.',
      note('A private bucket for the messages, a mail rule that saves them there, and a user that can reach nothing else.'),
      h('div', null, h('a', { class: 'btn small', href: '/archive-inbox.yaml', download: true }, icon('download', 's'), 'Download the template'))),
    step(2, 'In AWS, pick a region where Amazon SES can receive mail, such as Ireland. Open CloudFormation, choose Create stack and upload the template. Before you create it, tick that it may create IAM resources.',
      note('Address: where people will send documents, such as docs@inbox.example.com. Use a new subdomain, so the mail you have at example.com is not touched. The stack fails if Amazon SES in this region already has the domain of that address (here inbox.example.com).'),
      note('ExistingRuleSet: leave it empty. Only if Amazon SES already receives mail for you, give the name of its active rule set.')),
    step(3, 'When the stack is ready, open its Outputs. Add Dns1 to Dns4 as records where you manage your domain.',
      note('Dns1 brings the mail to Amazon, the others prove the domain is yours. AWS often sees them within minutes, but it can take a few hours.')),
    step(4, 'Open Amazon SES, then Email receiving, and set the rule set named after your stack as active.',
      note('Skip this if you filled in ExistingRuleSet.')),
    step(5, 'Open IAM, then Users, and choose the user named in the Outputs. Under Security credentials, create an access key.',
      note('AWS shows the secret access key only once. Keep that page open until you have entered it here.')),
    step(6, 'Fill in the fields below: Region, Bucket and Folder from the Outputs, and the access key you just made. Under Addresses it accepts, put the Address you gave in step 2. Then test and save.'),
    step(7, 'Try it: send a PDF to your new address from one listed under Who can send things in, wait a minute and press Check now.'));
  guide.classList.add('wide', 'how');
  guide.open = !(m.kind === 'ses' && m.bucket);

  const form = h('div', { class: 'form' });
  function draw() {
    const held = form.contains(document.activeElement) && document.activeElement;
    if (kind === 'ses') {
      form.replaceChildren(guide, region.el, bucket.el, prefix.el, interval.el, keyId.el, secretKey.el, wide(sesAccept));
    } else {
      const another = provider === 'Another';
      server.el.querySelector('span').textContent = another ? 'Its incoming (IMAP) server' : 'Server';
      server.input.setAttribute('aria-label', another ? 'Its incoming (IMAP) server' : 'Server');
      const securityBox = parts.labelled('Security', security);
      rare.replaceChildren(...[!another && server.el, securityBox, port.el, folder.el, wide(checker)].filter(Boolean));
      serverBox.replaceChildren(...(another ? [server.el] : []));
      form.replaceChildren(...[runs, another && serverBox, login.el, password.el, interval.el, done.el, wide(accept), rarely].filter(Boolean));
    }
    if (held) held.focus({ preventScroll: true });
  }

  const current = () => (kind === 'ses'
    ? { secret: secretKey, moved: movedKey, saved: m.secret_key, noun: 'secret access key', host: `${m.bucket} in ${m.region}` }
    : { secret: password, moved: movedPassword, saved: m.password, noun: 'password', host: m.server });
  const finish = () => serverForm(p, 'mail', {
    fields: (copy) => {
      copy.kind = kind;
      copy.interval_minutes = Number(interval.input.value) || 10;
      if (kind === 'ses') {
        Object.assign(copy, { region: region.input.value.trim(), bucket: bucket.input.value.trim(), folder: prefix.input.value, access_key_id: keyId.input.value.trim(), ses_accept_for: sesAccept.input.value });
      } else {
        Object.assign(copy, {
          server: server.input.value.trim(), security: security.value, port: Number(port.input.value) || PORTS[security.value],
          login: login.input.value, read_folder: folder.input.value, processed_folder: done.input.value, trusted_authserv_id: checker.input.value, accept_for: accept.input.value,
        });
      }
      const value = current().secret.value();
      if (value !== undefined) copy[kind === 'ses' ? 'secret_key' : 'password'] = value;
      // A first set-up needs these; one already saved may be emptied to stop the post.
      if (kind === 'imap' && !m.server && !copy.server) return { missing: 'Enter the server.', at: server.input };
      if (kind === 'imap' && !m.accept_for && !copy.accept_for.trim()) return { missing: 'Say which addresses it accepts.', at: accept.input };
      return {};
    },
    test: (body) => api.post('/api/settings/mail/test', body),
    anyway: () => true,
    ask: (result, { anyway }) => {
      const now = current();
      if (!now.saved.set || !now.moved() || now.secret.value() !== undefined) return undefined;
      return {
        title: `Save without the ${now.noun}?`,
        text: `The saved one is only for ${now.host} and is removed. Archive cannot check for post until a new one is typed.`,
        yes: anyway ? 'Save anyway' : 'Save', no: 'Cancel', danger: true,
      };
    },
    put: (body) => api.put('/api/settings/mail', body).then((answer) => {
      password.reset();
      secretKey.reset();
      return answer;
    }),
    label: 'Test and save', busy: kind === 'ses' ? 'Trying it…' : 'Trying the mailbox…', done: 'Connected, and saved.',
    then: (answer) => {
      data.mail = answer;
      p.back();
      saved();
    },
  });
  let bar = finish();
  const kinds = parts.choice('Where the post arrives', [['imap', 'An ordinary mailbox'], ['ses', 'Amazon SES, at my own domain']], kind, (v) => {
    kind = v;
    draw();
    // What a test answered was about the other kind.
    const next = finish();
    bar.replaceWith(next);
    bar = next;
  }, { form: true });
  draw();
  // A saved secret that is to be removed is not told by any field.
  p.dirty(() => password.value() === null || secretKey.value() === null);
  return { nodes: [h('h3', { class: 'big' }, 'Where does the post arrive?'), kinds, form, bar], typeSecret: () => p.focus(current().secret.type(), {}) };
}
