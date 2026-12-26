import { h, radios } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy, SAVE_LIMIT } from '../api.js';
import { plural, holdHere, srow, sgroup, head, status, input, select, toggle, dialog, savebar, reload } from './ui.js';

const GUIDE = 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md';
const HEADERS = ['CF-Connecting-IP', 'X-Forwarded-For', 'X-Real-IP'];
// The server answers with its own capitals: X-Real-Ip.
const written = (name) => HEADERS.find((n) => n.toLowerCase() === name.toLowerCase()) || name;

export async function signin(c, ctx) {
  const s = await api.get('/api/settings/signin');
  // A recovery session may fix sign-in and nothing else.
  const proxies = ctx.me().recovery ? null : await api.get('/api/settings/proxies');
  if (proxies) proxies.header = written(proxies.header);
  const was = s.mode;
  // Passkeys are tied to the host name they were made at.
  const host = (address) => { try { return new URL(address.trim()).hostname; } catch { return ''; } };
  const hadPasskeys = s.passkeys;
  const madeAt = host(s.public_url);
  let signinDirty = false;
  let proxyDirty = false;
  let proxyOpen = !!proxies?.warning;

  const body = () => {
    const [web, mcp] = [0, 1].map((i) => (s.gateway.audiences[i] || '').trim());
    return { ...s, public_url: s.public_url.trim(), gateway: { team_name: s.gateway.team_name.trim(), audiences: mcp ? [web, mcp] : [web] } };
  };
  const bar = savebar(ctx, async (asking) => {
    if (signinDirty) {
      const moved = s.mode === 'own' && hadPasskeys && madeAt && host(s.public_url) !== madeAt;
      if (s.mode === 'own' && !s.passkeys && !s.password_code) throw new Error('Allow at least one way to sign in.');
      if (!s.public_url.trim()) throw new Error('Enter the public address.');
      if (s.mode === 'sso' && !s.gateway.team_name.trim()) throw new Error('Enter the gateway’s team domain.');
      // Asked before anything is saved, so that a refusal leaves the proxies as they were too.
      if (s.mode !== was || proxyDirty || moved) {
        const check = await api.post('/api/settings/signin/test', body(), { timeout: SAVE_LIMIT })
          .catch((e) => { throw e.unanswered ? new Error('The check got no answer, so nothing was saved.') : e; });
        if (!check.ok) throw new Error(check.message);
      }
      if (s.mode !== was) {
        if (!(await asking(() => confirmed(ctx, 'Change the sign-in mode?', 'Everyone else is signed out and has to sign in the new way.', 'Change it')))) return false;
      } else if (moved && !(await asking(() => confirmed(ctx, 'Move to a new address?', 'Passkeys made for the old address stop working. Add a new one under Your account once you are at the new one.', 'Move')))) return false;
    }
    // Before sign-in, because a change of sign-in mode can end this session.
    let part;
    if (proxyDirty) {
      const kept = await api.put('/api/settings/proxies', { cidrs: proxies.cidrs.map((x) => x.trim()).filter(Boolean), header: proxies.header.trim(), version: proxies.version })
        .catch((e) => { throw signinDirty ? Object.assign(e, { unsent: 'the sign-in settings' }) : e; });
      // Should sign-in then be refused, a further change to the proxies starts from this one.
      proxies.version = kept.version;
      proxyDirty = false;
      part = { saved: 'The trusted proxies were saved', rest: 'the sign-in settings' };
    }
    if (signinDirty) {
      try { await api.put('/api/settings/signin', body()); } catch (e) { throw Object.assign(e, part); }
      // Signing out goes by who signs people in now; a refused read leaves what was known.
      // Never waited for: an answer that does not come must not hold the page.
      if (s.mode !== was) api.get('/api/me', { ask: false }).then(ctx.refreshMe).catch(() => {});
    }
  }, () => reload(ctx), () => [body(), proxies && [proxies.cidrs, proxies.header]]);
  const mark = () => { signinDirty = true; bar.mark(); };

  const text = (value, label, onInput, attrs) => {
    const el = input({ value, 'aria-label': label, spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off', ...attrs });
    el.addEventListener('input', () => onInput(el.value));
    return el;
  };

  const gatewayGroup = () => {
    const result = h('span', { role: 'status' });
    const audience = (i, label, hint) => srow(label, text(s.gateway.audiences[i] || '', label, (v) => { s.gateway.audiences[i] = v; mark(); }, { class: 'field compact mono' }), hint);
    return sgroup('Gateway', 'Cloudflare Access. Archive also needs a Bypass application for /drop.', [
      srow('Team domain', text(s.gateway.team_name, 'Team domain', (v) => { s.gateway.team_name = v; mark(); }, { placeholder: 'yourteam.cloudflareaccess.com' }),
        'In Cloudflare Zero Trust, under Settings. The team name alone or a pasted address works too.'),
      audience(0, 'Web app AUD tag', 'Zero Trust, under Access, Applications: open your application and copy its AUD tag.'),
      audience(1, 'Claude (/mcp) AUD tag (optional)', 'From the application for /mcp. It can’t be checked from your browser.'),
      srow('Check', [h('button', {
        type: 'button', class: 'btn small',
        onclick: (e) => busy(e.currentTarget, async () => {
          result.replaceChildren();
          try {
            const r = await api.post('/api/settings/signin/test', body());
            result.append(status(r.ok ? 'ok' : 'bad', r.message));
          } catch (err) { result.append(status('bad', err.message)); }
        }),
      }, 'Check the gateway'), h('a', { class: 'btn small ghost', href: GUIDE, target: '_blank', rel: 'noreferrer' }, 'Setup guide'), result],
      'Checks what you typed. Nothing is saved.'),
    ]);
  };

  const proxyGroup = () => {
    if (proxyOpen) return proxyForm();
    const open = () => {
      proxyOpen = true;
      const form = proxyForm();
      group.replaceWith(form);
      form.querySelector('textarea').focus();
    };
    const code = (v) => h('code', null, v);
    const through = proxies.client_ip !== proxies.peer;
    const group = proxies.cidrs.length
      ? sgroup('Trusted proxies', '', srow(
        h('span', { class: 'seen' }, through ? ['Behind a proxy at ', code(proxies.peer), '. Your address: ', code(proxies.client_ip), '.']
          : ['This request came straight to Archive, not through a proxy. Your address: ', code(proxies.client_ip), '.']),
        h('button', { type: 'button', class: 'btn small', 'aria-label': 'Change the trusted proxies', onclick: open }, 'Change'), null, 'inline'))
      : h('section', { class: 'sgroup' }, h('button', { type: 'button', class: 'btn small ghost', onclick: open }, 'Set up trusted proxies'));
    return group;
  };

  const proxyForm = () => {
    const dirty = () => { proxyDirty = true; bar.mark(); };
    const forwarded = Object.entries(proxies.forwarded || {});
    const addresses = h('textarea', { class: 'field mono', rows: '2', 'aria-label': 'Proxy addresses', spellcheck: 'false', placeholder: '172.17.0.1' }, proxies.cidrs.join('\n'));
    addresses.addEventListener('input', () => { proxies.cidrs = addresses.value.split('\n'); dirty(); });
    const header = text(proxies.header, 'Address header', (v) => { proxies.header = v; dirty(); }, { placeholder: 'X-Forwarded-For' });
    const use = () => {
      proxies.cidrs = [proxies.peer];
      // Cloudflare's header names one visitor, but other proxies pass it on untouched: theirs is X-Real-IP.
      const { forwarded: sent } = proxies;
      proxies.header = sent['CF-Connecting-IP'] && sent['X-Real-IP'] ? 'X-Real-IP' : HEADERS.find((n) => sent[n]);
      addresses.value = proxies.peer;
      header.value = proxies.header;
      dirty();
    };
    return sgroup('Trusted proxies', 'Only if Archive sits behind a reverse proxy or a tunnel. Otherwise leave this empty.', [
      proxies.warning && h('div', { class: 'callout bad' }, icon('warning'), h('div', null, proxies.warning)),
      srow('This request', [h('div', { class: 'seen' },
        h('p', null, 'Archive takes your address to be ', h('code', null, proxies.client_ip), '. It was connected to by ', h('code', null, proxies.peer), '.'),
        forwarded.map(([name, value]) => h('p', null, h('code', null, name), ': ', h('code', null, value)))),
      forwarded.length > 0 && h('button', { type: 'button', class: 'btn small', onclick: use }, 'Fill in from this request')],
      forwarded.length > 0 ? 'A proxy seems to be in front. Fill in only if it is yours.' : 'No proxy header on this request.', 'wide'),
      srow('Proxy addresses', addresses, 'One per line: the single address the proxy connects from. A range trusts every machine in it to name any address.', 'wide'),
      srow('Address header', header, 'The header the proxy puts the visitor’s address in. Cloudflare Tunnel uses CF-Connecting-IP.'),
    ]);
  };

  const draw = () => {
    c.replaceChildren(head('Sign-in', 'How people prove who they are.'));
    const pick = (mode) => { s.mode = mode; mark(); holdHere(); draw(); };
    const choice = (v, title, sub) => {
      const b = h('button', { type: 'button', class: 'choice', role: 'radio', 'aria-checked': String(s.mode === v) },
        h('span', { class: 'radio' }), h('span', null, h('span', { class: 't' }, title), h('span', { class: 's' }, sub)));
      b.addEventListener('click', () => pick(v));
      return b;
    };
    const address = text(s.public_url, 'Public address', (v) => { s.public_url = v; mark(); }, { type: 'url', placeholder: 'https://archive.example.com' });
    c.append(sgroup('Public address', '', srow('Address', address,
      'Where people reach Archive. Passkeys and the Claude connector need it. Passkeys only work at the address they were made on.')));
    const modes = h('div', { class: 'choices pad', role: 'radiogroup' },
      choice('own', 'Archive’s own sign-in', 'A passkey, or a password with a 6-digit code from an authenticator app.'),
      choice('sso', 'A gateway in front of Archive', 'Cloudflare Access lets people in, with an account they already have. It must be set up first.'));
    radios(modes);
    c.append(sgroup('Mode', '', modes));
    if (s.mode === 'sso') {
      c.append(gatewayGroup());
    } else {
      c.append(sgroup('Allowed methods', '', [
        srow('Passkeys', toggle(s.passkeys, 'Passkeys', (v) => { s.passkeys = v; mark(); }), 'Recommended. Needed to empty the Trash.', 'inline'),
        srow('Password + 6-digit code', toggle(s.password_code, 'Password and code', (v) => { s.password_code = v; mark(); }), 'Codes come from an authenticator app.', 'inline'),
        srow('Sessions last', select([[1, '1 day'], [7, '7 days'], [30, '30 days'], [90, '90 days'], ...([1, 7, 30, 90].includes(s.session_days) ? [] : [[s.session_days, plural(s.session_days, 'day', 'days')]])], s.session_days, {
          'aria-label': 'Sessions last', onchange: (e) => { s.session_days = Number(e.target.value); mark(); },
        })),
      ]));
    }
    if (proxies) c.append(proxyGroup());
  };
  draw();
}

function confirmed(ctx, title, desc, label) {
  return new Promise((resolve) => {
    let done = false;
    const finish = (v) => { if (!done) { done = true; resolve(v); } };
    dialog(ctx, { title, desc }, (close) => ({
      body: [],
      foot: [h('button', { type: 'button', class: 'btn', onclick: () => { finish(false); close(); } }, 'Cancel'),
        h('button', { type: 'button', class: 'btn primary', onclick: () => { finish(true); close(); } }, label)],
    }));
    // Closing any other way counts as no.
    const watch = setInterval(() => { if (!document.querySelector('.overlay')) { clearInterval(watch); finish(false); } }, 300);
  });
}
