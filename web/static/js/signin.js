// Sign-in: a passkey, or email and password followed by a 6-digit code. The same pieces ask again, over the
// page, when a session ends. Behind a gateway there is nothing to fill in, only why it did not let you in.
import { h, codeField } from './dom.js';
import { icon } from './icons.js';
import { api, busy, emptyCache, passkey, recoverCommand, session, takeReturn, writeWaiting } from './api.js';
import { GATEWAY_SIGN_OUT, loadStyles } from './shell.js';
import { leave } from './sheet.js';
import { lock } from './steps.js';

// The ticket from the password step lives only in memory, for the code step that follows.
let ticket = '';
// What was typed, so that going back keeps it. The password stays in memory only.
const typed = { email: session.get('archive-email'), password: '' };

function forget() {
  ticket = typed.email = typed.password = '';
  session.drop('archive-email');
}

// What has to be typed elsewhere, on a row of its own with a button that copies it.
export function keyRow(shown, copied = shown) {
  const said = h('span', { class: 'vh', role: 'status' });
  // Only a secure page may write to the clipboard.
  const button = navigator.clipboard && h('button', { type: 'button', class: 'btn small' }, 'Copy');
  let back;
  button?.addEventListener('click', async () => {
    const done = await navigator.clipboard.writeText(copied).then(() => true, () => false);
    button.textContent = said.textContent = done ? 'Copied' : 'Couldn’t copy';
    clearTimeout(back);
    back = setTimeout(() => { button.textContent = 'Copy'; said.textContent = ''; }, 1600);
  });
  return h('span', { class: 'setup-key copy' }, h('code', { class: 'mono' }, shown), button, said);
}

function alertBox(message) {
  return h('p', { class: 'alert', role: 'alert' }, message);
}

// The page asking for sign-in (an OAuth authorize, say) rides along as ?next=, in the address or after the #.
function nextParam() {
  const query = (location.hash.split('?')[1] || '') || location.search.slice(1);
  return new URLSearchParams(query).get('next') || '';
}

// Goes where sign-in was asked from: the ?next= page, else the page that was open, else the library.
export async function onward(ctx) {
  const me = ctx.me();
  // Signed in but with no way back in: finishing that comes before anywhere else.
  if (me?.needs_method && !me.recovery) return ctx.navigate('#/setup');
  // A recovery session may only fix sign-in: going on to ?next= would come straight back here, over and over.
  if (me?.recovery) {
    session.drop('archive-next');
    return ctx.navigate('#/settings/account');
  }
  const wanted = session.get('archive-next');
  session.drop('archive-next');
  if (wanted) {
    try {
      const { next } = await api.get('/api/login/next?next=' + encodeURIComponent(wanted));
      if (next && next !== '/') return location.assign(next);
    } catch { /* fall through */ }
  }
  ctx.navigate(takeReturn(ctx.me()?.user.id) || '#/library');
}

async function finish(ctx) {
  forget();
  await ctx.refreshMe();
  await onward(ctx);
}

// Which methods the admin left on; if the call fails, offer both and let the server refuse.
export async function methods() {
  try {
    const { mode, passkeys, password_code: passwordCode, gateway_email: stranger } = await api.get('/api/login/next');
    return { mode, passkeys, passwordCode, stranger };
  } catch { return { passkeys: true, passwordCode: true }; }
}

// The command is of use to one person only, so it is folded away from everybody else.
const onlyAdmin = (lede) => h('details', { class: 'only-admin hint' },
  h('summary', null, 'Only admin?', icon('chevron-down', 's')), h('p', null, lede), keyRow(recoverCommand()));

const lostHint = () => h('div', { class: 'lost' },
  h('p', { class: 'hint centred' }, 'Lost your passkey or authenticator, or forgotten your password? Ask an admin for a recovery link.'),
  onlyAdmin('Run this on the server for a recovery link:'));

function passkeyParts(done) {
  const note = h('div', { class: 'form-note' });
  const button = h('button', { type: 'button', class: 'btn primary large wide' }, icon('passkey'), 'Sign in with a passkey');
  button.addEventListener('click', () => busy(button, async () => {
    note.replaceChildren();
    try {
      const begin = await api.post('/api/login/passkey/begin');
      const credential = await passkey(begin.options);
      // Left, or moved on, while the passkey was being checked.
      // A panel on its way out is still in the page, but inert.
      if (!button.isConnected || button.closest('[inert]')) return;
      await api.post('/api/login/passkey/finish', { ceremony: begin.ceremony, credential });
      await done();
    } catch (e) {
      note.append(alertBox(e.message));
    }
  }));
  return [button, note];
}

function passwordForm({ back, onCode, onDone }) {
  const note = h('div', { class: 'form-note' });
  const email = h('input', { class: 'field', type: 'email', autocomplete: 'username', required: true, name: 'email', value: typed.email });
  const secret = h('input', { class: 'field', type: 'password', autocomplete: 'current-password', required: true, name: 'password' });
  secret.value = typed.password;
  email.addEventListener('input', () => { typed.email = email.value; session.set('archive-email', email.value); });
  secret.addEventListener('input', () => { typed.password = secret.value; });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Continue');
  const form = h('form', { class: 'entry-form' },
    h('div', { class: 'entry-group' },
      h('label', null, h('span', { class: 'label' }, 'Email'), email),
      h('label', null, h('span', { class: 'label' }, 'Password'), secret)),
    note,
    h('div', { class: 'actions' }, back, submit));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        // A password manager may fill the fields without an input event.
        typed.email = email.value;
        typed.password = secret.value;
        const r = await api.post('/api/login/password', { email: email.value.trim(), password: secret.value });
        if (r.next === 'code') {
          ticket = r.ticket;
          onCode();
        } else await onDone();
      } catch (err) {
        secret.setAttribute('aria-invalid', 'true');
        secret.focus();
        note.append(alertBox(err.message));
      }
    });
  });
  return form;
}

function codeForm({ back, onDone }) {
  const note = h('div', { class: 'form-note' });
  const field = codeField({ name: 'code', required: true });
  // Tells a password manager whose code to fill.
  const user = h('input', { class: 'vh', type: 'email', autocomplete: 'username', name: 'email', value: typed.email, readonly: true, tabindex: '-1', 'aria-hidden': 'true' });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Sign in');
  const form = h('form', { class: 'entry-form' },
    note,
    h('div', { class: 'entry-group' }, user, h('label', null, h('span', { class: 'label' }, 'Code'), field)),
    h('div', { class: 'actions' }, back, submit));
  field.addEventListener('complete', () => form.requestSubmit());
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        await api.post('/api/login/code', { ticket, code: field.value });
        await onDone();
      } catch (err) {
        field.setAttribute('aria-invalid', 'true');
        field.focus();
        field.select();
        note.append(alertBox(err.message));
      }
    });
  });
  return form;
}

function gateway(root, stranger) {
  if (stranger) {
    const out = h('a', { class: 'btn primary large wide', href: GATEWAY_SIGN_OUT }, 'Sign out of the gateway');
    root.append(
      h('p', { class: 'eyebrow' }, 'Signed in at the gateway'),
      h('h1', { class: 'entry-title' }, 'You’re not a user here'),
      h('p', { class: 'lede' }, 'The gateway let you in as ', h('strong', null, stranger), ', but that address can’t use this Archive.'),
      h('div', { class: 'entry-form' }, out,
        h('p', { class: 'hint centred' }, 'Ask whoever looks after this Archive to add you, or sign out and use another address.')));
    out.focus();
    return;
  }
  const again = h('button', { type: 'button', class: 'btn primary large wide', onclick: () => location.reload() }, 'Reload');
  root.append(
    h('p', { class: 'eyebrow' }, 'Sign-in gateway'),
    h('h1', { class: 'entry-title' }, 'Couldn’t check your sign-in'),
    h('p', { class: 'lede' }, 'This Archive is reached through a sign-in gateway. Open it at its usual address and sign in there.'),
    h('div', { class: 'entry-form' }, again,
      onlyAdmin('Locked out? Run this on the server for a one-time link:')));
  again.focus();
}

function start(root, ctx, on) {
  const options = [];
  if (on.passkeys) options.push(...passkeyParts(() => finish(ctx)));
  if (on.passkeys && on.passwordCode) options.push(h('div', { class: 'or' }, 'or'));
  if (on.passwordCode) options.push(h('a', { class: on.passkeys ? 'btn large wide' : 'btn primary large wide', href: '#/login/password' }, 'Use email and password'));
  root.append(
    h('p', { class: 'eyebrow' }, 'Welcome back'),
    h('h1', { class: 'entry-title' }, 'Sign in'),
    h('p', { class: 'lede' }, 'Your documents, filed and searchable.'),
    h('div', { class: 'entry-form' },
      ...options,
      h('p', { class: 'hint centred' }, 'New here? Use the invite link an admin sent you.'), lostHint()));
  options[0]?.focus();
}

function password(root, ctx) {
  const form = passwordForm({
    back: h('a', { class: 'btn ghost', href: '#/login' }, 'Back'),
    onCode: () => ctx.navigate('#/login/code'),
    onDone: () => finish(ctx),
  });
  root.append(h('p', { class: 'eyebrow' }, 'Welcome back'), h('h1', { class: 'entry-title' }, 'Sign in with a password'), form, lostHint());
  form.querySelector(typed.email ? '[name=password]' : '[name=email]').focus();
}

function code(root, ctx) {
  if (!ticket) return ctx.navigate('#/login/password');
  const form = codeForm({
    back: h('a', { class: 'btn ghost', href: '#/login/password' }, 'Back'),
    onDone: () => finish(ctx),
  });
  root.append(
    h('p', { class: 'eyebrow' }, 'Step 2 of 2'),
    h('h1', { class: 'entry-title' }, 'Enter your 6-digit code'),
    h('p', { class: 'lede' }, 'From the authenticator app you set up for your account.'),
    form, lostHint());
  form.querySelector('[name=code]').focus();
}

export async function render(root, params, ctx) {
  // The second holds the row a command is shown in.
  await Promise.all([loadStyles('signin'), loadStyles('setup')]);
  const wanted = nextParam();
  if (wanted) session.set('archive-next', wanted);
  if (ctx.me()) return onward(ctx);
  // The Claude approval page signs people out and sends them here; it runs no script to do this itself.
  if (wanted) emptyCache();
  const on = await methods();
  if (on.mode === 'sso') gateway(root, on.stranger);
  else if (params.step === 'password') password(root, ctx);
  else if (params.step === 'code') code(root, ctx);
  else start(root, ctx, on);
}

/* ---------- over the page, when a session ends ---------- */

// A native modal dialog: above any sheet already open, whose half-typed fields stay as they are.
function overlay(title, text, build) {
  return new Promise((resolve) => {
    const opener = document.activeElement;
    const body = h('div');
    const box = h('dialog', { class: 'reauth panel glass solid', 'aria-labelledby': 'reauth-title', 'aria-describedby': 'reauth-text' },
      h('h2', { id: 'reauth-title' }, title), h('p', { id: 'reauth-text', class: 'desc' }, text), body);
    let answered = false;
    const locked = lock();
    // With the focus on the body, a key would reach the page underneath.
    const shut = (e) => {
      if (box.contains(e.target)) return;
      e.stopPropagation();
      if (e.key === 'Escape') e.preventDefault();
    };
    addEventListener('keydown', shut, true);
    const answer = (value) => {
      answered = true;
      removeEventListener('keydown', shut, true);
      box.close();
      // Closed, the page is free at once; what leaves, as other dialogs do, is only the picture.
      const layer = h('div', { class: 'sheet-layer' }, h('div', { class: 'scrim' }), box);
      document.body.append(layer);
      // Moving the panel started its arrival again.
      for (const n of [layer.firstChild, box]) n.getAnimations().forEach((a) => a.finish());
      leave(layer);
      // The button that was pressed may have been disabled while its request waited, and lost the focus.
      if (document.activeElement === document.body) {
        (opener && opener !== document.body && opener.isConnected ? opener : document.getElementById('page'))?.focus();
      }
      // What the caller does next must find history free again.
      locked.then((unlock) => unlock()).then(() => resolve(value));
    };
    // Escape must not throw the page away, and a browser may close a dialog that refuses it twice.
    box.addEventListener('cancel', (e) => e.preventDefault());
    box.addEventListener('close', () => { if (!answered) box.showModal(); });
    // The app's shortcuts would act on the page underneath.
    box.addEventListener('keydown', (e) => e.stopPropagation());
    build(body, answer);
    document.body.append(box);
    box.showModal();
    // A form's own button is passed over: its password comes first, the email being filled in already.
    body.querySelector('.btn.primary:not([type=submit]), [name=password]')?.focus();
  });
}

// What leaving would drop: a save held for this sign-in, a page's unsaved changes, what was typed into a dialog.
const unsaved = () => writeWaiting() || !dispatchEvent(new Event('archive:unsaved', { cancelable: true }))
  || Boolean(document.querySelector('.sheet-layer:not([inert]) [data-typed]'));

// Resolves true once signed in again, false to leave for the sign-in page.
export async function signInAgain(me, on) {
  await loadStyles('signin');
  forget();
  typed.email = me.user.email || '';
  const signedIn = await overlay('Sign in again', 'Your session has ended. Sign in and carry on where you were.', (body, answer) => {
    const done = () => answer(true);
    const leave = h('button', { type: 'button', class: 'btn ghost wide', onclick: () => answer(false) }, 'Leave this page');
    const stage = h('div');
    const first = () => stage.replaceChildren(h('div', { class: 'entry-form' },
      ...(on.passkeys ? passkeyParts(done) : []),
      on.passkeys && on.passwordCode && h('div', { class: 'or' }, 'or'),
      on.passwordCode && passwordForm({
        onDone: done,
        onCode: () => {
          const back = h('button', { type: 'button', class: 'btn ghost', onclick: () => { first(); stage.querySelector('[name=password]').focus(); } }, 'Back');
          stage.replaceChildren(codeForm({ back, onDone: done }));
          stage.querySelector('[name=code]').focus();
        },
      })));
    first();
    body.append(stage, ...(unsaved() ? [h('p', { class: 'hint centred' }, 'If you leave this page, what you have not saved is lost.')] : []), leave);
  });
  forget();
  return signedIn;
}

let declined = false;

// Behind a gateway there is no sign-in here: only loading the page again reaches it.
export async function offerReload() {
  if (declined) return false;
  await loadStyles('signin');
  return overlay('Your sign-in has ended', 'Reload the page to sign in again. Copy anything you have typed and not saved first.', (body, answer) => {
    body.append(h('div', { class: 'actions reauth-actions' },
      h('button', { type: 'button', class: 'btn ghost', onclick: () => { declined = true; answer(false); } }, 'Not now'),
      h('button', { type: 'button', class: 'btn primary end', onclick: () => location.reload() }, 'Reload')));
  });
}
