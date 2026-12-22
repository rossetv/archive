// Settings: one screen, a page per topic (#/settings/:page). Everything shown is what the API sends;
// secrets are write-only, so a stored key or password is never displayed.
import { h } from './dom.js';
import { icon } from './icons.js';
import { api, busy, passkey } from './api.js';
import { loadStyles, signOut } from './shell.js';
import { qrSvg } from './qr.js';

// qrSvg throws when the text is too long for a code (a very long email); the key and link still work.
const qrBox = (uri) => {
  try { return h('div', { class: 'qr-box' }, qrSvg(uri, 'QR code for your authenticator app')); }
  catch { return h('p', { class: 't2 cl' }, 'Too long for a QR code; type the key into your app.'); }
};

/* ---------- small helpers ---------- */

const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' });
const DAY_YEAR = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
const CLOCK = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });

function parse(iso) {
  const d = iso ? new Date(iso) : null;
  return d && !Number.isNaN(d.getTime()) ? d : null;
}
const date = (iso) => { const d = parse(iso); return d ? DAY_YEAR.format(d) : ''; };
const dateTime = (iso) => { const d = parse(iso); return d ? `${DAY_YEAR.format(d)}, ${CLOCK.format(d)}` : ''; };
const midSentence = (iso) => when(iso).replace('Today', 'today');
export function when(iso) {
  const d = parse(iso);
  if (!d) return '';
  const now = new Date();
  if (d.toDateString() === now.toDateString()) return `Today ${CLOCK.format(d)}`;
  return `${(d.getFullYear() === now.getFullYear() ? DAY : DAY_YEAR).format(d)}, ${CLOCK.format(d)}`;
}
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

const srow = (label, control, hint, cls) => h('div', { class: ['srow', cls] },
  h('div', { class: 'head' }, h('span', null, label)),
  h('div', { class: 'control' }, control),
  hint && h('p', { class: 'hint' }, hint));

const sgroup = (title, sub, inner, extra) => h('section', { class: 'sgroup' },
  h('div', { class: 'sgroup-h' }, h('div', null, h('div', { class: 'ttl' }, title), sub && h('div', { class: 'subt' }, sub)), extra),
  h('div', { class: 'card' }, inner));

const head = (title, sub, action) => h('div', { class: 'page-head' }, h('div', null, h('h1', { class: 'title-1' }, title), sub && h('p', { class: 'sub' }, sub)), action);

const status = (kind, text) => h('span', { class: ['status', kind === 'bad' && 'err'] }, h('span', { class: ['dot', kind] }), h('span', null, text));

const input = (attrs) => h('input', { class: 'field compact', ...attrs });

function select(options, value, attrs) {
  const el = h('select', { class: 'field compact auto', ...attrs },
    options.map(([v, label]) => h('option', { value: v, selected: String(v) === String(value) }, label)));
  el.value = String(value);
  return el;
}

function toggle(on, label, onchange) {
  const b = h('button', { type: 'button', class: 'toggle', role: 'switch', 'aria-checked': String(on), 'aria-label': label });
  b.addEventListener('click', () => {
    const next = b.getAttribute('aria-checked') !== 'true';
    b.setAttribute('aria-checked', String(next));
    onchange(next);
  });
  return b;
}

function seg(options, value, label, onpick) {
  const g = h('div', { class: 'seg', role: 'group', 'aria-label': label });
  const paint = (v) => [...g.children].forEach((b, i) => b.setAttribute('aria-pressed', String(options[i][0] === v)));
  options.forEach(([v, text]) => g.append(h('button', { type: 'button', onclick: () => { paint(v); onpick(v); } }, text)));
  paint(value);
  return g;
}

// A labelled tick box; get() says whether it is ticked.
function checkbox(label, sub, on, onchange) {
  const box = h('button', { type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(on) }, icon('check', 's'));
  box.addEventListener('click', () => {
    box.setAttribute('aria-checked', String(box.getAttribute('aria-checked') !== 'true'));
    if (onchange) onchange();
  });
  return { el: h('label', { class: 'checkline' }, box, h('span', null, label, sub && h('small', null, sub))), get: () => box.getAttribute('aria-checked') === 'true' };
}

const notice = (text) => h('p', { class: 'alert', role: 'alert' }, text);

function failed(e) {
  return h('div', { class: 'empty' }, icon('warning', 'xl'), h('h2', null, 'This page didn’t load'), h('p', null, e.message || 'Something went wrong.'));
}

async function copy(ctx, text) {
  try {
    await navigator.clipboard.writeText(text);
    ctx.toast('Copied');
  } catch {
    ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
  }
}

const copyline = (ctx, text) => h('div', { class: 'copyline' }, h('code', null, text),
  h('button', { type: 'button', class: 'btn small', onclick: () => copy(ctx, text) }, icon('copy', 's'), 'Copy'));

/* ---------- dialogs ---------- */

// build(close) returns {body, foot}; the dialog is a sheet over the page.
function dialog(ctx, { title, desc, wide }, build) {
  let handle;
  const close = () => handle.close();
  const { body, foot } = build(close);
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, title), h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close'))),
    desc ? h('p', { class: 'desc' }, desc) : '',
    h('div', { class: 'panel-body' }, body),
    foot ? h('div', { class: 'panel-foot' }, foot) : '');
  handle = ctx.sheet(content, { label: title, wide });
  return handle;
}

// A save button that runs fn, shows its error in the dialog and closes on success.
function submitter(label, fn, { danger } = {}) {
  const note = h('div', { class: 'dlg-note' });
  const btn = h('button', { type: 'button', class: ['btn', danger ? 'danger' : 'primary'] }, label);
  btn.addEventListener('click', () => busy(btn, async () => {
    note.replaceChildren();
    try { await fn(); } catch (e) { note.append(notice(e.message)); }
  }));
  return { note, btn };
}

function confirmDialog(ctx, { title, desc, label, danger = true, extra }, fn) {
  dialog(ctx, { title, desc }, (close) => {
    const { note, btn } = submitter(label, async () => { await fn(btn); close(); }, { danger });
    return { body: [extra, note], foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn] };
  });
}

function showLink(ctx, title, desc, link) {
  dialog(ctx, { title, desc }, (close) => ({
    body: [copyline(ctx, link.url), link.expires_at && h('p', { class: 'hint' }, `Works once. Expires ${midSentence(link.expires_at)}.`)],
    foot: [h('button', { type: 'button', class: 'btn primary', onclick: close }, 'Done')],
  }));
}

/* ---------- unsaved changes ---------- */

let cleanup = [];

export function destroy() {
  const fns = cleanup;
  cleanup = [];
  fns.forEach((fn) => fn());
}

// A floating bar that appears when something changes. onSave resolves when saved.
function savebar(ctx, onSave, onDiscard) {
  let bar = null;
  const remove = () => { if (bar) bar.remove(); bar = null; };
  cleanup.push(remove);
  return {
    remove,
    mark() {
      if (bar) return;
      const save = h('button', { type: 'button', class: 'btn primary small' }, 'Save');
      save.addEventListener('click', () => busy(save, async () => {
        try {
          await onSave();
          remove();
          ctx.toast('Saved. Recorded in the security log.', { kind: 'ok' });
        } catch (e) {
          ctx.toast(e.message, { kind: 'bad' });
        }
      }));
      bar = h('div', { class: 'savebar glass', role: 'region', 'aria-label': 'Unsaved changes' },
        h('span', { class: 'msg' }, 'Unsaved changes'),
        h('button', { type: 'button', class: 'btn ghost small', onclick: () => { remove(); onDiscard(); } }, 'Discard'),
        save);
      ctx.barHost.append(bar);
    },
  };
}

const reload = (ctx) => ctx.navigate(location.hash);

/* ---------- the frame ---------- */

const PERM_LABELS = {
  view: 'View', download: 'Download', upload: 'Upload', edit: 'Edit details', trash: 'Move to Trash',
  restore: 'Restore from Trash', empty_trash: 'Empty the Trash', manage_settings: 'Change settings', manage_users: 'Manage people',
};

// [page, label, icon, permission needed]
const NAV = [
  ['You', [['account', 'Your account', 'user', null]]],
  ['Archive', [
    ['signin', 'Sign-in', 'key', 'manage_settings'], ['users', 'Users and groups', 'users', 'manage_users'],
    ['collections', 'Collections', 'folder', 'manage_settings'], ['ai', 'AI providers', 'sparkle', 'manage_settings'],
    ['rules', 'Classification rules', 'rules', 'manage_settings'], ['email', 'Email inbox', 'mail', 'manage_settings'],
    ['taxonomy', 'Tags, types and senders', 'tag', 'manage_settings'], ['claude', 'Claude connector', 'plug', 'manage_settings'],
  ]],
  ['Records', [['log', 'Security log', 'log', 'manage_settings']]],
];

export async function render(root, params, ctx) {
  await loadStyles('settings');
  // A recovery session may fix sign-in and nothing else; a passkey link's session cannot even open the sign-in settings.
  const recovering = Boolean(ctx.me().recovery);
  const groups = NAV.map(([cap, items]) => [cap, items.filter(([k, , , perm]) => (!perm || ctx.can(perm)) && (!recovering || k === 'account' || (k === 'signin' && !ctx.me().link_session)))]).filter(([, items]) => items.length);
  const allowed = new Set(groups.flatMap(([, items]) => items.map(([k]) => k)));
  if (ctx.isAdmin() && !recovering) allowed.add('overview');
  let page = params.page;
  if (!page) page = ctx.isAdmin() && !recovering ? 'overview' : 'account';
  if (!allowed.has(page)) page = 'account';

  const bad = new Set((ctx.me().warnings || []).filter((w) => w.state === 'bad').map((w) => w.key));
  const nav = h('nav', { class: 'snav', 'aria-label': 'Settings' }, groups.map(([cap, items]) => h('div', { class: 'grp' },
    h('div', { class: 'cap' }, cap),
    items.map(([k, label, ic]) => h('a', { href: '#/settings/' + k, class: page === k && 'on', 'aria-current': page === k ? 'page' : null },
      icon(ic, 's'), label, bad.has(k) && h('span', { class: 'dot bad', role: 'img', 'aria-label': 'needs attention' }))))));
  const content = h('div', { class: 'spage' });
  root.append(h('div', { class: 'sframe' }, nav, h('div', null,
    page !== 'overview' && ctx.isAdmin() && !recovering && h('a', { class: 's-back', href: '#/settings/overview' }, icon('chevron-left', 's'), 'Settings'),
    content)));
  try {
    await PAGES[page](content, ctx);
  } catch (e) {
    content.replaceChildren(failed(e));
  }
}

/* ---------- overview ---------- */

const PART_ICONS = { email: 'mail', ai: 'sparkle', claude: 'plug', users: 'users', collections: 'folder', signin: 'key', rules: 'rules', taxonomy: 'tag', log: 'log' };

async function overview(c) {
  const { parts } = await api.get('/api/health');
  c.append(head('Settings', 'Archive’s health at a glance. Claude can never change anything here.'),
    h('div', { class: 'overview' }, parts.map((p) => h('a', { class: 'card', href: p.link },
      h('span', { class: 'top-line' }, icon(PART_ICONS[p.key] || 'info', 's'), h('span', { class: 'fn' }, p.title)),
      h('span', { class: 'headline' }, p.summary),
      p.state !== 'info' && h('span', { class: ['status fn', p.state === 'bad' && 'err'] }, h('span', { class: ['dot', p.state] }), p.state === 'bad' ? 'Needs attention' : p.state === 'warn' ? 'Warning' : 'Working')))));
}

/* ---------- your account ---------- */

function sessionRows(ctx, list, redraw) {
  return list.map((s) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small' }, icon('document', 's')),
    h('div', { class: 'body' }, s.device || 'Unknown device', s.current && [' ', h('span', { class: 'badge tiny accent' }, 'This device')],
      h('div', { class: 's' }, [s.ip, `signed in ${midSentence(s.created_at)}`, `last seen ${midSentence(s.last_seen_at)}`].filter(Boolean).join(' · '))),
    h('div', { class: 'acts' }, !s.current && h('button', {
      type: 'button', class: 'btn ghost small',
      onclick: (e) => busy(e.currentTarget, async () => {
        try { await api.del('/api/sessions/' + s.id); await redraw(); } catch (err) { ctx.toast(err.message, { kind: 'bad' }); }
      }),
    }, 'Sign out'))));
}

// Changing how you sign in needs a recent sign-in. When the server refuses, a passkey check
// stands in for it; someone with no passkey has to sign in again.
async function recently(action, call, gone = () => false) {
  try {
    return await call();
  } catch (e) {
    if (e.status !== 403) throw e;
    if (!(await api.get('/api/passkeys')).passkeys.length) throw new Error('For your safety this needs a recent sign-in. Sign out below, sign in again, then try again.');
    const check = await api.post('/api/stepup/begin', { action });
    const credential = await passkey(check.options);
    // Cancelled while the passkey was being checked.
    if (gone()) return;
    const grant = await api.post('/api/stepup/finish', { ceremony: check.ceremony, credential });
    return call({ headers: { 'X-Archive-Stepup': grant.token } });
  }
}

function totpDialog(ctx, redraw) {
  recently('reset_code', (opts) => api.post('/api/totp/begin', undefined, opts)).then((t) => dialog(ctx, { title: 'Set up your code', desc: 'Use an authenticator app. A new code replaces the old one once you confirm it.' }, (close) => {
    const code = h('input', { class: 'field code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '6', placeholder: '••••••', 'aria-label': 'Code' });
    const { note, btn } = submitter('Confirm', async () => {
      await api.post('/api/totp/confirm', { code: code.value.trim() });
      close();
      ctx.toast('Authenticator code saved', { kind: 'ok' });
      await redraw();
    });
    return {
      body: [
        h('p', { class: 't2 cl' }, 'Scan the code with your app, or choose “enter a setup key” and type this key.'),
        qrBox(t.uri),
        h('code', { class: 'setup-key mono' }, t.secret.match(/.{1,4}/g).join(' ')),
        h('a', { class: 'btn small self-start', href: t.uri }, 'Open in authenticator app'),
        h('label', null, h('span', { class: 'label' }, 'Then enter the 6-digit code it shows'), code), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  })).catch((e) => ctx.toast(e.message, { kind: 'bad' }));
}

// A second passkey needs a passkey check first; the first one rides on a fresh sign-in,
// and a recovery session is how someone who lost every passkey gets back in.
async function addPasskey(ctx, redraw) {
  try {
    let opts;
    if (!ctx.me().recovery && (await api.get('/api/passkeys')).passkeys.length) {
      const check = await api.post('/api/stepup/begin', { action: 'add_passkey' });
      const credential = await passkey(check.options);
      const grant = await api.post('/api/stepup/finish', { ceremony: check.ceremony, credential });
      opts = { headers: { 'X-Archive-Stepup': grant.token } };
    }
    const begin = await api.post('/api/passkeys/begin', undefined, opts);
    const credential = await passkey(begin.options);
    await api.post('/api/passkeys/finish', { ceremony: begin.ceremony, credential, name: '' });
    ctx.toast('Passkey added', { kind: 'ok' });
    await redraw();
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
  }
}

// Every read the Account page makes. A passkey-link session reaches only the first list, and a
// test calls each of them in such a session, so a read added anywhere else cannot slip in.
const ACCOUNT_READS = {
  link: ['/api/login/next', '/api/passkeys'],
  full: ['/api/sessions'],
};

async function account(c, ctx) {
  const me = ctx.me();
  const read = (path) => {
    // A link session is refused the rest: draw nothing for it rather than fail the page.
    if (me.link_session && !ACCOUNT_READS.link.includes(path)) return Promise.resolve({});
    return api.get(path);
  };
  const own = me.mode !== 'sso' || Boolean(me.recovery);
  const passkeysOn = await read('/api/login/next').then((n) => n.passkeys, () => true);
  const u = me.user;
  const names = me.all_collections ? ['Everything'] : me.collections.map((x) => x.name);
  const perms = me.perms.map((p) => PERM_LABELS[p] || p);
  c.append(head('Your account'),
    sgroup('Profile', '', [
      srow('Name', h('span', null, u.name)),
      srow('Email', h('span', { class: 't2' }, u.email), 'Ask an admin to change either.'),
      srow('Groups', h('div', { class: 'row-flex' }, (u.groups || []).map((g) => h('span', { class: 'badge' }, g)))),
      srow('Can see', h('div', { class: 'row-flex' }, names.map((n) => h('span', { class: 'badge' }, n)))),
      srow('Can do', h('div', { class: 'row-flex' }, perms.map((p) => h('span', { class: 'badge accent' }, p)))),
    ]));
  const keys = h('div');
  const sessions = h('div');
  const code = h('div');
  let keysGroup;
  const drawKeys = async () => {
    const { passkeys = [] } = await read('/api/passkeys');
    // With passkeys off and none saved the section has nothing to offer.
    keysGroup.hidden = !passkeysOn && !passkeys.length;
    keys.replaceChildren(...(passkeys.length ? passkeys.map((k) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small' }, icon('passkey', 's')),
      h('div', { class: 'body' }, k.name, h('div', { class: 's' }, `Added ${dateTime(k.added_at)}${k.last_used_at ? ` · used ${midSentence(k.last_used_at)}` : ' · never used'}`)),
      !me.link_session && h('div', { class: 'acts' }, h('button', {
        type: 'button', class: 'btn ghost small',
        onclick: () => confirmDialog(ctx, { title: `Remove “${k.name}”?`, desc: 'You will no longer be able to sign in with it.', label: 'Remove' }, async (btn) => { await recently('remove_passkey', (opts) => api.del('/api/passkeys/' + k.id, undefined, opts), () => btn.closest('[inert]')); await drawKeys(); }),
      }, 'Remove')))) : [h('div', { class: 'rule t2' }, 'No passkeys yet.')]));
  };
  const drawSessions = async () => {
    const { sessions: list = [] } = await read('/api/sessions');
    sessions.replaceChildren(...sessionRows(ctx, list, drawSessions));
  };
  if (own) {
    keysGroup = sgroup('Passkeys', 'Sign in with your fingerprint, face or a security key. No password to remember.', keys,
      passkeysOn && h('button', { type: 'button', class: 'btn small', onclick: () => addPasskey(ctx, drawKeys) }, icon('plus', 's'), 'Add a passkey'));
    c.append(keysGroup,
      sgroup('Authenticator code', 'The 6-digit code that goes with a password.', h('div', { class: 'rule' },
        h('div', { class: 'body' }, 'Set up or replace your authenticator code'),
        h('div', { class: 'acts' }, h('button', { type: 'button', class: 'btn small', onclick: () => totpDialog(ctx, async () => {}) }, 'Set up'))), code));
  }
  if (!me.link_session) c.append(sgroup('Where you’re signed in', '', sessions));
  const t = ctx.theme();
  c.append(sgroup('Appearance', '', srow('Theme', seg([['dark', 'Dark'], ['light', 'Light'], ['system', 'System']], t, 'Theme', (v) => ctx.setTheme(v)))));
  if (own) {
    c.append(h('div', { class: 'after' }, h('button', {
      type: 'button', class: 'btn',
      onclick: (e) => busy(e.currentTarget, () => signOut()),
    }, icon('sign-out', 's'), 'Sign out')));
  }
  await Promise.all([own && drawKeys(), !me.link_session && drawSessions()]);
}

/* ---------- sign-in ---------- */

async function signin(c, ctx) {
  const s = await api.get('/api/settings/signin');
  const was = s.mode;
  const bar = savebar(ctx, async () => {
    if (s.mode === 'own' && !s.passkeys && !s.password_code) throw new Error('Allow at least one way to sign in.');
    if (!s.public_url.trim()) throw new Error('Enter the public address.');
    if (s.mode === 'sso' && !s.gateway.team_name.trim()) throw new Error('Enter the gateway’s team name.');
    const body = { ...s, public_url: s.public_url.trim(), gateway: { team_name: s.gateway.team_name.trim(), audiences: s.gateway.audiences.filter(Boolean) } };
    if (s.mode !== was && !(await confirmed(ctx))) throw new Error('Not saved.');
    await api.put('/api/settings/signin', body);
    // Signing out goes by who signs people in now; a refused read leaves what was known.
    if (s.mode !== was) await api.get('/api/me', { ask: false }).then(ctx.refreshMe, () => {});
    reload(ctx);
  }, () => reload(ctx));
  const draw = () => {
    c.replaceChildren(head('Sign-in', 'How people prove who they are. Changing this signs everyone else out.'));
    const pick = (mode) => { s.mode = mode; bar.mark(); draw(); };
    const choice = (v, title, sub) => {
      const b = h('button', { type: 'button', class: 'choice', role: 'radio', 'aria-checked': String(s.mode === v) },
        h('span', { class: 'radio' }), h('span', null, h('span', { class: 't' }, title), h('span', { class: 's' }, sub)));
      b.addEventListener('click', () => pick(v));
      return b;
    };
    const address = input({ value: s.public_url, type: 'url', placeholder: 'https://archive.example.com', 'aria-label': 'Public address', spellcheck: 'false' });
    address.addEventListener('input', () => { s.public_url = address.value; bar.mark(); });
    c.append(sgroup('Public address', '', srow('Address', address, 'Where people reach Archive. Passkeys and the Claude connector need it.', 'wide')));
    c.append(sgroup('Mode', '', h('div', { class: 'choices pad', role: 'radiogroup' },
      choice('own', 'Archive’s own sign-in', 'A passkey, or a password with a 6-digit code from an authenticator app.'),
      choice('sso', 'Single sign-on through a gateway', 'Your organisation’s gateway in front of Archive signs people in; Archive trusts it.'))));
    c.append(sgroup('Claude connector', '', srow('Claude Code on this computer', toggle(Boolean(s.allow_loopback_redirects), 'Allow Claude clients on the same computer', (v) => { s.allow_loopback_redirects = v; bar.mark(); }),
      'Lets Claude Code, which listens on a local port, connect. Leave off unless you use it.', 'inline')));
    if (s.mode === 'sso') {
      const team = input({ value: s.gateway.team_name, 'aria-label': 'Team name' });
      team.addEventListener('input', () => { s.gateway.team_name = team.value; bar.mark(); });
      const aud = h('textarea', { class: 'field mono', rows: '3', 'aria-label': 'Audience codes', spellcheck: 'false' }, s.gateway.audiences.join('\n'));
      aud.addEventListener('input', () => { s.gateway.audiences = aud.value.split('\n').map((x) => x.trim()); bar.mark(); });
      const result = h('span', { role: 'status' });
      c.append(sgroup('Gateway', '', [
        srow('Team name', team, 'As shown in the gateway’s dashboard.'),
        srow('Audience codes', aud, 'One per line if Archive sits behind more than one application.', 'wide'),
        srow('Test', [h('button', {
          type: 'button', class: 'btn small',
          onclick: (e) => busy(e.currentTarget, async () => {
            result.replaceChildren();
            try {
              const r = await api.post('/api/settings/signin/test');
              result.append(status(r.ok ? 'ok' : 'bad', r.message));
            } catch (err) { result.append(status('bad', err.message)); }
          }),
        }, 'Check the gateway'), result], 'Checks the saved settings, so save first.'),
      ]));
    } else {
      c.append(sgroup('Allowed methods', '', [
        srow('Passkeys', toggle(s.passkeys, 'Passkeys', (v) => { s.passkeys = v; bar.mark(); }), 'Recommended. Needed to empty the Trash.', 'inline'),
        srow('Password + 6-digit code', toggle(s.password_code, 'Password and code', (v) => { s.password_code = v; bar.mark(); }), 'Codes come from an authenticator app.', 'inline'),
        srow('Sessions last', select([[1, '1 day'], [7, '7 days'], [30, '30 days'], [90, '90 days'], ...([1, 7, 30, 90].includes(s.session_days) ? [] : [[s.session_days, plural(s.session_days, 'day', 'days')]])], s.session_days, {
          'aria-label': 'Sessions last', onchange: (e) => { s.session_days = Number(e.target.value); bar.mark(); },
        })),
      ]));
    }
  };
  draw();
}

function confirmed(ctx) {
  return new Promise((resolve) => {
    let done = false;
    const finish = (v) => { if (!done) { done = true; resolve(v); } };
    dialog(ctx, { title: 'Change the sign-in mode?', desc: 'Everyone else is signed out and has to sign in the new way.' }, (close) => ({
      body: [],
      foot: [h('button', { type: 'button', class: 'btn', onclick: () => { finish(false); close(); } }, 'Cancel'),
        h('button', { type: 'button', class: 'btn primary', onclick: () => { finish(true); close(); } }, 'Change it')],
    }));
    // Closing any other way counts as no.
    const watch = setInterval(() => { if (!document.querySelector('.overlay')) { clearInterval(watch); finish(false); } }, 300);
  });
}

/* ---------- users and groups ---------- */

let usersTab = 'people';

async function users(c, ctx) {
  const draw = async () => {
    const [{ users: people }, { groups }, cols] = await Promise.all([api.get('/api/users'), api.get('/api/groups'), api.get('/api/collections')]);
    const collections = cols.collections;
    const tabs = h('div', { class: 'tabs', role: 'tablist' }, [['people', 'People'], ['groups', 'Groups']].map(([k, l]) => h('button', {
      type: 'button', role: 'tab', 'aria-selected': String(usersTab === k), onclick: () => { usersTab = k; draw(); },
    }, l)));
    const action = usersTab === 'people'
      ? h('button', { type: 'button', class: 'btn primary', onclick: () => inviteDialog(ctx, groups, draw) }, icon('plus', 's'), 'Invite')
      : h('button', { type: 'button', class: 'btn primary', onclick: () => groupDialog(ctx, null, collections, draw) }, icon('plus', 's'), 'New group');
    c.replaceChildren(head('Users and groups', 'A person sees only the collections their groups see, and can do only what their groups allow.', action), tabs,
      usersTab === 'people' ? peopleTable(ctx, people, groups, draw) : groupList(ctx, groups, collections, draw));
  };
  await draw();
}

const SIGNIN_LABELS = { passkey: 'Passkey', password: 'Password + code', none: 'Not set up', needs_setup: 'Password, code lost' };

function peopleTable(ctx, people, groups, draw) {
  return h('div', { class: 'card' }, h('table', { class: 'tbl' },
    h('thead', null, h('tr', null, h('th', null, 'Person'), h('th', null, 'Groups'), h('th', { class: 'hide-phone' }, 'Signs in with'), h('th', { class: 'hide-phone' }, 'Last seen'))),
    h('tbody', null, people.map((p) => {
      const open = () => userDialog(ctx, p, groups, draw);
      const tr = h('tr', { class: 'clickable', tabindex: '0', onclick: open, onkeydown: (e) => { if (e.key === 'Enter') open(); } },
        h('td', null, h('div', { class: 'row-flex nowrap' }, h('span', { class: 'avatar small' }, p.initials),
          h('div', { class: 'grow' }, h('div', null, p.name), h('div', { class: 'fn t3' }, p.email),
            p.signin === 'needs_setup' && h('div', { class: 'fn t2' }, 'Needs a recovery link to sign in again')))),
        h('td', null, h('div', { class: 'row-flex' }, p.groups.map((g) => h('span', { class: 'badge' }, g.name)))),
        h('td', { class: 'hide-phone t2' }, p.invited ? h('span', { class: 'badge tiny accent' }, 'Invited') : SIGNIN_LABELS[p.signin] || p.signin),
        h('td', { class: 'hide-phone t2' }, p.last_seen_at ? when(p.last_seen_at) : '—'));
      return tr;
    }))));
}

function groupBoxes(groups, picked) {
  return groups.map((g) => checkbox(g.name, g.all_collections ? 'Sees all collections' : `Sees ${g.collections.map((x) => x.name).join(', ') || 'no collections'}`, picked.includes(g.id)));
}

function inviteDialog(ctx, groups, draw) {
  dialog(ctx, { title: 'Invite someone', desc: 'They get a one-time link to set up their own passkey or password.' }, (close) => {
    const name = h('input', { class: 'field', autocomplete: 'off', 'aria-label': 'Name' });
    const email = h('input', { class: 'field', type: 'email', autocomplete: 'off', placeholder: 'name@example.com', 'aria-label': 'Email' });
    const boxes = groupBoxes(groups, []);
    const { note, btn } = submitter('Create invite link', async () => {
      const link = await api.post('/api/invites', {
        name: name.value.trim(), email: email.value.trim(), group_ids: groups.filter((_, i) => boxes[i].get()).map((g) => g.id),
      });
      close();
      showLink(ctx, 'Invite link', 'Send this link yourself.', link);
      await draw();
    });
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name), h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('div', null, h('span', { class: 'label' }, 'Groups'), boxes.map((b) => b.el)), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

function userDialog(ctx, p, groups, draw) {
  dialog(ctx, { title: p.name, desc: p.invited ? 'Invited, hasn’t joined yet.' : p.email }, (close) => {
    const name = h('input', { class: 'field', value: p.name, 'aria-label': 'Name' });
    const email = h('input', { class: 'field', type: 'email', value: p.email, 'aria-label': 'Email' });
    const boxes = groupBoxes(groups, p.groups.map((g) => g.id));
    const { note, btn } = submitter('Save', async () => {
      await api.patch('/api/users/' + p.id, { name: name.value.trim(), email: email.value.trim(), group_ids: groups.filter((_, i) => boxes[i].get()).map((g) => g.id) });
      close();
      await draw();
    });
    const link = h('button', { type: 'button', class: 'btn small' }, 'Recovery link');
    link.addEventListener('click', () => busy(link, async () => {
      try {
        const l = await api.post(`/api/users/${p.id}/passkey-link`);
        close();
        showLink(ctx, `Recovery link for ${p.name}`, 'Send this link yourself. It lets them add a passkey and set up a new authenticator.', l);
      } catch (e) { note.replaceChildren(notice(e.message)); }
    }));
    const remove = h('button', { type: 'button', class: 'btn ghost danger push', onclick: () => {
      close();
      confirmDialog(ctx, { title: p.invited ? `Cancel the invite for ${p.name}?` : `Remove ${p.name}?`, desc: p.invited ? 'The link stops working.' : 'They lose access at once. Their documents stay.', label: p.invited ? 'Cancel invite' : 'Remove access' },
        async () => { await api.del('/api/users/' + p.id); await draw(); });
    } }, p.invited ? 'Cancel invite' : 'Remove access');
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name), h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('div', null, h('span', { class: 'label' }, 'Groups'), boxes.map((b) => b.el)), link,
        h('p', { class: 'hint' }, 'Lets them add a passkey and set up a new authenticator.'), note],
      foot: [remove, h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

function groupList(ctx, groups, collections, draw) {
  return h('div', null, groups.map((g) => sgroup(g.name,
    `${plural(g.members, 'member', 'members')} · sees ${g.all_collections ? 'all collections' : (g.collections.map((x) => x.name).join(', ') || 'no collections')}`,
    h('div', { class: 'perm-badges' }, Object.keys(PERM_LABELS).map((p) => h('span', { class: ['badge', g.perms.includes(p) ? 'accent' : 'off'] }, PERM_LABELS[p]))),
    h('button', { type: 'button', class: 'btn small', onclick: () => groupDialog(ctx, g, collections, draw) }, 'Edit'))));
}

function groupDialog(ctx, g, collections, draw) {
  dialog(ctx, { title: g ? `Group: ${g.name}` : 'New group', wide: true }, (close) => {
    const name = h('input', { class: 'field', value: g ? g.name : '', 'aria-label': 'Name' });
    const perms = Object.keys(PERM_LABELS).map((p) => checkbox(PERM_LABELS[p], '', g ? g.perms.includes(p) : p === 'view'));
    let all = g ? g.all_collections : false;
    const picks = collections.map((x) => checkbox(x.name, '', g ? g.collections.some((y) => y.id === x.id) : false));
    const list = h('div', { class: 'perm-grid', hidden: all }, picks.map((b) => b.el));
    const scope = seg([['all', 'All collections'], ['some', 'Only these']], all ? 'all' : 'some', 'Collections', (v) => { all = v === 'all'; list.hidden = all; });
    const { note, btn } = submitter(g ? 'Save' : 'Create group', async () => {
      const body = {
        name: name.value.trim(), perms: Object.keys(PERM_LABELS).filter((_, i) => perms[i].get()), all_collections: all,
        collection_ids: all ? [] : collections.filter((_, i) => picks[i].get()).map((x) => x.id),
      };
      if (g) await api.patch('/api/groups/' + g.id, body); else await api.post('/api/groups', body);
      close();
      await draw();
    });
    const del = g && h('button', { type: 'button', class: 'btn ghost danger push', onclick: () => {
      close();
      confirmDialog(ctx, { title: `Delete “${g.name}”?`, desc: g.members ? `${plural(g.members, 'person is', 'people are')} in it. Move them to another group first.` : 'No one is in it.', label: 'Delete group' },
        async () => { await api.del('/api/groups/' + g.id); await draw(); });
    } }, 'Delete');
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name),
        h('div', null, h('span', { class: 'label' }, 'Allows'), h('div', { class: 'perm-grid' }, perms.map((b) => b.el))),
        h('div', null, h('span', { class: 'label' }, 'Sees'), scope, list), note],
      foot: [del, h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

/* ---------- collections and their rules ---------- */

const RULE_KINDS = [['recipient', 'Received at an address'], ['uploader', 'Uploaded by'], ['ai', 'The AI checks a plain-language rule']];

async function collections(c, ctx) {
  const [cols, rulesReply] = await Promise.all([api.get('/api/collections'), api.get('/api/collection-rules')]);
  let people = [];
  if (ctx.can('manage_users')) people = (await api.get('/api/users')).users.filter((p) => !p.invited);
  const rows = cols.collections.map((x) => ({ ...x }));
  let defaultId = cols.default_id;
  const rules = rulesReply.rules.map((r) => ({ kind: r.kind, value: r.value || '', user: r.user || null, collection: r.collection }));
  let colsDirty = false;
  let rulesDirty = false;
  const bar = savebar(ctx, async () => {
    if (colsDirty) {
      if (rows.some((r) => !r.name.trim())) throw new Error('Every collection needs a name.');
      await api.put('/api/collections', { collections: rows.map((r) => ({ ...(r.id ? { id: r.id } : {}), name: r.name.trim() })), default_id: defaultId });
    }
    if (rulesDirty) {
      await api.put('/api/collection-rules', { rules: rules.map((r) => ({
        kind: r.kind, ...(r.kind === 'uploader' ? { user_id: r.user.id } : { value: r.value }), collection_id: r.collection.id,
      })) });
    }
    reload(ctx);
  }, () => reload(ctx));
  const touchCols = () => { colsDirty = true; bar.mark(); };
  const touchRules = () => { rulesDirty = true; bar.mark(); };
  const saved = () => rows.filter((r) => r.id);

  const draw = () => {
    c.replaceChildren(head('Collections', 'Every document belongs to one collection. Collections decide who can see it.',
      h('button', { type: 'button', class: 'btn', onclick: () => { rows.push({ name: '', seen_by: [], documents: 0 }); touchCols(); draw(); } }, icon('plus', 's'), 'New collection')));
    c.append(sgroup('Collections', 'A collection can be removed only when it has no documents.', h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'hide-phone' }, 'Seen by'), h('th', { class: 'num' }, 'Documents'), h('th'))),
      h('tbody', null, rows.map((r, i) => h('tr', null,
        h('td', null, input({ value: r.name, 'aria-label': 'Collection name', placeholder: 'Name', oninput: (e) => { r.name = e.target.value; touchCols(); } })),
        h('td', { class: 'hide-phone t2' }, r.seen_by.join(', ')),
        h('td', { class: 'num t2' }, r.documents.toLocaleString('en-GB')),
        h('td', { class: 'num' }, !r.documents && r.id !== defaultId && h('button', {
          type: 'button', class: 'icon-btn small', 'aria-label': `Remove ${r.name || 'collection'}`,
          onclick: () => { rows.splice(i, 1); touchCols(); draw(); },
        }, icon('trash', 's')))))))));
    const ruleRows = rules.map((r, i) => h('div', { class: 'rule' },
      h('span', { class: 'num' }, i + 1),
      h('div', { class: 'body' }, describeRule(r), h('div', { class: 's' },
        r.kind === 'ai' ? [h('span', { class: 'badge tiny accent' }, icon('sparkle', 's'), 'AI checks'), ' '] : [h('span', { class: 'badge tiny' }, 'Fixed'), ' '], `→ ${r.collection.name}`)),
      h('div', { class: 'acts' },
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move up', disabled: i === 0, onclick: () => { [rules[i - 1], rules[i]] = [rules[i], rules[i - 1]]; touchRules(); draw(); } }, icon('chevron-up', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move down', disabled: i === rules.length - 1, onclick: () => { [rules[i + 1], rules[i]] = [rules[i], rules[i + 1]]; touchRules(); draw(); } }, icon('chevron-down', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Edit rule', onclick: () => ruleDialog(ctx, rules[i], saved(), people, (r2) => { rules[i] = r2; touchRules(); draw(); }) }, icon('edit', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Delete rule', onclick: () => { rules.splice(i, 1); touchRules(); draw(); } }, icon('trash', 's')))));
    const otherwise = h('div', { class: 'rule' }, h('span', { class: 'num' }, '—'),
      h('div', { class: 'body t2' }, 'Otherwise → ', select(saved().map((r) => [r.id, r.name]), defaultId, { 'aria-label': 'Default collection', onchange: (e) => { defaultId = Number(e.target.value); touchCols(); } })));
    c.append(sgroup('Rules', 'Checked in order; the first that matches decides. Fixed rules run first, then the AI checks the plain-language rules while it classifies.',
      [...ruleRows, otherwise],
      h('button', { type: 'button', class: 'btn small', disabled: !saved().length, onclick: () => ruleDialog(ctx, null, saved(), people, (r) => { rules.push(r); touchRules(); draw(); }) }, icon('plus', 's'), 'Add rule')));
  };
  draw();
}

function describeRule(r) {
  if (r.kind === 'recipient') return ['Received at ', h('span', { class: 'mono' }, r.value)];
  if (r.kind === 'uploader') return ['Uploaded by ', h('strong', null, r.user ? r.user.name : '')];
  return `“${r.value}”`;
}

function ruleDialog(ctx, rule, cols, people, onsave) {
  dialog(ctx, { title: rule ? 'Edit rule' : 'Add rule' }, (close) => {
    let kind = rule ? rule.kind : 'recipient';
    const value = h('input', { class: 'field', value: rule ? rule.value : '', 'aria-label': 'Value' });
    const who = select(people.map((p) => [p.id, p.name]), rule && rule.user ? rule.user.id : (people[0] ? people[0].id : ''), { class: 'field auto', 'aria-label': 'Person' });
    const valueLabel = h('span', { class: 'label' });
    const valueRow = h('label', null, valueLabel, value);
    const whoRow = h('label', null, h('span', { class: 'label' }, 'Person'), who);
    const target = select(cols.map((x) => [x.id, x.name]), rule ? rule.collection.id : (cols[0] ? cols[0].id : ''), { 'aria-label': 'Collection' });
    const paint = () => {
      valueRow.hidden = kind === 'uploader';
      whoRow.hidden = kind !== 'uploader';
      valueLabel.textContent = kind === 'recipient' ? 'Address received at' : 'Rule, in plain language';
      value.placeholder = kind === 'recipient' ? 'name@archive.example' : 'Payslips for Alex are private to Alex.';
    };
    const type = select(kinds(people), kind, { 'aria-label': 'Kind', onchange: (e) => { kind = e.target.value; paint(); } });
    paint();
    const { note, btn } = submitter('Save rule', async () => {
      const col = cols.find((x) => x.id === Number(target.value));
      if (kind === 'uploader') {
        const p = people.find((x) => x.id === Number(who.value));
        if (!p) throw new Error('Pick the person.');
        onsave({ kind, value: '', user: { id: p.id, name: p.name }, collection: { id: col.id, name: col.name } });
      } else {
        if (!value.value.trim()) throw new Error('Enter the rule.');
        onsave({ kind, value: value.value.trim(), user: null, collection: { id: col.id, name: col.name } });
      }
      close();
    });
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'When'), type), valueRow, whoRow, h('label', null, h('span', { class: 'label' }, 'Send it to'), target), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

// Choosing a person needs the user list, which only people who manage users can read.
const kinds = (people) => RULE_KINDS.filter(([k]) => k !== 'uploader' || people.length);

/* ---------- AI providers ---------- */

const PROVIDERS = [['anthropic', 'Anthropic'], ['openai', 'OpenAI']];
const STEPS = [
  ['read', 'Reading scans', 'Turns photos and scanned PDFs into text.'],
  ['classify', 'Classifying', 'Writes the title, date, sender, type, tags, person and collection.'],
  ['embed', 'Search by meaning', 'Changing this rebuilds the search index in the background. Keyword search keeps working.'],
];

async function ai(c, ctx) {
  let s = await api.get('/api/settings/ai');
  const steps = JSON.parse(JSON.stringify({ read: s.read, classify: s.classify, embed: s.embed }));
  const models = {};
  const failedLists = new Set();
  // Only a provider with a working key is asked, so a fresh install makes no model calls.
  const usable = (provider) => Boolean(provider) && s[provider + '_key'].set && !s[provider + '_key'].needs_reentry;
  const modelsFor = async (provider) => {
    if (!usable(provider)) return [];
    // The promise is kept, so two steps asking at once share one request.
    if (!models[provider]) {
      models[provider] = api.get('/api/ai/models?provider=' + provider).then((r) => r.models, () => { failedLists.add(provider); return []; });
    }
    return models[provider];
  };
  const bar = savebar(ctx, async () => {
    if (!steps.read.model || !steps.classify.model) throw new Error('Choose a provider and model for reading and for classifying.');
    if (steps.embed.provider && !steps.embed.model) throw new Error('Choose a model for search by meaning, or turn it off.');
    s = await api.put('/api/settings/ai', { read: steps.read, classify: steps.classify, embed: steps.embed });
    reload(ctx);
  }, () => reload(ctx));

  const keyRow = (provider, label) => {
    const k = () => s[provider + '_key'];
    const row = h('div', { class: 'srow' });
    const draw = () => {
      const st = k();
      const line = !st.set ? 'No key saved' : st.needs_reentry ? 'Saved, but it needs to be entered again' : `Saved ${date(st.set_at)}`;
      const result = h('span', { role: 'status' });
      row.replaceChildren(
        h('div', { class: 'head' }, h('span', { class: 'with-mark' }, h('span', { class: 'avatar small' }, label[0]), label)),
        h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, line)),
          h('button', { type: 'button', class: 'btn small', onclick: () => keyDialog(provider, label, draw) }, st.set ? 'Replace' : 'Add key'),
          st.set && h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, async () => {
            result.replaceChildren();
            try { const r = await api.post('/api/settings/ai/test', { provider }); result.append(status(r.ok ? 'ok' : 'bad', r.message)); } catch (err) { result.append(status('bad', err.message)); }
          }) }, 'Test'),
          st.set && h('button', { type: 'button', class: 'btn ghost small', onclick: () => confirmDialog(ctx, {
            title: `Remove the ${label} key?`, desc: 'Steps that use it stop working until you add another key.', label: 'Remove',
          }, async () => { s = await api.put('/api/settings/ai', { [provider + '_key']: null }); draw(); drawSteps(); }) }, 'Remove')),
        h('p', { class: 'hint' }, st.last_status && status('bad', st.last_status), result));
    };
    draw();
    return row;
  };

  // A key saves at once, on its own; step choices stay on the page until you save them.
  const keyDialog = (provider, label, redraw) => dialog(ctx, { title: `${s[provider + '_key'].set ? 'Replace' : 'Add'} the ${label} key`, desc: 'The new key is stored encrypted and never shown again. The old one stops working as soon as you save.' }, (close) => {
    const key = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'API key' });
    const { note, btn } = submitter('Save and test', async () => {
      if (!key.value.trim()) throw new Error('Paste the key first.');
      s = await api.put('/api/settings/ai', { [provider + '_key']: key.value.trim() });
      key.value = '';
      close();
      redraw();
      if (!steps.read.provider) { // first key: suggest it for the steps
        steps.read.provider = steps.classify.provider = provider;
        if (provider === 'openai' && !steps.embed.provider) steps.embed.provider = 'openai';
        bar.mark();
      }
      drawSteps();
      try { const r = await api.post('/api/settings/ai/test', { provider }); ctx.toast(r.message || (r.ok ? 'The key works.' : 'The key didn’t work.'), { kind: r.ok ? 'ok' : 'bad' }); } catch (e) { ctx.toast(e.message, { kind: 'bad' }); }
    });
    return { body: [h('label', null, h('span', { class: 'label' }, 'API key'), key), note], foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn] };
  });

  const stepRow = ([k, label, hint]) => {
    const optional = k === 'embed';
    const choices = optional ? [['', 'Off: keyword search only'], ['openai', 'OpenAI']] : [['', 'Choose a provider'], ...PROVIDERS];
    const providerSel = select(choices, steps[k].provider, { 'aria-label': `${label}: provider` });
    const modelSel = h('select', { class: 'field compact auto', 'aria-label': `${label}: model` });
    const note = h('p', { class: 'hint' }, hint);
    const fill = async () => {
      const p = steps[k].provider;
      const list = (await modelsFor(p)).filter((m) => m.purposes.includes(k));
      if (!steps[k].model && list[0]) steps[k].model = list[0].id;
      const options = list.map((m) => [m.id, m.name]);
      if (steps[k].model && !options.some(([id]) => id === steps[k].model)) options.unshift([steps[k].model, steps[k].model]);
      if (!options.length) options.push(['', p ? (failedLists.has(p) ? 'Couldn’t list models: check the key' : 'Add a key to choose a model') : optional ? 'No model needed' : 'Choose a provider first']);
      modelSel.replaceChildren(...options.map(([id, name]) => h('option', { value: id, selected: id === steps[k].model }, name)));
      modelSel.value = steps[k].model;
      modelSel.disabled = !usable(p);
    };
    providerSel.addEventListener('change', async () => {
      steps[k].provider = providerSel.value;
      steps[k].model = '';
      await fill();
      drawNote();
      bar.mark();
    });
    modelSel.addEventListener('change', () => { steps[k].model = modelSel.value; bar.mark(); });
    fill();
    return h('div', { class: 'srow' }, h('div', { class: 'head' }, h('span', null, label)), h('div', { class: 'control' }, providerSel, modelSel), note);
  };

  const stepsBox = h('div');
  const keyword = h('p', { class: 'hint', role: 'status' });
  const drawNote = () => { keyword.textContent = steps.embed.provider === 'openai' ? '' : 'Search by meaning is off, so search matches keywords only. Add an OpenAI key to turn it on.'; };
  const drawSteps = () => { stepsBox.replaceChildren(...STEPS.map(stepRow)); drawNote(); };
  drawSteps();

  c.append(head('AI providers', 'Keys are stored encrypted and never shown again. You can replace or remove them.'),
    sgroup('Keys', '', PROVIDERS.map(([p, l]) => keyRow(p, l))),
    sgroup('Which model does each step', '', [stepsBox, keyword]));
  const progress = h('div', { class: 'reindex', role: 'status' });
  c.append(progress);
  const paint = () => {
    progress.replaceChildren(...(s.reindex.running ? [status('busy', `Rebuilding the search index: ${s.reindex.percent}%`)] : []));
  };
  paint();
  let timer = null;
  const poll = () => {
    if (!s.reindex.running) return;
    timer = setTimeout(async () => {
      try { s = { ...s, reindex: (await api.get('/api/settings/ai')).reindex }; paint(); } catch { /* try again next time */ }
      poll();
    }, 5000);
  };
  poll();
  cleanup.push(() => clearTimeout(timer));
}

/* ---------- classification rules ---------- */

async function rules(c, ctx) {
  const r = await api.get('/api/rules');
  const builtin = r.builtin.map((b) => ({ ...b }));
  const own = [...r.own];
  const bar = savebar(ctx, async () => {
    await api.put('/api/rules', { builtin: builtin.map(({ id, enabled }) => ({ id, enabled })), own: own.map((x) => x.trim()).filter(Boolean) });
    reload(ctx);
  }, () => reload(ctx));
  const draw = () => {
    c.replaceChildren(head('Classification rules', 'How the AI files documents. Rules apply to new documents and to “Classify again”.'),
      sgroup('Built-in', '', builtin.map((b) => srow(b.text, toggle(b.enabled, b.text, (v) => { b.enabled = v; bar.mark(); }), '', 'inline'))),
      sgroup('Your rules', `${own.length} of ${r.max} · written in plain language`,
        own.length ? own.map((text, i) => h('div', { class: 'rule' },
          h('span', { class: 'num' }, i + 1),
          h('div', { class: 'body' }, input({ value: text, maxlength: '300', 'aria-label': `Rule ${i + 1}`, oninput: (e) => { own[i] = e.target.value; bar.mark(); } })),
          h('div', { class: 'acts' },
            h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Move rule ${i + 1} up`, disabled: i === 0, onclick: () => { [own[i - 1], own[i]] = [own[i], own[i - 1]]; bar.mark(); draw(); } }, icon('chevron-up', 's')),
            h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Delete rule ${i + 1}`, onclick: () => { own.splice(i, 1); bar.mark(); draw(); } }, icon('trash', 's'))))) : h('div', { class: 'rule t2' }, 'No rules of your own yet.'),
        h('button', { type: 'button', class: 'btn small', disabled: own.length >= r.max, onclick: () => { own.push(''); bar.mark(); draw(); c.querySelector('.rule:last-of-type input')?.focus(); } }, icon('plus', 's'), 'Add rule')),
      h('p', { class: 'hint after' }, 'To apply changed rules to older documents, select them in the Library and choose Re-run → Classify again.'));
  };
  draw();
}

/* ---------- email inbox ---------- */

async function email(c, ctx) {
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
  const checked = m.last_check_at ? ` · last checked ${midSentence(m.last_check_at)}` : '';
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
      h('div', { class: 'body' }, x.subject || '(no subject)', h('div', { class: 's' }, `${x.from} · ${when(x.at)} · ${x.outcome}`)))).concat(m.recent_skipped_more ? h('div', { class: 'rule t2' }, `${m.recent_skipped_more} more not shown.`) : []) : h('div', { class: 'rule t2' }, 'Nothing skipped.')),
    sgroup('Who may send in', 'Each address files as an Archive user, with that person’s collections and permissions. Use *@example.com for everyone at a domain.', wrap,
      h('button', { type: 'button', class: 'btn small', disabled: !people.length && !senders.length, onclick: () => {
        senders.push({ address: '', user_id: (people[0] || { id: 0 }).id, name: '' });
        bar.mark(); drawSenders(); wrap.querySelector('tbody tr:last-child input')?.focus();
      } }, icon('plus', 's'), 'Add sender')));
}

/* ---------- tags, types, senders, people ---------- */

const TAX_KINDS = [['sender', 'Senders'], ['type', 'Types'], ['tag', 'Tags'], ['person', 'People']];
let taxKind = 'sender';

async function taxonomy(c, ctx) {
  let find = '';
  const draw = async () => {
    const { values } = await api.get('/api/taxonomy/' + taxKind);
    const table = h('div', { class: 'card tax' });
    const paint = () => {
      const shown = values.filter((v) => v.name.toLowerCase().includes(find.toLowerCase()));
      table.replaceChildren(h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'num' }, 'Documents'), h('th'))),
        h('tbody', null, shown.length ? shown.map((v) => h('tr', null,
          h('td', null, v.name), h('td', { class: 'num t2 nowrap' }, v.count.toLocaleString('en-GB')),
          h('td', { class: 'num nowrap' }, h('button', {
            type: 'button', class: 'icon-btn small', 'aria-label': `Actions for ${v.name}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false',
            onclick: (e) => ctx.menu(e.currentTarget, [
              { label: 'Rename', icon: 'edit', fn: () => taxDialog(ctx, 'rename', v, values, draw) },
              { label: 'Merge into…', icon: 'link', fn: () => taxDialog(ctx, 'merge', v, values, draw) },
              { sep: true },
              { label: 'Delete', icon: 'trash', danger: true, fn: () => taxDialog(ctx, 'delete', v, values, draw) },
            ]),
          }, icon('more', 's'))))) : h('tr', null, h('td', { class: 't2', colspan: '3' }, find ? 'Nothing matches.' : 'Nothing here yet.')))));
    };
    const search = h('input', { class: 'field compact find', type: 'search', placeholder: 'Find', 'aria-label': 'Find', value: find });
    search.addEventListener('input', () => { find = search.value; paint(); });
    c.replaceChildren(head('Tags, types and senders', 'Rename, merge or delete. You see what happens to the documents before anything changes.'),
      h('div', { class: 'tabs', role: 'tablist' }, TAX_KINDS.map(([k, l]) => h('button', {
        type: 'button', role: 'tab', 'aria-selected': String(taxKind === k), onclick: () => { taxKind = k; find = ''; draw(); },
      }, l, taxKind === k && [' ', h('span', { class: 't3 fn' }, values.length)]))),
      h('div', { class: 'row-flex toolbar' }, search), table);
    paint();
  };
  await draw();
}

function taxDialog(ctx, op, v, values, draw) {
  const base = `/api/taxonomy/${taxKind}/${v.id}`;
  const impactBox = h('div', { class: 'impact', role: 'status' }, h('span', { class: 'spinner' }));
  const showImpact = (text) => api.get(base + '/impact').then((i) => {
    impactBox.replaceChildren(h('p', null, text(i)), i.samples.length && h('ul', { class: 'samples' }, i.samples.map((t) => h('li', null, t))));
  }).catch((e) => impactBox.replaceChildren(notice(e.message)));
  const docs = (n) => plural(n, 'document', 'documents');
  const cancel = (close) => h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel');
  if (op === 'rename') {
    dialog(ctx, { title: `Rename “${v.name}”` }, (close) => {
      const name = h('input', { class: 'field', value: v.name, 'aria-label': 'New name' });
      showImpact((i) => `${docs(i.documents)} will show the new name.`);
      const { note, btn } = submitter('Rename', async () => {
        if (!name.value.trim()) throw new Error('Enter a name.');
        await api.post(base + '/rename', { name: name.value.trim() });
        close(); await draw();
      });
      return { body: [name, impactBox, note], foot: [cancel(close), btn] };
    });
  } else if (op === 'merge') {
    dialog(ctx, { title: `Merge “${v.name}”`, desc: 'Every document moves to the one you keep. This one is deleted.' }, (close) => {
      const others = values.filter((x) => x.id !== v.id);
      const into = select(others.map((x) => [x.id, `${x.name} (${x.count})`]), others[0] ? others[0].id : '', { class: 'field auto', 'aria-label': 'Merge into' });
      showImpact((i) => `${docs(i.documents)} will move.`);
      const { note, btn } = submitter('Merge', async () => {
        if (!others.length) throw new Error('There is nothing to merge into.');
        await api.post(base + '/merge', { into_id: Number(into.value) });
        close(); await draw();
      });
      return { body: [h('label', null, h('span', { class: 'label' }, 'Merge into'), into), impactBox, note], foot: [cancel(close), btn] };
    });
  } else {
    dialog(ctx, { title: `Delete “${v.name}”?`, desc: 'It is cleared from its documents; they keep their other details.' }, (close) => {
      showImpact((i) => `${docs(i.documents)} will lose this ${taxKind}.`);
      const { note, btn } = submitter('Delete', async () => { await api.del(base); close(); await draw(); }, { danger: true });
      return { body: [impactBox, note], foot: [cancel(close), btn] };
    });
  }
}

/* ---------- Claude connector ---------- */

async function claude(c, ctx) {
  const k = await api.get('/api/connector');
  const clients = h('div', { class: 'row-flex' });
  const recent = k.recent || [];
  const draw = () => {
    clients.replaceChildren(...(k.clients.length ? k.clients.map((x) => h('span', { class: 'badge ok client' },
      `${x.user.name} · since ${date(x.since)}`,
      h('button', { type: 'button', class: 'x', 'aria-label': `Disconnect ${x.user.name}`, onclick: () => confirmDialog(ctx, {
        title: `Disconnect Claude for ${x.user.name}?`, desc: 'Claude stops working for them until they connect again.', label: 'Disconnect',
      }, async () => { await api.del('/api/connector/clients/' + x.id); k.clients = k.clients.filter((y) => y.id !== x.id); draw(); }) }, icon('close', 's')))) : [h('span', { class: 't2' }, k.mode === 'sso' && recent.length ? 'No one has connected here.' : 'Nobody has connected yet.')]));
  };
  draw();
  const address = k.url || location.origin + '/mcp';
  c.append(head('Claude connector', 'Add this address in Claude as a connector. Each person connects with their own account and Claude acts with their permissions.'),
    sgroup('Connector', '', [
      srow('Address', copyline(ctx, address), k.url ? '' : 'This is the address you are using now. Set the public address under Sign-in so Claude gets one that works from anywhere.'),
      srow('Connected', clients),
      k.mode === 'sso' && srow('Used recently', recent.length ? h('div', { class: 'row-flex' }, recent.map((x) => h('span', { class: 'badge ok client' }, `${x.user.name} · ${when(x.at)}`)))
        : h('span', { class: 't2' }, 'No one in the last 30 days.'), 'Your gateway signs Claude in, so people appear here once Claude has done something for them.'),
      srow('Claude can', h('span', { class: 't2' }, 'Search, read, upload, edit details, and move to Trash.'), 'Claude can never change settings or users, and never empties the Trash.'),
    ]),
    sgroup('Recent Claude activity', '', k.activity.length ? k.activity.map((a) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
      h('div', { class: 'body' }, a.what, h('div', { class: 's' }, `For ${a.for} · ${when(a.at)}`)))) : h('div', { class: 'rule t2' }, 'Nothing yet.')));
}

/* ---------- security log ---------- */

const LOG_KINDS = [['', 'All'], ['signin', 'Sign-ins'], ['settings', 'Settings'], ['users', 'Users'], ['upload_links', 'Upload links'], ['trash', 'Trash'], ['claude', 'Claude']];
let logKind = '';

async function log(c, ctx) {
  const body = h('tbody');
  const more = h('div', { class: 'more' });
  let cursor = '';
  const load = async (append) => {
    const q = new URLSearchParams({ limit: '50' });
    if (logKind) q.set('kind', logKind);
    if (append && cursor) q.set('cursor', cursor);
    const r = await api.get('/api/security-log?' + q);
    if (!append) body.replaceChildren();
    body.append(...r.entries.map((e) => h('tr', null,
      h('td', { class: 't2 nowrap' }, when(e.at)), h('td', null, e.what), h('td', { class: 'hide-phone t2' }, e.who), h('td', { class: 'hide-phone t3' }, e.where))));
    if (!body.children.length) body.append(h('tr', null, h('td', { class: 't2', colspan: '4' }, 'Nothing logged here yet.')));
    cursor = r.next_cursor;
    more.replaceChildren(...(cursor ? [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => load(true).catch((err) => ctx.toast(err.message, { kind: 'bad' }))) }, 'Show more')] : []));
  };
  const kinds = h('div', { class: 'kinds' }, LOG_KINDS.map(([k, l]) => h('button', {
    type: 'button', class: ['chip small', logKind === k && 'on'], 'aria-pressed': String(logKind === k),
    onclick: (e) => {
      logKind = k;
      kinds.querySelectorAll('button').forEach((b) => { b.classList.toggle('on', b === e.currentTarget); b.setAttribute('aria-pressed', String(b === e.currentTarget)); });
      load(false).catch((err) => ctx.toast(err.message, { kind: 'bad' }));
    },
  }, l)));
  c.append(head('Security log', 'Sign-ins, setting and user changes, upload links, Trash emptied and Claude connections.'), kinds,
    h('div', { class: 'card' }, h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, h('th', null, 'When'), h('th', null, 'What'), h('th', { class: 'hide-phone' }, 'Who'), h('th', { class: 'hide-phone' }, 'From'))), body)), more);
  await load(false);
}

const PAGES = { overview, account, signin, users, collections, ai, rules, email, taxonomy, claude, log };
