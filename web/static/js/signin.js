// Sign-in: a passkey, or email and password followed by a 6-digit code.
import { h } from './dom.js';
import { icon } from './icons.js';
import { api, busy, passkey } from './api.js';
import { loadStyles } from './shell.js';

// The ticket from the password step lives only in memory, for the code step that follows.
let ticket = '';

function alertBox(message) {
  return h('p', { class: 'alert', role: 'alert' }, message);
}

// The page asking for sign-in (an OAuth authorize, say) rides along as ?next=, in the address or after the #.
function nextParam() {
  const query = (location.hash.split('?')[1] || '') || location.search.slice(1);
  return new URLSearchParams(query).get('next') || '';
}

async function finish(ctx) {
  ticket = '';
  await ctx.refreshMe();
  const wanted = nextParam();
  if (wanted) {
    try {
      const { next } = await api.get('/api/login/next?next=' + encodeURIComponent(wanted));
      if (next && next !== '/') return location.assign(next);
    } catch { /* fall through to the library */ }
  }
  ctx.navigate('#/library');
}

// Which methods the admin left on; if the call fails, offer both and let the server refuse.
async function methods() {
  try {
    const { passkeys, password_code: passwordCode } = await api.get('/api/login/next');
    return { passkeys, passwordCode };
  } catch { return { passkeys: true, passwordCode: true }; }
}

const lostHint = () => h('p', { class: 'hint centred' }, 'Lost your passkey or authenticator? Ask an admin for a recovery link.');

function start(root, ctx, on) {
  const note = h('div', { class: 'form-note' });
  const button = h('button', { type: 'button', class: 'btn primary large wide' }, icon('passkey'), 'Sign in with a passkey');
  button.addEventListener('click', () => busy(button, async () => {
    note.replaceChildren();
    try {
      const begin = await api.post('/api/login/passkey/begin');
      const credential = await passkey(begin.options);
      await api.post('/api/login/passkey/finish', { ceremony: begin.ceremony, credential });
      await finish(ctx);
    } catch (e) {
      note.append(alertBox(e.message));
    }
  }));
  const options = [];
  if (on.passkeys) options.push(button, note);
  if (on.passkeys && on.passwordCode) options.push(h('div', { class: 'or' }, 'or'));
  if (on.passwordCode) options.push(h('a', { class: on.passkeys ? 'btn large wide' : 'btn primary large wide', href: '#/login/password' }, 'Use email and password'));
  root.append(
    h('p', { class: 'eyebrow' }, 'Welcome back'),
    h('h1', { class: 'entry-title' }, 'Sign in'),
    h('p', { class: 'lede' }, 'Your documents, filed and searchable.'),
    h('div', { class: 'entry-form' },
      ...options,
      h('p', { class: 'hint centred' }, 'New here? Use the invite link an admin sent you.'), lostHint()));
  if (on.passkeys) button.focus();
}

function password(root, ctx) {
  const note = h('div', { class: 'form-note' });
  const email = h('input', { class: 'field', type: 'email', autocomplete: 'username', required: true, name: 'email' });
  const secret = h('input', { class: 'field', type: 'password', autocomplete: 'current-password', required: true, name: 'password' });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Continue');
  const form = h('form', { class: 'entry-form' },
    h('div', { class: 'entry-group' },
      h('label', null, h('span', { class: 'label' }, 'Email'), email),
      h('label', null, h('span', { class: 'label' }, 'Password'), secret)),
    note,
    h('div', { class: 'actions' }, h('a', { class: 'btn ghost', href: '#/login' }, 'Back'), submit));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        const r = await api.post('/api/login/password', { email: email.value.trim(), password: secret.value });
        secret.value = '';
        if (r.next === 'code') {
          ticket = r.ticket;
          ctx.navigate('#/login/code');
        } else await finish(ctx);
      } catch (err) {
        secret.setAttribute('aria-invalid', 'true');
        note.append(alertBox(err.message));
      }
    });
  });
  root.append(h('p', { class: 'eyebrow' }, 'Welcome back'), h('h1', { class: 'entry-title' }, 'Sign in with a password'), form, lostHint());
  email.focus();
}

function code(root, ctx) {
  if (!ticket) return ctx.navigate('#/login/password');
  const note = h('div', { class: 'form-note' });
  const field = h('input', {
    class: 'field code', name: 'code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '6',
    pattern: '[0-9]{6}', placeholder: '••••••', required: true, 'aria-label': 'Code',
  });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Sign in');
  const form = h('form', { class: 'entry-form' },
    note,
    h('div', { class: 'entry-group' }, h('label', null, h('span', { class: 'label' }, 'Code'), field)),
    h('div', { class: 'actions' }, h('a', { class: 'btn ghost', href: '#/login/password' }, 'Back'), submit));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        await api.post('/api/login/code', { ticket, code: field.value.trim() });
        await finish(ctx);
      } catch (err) {
        field.setAttribute('aria-invalid', 'true');
        field.select();
        note.append(alertBox(err.message));
      }
    });
  });
  root.append(
    h('p', { class: 'eyebrow' }, 'Step 2 of 2'),
    h('h1', { class: 'entry-title' }, 'Enter your 6-digit code'),
    h('p', { class: 'lede' }, 'From the authenticator app you set up for your account.'),
    form, lostHint());
  field.focus();
}

export async function render(root, params, ctx) {
  await loadStyles('signin');
  if (ctx.me()) return ctx.navigate('#/library');
  if (params.step === 'password') password(root, ctx);
  else if (params.step === 'code') code(root, ctx);
  else start(root, ctx, await methods());
}
