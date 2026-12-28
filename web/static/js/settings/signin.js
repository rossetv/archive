import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, SAVE_LIMIT } from '../api.js';
import { print } from '../art.js';
import { plural } from './ui.js';
import { button, dot, fold, item, labelled, menu, part, quiet, standing, choice, switchRow, tileHead, toggle, trouble } from './parts.js';
import { held, request, saveNow, serverForm } from './save.js';
import * as reads from './reads.js';

const GUIDE = 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md';
const HEADERS = ['CF-Connecting-IP', 'X-Forwarded-For', 'X-Real-IP'];
const OTHER = 'Another';
const NEED_ONE = 'One of the two has to stay on.';
// The server asks nothing on a change of mode, signs everybody else out and takes back every connection of Claude.
const NEW_MODE = {
  title: 'Change the sign-in mode?', yes: 'Change it', no: 'Leave it as it is',
  text: 'Everyone else is signed out and has to sign in the new way. Every connection to Claude is ended, yours too.',
};
const PASSKEY_HINT = 'A fingerprint, a face or a security key. Best.';
const PASSWORD_HINT = 'The code comes from an app on their phone.';

// The server answers with its own capitals: X-Real-Ip.
const written = (name) => HEADERS.find((n) => n.toLowerCase() === name.toLowerCase()) || name;
// Passkeys are tied to the host name they were made at.
const host = (address) => { try { return new URL(address.trim()).hostname; } catch { return ''; } };

function waysIn(s) {
  if (s.mode === 'sso') return 'Through your gateway';
  if (s.passkeys && s.password_code) return 'Passkey or password';
  return s.passkeys ? 'Passkeys only' : 'Password and code';
}

export const tile = {
  open: 'Open Sign-in',
  load: () => reads.signin(),
  draw: (s) => [tileHead('Sign-in'), print(), quiet(waysIn(s))],
};

export const panel = { title: 'Sign-in', width: 960, height: 580, styles: ['signin'], fill };

async function fill(p, arg) {
  // A recovery session may fix sign-in and nothing else.
  const recovery = Boolean(p.ctx.me().recovery);
  const [, , users, health] = await Promise.all([
    reads.signin(),
    recovery ? null : reads.proxies(),
    !recovery && p.ctx.can('manage_users') ? reads.users().catch(() => null) : null,
    recovery ? null : reads.health().catch(() => null),
  ]);
  if (!p.open) return;

  const counts = health && [
    users && plural(users.users.length, 'person', 'people'),
    plural(health.parts.find((x) => x.key === 'signin')?.count || 0, 'passkey', 'passkeys'),
  ].filter(Boolean).join(', ');

  let folded = null;
  const main = part('side', () => mainPage());
  p.body.replaceChildren(h('div', { class: 'two slim' },
    h('div', { class: 'thing print-side' }, print(true), counts && h('p', { class: 'hint' }, counts)), main));

  // Saved: back to where it began, which says what stands now.
  const done = async () => { if (await p.back()) main.draw(); };
  const check = (body) => api.post('/api/settings/signin/test', body, { timeout: SAVE_LIMIT }).catch((e) => {
    if (e.stale) p.unsaved({ stale: true });
    throw e;
  });
  const turn = (to) => p.turn('Sign-in', () => PAGES[to]());
  const PAGES = { address: addressPage, gateway: gatewayPage, own: ownPage, proxies: proxiesPage };
  if (arg === 'address' || arg === 'gateway' || (arg === 'proxies' && !recovery)) await turn(arg);

  /* ---------- the page it opens on ---------- */

  function mainPage() {
    const s = held('signin');
    const proxies = recovery ? null : held('proxies');
    return [
      h('h3', { class: 'big' }, 'How does everyone get in?'),
      s.mode === 'own' ? ways(s) : standing('shield', 'Cloudflare Access lets people in', s.gateway.team_name, button('Change', () => turn('gateway'), 'small')),
      standing('link', s.public_url ? ['Archive lives at ', h('b', null, s.public_url.replace(/^https:\/\//, ''))] : 'Archive has no public address yet',
        !s.public_url && 'Passkeys, Claude and confirmation emails need one', button(s.public_url ? 'Move' : 'Set it', () => turn('address'), 'small')),
      proxies?.warning && proxyTrouble(proxies),
      serverFold(s, proxies),
    ];
  }

  function ways(s) {
    const on = { passkeys: s.passkeys, password_code: s.password_code };
    const lined = h('div', { class: 'lined' });
    const way = (key, other, title, hint) => {
      const el = toggle(title, on[key], (v) => {
        if (!v && !on[other]) {
          el.set(true);
          p.refuse(NEED_ONE, lined);
          return;
        }
        on[key] = v;
        p.refuse('', lined);
        saveNow(p, 'signin', (copy) => { copy[key] = v; }, { at: lined, undo: () => { on[key] = !v; el.set(!v); } });
      });
      return switchRow(title, hint, el);
    };
    lined.append(way('passkeys', 'password_code', 'With a passkey', PASSKEY_HINT), way('password_code', 'passkeys', 'With a password and a code', PASSWORD_HINT));

    let days = s.session_days;
    const lasts = [[1, 'A day'], [7, 'A week'], [30, '30 days'], [90, '90 days']];
    if (!lasts.some(([n]) => n === days)) lasts.push([days, plural(days, 'day', 'days')]);
    const pairs = h('div', { class: 'pairs' });
    const stay = choice('Stay signed in for', lasts, days, (v) => {
      const was = days;
      days = v;
      saveNow(p, 'signin', (copy) => { copy.session_days = v; }, { at: pairs, undo: () => { days = was; stay.set(was); } });
    });
    pairs.append(h('div', { class: 'pair' }, h('span', null, 'Stay signed in for'), stay));
    return [lined, pairs];
  }

  function proxyTrouble(proxies) {
    const look = button('Look', () => turn('proxies'), 'small');
    // The usual case in the drawing's words; the server's own for anything else it has to say.
    return proxies.warning.startsWith('A proxy seems to be in front')
      ? trouble('A proxy seems to be in front.', `Archive takes everyone’s address to be ${proxies.peer}. Fill in the proxy only if it is yours.`, look, 'warn')
      : trouble('Check the trusted proxies.', proxies.warning, look, 'warn');
  }

  function serverFold(s, proxies) {
    const own = s.mode === 'own';
    const through = proxies && proxies.cidrs.length > 0 && proxies.client_ip !== proxies.peer;
    const items = h('div', { class: 'items' },
      item(null, own ? 'Archive checks people itself' : 'A gateway checks people',
        own ? 'Cloudflare Access can do it instead' : 'Archive can do it itself, with passkeys or passwords',
        button(own ? 'Use a gateway' : 'Stop using it', () => turn(own ? 'gateway' : 'own'), 'small ghost')),
      proxies && item(null, through ? `Behind a proxy at ${proxies.peer}` : 'Requests come straight here',
        `Archive takes your address to be ${proxies.client_ip}`,
        button(proxies.cidrs.length ? 'Change' : 'Trusted proxies', () => turn('proxies'), 'small ghost')));
    const el = fold('For whoever runs the server', items);
    el.open = folded ?? (recovery || !own);
    el.addEventListener('toggle', () => { folded = el.open; });
    return el;
  }

  /* ---------- typed, tested, asked about, saved ---------- */

  function field(label, value, attrs) {
    return h('input', { class: 'field', value, 'aria-label': label, spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off', ...attrs });
  }

  function addressPage() {
    const s = held('signin');
    const address = field('Public address', s.public_url, { type: 'url', inputmode: 'url', placeholder: 'https://archive.example.com' });
    const form = h('div', { class: 'form' }, h('div', { class: 'wide' }, labelled('Public address', address, 'Where people reach Archive. It starts with https:// and has no path.')));
    const moved = () => {
      const was = held('signin');
      return was.mode === 'own' && was.passkeys && host(was.public_url) !== '' && host(address.value) !== host(was.public_url);
    };
    return [h('h3', { class: 'big' }, 'Where should Archive live?'), form, serverForm(p, 'signin', {
      label: s.public_url ? 'Try it and move' : 'Try it and save', busy: 'Trying it first…', found: 'The address works.', done: 'Saved.',
      fields(copy) {
        copy.public_url = address.value;
        return host(address.value) ? undefined : { missing: 'Enter the public address.', at: address };
      },
      // Behind a gateway a move takes nothing from anybody, and a check would turn away the person repairing it.
      test: s.mode === 'own' ? check : undefined,
      ask: () => (moved() ? {
        title: 'Move to a new address?', yes: 'Move', no: 'Stay here',
        text: 'Passkeys made for the old address stop working. Add a new one under You once you are at the new one.',
      } : undefined),
      then: done,
    })];
  }

  // Signing out goes by who signs people in now. Never waited for: an answer that does not come must not hold the page.
  async function putMode(body) {
    const was = held('signin').mode;
    const answer = await api.put('/api/settings/signin', body);
    if (body.mode !== was) api.get('/api/me', { ask: false }).then(p.ctx.refreshMe).catch(() => {});
    return answer;
  }

  function gatewayPage() {
    const s = held('signin');
    const own = s.mode === 'own';
    const team = field('Team domain', s.gateway.team_name, { placeholder: 'yourteam.cloudflareaccess.com' });
    const [web, mcp] = [['Web app AUD tag', 0], ['Claude (/mcp) AUD tag', 1]].map(([label, i]) => field(label, s.gateway.audiences[i] || '', { class: 'field mono' }));
    const fields = (copy) => {
      copy.mode = 'sso';
      copy.gateway = { team_name: team.value, audiences: [web.value, mcp.value] };
      if (!team.value.trim()) return { missing: 'Enter the gateway’s team domain.', at: team };
      return web.value.trim() ? undefined : { missing: 'Enter the web app’s AUD tag.', at: web };
    };
    const form = h('div', { class: 'form' },
      h('div', { class: 'wide' }, labelled('Team domain', team, 'In Cloudflare Zero Trust, under Settings.')),
      labelled('Web app AUD tag', web, 'Under Access, Applications: open your application and copy it.'),
      labelled('Claude (/mcp) AUD tag, if you use Claude', mcp, 'It can’t be checked from your browser.'));
    const found = h('p', { class: 'result', role: 'status' });
    const say = (tone, text) => {
      found.classList.toggle('bad', tone === 'bad');
      found.replaceChildren(dot(tone), h('span', null, text));
    };
    const only = button('Only check it', async () => {
      only.disabled = true;
      say('busy', 'Asking the gateway…');
      try {
        let missing;
        const body = await request('signin', (copy) => { missing = fields(copy); });
        const got = missing ? { message: missing.missing } : await check(body);
        say(got.ok ? 'ok' : 'bad', got.message);
      } catch (e) {
        say('bad', e.unanswered ? 'No answer came back.' : e.message);
      }
      only.disabled = false;
    }, 'small');
    return [
      h('h3', { class: 'big' }, own ? 'Let a gateway do it' : 'Your gateway'),
      h('p', { class: 'hint' }, 'Cloudflare Access lets people in, with an account they already have. Set it up there first, with a Bypass application for /drop. ',
        h('a', { href: GUIDE, target: '_blank', rel: 'noreferrer' }, 'Setup guide')),
      form, h('div', { class: 'acts' }, only, found),
      serverForm(p, 'signin', {
        label: own ? 'Check it and switch' : 'Check it and save', busy: 'Asking the gateway…', done: own ? 'Your gateway lets people in now.' : 'Saved.',
        fields, put: putMode, then: done,
        // Claude's tag alone is on no request from a browser, so the server saves it without one through the gateway.
        test: (body) => {
          const now = held('signin');
          const same = now.mode === 'sso' && body.gateway.team_name === now.gateway.team_name && body.gateway.audiences[0] === now.gateway.audiences[0];
          return same ? Promise.resolve({ ok: true }) : check(body);
        },
        ask: () => (held('signin').mode === 'sso' ? undefined : NEW_MODE),
      }),
    ];
  }

  function ownPage() {
    const s = held('signin');
    const on = { passkeys: s.passkeys, password_code: s.password_code };
    const way = (key, title, hint) => switchRow(title, hint, toggle(title, on[key], (v) => { on[key] = v; }, { form: true }));
    const form = h('div', { class: 'lined' }, way('passkeys', 'With a passkey', PASSKEY_HINT), way('password_code', 'With a password and a code', PASSWORD_HINT));
    return [
      h('h3', { class: 'big' }, 'Let Archive check people itself'),
      h('p', { class: 'hint' }, 'You need a way in of your own first: a passkey, or a password and a code, under You.'),
      form,
      serverForm(p, 'signin', {
        label: 'Check it and switch', busy: 'Checking that you can still get in…', done: 'Archive checks people itself now.',
        fields(copy) {
          copy.mode = 'own';
          Object.assign(copy, on);
          return on.passkeys || on.password_code ? undefined : { missing: NEED_ONE, at: form.querySelector('button') };
        },
        test: check, put: putMode, then: done,
        ask: () => NEW_MODE,
      }),
    ];
  }

  function proxiesPage() {
    const proxies = held('proxies');
    const sent = proxies.forwarded || {};
    const header = written(proxies.header);
    const addresses = h('textarea', { class: 'field mono', rows: '3', 'aria-label': 'Their addresses', spellcheck: 'false', placeholder: 'One address or range a line' }, proxies.cidrs.join('\n'));
    const known = !header || HEADERS.includes(header);
    const other = h('input', { class: 'field', value: known ? '' : header, 'aria-label': 'The other header', placeholder: 'Its name', maxlength: 64, spellcheck: 'false', autocomplete: 'off', hidden: known });
    // Never chosen for the person: a proxy that passes on a header it did not write lets a visitor name any address.
    const names = menu('The header with the visitor’s address', [['', 'Choose the header'], ...[...HEADERS, OTHER].map((n) => [n, n])], known ? header : OTHER, (v) => {
      names.removeAttribute('aria-invalid');
      other.hidden = v !== OTHER;
    }, '', { form: true });
    const form = h('div', { class: 'form one-col' },
      labelled('Their addresses', addresses, 'One a line: the single address the proxy connects from. A range trusts every machine in it.'),
      labelled('The header with the visitor’s address', names, 'Cloudflare Tunnel uses CF-Connecting-IP.'), other);
    const fill = () => {
      // Cloudflare's header names one visitor, but other proxies pass it on untouched: theirs is X-Real-IP.
      const name = sent['CF-Connecting-IP'] && sent['X-Real-IP'] ? 'X-Real-IP' : HEADERS.find((n) => sent[n]);
      addresses.value = proxies.peer;
      if (name) {
        names.set(name);
        names.removeAttribute('aria-invalid');
        other.hidden = true;
      }
      // Heard by the panel as typed.
      addresses.dispatchEvent(new Event('input', { bubbles: true }));
    };
    const fact = (name, value) => h('div', null, h('dt', null, name), h('dd', null, value));
    const saved = document.createTextNode('Saved.');
    return [
      h('h3', { class: 'big' }, 'Which proxies are yours?'),
      h('p', { class: 'hint' }, 'Only if Archive sits behind a reverse proxy or a tunnel. Otherwise leave this empty.'),
      proxies.warning && h('div', { class: 'trouble warn' }, icon('warning'), h('p', null, proxies.warning)),
      h('dl', { class: 'facts' }, fact('Archive takes you to be', proxies.client_ip), fact('Who connected', proxies.peer),
        Object.entries(sent).map(([name, value]) => fact(name, value))),
      form,
      Object.keys(sent).length > 0 && h('div', null, button('Fill in from this visit', fill, 'small')),
      serverForm(p, 'proxies', {
        label: 'Try it and save', busy: 'Trying it first…', done: saved,
        fields(copy) {
          copy.cidrs = addresses.value.split('\n');
          copy.header = names.value === OTHER ? other.value : names.value;
          if (copy.header.trim() || !copy.cidrs.some((line) => line.trim())) return undefined;
          return names.value === OTHER ? { missing: 'Name the header with the visitor’s address.', at: other }
            : { missing: 'Choose the header with the visitor’s address.', at: names };
        },
        // Sign-in as it is saved has to hold for this request before anything about it changes.
        test: async () => check(await request('signin', () => {})),
        put: async (body) => {
          const answer = await api.put('/api/settings/proxies', body);
          saved.textContent = `Saved. Archive sees you as ${answer.client_ip}.`;
          return answer;
        },
        then: done,
      }),
    ];
  }
}
