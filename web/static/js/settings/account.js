// You: your tile, and the panel where your own ways in, your browsers, your Claude and your passwords for locked
// PDFs are.
import { h, codeField } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy, passkey, recoverCommand, session } from '../api.js';
import { signOut } from '../shell.js';
import { qrSvg } from '../qr.js';
import * as art from '../art.js';
import { date, midSentence, dateTime, plural, say, dialog, confirmDialog, PERM_LABELS } from './ui.js';
import * as reads from './reads.js';
import { button, textButton, item, sure, copyButton, tileHead } from './parts.js';

// api.js's words for a browser that refuses to register a passkey it already holds.
const HELD = 'This device already has a passkey for Archive.';
const STALE = 'For your safety this needs a recent sign-in. Sign out, sign in again, then try again.';
const DOUBT = 'No answer came back, so it may or may not have been saved.';
const why = (e) => (e.unanswered ? DOUBT : e.message);

// What was made while the person was on a recovery link: only a whole way in says they are set, since a password or a
// code from before may be the half they lost.
const made = new Set();
addEventListener('archive:signout', () => made.clear());

// Passkey or password sign-in that is on, and whether it can be said that the person can get back in.
// What is assumed where it cannot be told how people sign in.
const UNKNOWN = { passkeys: true, password_code: true, unknown: true };
const how = () => api.get('/api/login/next').then((n) => n, () => UNKNOWN);

// It may understate, never overstate: what was made here has still to be there, and known to sign people in.
function whole(on, { passkeys = [], has_password: password, has_code: code }) {
  const secured = session.get('archive-secured');
  const byPasskey = on.passkeys && passkeys.some((k) => !k.other_address) && (made.has('passkey') || secured);
  const byCode = on.password_code && password && code && ((made.has('password') && made.has('code')) || secured);
  return !on.unknown && Boolean(byPasskey || byCode);
}

// Came by a link and has nothing to sign in with yet: half a way in leaves them stranded once they sign out.
const bare = (me, on, keys) => Boolean(me.recovery) && !whole(on, keys)
  && !(keys.passkeys || []).some((k) => !k.other_address) && !(keys.has_password && keys.has_code);

/* ---------- the tile ---------- */

const signedInOn = (n) => (n > 1 ? `Signed in on ${n} devices` : 'Signed in here only');

export const tile = {
  open: 'Open You',
  load: async (ctx) => {
    const me = ctx.me();
    // A link session is refused the list of browsers.
    if (me.recovery || me.link_session) {
      const [on, keys] = await Promise.all([how(), reads.passkeys()]);
      return { on, keys };
    }
    return { sessions: (await reads.sessions()).sessions || [] };
  },
  draw: (data, { ctx, small, open }) => {
    const me = ctx.me();
    const who = () => h('div', { class: 'me' }, art.face(me.user, 'xl', { fly: false }),
      h('div', null, h('b', null, me.user.name), h('p', { class: 'sb-quiet' }, me.user.email)));
    if (data.keys) {
      let state = null;
      if (data.keys.no_way_in || bare(me, data.on, data.keys)) state = 'You have no way to sign in yet';
      else if (whole(data.on, data.keys)) state = 'You can sign in again';
      return [tileHead('You'), who(), state && h('p', { class: 'sb-quiet' }, state),
        h('footer', null, button('Add a way to sign in', () => open(), 'primary'))];
    }
    const n = data.sessions.length;
    if (!small) return [h('div', { class: 'say' }, h('h2', null, 'You'), h('p', { class: 'sb-quiet' }, signedInOn(n))), art.devices(n)];
    const folders = me.collections.slice(0, 4);
    return [tileHead('You'), who(),
      h('div', { class: 'mine' }, h('p', { class: 'sb-quiet' }, 'You can open'),
        // Who is signed in names their collections but not how full they are.
        folders.length ? h('div', { class: 'row' }, folders.map((f) => h('span', { class: 'mini' }, art.folder({ ...f, documents: 1 }, 'mid', { fly: false }), f.name)))
          : h('p', { class: 'sb-quiet' }, me.all_collections ? 'Everything' : 'Nothing yet')),
      h('footer', null, h('p', { class: 'sb-quiet' }, signedInOn(n)), art.devices(n))];
  },
};

/* ---------- a recent sign-in ---------- */

// A passkey made for another address cannot pass a check here.
const usable = async () => (await api.get('/api/passkeys')).passkeys.some((k) => !k.other_address);

const gatewayOut = () => h('a', { class: 'btn primary', href: '/cdn-cgi/access/logout' }, 'Sign out of the gateway');

// Turns a page of the side that says why a recent sign-in is wanted. Behind a gateway only its own sign-out ends the
// sign-in, so an old one gets the link to it.
function signAgain(p, gateway) {
  const desc = gateway ? 'This needs a recent sign-in. Sign out of your gateway, sign in again, then try again.' : STALE;
  return p.turn('You', () => [
    h('h3', { class: 'big' }, 'Sign in again'),
    h('p', { class: 'hint', role: 'alert' }, desc),
    h('div', { class: 'acts' }, gateway ? gatewayOut() : button('Sign out', (e) => busy(e.currentTarget, () => signOut()), 'primary')),
  ]);
}

// The page that stands in for a fresh sign-in: a check with a passkey, asked for by a press. Resolves to the
// request options that prove it, or null where the person turned back or there is nothing to check with.
async function proof(p, action, asked, gateway) {
  const can = await usable();
  if (!p.open) return null;
  if (!can) {
    await signAgain(p, gateway);
    return null;
  }
  let done;
  const answer = new Promise((resolve) => { done = resolve; });
  const said = h('p', { class: 'warn-line', role: 'alert' });
  const gate = h('div', { class: 'acts' });
  let watch;
  const page = await p.turn('You', () => [
    h('h3', { class: 'big' }, 'Confirm it’s you'),
    h('p', { class: 'hint' }, asked),
    said, gate,
  ]);
  if (!page) return null;
  const stop = (value) => { watch?.disconnect(); done(value); };
  watch = new MutationObserver(() => { if (!page.isConnected) stop(null); });
  watch.observe(page.parentNode, { childList: true });
  p.onClose(() => stop(null));
  const confirm = button('Confirm with passkey', () => busy(confirm, async () => {
    said.textContent = '';
    gate.querySelector('a')?.remove();
    try {
      const check = await api.post('/api/stepup/begin', { action });
      if (!page.isConnected) return;
      const credential = await passkey(check.options);
      // Turned back while the passkey was being checked: the change is not sent.
      if (!page.isConnected) return;
      const grant = await api.post('/api/stepup/finish', { ceremony: check.ceremony, credential });
      if (!page.isConnected) return;
      watch.disconnect();
      await p.back();
      done({ headers: { 'X-Archive-Stepup': grant.token } });
    } catch (e) {
      // Only the check was lost: the change itself was never sent.
      said.textContent = gateway ? STALE : e.message;
      if (gateway) gate.append(gatewayOut());
    }
  }), 'primary');
  gate.append(confirm);
  confirm.focus();
  return answer;
}

// Runs call; where the server wants a recent sign-in, a page asks for it and call runs again with the proof.
// Resolves to whether call was made and accepted; a refusal of it throws.
async function recently(p, { action, asked, gateway }, call) {
  try {
    return { value: await call() };
  } catch (e) {
    if (e.status !== 403) throw e;
  }
  const opts = await proof(p, action, asked, gateway);
  return opts && p.open ? { value: await call(opts) } : null;
}

/* ---------- the rows of how you get in ---------- */

// Tells a password manager whose secret it is saving.
const username = (email) => h('input', { class: 'vh', type: 'email', autocomplete: 'username', name: 'email', value: email, readonly: true, tabindex: '-1', 'aria-hidden': 'true' });

// A row that can open a form under itself. rest() sets what it says while closed; while open it keeps what is typed.
function factor(p, glyph, title) {
  const state = h('span');
  const act = button('', () => {}, 'small ghost');
  const row = item(glyph, title, null, act);
  row.querySelector(':scope > div').append(state);
  row.classList.add('wrap');
  let form = null;
  const close = () => {
    if (!form) return;
    p.clean(form);
    form.remove();
    form = null;
    act.hidden = !act.dataset.label;
  };
  return {
    el: row,
    act,
    get isOpen() { return Boolean(form); },
    rest(text, label, note) {
      state.textContent = text;
      row.querySelector(':scope .needs')?.remove();
      if (note) row.querySelector(':scope > div').append(h('span', { class: 'needs' }, note));
      act.dataset.label = label || '';
      act.textContent = label || '';
      act.hidden = !label || Boolean(form);
    },
    // Puts a form in the row. submit(form) sends it; what it throws is told under the fields.
    open(fields, yes, submit) {
      close();
      const said = h('p', { class: 'warn-line', role: 'alert' });
      const send = h('button', { type: 'submit', class: 'btn small primary' }, yes);
      form = h('form', {
        class: 'inline-form rise-in', tabindex: '-1', novalidate: true,
        onsubmit: (e) => {
          e.preventDefault();
          said.textContent = '';
          busy(send, async () => {
            try { await submit(form); } catch (err) { said.textContent = why(err); said.scrollIntoView({ block: 'nearest' }); }
          });
        },
      }, fields, said, h('div', { class: 'acts' }, send, button('Cancel', () => { close(); act.focus(); }, 'small ghost')));
      act.hidden = true;
      row.append(form);
      return form;
    },
    close,
  };
}

// qrSvg throws when the text is too long for a code (a very long email); the key and link still work.
const qrBox = (uri) => {
  try { return qrSvg(uri, 'QR code for your authenticator app'); }
  catch { return h('p', { class: 'hint' }, 'Too long for a QR code; type the key into your app.'); }
};

/* ---------- the panel ---------- */

export const panel = {
  title: 'You',
  width: 980,
  height: 660,
  styles: ['account'],
  fill: account,
};

// Every read the panel makes. A passkey-link session reaches only the first list, and a test calls each of them in
// such a session, so a read added anywhere else cannot slip in.
const ACCOUNT_READS = {
  link: ['/api/login/next', '/api/passkeys'],
  full: ['/api/sessions', '/api/me/claude', '/api/me/pdf-passwords'],
};

async function account(p) {
  const ctx = p.ctx;
  const me = ctx.me();
  if (!me.recovery) made.clear();
  // The page that sent someone here to make a passkey, to go back to once there is one.
  const back = session.get('archive-back');
  session.drop('archive-back');
  const link = me.link_session;
  const read = (path) => {
    // A link session is refused the rest: draw nothing for it rather than fail the panel.
    if (me.link_session && !ACCOUNT_READS.link.includes(path)) return Promise.resolve({});
    return api.get(path);
  };
  // A link session is refused the list of browsers, the connections and the passwords for locked PDFs, a recovery one
  // the last two.
  const [on, first, browsers, claude, passwordsKept] = await Promise.all([
    read('/api/login/next').then((n) => n, () => UNKNOWN), read('/api/passkeys'),
    link ? null : read('/api/sessions'), link || me.recovery ? null : read('/api/me/claude'),
    // Without this list the panel still stands.
    link || me.recovery ? null : read('/api/me/pdf-passwords').then((r) => r.passwords, () => null),
  ]);
  if (!p.open) return;

  const own = me.mode !== 'sso' || Boolean(me.recovery);
  const manages = !link && me.perms.includes('manage_settings');
  const gateway = !own;
  // Behind a gateway, whoever can switch it off needs a way in of their own first.
  const preparing = gateway && manages;
  // Deleting for good asks for a passkey, however the person signs in.
  const deletes = !link && me.perms.includes('empty_trash');
  const passkeysOn = preparing || deletes || (own && on.passkeys);
  const passwords = preparing || (own && on.password_code);
  const u = me.user;
  let keys = first;

  /* ----- who you are ----- */

  const all = Object.keys(PERM_LABELS).every((x) => me.perms.includes(x));
  const names = me.collections.map((x) => x.name);
  let opens = `You can open ${me.all_collections ? 'everything' : names.join(', ') || 'nothing yet'}.`;
  if (me.all_collections && all) opens = 'You can open and change everything.';
  const may = Object.keys(PERM_LABELS).filter((x) => me.perms.includes(x)).map((x) => PERM_LABELS[x].toLowerCase());
  // A recovery session is refused People.
  const renames = !me.recovery && !link && me.perms.includes('manage_users');

  const left = h('div', { class: 'thing' },
    h('div', { class: 'me' }, art.face(u, 'xl'),
      h('div', null, h('h3', { class: 'big wraps' }, u.name), h('p', { class: 'hint wraps' }, u.email), h('p', { class: 'hint' }, opens),
        u.groups?.length ? h('p', { class: 'hint wraps' }, `Groups: ${u.groups.join(', ')}.`) : null)),
    !(me.all_collections && all) && h('p', { class: 'hint may' }, may.length ? `You may: ${may.join(', ')}.` : 'You may only look around.'),
    h('p', { class: 'hint' }, renames ? textButton('Change your name in People', () => p.go('users', String(u.id))) : 'An admin can change your name.'),
    h('p', { class: 'hint email-note' }, 'Your email can’t be changed: a new address needs a new invite.'));

  /* ----- where you are signed in ----- */

  const heading = h('h4', { tabindex: '-1' }, 'Where you’re signed in');
  const devicesAt = h('div', { class: 'devices-row' });
  const list = h('div', { class: 'items' });
  const elsewhere = sure(p, 'Sign out everywhere else', {
    title: 'Sign out everywhere else?',
    desc: `Every other browser signed in as you is signed out; this one stays. It does not disconnect Claude, remove your passkeys or change your password. Unused links for adding a passkey or getting back in stop working.${gateway ? ' Your gateway’s own sign-in is not ended.' : ''}`,
    kind: 'small',
  }, async () => {
    await api.post('/api/sessions/revoke-others');
    await drawSessions();
    heading.focus();
    p.saved();
    say('Signed out everywhere else');
    p.changed('account');
    return true;
  });
  const here = own && button('Sign out here', (e) => busy(e.currentTarget, () => signOut()), 'small ghost');
  function paintSessions(sessions) {
    devicesAt.replaceChildren(art.devices(sessions.length));
    list.replaceChildren(...sessions.map((s) => {
      const name = s.device || 'Unknown device';
      const seen = s.current ? 'This device' : `Last seen ${midSentence(s.last_seen_at)}`;
      const act = !s.current && button('Sign out', () => busy(act, async () => {
        const at = [...list.querySelectorAll('.btn')].indexOf(act);
        try { await api.del('/api/sessions/' + s.id); } catch (e) { p.refuse(why(e), act); return; }
        await drawSessions();
        const next = list.querySelectorAll('.btn');
        (next[Math.min(at, next.length - 1)] || heading).focus();
        p.saved();
        say('Signed out');
        p.changed('account');
      }), 'small ghost');
      // Several rows can name the same device.
      if (act) act.setAttribute('aria-label', `Sign out ${name}, signed in ${midSentence(s.created_at)}, last seen ${midSentence(s.last_seen_at)}`);
      return h('div', { class: 'item' }, h('div', null, h('b', { class: 'cut', title: name }, name),
        h('span', null, [seen, `signed in ${midSentence(s.created_at)}`, s.ip].filter(Boolean).join(' · '))), act);
    }));
    elsewhere.hidden = !sessions.some((s) => !s.current);
  }
  async function drawSessions() {
    const { sessions = [] } = await read('/api/sessions');
    paintSessions(sessions);
  }
  const signedIn = [heading, devicesAt, list];
  if (!link) paintSessions(browsers.sessions || []);
  if (!me.link_session) left.append(...signedIn);
  left.append(h('div', { class: 'acts foot' }, !link && elsewhere, here));

  /* ----- how you get in ----- */

  const side = h('div', { class: 'side' });
  const stranded = h('div', { class: 'trouble' }, icon('warning'), h('div', null,
    h('p', null, h('b', null, 'You have no way to sign in yet.'), h('span', { class: 'told' })),
    h('div', { class: 'copy-line' }, h('code', null, recoverCommand()), (() => {
      const copy = copyButton(ctx, recoverCommand());
      copy.setAttribute('aria-label', 'Copy recovery command');
      return copy;
    })())));
  const setUp = h('div', { class: 'offer' }, h('p', null, h('b', null, 'You can sign in again'), h('br'), 'Sign out, then sign in to see your documents.'),
    h('div', { class: 'acts' }, button('Sign out', (e) => busy(e.currentTarget, () => signOut()), 'small primary')));
  const keyTitle = h('h3', { class: 'big', tabindex: '-1' }, 'How you get in');
  let purpose = null;
  if (preparing) purpose = `Your gateway signs you in. A passkey, password and code here are for when Archive’s own sign-in is on.${deletes ? ' A passkey also confirms it is you before documents are deleted for good.' : ''}`;
  else if (gateway && !deletes) purpose = 'For signing in once Archive’s own sign-in is on.';
  else if (deletes && (gateway || !on.passkeys)) purpose = 'Your fingerprint, face or a security key confirms it is you before documents are deleted for good.';
  const passkeyList = h('div', { class: 'items' });
  const password = factor(p, 'key', 'Password');
  const code = factor(p, 'device', 'Authenticator code');
  const items = h('div', { class: 'items' }, passkeyList, passwords && password.el, (own || preparing) && code.el);
  // A form is only told of as being saved while its request is out, not while a check is asked for.
  const sending = (el, request) => { p.sending(el.querySelector('form'), request); return request; };
  const addBtn = button('Add a passkey', () => addPasskey(), 'small', 'plus');
  const addWrap = h('div', { class: 'add-passkey' }, addBtn);
  const purposeLine = purpose && h('p', { class: 'hint' }, purpose);

  function paintKeys() {
    const { passkeys = [], has_password: hasPassword, has_code: hasCode, no_way_in: noWayIn } = keys;
    const full = whole(on, keys);
    const none = bare(me, on, keys);
    // Only there while it is true: on a phone the side that holds it goes first.
    if (noWayIn || none) side.prepend(stranded);
    else stranded.remove();
    stranded.querySelector('.told').textContent = noWayIn
      ? ' Once you sign out you can’t get back in. Ask an admin for a recovery link before you do; if you are the only admin, run this on the server:'
      : ' Once you sign out you can’t get back in. Add one below, or ask an admin for a recovery link. If you are the only admin, run this on the server:';
    setUp.hidden = !(me.recovery && me.mode !== 'sso' && !noWayIn && full);
    // With passkeys off and none saved there is nothing to offer.
    const showKeys = passkeysOn || passkeys.length > 0;
    const rows = [];
    if (showKeys && !passkeys.length) rows.push(item('passkey', 'No passkeys yet', 'Your fingerprint, face or a security key. No password to remember.'));
    if (showKeys) {
      rows.push(...passkeys.map((k) => {
        const act = !link && !noWayIn && button('Remove', () => removePasskey(k, act), 'small ghost');
        if (act) act.setAttribute('aria-label', `Remove ${k.name}`);
        const meta = `${k.other_address ? 'Made for another address, so it can’t be used here · ' : ''}Added ${dateTime(k.added_at)}${k.last_used_at ? ` · used ${midSentence(k.last_used_at)}` : ' · never used'}`;
        const row = item('passkey', k.name, meta, act || null);
        row.classList.add('wrap');
        return row;
      }));
    }
    passkeyList.replaceChildren(...rows);
    if (!password.isOpen) {
      password.rest(hasPassword ? 'Saved' : 'Not set. It works together with a code.', noWayIn ? '' : hasPassword ? 'Change' : 'Set',
        hasPassword && !hasCode ? 'It only works together with an authenticator code: set one up below.' : '');
      password.act.setAttribute('aria-label', hasPassword ? 'Change password' : 'Set password');
    }
    if (!code.isOpen) {
      code.rest(hasCode ? 'Set up on your phone' : 'Not set up', noWayIn ? '' : hasCode ? 'Replace' : 'Set up');
      code.act.setAttribute('aria-label', hasCode ? 'Replace authenticator code' : 'Set up authenticator code');
    }
    addWrap.hidden = !passkeysOn || Boolean(noWayIn);
    // In a recovery with nothing to sign in with, this is the way on.
    addBtn.classList.toggle('primary', none);
    const nothing = !showKeys && !passwords && !(own || preparing);
    keyTitle.hidden = nothing;
    if (purposeLine) purposeLine.hidden = nothing;
  }
  async function drawKeys() {
    keys = await read('/api/passkeys');
    if (p.open) paintKeys();
  }
  const changed = () => { p.saved(); p.changed('account'); };

  password.act.addEventListener('click', () => {
    const secret = h('input', { class: 'field', type: 'password', autocomplete: 'new-password', minlength: '12', 'aria-label': 'New password' });
    const form = password.open([username(u.email), h('label', { class: 'labelled' }, h('span', null, 'A new password'), secret,
      h('small', null, 'At least 12 characters. It goes with your authenticator code. Your other browsers are signed out; a connected Claude stays connected.'))],
    'Save it', async () => {
      const sent = await recently(p, { action: 'change_password', asked: 'Changing your password needs a recent sign-in. A check with your passkey stands in for it.', gateway },
        (opts) => sending(password.el, api.put('/api/password', { password: secret.value }, opts)));
      if (!sent) return;
      made.add('password');
      // Saved after the panel was closed, the tile still has to hear of it.
      if (!p.open) return p.changed('account');
      password.close();
      await Promise.all([drawKeys(), !me.link_session && drawSessions()]);
      password.act.focus();
      changed();
    });
    secret.focus({ preventScroll: true });
    form.scrollIntoView({ block: 'nearest' });
  });

  code.act.addEventListener('click', () => busy(code.act, async () => {
    let begun;
    try {
      begun = await recently(p, { action: 'reset_code', asked: 'A new authenticator code needs a recent sign-in. A check with your passkey stands in for it.', gateway },
        (opts) => api.post('/api/totp/begin', undefined, opts));
    } catch (e) {
      p.refuse(why(e), code.el);
      return;
    }
    if (!begun || !p.open) return;
    const t = begun.value;
    const field = codeField();
    const form = code.open([
      h('div', { class: 'qr-line' }, qrBox(t.uri), h('div', null,
        h('p', { class: 'hint' }, 'Scan this with your authenticator app, or type this key into it. Then enter the 6 digits it shows. The old code works until you do.'),
        h('code', { class: 'sb-key' }, t.secret.match(/.{1,4}/g).join(' ')),
        h('a', { href: t.uri }, 'Open in authenticator app'))),
      username(u.email), field,
    ], 'Confirm', async () => {
      await sending(code.el, api.post('/api/totp/confirm', { code: field.value }));
      made.add('code');
      if (!p.open) return p.changed('account');
      code.close();
      await drawKeys();
      code.act.focus();
      changed();
    });
    // Where it all fits it stands in the middle; else from its top, so that the code to scan is not scrolled past.
    code.el.scrollIntoView({ block: code.el.offsetHeight < side.clientHeight ? 'center' : 'start' });
    (field.getBoundingClientRect().bottom <= Math.min(innerHeight, side.getBoundingClientRect().bottom) ? field : form).focus({ preventScroll: true });
  }));

  // A removal ends what may have made the person set.
  async function removed() {
    made.delete('passkey');
    session.drop('archive-secured');
    await drawKeys();
    if (!p.open) return p.changed('account');
    (passkeyList.querySelector('.btn') || keyTitle).focus();
    changed();
  }
  function removePasskey(k, act) {
    confirmDialog(ctx, {
      title: `Remove “${k.name}”?`,
      desc: k.only_way ? 'It is your only way to sign in: once you sign out, you need a recovery link from an admin to get back in.' : 'Archive will no longer accept it.',
      label: 'Remove', at: act,
    }, async () => {
      try {
        await api.del('/api/passkeys/' + k.id);
      } catch (e) {
        if (e.status !== 403) throw e;
        // Once this question has closed, so that the page does not close it over again.
        setTimeout(async () => {
          if (!p.open) return;
          try {
            const opts = await proof(p, 'remove_passkey', 'Removing a passkey needs a recent sign-in. A check with a passkey stands in for it.', gateway);
            if (!opts) return;
            await api.del('/api/passkeys/' + k.id, undefined, opts);
            await removed();
          } catch (err) { p.refuse(why(err), act); }
        });
        return;
      }
      await removed();
      return true;
    });
  }

  // Another passkey needs a check with one that works here; without one it rides on a fresh sign-in, and a recovery
  // session is how someone who lost every passkey gets back in.
  function addPasskey() {
    return busy(addBtn, async () => {
      let opts;
      let checked = false;
      p.refuse('', addWrap);
      const added = async () => {
        made.add('passkey');
        await drawKeys();
        if (back && p.open) ctx.navigate(back);
      };
      try {
        if (!me.recovery && await usable()) {
          opts = await proof(p, 'add_passkey', 'Before another passkey is added, confirm with one you already have.', gateway);
          if (!opts) return;
          checked = true;
        }
        const begin = await api.post('/api/passkeys/begin', undefined, opts);
        if (!p.open) return;
        const credential = await passkey(begin.options);
        await api.post('/api/passkeys/finish', { ceremony: begin.ceremony, credential, name: '' });
        // The browser's own dialog outlives the panel: what it made is told of wherever the person now is.
        if (!p.open) {
          made.add('passkey');
          p.changed('account');
          ctx.toast('Passkey added', { kind: 'ok' });
          return;
        }
        changed();
        say('Passkey added');
        await added();
      } catch (e) {
        if (!p.open) return;
        // The check just made has recorded that the passkey this device holds works here.
        if (e.message === HELD) {
          ctx.toast(checked && preparing && on.passkeys ? 'This device already has a passkey for Archive, and it is now ready for own sign-in' : HELD, { kind: 'ok' });
          await added();
          return;
        }
        // What to do about it is too long for a passing message.
        if (e.status === 409) {
          dialog(ctx, { title: 'The passkey wasn’t added', desc: e.message, at: addWrap }, (close) => ({
            body: [], foot: [h('button', { type: 'button', class: 'btn primary', onclick: close }, 'Done')],
          }));
          return;
        }
        // A 403 here means the sign-in is old, which the server's wording does not say.
        if (e.status === 403) { await signAgain(p, gateway); return; }
        p.refuse(why(e), addWrap);
      }
    });
  }

  side.append(setUp,
    ...[me.recovery && me.mode === 'sso' && h('p', { class: 'hint' }, 'This link only opens your own settings. Once your gateway signs you in again, sign out here to see your documents.'),
      keyTitle, purposeLine, items, addWrap].filter(Boolean));
  paintKeys();

  /* ----- your Claude ----- */

  if (claude) side.append(claudeSection(p, claude));
  if (passwordsKept) side.append(lockedSection(p, passwordsKept));

  p.body.replaceChildren(h('div', { class: 'two' }, left, side));
  // Sent here to add one: it is where they are looking.
  if (back && passkeysOn) addBtn.scrollIntoView({ block: 'nearest' });
}

// The person's own connections. Nothing at all where Claude cannot be connected.
function claudeSection(p, { mode, set_up: setUp, clients, connection }) {
  const me = p.ctx.me();
  const box = h('div', { class: 'claude' });
  let list = clients;
  const row = (since, last, act) => item(art.face(me.user, 'm', { fly: false }), me.user.name,
    `Connected since ${date(since)} · ${last ? `last used ${midSentence(last)}` : 'not used yet'}`, act);
  const note = (text) => h('p', { class: 'hint' }, text);
  const draw = () => {
    let inside = list.map((x) => {
      const act = sure(p, 'Disconnect', {
        title: 'Disconnect Claude?', desc: 'Claude stops working with your documents at once. To connect it again, sign in from Claude.',
      }, async () => {
        await api.del('/api/me/claude/' + x.id);
        list = list.filter((y) => y !== x);
        draw();
        box.querySelector('h4')?.focus();
        p.saved();
        p.changed('claude');
        return true;
      });
      const item_ = row(x.since, x.last_used_at, act);
      item_.classList.add('wrap');
      return item_;
    });
    // Behind a gateway Archive holds no connection of its own to end.
    if (mode === 'sso' && connection) {
      inside = [row(connection.since, connection.at, null),
        note('Archive can’t end this connection: remove Archive from Claude’s connectors, and end your session at your gateway.')];
    } else if (!inside.length && setUp) {
      inside = [h('p', { class: 'hint' }, mode === 'sso' ? 'Claude has not connected yet. ' : 'Not connected. ', textButton('How to connect it', () => p.go('claude')))];
    } else if (inside.length && setUp) {
      inside.push(h('p', { class: 'hint' }, textButton('How to connect it', () => p.go('claude'))));
    }
    box.replaceChildren(...(inside.length ? [h('h4', { tabindex: '-1' }, 'Your Claude'), ...inside] : []));
  };
  draw();
  return box;
}

const LONG_DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'long', year: 'numeric' });
function lastDay(iso) {
  const d = new Date(iso);
  const day = new Date();
  if (d.toDateString() === day.toDateString()) return 'today';
  day.setDate(day.getDate() - 1);
  return d.toDateString() === day.toDateString() ? 'yesterday' : LONG_DAY.format(d);
}

// The person's remembered passwords for locked PDFs. Nothing at all while there are none.
function lockedSection(p, passwords) {
  const box = h('div', { class: 'opens' });
  let list = passwords;
  const draw = () => {
    const rows = list.map((x) => {
      const name = x.from || x.file || 'A locked PDF';
      const act = sure(p, 'Remove', {
        title: 'Remove this password?',
        desc: `It opened ${x.from ? `papers from ${x.from}` : 'locked PDFs'}. New ones you add will wait until you type it again. Papers already unlocked stay as they are, and so does your Archive password.`,
      }, async () => {
        await api.del('/api/me/pdf-passwords/' + x.id);
        list = list.filter((y) => y !== x);
        draw();
        // With the last one the section goes, heading and all.
        (box.querySelector('h4') || document.getElementById('panel-title'))?.focus();
        p.ctx.toast('Password removed', { kind: 'ok' });
        p.changed('account');
        return true;
      });
      act.setAttribute('aria-label', `Remove the password for ${name}`);
      const row = item('document', name, `Opened ${plural(x.opened, 'paper', 'papers')}, last ${lastDay(x.last_opened)}`, act);
      // The question stands under the row's words, not squeezed beside them.
      row.classList.add('wrap');
      return row;
    });
    box.replaceChildren(...(rows.length ? [h('h4', { tabindex: '-1' }, 'Passwords for locked PDFs'),
      h('p', { class: 'hint' }, 'Not for signing in: they open locked PDFs you add or email in. Only you see this list, and the passwords are never shown.'),
      h('div', { class: 'items' }, rows)] : []));
  };
  draw();
  return box;
}
