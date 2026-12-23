import { h, codeField } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy, passkey, recoverCommand, session } from '../api.js';
import { loadStyles, signOut } from '../shell.js';
import { qrSvg } from '../qr.js';
import { date, midSentence, dateTime, srow, sgroup, head, seg, dialog, submitter, confirmDialog, permBadges, addCleanup, say, copyline } from './ui.js';
import { connectSteps } from './connect.js';

// qrSvg throws when the text is too long for a code (a very long email); the key and link still work.
const qrBox = (uri) => {
  try { return h('div', { class: 'qr-box' }, qrSvg(uri, 'QR code for your authenticator app')); }
  catch { return h('p', { class: 't2 cl' }, 'Too long for a QR code; type the key into your app.'); }
};

function sessionRows(ctx, list, signedOut) {
  return list.map((s) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small' }, icon('device', 's')),
    h('div', { class: 'body' }, s.device || 'Unknown device', s.current && [' ', h('span', { class: 'badge tiny accent' }, 'This device')],
      h('div', { class: 's' }, [s.ip, `signed in ${midSentence(s.created_at)}`, `last seen ${midSentence(s.last_seen_at)}`].filter(Boolean).join(' · '))),
    h('div', { class: 'acts' }, !s.current && h('button', {
      type: 'button', class: 'btn ghost small',
      // Several rows can name the same device.
      'aria-label': `Sign out ${s.device || 'Unknown device'}, signed in ${midSentence(s.created_at)}, last seen ${midSentence(s.last_seen_at)}`,
      onclick: (e) => {
        const at = [...e.currentTarget.closest('.rule').parentNode.querySelectorAll('.acts button')].indexOf(e.currentTarget);
        return busy(e.currentTarget, async () => {
          try { await api.del('/api/sessions/' + s.id); await signedOut(at); } catch (err) { ctx.toast(err.message, { kind: 'bad' }); }
        });
      },
    }, 'Sign out'))));
}

// The person's own Claude connections, and how to make one. Draws nothing where Claude cannot be connected.
function claudeSection(ctx, box, { mode, clients, set_up: setUp, url, connection }) {
  let list = clients;
  const row = (x) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
    h('div', { class: 'body' }, `Connected since ${date(x.since)}`,
      h('div', { class: 's' }, x.last_used_at ? `Last used ${midSentence(x.last_used_at)}` : 'Not used yet')),
    h('div', { class: 'acts' }, h('button', {
      type: 'button', class: 'btn ghost small',
      onclick: () => confirmDialog(ctx, {
        title: 'Disconnect Claude?', desc: 'Claude stops working with your documents at once. To connect it again, sign in from Claude.', label: 'Disconnect',
      }, async () => {
        await api.del('/api/me/claude/' + x.id);
        list = list.filter((y) => y !== x);
        draw();
      }),
    }, 'Disconnect')));
  const steps = setUp ? [sgroup('Connect Claude', 'Claude acts as you: it sees and changes what you can.', h('details', { class: 'how' }, h('summary', null, 'How to connect Claude'), connectSteps(ctx, { url, mode })))] : [];
  const draw = () => {
    let rows = list.map(row);
    if (mode === 'sso') {
      const note = (text) => h('div', { class: 'rule' }, h('div', { class: 'body t2' }, text));
      rows = [];
      if (connection) {
        rows = [h('div', { class: 'rule' },
          h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
          h('div', { class: 'body' }, `Connected since ${date(connection.since)}`, h('div', { class: 's' }, `Last used ${midSentence(connection.at)}`))),
        note('Archive can’t end this connection: remove Archive from Claude’s connectors, and end your session at your gateway.')];
      } else if (setUp) {
        rows = [note('Claude has not connected yet.')];
      }
    }
    box.replaceChildren(...(rows.length ? [sgroup('Claude', '', rows)] : []), ...steps);
  };
  draw();
}

const THEMES = [['dark', 'Dark'], ['light', 'Light'], ['system', 'System']];
// api.js's words for a browser that refuses to register a passkey it already holds.
const HELD = 'This device already has a passkey for Archive.';

// A passkey made for another address cannot pass a check here.
const usable = async () => (await api.get('/api/passkeys')).passkeys.some((k) => !k.other_address);

// Tells a password manager whose secret it is saving.
const username = (email) => h('input', { class: 'vh', type: 'email', autocomplete: 'username', name: 'email', value: email, readonly: true, tabindex: '-1', 'aria-hidden': 'true' });

const STALE = 'For your safety this needs a recent sign-in. Sign out, sign in again, then try again.';

// Behind a gateway only its own sign-out ends the sign-in, so an old one gets the link to it.
function report(ctx, e, gateway) {
  if (e.message !== STALE) return ctx.toast(e.message, { kind: 'bad' });
  const desc = gateway ? 'This needs a recent sign-in. Sign out of your gateway, sign in again, then try again.' : STALE;
  dialog(ctx, { title: 'Sign in again', desc }, (close) => ({
    body: [],
    foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'),
      gateway ? h('a', { class: 'btn primary', href: '/cdn-cgi/access/logout' }, 'Sign out of the gateway')
        : h('button', { type: 'button', class: 'btn primary', onclick: (e2) => busy(e2.currentTarget, () => signOut()) }, 'Sign out')],
  }));
}

// Changing how you sign in needs a recent sign-in. When the server refuses, a passkey check
// stands in for it; someone with no passkey has to sign in again. Behind a gateway a fresh sign-in
// also stands in for a check that fails, as it does with a passkey made for another address.
async function recently(action, call, gateway, gone) {
  try {
    return await call();
  } catch (e) {
    if (e.status !== 403) throw e;
    if (!(await usable())) throw new Error(STALE);
    let grant;
    try {
      const check = await api.post('/api/stepup/begin', { action });
      if (gone?.()) throw new Error('Cancelled.');
      const credential = await passkey(check.options);
      // Cancelled while the passkey was being checked.
      if (gone?.()) throw new Error('Cancelled.');
      grant = await api.post('/api/stepup/finish', { ceremony: check.ceremony, credential });
    } catch (failed) {
      // Only the check was lost: the change itself was never sent.
      throw gateway && !gone?.() ? new Error(STALE) : Object.assign(failed, { unanswered: false });
    }
    return call({ headers: { 'X-Archive-Stepup': grant.token } });
  }
}

// gone says the page has been left, after which nothing is opened.
function totpDialog(ctx, redraw, gateway, gone) {
  const code = codeField();
  return recently('reset_code', (opts) => api.post('/api/totp/begin', undefined, opts), gateway, gone).then((t) => !gone() && dialog(ctx, { title: 'Set up your code', desc: 'Use an authenticator app. A new code replaces the old one once you confirm it.' }, (close) => {
    const { note, btn } = submitter('Confirm', async () => {
      await api.post('/api/totp/confirm', { code: code.value });
      close();
      ctx.toast('Authenticator code saved', { kind: 'ok' });
      await redraw();
      return true;
    });
    return {
      body: [
        h('p', { class: 't2 cl' }, 'Scan the code with your app, or choose “enter a setup key” and type this key.'),
        qrBox(t.uri),
        h('code', { class: 'setup-key mono' }, t.secret.match(/.{1,4}/g).join(' ')),
        h('a', { class: 'btn small self-start', href: t.uri }, 'Open in authenticator app'),
        username(ctx.me().user.email),
        h('label', null, h('span', { class: 'label' }, 'Then enter the 6-digit code it shows'), code), note],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
    // The first field is the hidden user name.
  })).then((shown) => {
    if (!shown) return;
    const { panel } = shown;
    const body = panel.querySelector('.panel-body');
    for (const el of [panel, body]) el.scrollTop = 0;
    // Going to a box that is out of sight would scroll past what is to be scanned.
    const foot = panel.querySelector('.panel-foot');
    // The foot's padding is see-through, so what is under it alone still shows.
    const fold = Math.min(...[panel, body].map((el) => el.getBoundingClientRect().bottom), foot.getBoundingClientRect().top + parseFloat(getComputedStyle(foot).paddingTop));
    (code.getBoundingClientRect().bottom <= fold ? code : panel).focus({ preventScroll: true });
  }).catch((e) => { if (!gone()) report(ctx, e, gateway); });
}

function passwordDialog(ctx, has, redraw, gateway) {
  const desc = 'At least 12 characters. It goes with your authenticator code. Your other browsers are signed out; a connected Claude stays connected.';
  const secret = h('input', { class: 'field', type: 'password', autocomplete: 'new-password', minlength: '12', 'aria-label': 'New password' });
  dialog(ctx, { title: has ? 'Change your password' : 'Set your password', desc }, (close) => {
    const { note, btn } = submitter('Save', async () => {
      try {
        await recently('change_password', (opts) => api.put('/api/password', { password: secret.value }, opts), gateway, () => btn.closest('[inert]'));
      } catch (e) {
        if (!gateway || e.message !== STALE) throw e;
        close();
        report(ctx, e, gateway);
        return;
      }
      close();
      ctx.toast('Password saved. A connected Claude stays connected.', { kind: 'ok' });
      await redraw();
      return true;
    });
    return {
      body: [username(ctx.me().user.email), h('label', null, h('span', { class: 'label' }, 'New password'), secret), note],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
  });
  // The first field is the hidden user name.
  secret.focus();
}

// Another passkey needs a check with one that works here; without one it rides on a fresh
// sign-in, and a recovery session is how someone who lost every passkey gets back in.
// readies says that passkeys will sign this person in once own sign-in is on.
async function addPasskey(ctx, redraw, gateway, readies, gone) {
  let checked = false;
  try {
    let opts;
    if (!ctx.me().recovery && await usable()) {
      const check = await api.post('/api/stepup/begin', { action: 'add_passkey' });
      if (gone()) return;
      const credential = await passkey(check.options);
      const grant = await api.post('/api/stepup/finish', { ceremony: check.ceremony, credential });
      opts = { headers: { 'X-Archive-Stepup': grant.token } };
      checked = true;
    }
    const begin = await api.post('/api/passkeys/begin', undefined, opts);
    if (gone()) return;
    const credential = await passkey(begin.options);
    await api.post('/api/passkeys/finish', { ceremony: begin.ceremony, credential, name: '' });
    ctx.toast('Passkey added', { kind: 'ok' });
    await redraw();
  } catch (e) {
    // The check just made has recorded that the passkey this device holds works here.
    if (e.message === HELD) {
      ctx.toast(checked && readies ? 'This device already has a passkey for Archive, and it is now ready for own sign-in' : HELD, { kind: 'ok' });
      await redraw();
      return;
    }
    if (gone()) return;
    // What to do about a refusal is too long for a passing message.
    if (e.status === 409) {
      dialog(ctx, { title: 'The passkey wasn’t added', desc: e.message }, (close) => ({
        body: [], foot: [h('button', { type: 'button', class: 'btn primary', onclick: close }, 'Done')],
      }));
      return;
    }
    // A 403 here means the sign-in is old, which the server's wording does not say.
    report(ctx, e.status === 403 ? new Error(STALE) : e, gateway);
  }
}

// Every read the Account page makes. A passkey-link session reaches only the first list, and a
// test calls each of them in such a session, so a read added anywhere else cannot slip in.
const ACCOUNT_READS = {
  link: ['/api/login/next', '/api/passkeys'],
  full: ['/api/sessions', '/api/me/claude'],
};

export async function account(c, ctx) {
  const me = ctx.me();
  const gone = () => !c.isConnected;
  // The page that sent someone here to make a passkey, to go back to once there is one.
  const back = session.get('archive-back');
  session.drop('archive-back');
  const read = (path) => {
    // A link session is refused the rest: draw nothing for it rather than fail the page.
    if (me.link_session && !ACCOUNT_READS.link.includes(path)) return Promise.resolve({});
    return api.get(path);
  };
  const own = me.mode !== 'sso' || Boolean(me.recovery);
  const manages = !me.link_session && me.perms.includes('manage_settings');
  const gateway = !own;
  // Behind a gateway, whoever can switch it off needs a way in of their own first.
  const preparing = gateway && manages;
  // Deleting for good asks for a passkey, however the person signs in.
  const deletes = !me.link_session && me.perms.includes('empty_trash');
  const on = await read('/api/login/next').then((n) => n, () => ({ passkeys: true, password_code: true, unknown: true }));
  const passkeysOn = preparing || deletes || (own && on.passkeys);
  const passwords = preparing || (own && on.password_code);
  const u = me.user;
  const names = me.all_collections ? ['Everything'] : me.collections.map((x) => x.name);
  c.append(head('Your account'));
  // A recovery session opens settings and nothing else, which the page would not otherwise say.
  const leave = h('button', { type: 'button', class: 'btn', onclick: (e) => busy(e.currentTarget, () => signOut()) }, icon('sign-out', 's'), 'Sign out');
  const recovering = h('div', { class: 'body' }, me.mode === 'sso'
    ? 'This link only opens your own settings. Once your gateway signs you in again, sign out here to see your documents.'
    : 'This link only opens your own settings. Once you have added a way to sign in, sign out and sign in with it to see your documents.');
  const unset = recovering.textContent;
  if (me.recovery) c.append(h('div', { class: 'card rule recovering' }, recovering, h('div', { class: 'acts' }, leave)));
  // What was made here: only a whole way in says the person is set, since a password or a code from before
  // may be the half they lost.
  const made = new Set();
  const stranded = h('div', { class: 'card rule recovering', hidden: true }, h('div', { class: 'body' },
    'You have no way to sign in yet, so once you sign out you can’t get back in. Ask an admin for a recovery link before you do; if you are the only admin, run this on the server:',
    copyline(ctx, recoverCommand(), 'recovery command')));
  c.append(stranded);
  // What adds a way in, all of which the server would refuse someone stranded.
  const adding = [];
  const addsAWay = (n) => { adding.push(n); return n; };
  // A recovery session is refused Users and groups.
  const renames = !me.recovery && me.perms.includes('manage_users');
  const profile = sgroup('Profile', '', [
      srow('Name', h('span', null, u.name), renames ? h('a', { href: '#/settings/users' }, 'Change it under Users and groups') : 'An admin can change it.'),
      srow('Email', h('span', { class: 't2' }, u.email), 'It can’t be changed. A new address needs a new invite.'),
      srow('Groups', h('div', { class: 'row-flex' }, (u.groups || []).map((g) => h('span', { class: 'badge' }, g)))),
      srow('Can see', h('div', { class: 'row-flex' }, names.map((n) => h('span', { class: 'badge' }, n)))),
      srow('Can do', h('div', { class: 'row-flex' }, permBadges(me.perms))),
    ]);
  const themes = seg(THEMES, ctx.theme(), 'Theme', (v) => ctx.setTheme(v));
  // The account menu and another tab change it too.
  const paint = () => [...themes.children].forEach((b, i) => b.setAttribute('aria-pressed', String(THEMES[i][0] === ctx.theme())));
  addEventListener('archive-theme', paint);
  addCleanup(() => removeEventListener('archive-theme', paint));
  const about = [profile, sgroup('Appearance', '', srow('Theme', themes))];
  // Someone on a recovery link came for the sign-in sections, so those go first.
  if (!me.recovery) c.append(...about);
  const keys = h('div');
  const sessions = h('div');
  let keysGroup;
  let hasPassword = false;
  const setPassword = h('button', { type: 'button', class: 'btn small', onclick: () => passwordDialog(ctx, hasPassword, () => { made.add('password'); return Promise.all([drawKeys(), !me.link_session && drawSessions()]); }, gateway) }, 'Set password');
  const setCode = h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => totpDialog(ctx, () => { made.add('code'); return drawKeys(); }, gateway, gone)) }, 'Set up');
  const needsCode = h('div', { class: 's', hidden: true }, 'It only works together with an authenticator code: set one up below.');
  const drawKeys = async () => {
    const { passkeys = [], has_password: password, has_code: code, no_way_in: noWayIn } = await read('/api/passkeys');
    stranded.hidden = !noWayIn;
    // It may understate, never overstate: what was made here has still to be there, and known to sign people in.
    const secured = session.get('archive-secured');
    const byPasskey = on.passkeys && passkeys.some((k) => !k.other_address) && (made.has('passkey') || secured);
    const byCode = on.password_code && password && code && ((made.has('password') && made.has('code')) || secured);
    const whole = !on.unknown && (byPasskey || byCode);
    recovering.textContent = me.recovery && me.mode !== 'sso' && !noWayIn && whole ? 'You’re set. Sign out, then sign in to see your documents.' : unset;
    for (const n of adding) n.hidden = Boolean(noWayIn);
    hasPassword = Boolean(password);
    setPassword.textContent = hasPassword ? 'Change password' : 'Set password';
    needsCode.hidden = !hasPassword || Boolean(code);
    setCode.textContent = code ? 'Replace' : 'Set up';
    // With passkeys off and none saved the section has nothing to offer.
    keysGroup.hidden = !passkeysOn && !passkeys.length;
    keys.replaceChildren(...(passkeys.length ? passkeys.map((k) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small' }, icon('passkey', 's')),
      h('div', { class: 'body' }, k.name, h('div', { class: 's' }, k.other_address && 'Made for another address, so it can’t be used here · ',
        `Added ${dateTime(k.added_at)}${k.last_used_at ? ` · used ${midSentence(k.last_used_at)}` : ' · never used'}`)),
      !me.link_session && !noWayIn && h('div', { class: 'acts' }, h('button', {
        type: 'button', class: 'btn ghost small',
        onclick: () => confirmDialog(ctx, { title: `Remove “${k.name}”?`, desc: k.only_way
          ? 'It is your only way to sign in: once you sign out, you need a recovery link from an admin to get back in.'
          : 'Archive will no longer accept it.', label: 'Remove' }, async (btn) => {
          try {
            await recently('remove_passkey', (opts) => api.del('/api/passkeys/' + k.id, undefined, opts), gateway, () => btn.closest('[inert]'));
          } catch (e) {
            if (!gateway || e.message !== STALE) throw e;
            // After this dialog has closed itself, or it would take the new one with it.
            setTimeout(() => { if (!gone()) report(ctx, e, gateway); });
            return;
          }
          // What made the person set may be the one just removed.
          made.delete('passkey');
          session.drop('archive-secured');
          await drawKeys();
        }),
      }, 'Remove')))) : [h('div', { class: 'rule t2' }, 'No passkeys yet.')]));
  };
  const drawSessions = async () => {
    const { sessions: list = [] } = await read('/api/sessions');
    sessions.replaceChildren(...sessionRows(ctx, list, signedOut));
    elsewhere.hidden = !list.some((s) => !s.current);
  };
  const signedOut = async (at) => {
    await drawSessions();
    say('Signed out');
    const left = sessions.querySelectorAll('.acts button');
    const heading = signedIn.querySelector('.ttl');
    heading.tabIndex = -1;
    (left[Math.min(at, left.length - 1)] || heading).focus();
  };
  const elsewhere = h('button', {
    type: 'button', class: 'btn small', hidden: true,
    onclick: () => confirmDialog(ctx, {
      title: 'Sign out everywhere else?',
      desc: `Every other browser signed in as you is signed out; this one stays. It does not disconnect Claude, remove your passkeys or change your password. Unused links for adding a passkey or getting back in stop working.${gateway ? ' Your gateway’s own sign-in is not ended.' : ''}`,
      label: 'Sign out everywhere else',
    }, async () => {
      await api.post('/api/sessions/revoke-others');
      ctx.toast('Signed out everywhere else', { kind: 'ok' });
      await drawSessions();
      return true;
    }),
  }, 'Sign out everywhere else');
  if (preparing) c.append(h('p', { class: 'hint after' }, 'Your password and your code here are for when Archive’s own sign-in is on. Until then your gateway signs you in.'));
  let purpose = 'Sign in with your fingerprint, face or a security key. No password to remember.';
  if (gateway && !deletes) purpose = 'For signing in once Archive’s own sign-in is on.';
  else if (gateway || !on.passkeys) purpose = 'Your fingerprint, face or a security key confirms it is you before documents are deleted for good.';
  const added = async () => {
    made.add('passkey');
    await drawKeys();
    if (back && !gone()) ctx.navigate(back);
  };
  const add = passkeysOn && h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => addPasskey(ctx, added, gateway, preparing && on.passkeys, gone)) }, icon('plus', 's'), 'Add a passkey');
  keysGroup = sgroup('Passkeys', purpose, keys, add && addsAWay(add));
  c.append(keysGroup);
  if (passwords) {
    c.append(addsAWay(sgroup('Password', 'For signing in with your email address.', h('div', { class: 'rule' },
      h('div', { class: 'body' }, 'Your password', needsCode),
      h('div', { class: 'acts' }, setPassword)))));
  }
  if (own || preparing) {
    c.append(addsAWay(sgroup('Authenticator code', 'The 6-digit code that goes with a password.', h('div', { class: 'rule' },
      h('div', { class: 'body' }, 'Set up or replace your authenticator code'),
      h('div', { class: 'acts' }, setCode)))));
  }
  if (me.recovery) c.append(...about);
  const signedIn = sgroup('Where you’re signed in', '', sessions, elsewhere);
  if (!me.link_session) c.append(signedIn);
  const claude = h('div');
  c.append(claude);
  if (own && !me.recovery) c.append(h('div', { class: 'after' }, leave));
  // A recovery session is refused the connections.
  const drawClaude = async () => {
    // The steps are laid out as on the Claude page.
    const [mine] = await Promise.all([read('/api/me/claude'), loadStyles('settings/claude')]);
    claudeSection(ctx, claude, mine);
  };
  await Promise.all([drawKeys(), !me.link_session && drawSessions(), !me.recovery && drawClaude()]);
}
