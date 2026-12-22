import { h } from '../dom.js';
import { api, busy, passkey } from '../api.js';
import { plural, srow, sgroup, head, status, input, select, toggle, dialog, savebar, reload } from './ui.js';

export async function signin(c, ctx) {
  const s = await api.get('/api/settings/signin');
  const was = s.mode;
  const bar = savebar(ctx, async () => {
    if (s.mode === 'own' && !s.passkeys && !s.password_code) throw new Error('Allow at least one way to sign in.');
    if (!s.public_url.trim()) throw new Error('Enter the public address.');
    if (s.mode === 'sso' && !s.gateway.team_name.trim()) throw new Error('Enter the gateway’s team name.');
    const body = { ...s, public_url: s.public_url.trim(), gateway: { team_name: s.gateway.team_name.trim(), audiences: s.gateway.audiences.filter(Boolean) } };
    if (s.mode !== was && !(await confirmed(ctx))) throw new Error('Not saved.');
    await api.put('/api/settings/signin', body);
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
