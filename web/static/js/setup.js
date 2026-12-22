// First-run setup (a one-time link creates the first admin) and invite acceptance. Both end with
// the person enrolling a passkey or an authenticator code.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, busy, passkey } from './api.js';
import { loadStyles, signOut } from './shell.js';
import { qrSvg } from './qr.js';

// qrSvg throws when the text is too long for a code (a very long email); the key and link still work.
const qrBox = (uri) => {
  try { return h('div', { class: 'qr-box' }, qrSvg(uri, 'QR code for your authenticator app')); }
  catch { return h('p', { class: 't2 cl' }, 'Too long for a QR code; type the key into your app.'); }
};

const STEPS = 5;

const stepper = (n) => h('div', { class: 'stepper', 'aria-label': `Step ${n} of ${STEPS}` },
  [1, 2, 3, 4, 5].map((i) => h('i', { class: i <= n && 'done' })));

const alertBox = (message) => h('p', { class: 'alert', role: 'alert' }, message);

function choice(title, sub, checked, onpick, badge) {
  const b = h('button', { type: 'button', class: 'choice', role: 'radio', 'aria-checked': String(checked) },
    h('span', { class: 'radio' }),
    h('span', null,
      h('span', { class: 't' }, title, badge && ' ', badge && h('span', { class: 'badge tiny accent' }, badge)),
      h('span', { class: 's' }, sub)));
  b.addEventListener('click', onpick);
  return b;
}

// A radio group of choices; pick(i) is told which one was chosen.
function choices(items, selected, pick) {
  const group = h('div', { class: 'choices', role: 'radiogroup' });
  const paint = (at) => [...group.children].forEach((el, i) => el.setAttribute('aria-checked', String(i === at)));
  items.forEach((it, i) => group.append(choice(it.title, it.sub, i === selected, () => { paint(i); pick(i); }, it.badge)));
  return group;
}

function fmtExpiry(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const day = d.toDateString() === new Date().toDateString() ? 'today' : d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
  return `${day} at ${d.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}`;
}

function notice(root, title, text, action) {
  root.append(h('h1', { class: 'entry-title' }, title), h('p', { class: 'lede' }, text),
    h('div', { class: 'entry-form' }, h('div', { class: 'actions' }, action || h('a', { class: 'btn primary', href: '#/login' }, 'Go to sign-in'))));
}

/* ---------- choosing and finishing a sign-in method ---------- */

// Picks between a passkey and a password with a code. onSubmit(method, password) must return the enrolment reply.
function methodForm({ submitLabel, back, onSubmit, withFields, onMethod }) {
  const note = h('div', { class: 'form-note' });
  let method = window.PublicKeyCredential ? 'passkey' : 'password';
  const secret = h('input', { class: 'field', type: 'password', autocomplete: 'new-password', name: 'password', 'aria-label': 'Password' });
  const secretRow = h('label', { hidden: method !== 'password' }, h('span', { class: 'label' }, 'Password'), secret);
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, method === 'passkey' ? submitLabel : 'Continue');
  const options = choices([
    { title: 'A passkey', badge: 'Recommended', sub: 'Fingerprint, face or security key. Needed to empty the Trash.' },
    { title: 'Password + 6-digit code', sub: 'You’ll add an authenticator app next.' },
  ], method === 'passkey' ? 0 : 1, (i) => {
    method = i === 0 ? 'passkey' : 'password';
    secretRow.hidden = method !== 'password';
    secret.required = method === 'password';
    submit.textContent = method === 'passkey' ? submitLabel : 'Continue';
    if (onMethod) onMethod(method);
  });
  secret.required = method === 'password';
  const form = h('form', { class: 'entry-form' },
    withFields,
    h('div', { class: 'entry-group' }, h('h3', null, 'Secure it with'), options, secretRow),
    note,
    h('div', { class: 'actions' }, back, submit));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        await onSubmit(method, secret.value);
      } catch (err) {
        note.append(alertBox(err.message));
      }
    });
  });
  return form;
}

// The enrolment reply holds either passkey options or an authenticator secret; this runs the matching step.
function enrol(root, reply, { n, done }) {
  clear(root);
  const note = h('div', { class: 'form-note' });
  if (reply.passkey) {
    const name = h('input', { class: 'field', placeholder: 'This device', 'aria-label': 'Name for this passkey (optional)', maxlength: '60' });
    const go = h('button', { type: 'button', class: 'btn primary large wide' }, icon('passkey'), 'Create passkey');
    go.addEventListener('click', () => busy(go, async () => {
      note.replaceChildren();
      try {
        const credential = await passkey(reply.passkey.options);
        await api.post('/api/passkeys/finish', { ceremony: reply.passkey.ceremony, credential, name: name.value.trim() });
        await done();
      } catch (e) {
        note.append(alertBox(e.message));
      }
    }));
    root.append(n ? stepper(n) : [], h('p', { class: 'eyebrow' }, 'Your passkey'), h('h1', { class: 'entry-title' }, 'Create your passkey'),
      h('p', { class: 'lede' }, 'Your device will ask for your fingerprint, face or screen lock. Archive never sees it.'),
      h('div', { class: 'entry-form' }, h('div', { class: 'entry-group' }, h('label', null, h('span', { class: 'label' }, 'Name this passkey'), name)), note, go));
    return;
  }
  const { secret, uri } = reply.totp;
  const code = h('input', { class: 'field code', inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: '6', pattern: '[0-9]{6}', placeholder: '••••••', required: true, 'aria-label': 'Code' });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Confirm');
  const form = h('form', { class: 'entry-form' },
    h('div', { class: 'entry-group' },
      h('h3', null, 'Add it to an authenticator app'),
      h('p', { class: 't2 cl' }, 'Scan the code with your app, or choose “enter a setup key” and type this key.'),
      qrBox(uri),
      h('code', { class: 'setup-key mono' }, secret.match(/.{1,4}/g).join(' ')),
      h('a', { class: 'btn small', href: uri }, 'Open in authenticator app')),
    h('div', { class: 'entry-group' }, h('label', null, h('span', { class: 'label' }, 'Then enter the 6-digit code it shows'), code)),
    note,
    h('div', { class: 'actions' }, submit));
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        await api.post('/api/totp/confirm', { code: code.value.trim() });
        await done();
      } catch (err) {
        code.setAttribute('aria-invalid', 'true');
        note.append(alertBox(err.message));
      }
    });
  });
  root.append(n ? stepper(n) : [], h('p', { class: 'eyebrow' }, 'Your authenticator code'), h('h1', { class: 'entry-title' }, 'Set up your code'), form);
  code.focus();
}

/* ---------- first-run setup ---------- */

async function setup(root, token, ctx) {
  let info;
  try {
    info = await api.get('/api/setup/' + encodeURIComponent(token));
  } catch (e) {
    return notice(root, 'This link isn’t working', e.message);
  }
  if (!info.valid) return notice(root, 'This link has expired or was already used', 'Setup links work once. Ask whoever runs this server for a fresh one, or sign in if you already have an account.');

  const view = (render) => { clear(root); render(); };

  const intro = () => view(() => root.append(stepper(1), h('p', { class: 'eyebrow' }, 'First-run setup'), h('h1', { class: 'entry-title' }, 'Set up Archive'),
    h('p', { class: 'lede' }, 'This one-time link creates the first admin. It works once' + (info.expires_at ? `, and expires ${fmtExpiry(info.expires_at)}.` : '.')),
    h('div', { class: 'entry-form' },
      h('div', { class: 'entry-group' }, h('h3', null, 'You’ll choose'), h('p', { class: 't2 cl' }, 'Who you are and how you sign in · how everyone signs in · which AI reads and files documents')),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn primary end', onclick: admin }, 'Start')))));

  const admin = () => view(() => {
    const name = h('input', { class: 'field', name: 'name', autocomplete: 'name', required: true, 'aria-label': 'Name' });
    const email = h('input', { class: 'field', name: 'email', type: 'email', autocomplete: 'email', required: true, 'aria-label': 'Email' });
    // Browsers drop the sign-in cookies on plain http away from localhost, so setup cannot finish there.
    const { protocol, hostname, origin } = window.location;
    const insecure = protocol === 'http:' && !['localhost', '127.0.0.1', '[::1]', '::1'].includes(hostname);
    const passkeys = !!window.PublicKeyCredential;
    const address = h('input', { class: 'field', name: 'public_url', type: 'url', autocomplete: 'url', required: passkeys, value: insecure ? '' : origin, 'aria-label': 'Public address', spellcheck: 'false' });
    const httpNote = h('p', { class: 'hint', hidden: !insecure }, 'Setup needs HTTPS or localhost. Open this page at http://localhost:8080 through an ssh tunnel (ssh -L 8080:localhost:8080 <host>) or a published port, or put Archive behind HTTPS.');
    const form = methodForm({
      onMethod(method) {
        address.required = method === 'passkey';
        if (!address.value && !insecure) address.value = origin;
      },
      submitLabel: 'Create passkey',
      back: h('button', { type: 'button', class: 'btn ghost', onclick: intro }, 'Back'),
      withFields: h('div', { class: 'entry-group' },
        h('label', null, h('span', { class: 'label' }, 'Name'), name),
        h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('label', null, h('span', { class: 'label' }, 'Public address'), address),
        h('p', { class: 'hint' }, 'The address people use to reach Archive. Passkeys and the Claude connector need it.'),
        httpNote),
      async onSubmit(method, password) {
        const body = { token, name: name.value.trim(), email: email.value.trim(), method, public_url: address.value.trim() };
        if (method === 'password') body.password = password;
        if (!body.public_url) delete body.public_url;
        let reply;
        try {
          reply = await api.post('/api/setup', body);
        } catch (e) {
          if (e.status !== 409) throw e;
          // The admin exists but the link is spent: carry on from sign-in settings if there is a session, else sign in.
          await ctx.refreshMe();
          ctx.toast(e.message, { kind: 'bad' });
          ctx.navigate(ctx.me() ? '#/settings/signin' : '#/login');
          return;
        }
        enrol(root, reply, { n: 2, done: async () => { await ctx.refreshMe(); mode(); } });
      },
    });
    root.append(stepper(2), h('p', { class: 'eyebrow' }, 'Step 2 of 5'), h('h1', { class: 'entry-title' }, 'Create the admin'), form);
    name.focus();
  });

  const mode = async () => {
    let current;
    try {
      current = await api.get('/api/settings/signin');
    } catch (e) {
      return view(() => notice(root, 'Couldn’t load the sign-in settings', e.message));
    }
    view(() => {
      let pick = current.mode === 'sso' ? 1 : 0;
      const team = h('input', { class: 'field compact', value: current.gateway.team_name, 'aria-label': 'Team name' });
      const aud = h('textarea', { class: 'field mono', rows: '2', 'aria-label': 'Audience codes' }, (current.gateway.audiences || []).join('\n'));
      const gateway = h('div', { class: 'entry-group', hidden: pick !== 1 },
        h('label', null, h('span', { class: 'label' }, 'Team name'), team),
        h('label', null, h('span', { class: 'label' }, 'Audience codes, one per line'), aud));
      const note = h('div', { class: 'form-note' });
      const next = h('button', { type: 'button', class: 'btn primary end' }, 'Continue');
      const options = choices([
        { title: 'Archive’s own sign-in', sub: 'Each person uses a passkey, or a password with a code. Best for a home server.' },
        { title: 'Single sign-on through a gateway', sub: 'If a gateway already sits in front of Archive. You’ll need its team name and audience code.' },
      ], pick, (i) => { pick = i; gateway.hidden = i !== 1; });
      next.addEventListener('click', () => busy(next, async () => {
        note.replaceChildren();
        const want = pick === 1 ? 'sso' : 'own';
        const audiences = aud.value.split('\n').map((s) => s.trim()).filter(Boolean);
        try {
          if (want !== current.mode || (want === 'sso' && (team.value.trim() !== current.gateway.team_name || audiences.join() !== (current.gateway.audiences || []).join()))) {
            await api.put('/api/settings/signin', { ...current, mode: want, gateway: { team_name: team.value.trim(), audiences } });
          }
          ai();
        } catch (e) {
          note.append(alertBox(e.message));
        }
      }));
      root.append(stepper(3), h('p', { class: 'eyebrow' }, 'Step 3 of 5'), h('h1', { class: 'entry-title' }, 'How will everyone sign in?'),
        h('div', { class: 'entry-form' }, options, gateway, h('p', { class: 'hint' }, 'You can change this later in Settings → Sign-in.'), note,
          h('div', { class: 'actions' }, next)));
    });
  };

  // The key is already saved; if the models cannot be listed, the steps wait in Settings.
  const chooseSteps = async (provider) => {
    try {
      const { models } = await api.get('/api/ai/models?provider=' + encodeURIComponent(provider));
      const pick = (purpose) => models.find((m) => m.purposes.includes(purpose));
      const read = pick('read');
      const classify = pick('classify');
      const embed = provider === 'openai' ? pick('embed') : null;
      if (!read || !classify) return;
      const step = (m) => ({ provider, model: m.id });
      await api.put('/api/settings/ai', { read: step(read), classify: step(classify), embed: embed ? step(embed) : { provider: '', model: '' } });
    } catch { /* choose them in Settings */ }
  };

  const ai = async () => {
    let current;
    try {
      current = await api.get('/api/settings/ai');
    } catch (e) {
      return view(() => notice(root, 'Couldn’t load the AI settings', e.message));
    }
    view(() => {
      let provider = 'anthropic';
      const key = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', placeholder: 'sk-ant-…', 'aria-label': 'API key', spellcheck: 'false' });
      const status = h('p', { class: 'note hint', role: 'status' });
      const hint = h('p', { class: 'hint' }, 'Anthropic reads scans and files documents. Without an OpenAI key, search matches keywords only; add one in Settings to search by meaning.');
      const seg = h('div', { class: 'seg start', role: 'group', 'aria-label': 'Provider' },
        [['anthropic', 'Anthropic'], ['openai', 'OpenAI']].map(([v, label]) => h('button', {
          type: 'button', 'aria-pressed': String(v === provider),
          onclick: (e) => {
            provider = v;
            seg.querySelectorAll('button').forEach((b) => b.setAttribute('aria-pressed', String(b === e.currentTarget)));
            key.placeholder = v === 'anthropic' ? 'sk-ant-…' : 'sk-…';
            hint.textContent = v === 'anthropic' ? 'Anthropic reads scans and files documents. Without an OpenAI key, search matches keywords only; add one in Settings to search by meaning.' : 'OpenAI can read, file and power search by meaning.';
          },
        }, label)));
      const save = h('button', { type: 'button', class: 'btn primary end' }, 'Save and test');
      let tested = false;
      save.addEventListener('click', () => busy(save, async () => {
        if (tested) return done();
        status.replaceChildren();
        if (!key.value.trim()) { status.append(h('span', { class: 'status err' }, h('span', { class: 'dot bad' }), h('span', null, 'Paste a key first, or skip for now.'))); return; }
        try {
          await api.put('/api/settings/ai', { [provider + '_key']: key.value.trim() });
          key.value = '';
          const r = await api.post('/api/settings/ai/test', { provider });
          if (r.ok && !current.read.model) await chooseSteps(provider);
          status.append(h('span', { class: ['status', !r.ok && 'err'] }, h('span', { class: ['dot', r.ok ? 'ok' : 'bad'] }), h('span', null, r.message || (r.ok ? 'The key works.' : 'The key didn’t work.'))));
          if (r.ok) { tested = true; save.textContent = 'Continue'; }
        } catch (e) {
          status.append(h('span', { class: 'status err' }, h('span', { class: 'dot bad' }), h('span', null, e.message)));
        }
      }));
      root.append(stepper(4), h('p', { class: 'eyebrow' }, 'Step 4 of 5'), h('h1', { class: 'entry-title' }, 'Connect an AI provider'),
        h('p', { class: 'lede' }, 'It reads scans and files documents. The key is stored encrypted and never shown again.'),
        h('div', { class: 'entry-form' },
          h('div', { class: 'entry-group' }, seg, h('label', null, h('span', { class: 'label' }, 'API key'), key), status, hint),
          h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn ghost', onclick: done }, 'Skip for now'), save)));
      key.focus();
    });
  };

  const done = () => view(() => root.append(stepper(5), h('p', { class: 'eyebrow' }, 'Done'), h('h1', { class: 'entry-title' }, 'Archive is ready'),
    h('p', { class: 'lede' }, 'Next, add documents. You can invite the rest of the household from Settings → Users and groups.'),
    h('div', { class: 'entry-form' },
      h('div', { class: 'entry-group' },
        h('div', { class: 'row-flex' }, icon('upload', 's'), h('span', null, 'Upload or photograph documents')),
        h('div', { class: 'row-flex' }, icon('mail', 's'), h('span', null, 'Forward email to the inbox address in Settings → Email inbox')),
        h('div', { class: 'row-flex' }, icon('plug', 's'), h('span', null, 'Connect Claude from Settings → Claude connector'))),
      h('div', { class: 'actions' }, h('a', { class: 'btn primary end', href: '#/library' }, 'Open the library')))));

  intro();
}

/* ---------- invite ---------- */

async function invite(root, token, ctx) {
  let info;
  try {
    info = await api.get('/api/invites/' + encodeURIComponent(token));
  } catch (e) {
    return notice(root, 'This invite isn’t working', e.message);
  }
  if (!info.valid) return notice(root, 'This invite has expired or was already used', 'Ask an admin to send you a new one, or sign in if you already have an account.');
  const first = (info.name || '').split(/\s+/)[0];
  const form = methodForm({
    submitLabel: 'Create passkey',
    back: h('a', { class: 'btn ghost', href: '#/login' }, 'Sign in instead'),
    async onSubmit(method, password) {
      const body = { method };
      if (method === 'password') body.password = password;
      const reply = await api.post(`/api/invites/${encodeURIComponent(token)}/accept`, body);
      enrol(root, reply, { done: async () => { await ctx.refreshMe(); ctx.navigate('#/library'); } });
    },
  });
  root.append(h('p', { class: 'eyebrow' }, 'You’re invited'), h('h1', { class: 'entry-title' }, first ? `Welcome, ${first}` : 'Welcome'),
    h('p', { class: 'lede' }, info.email ? `Choose how you’ll sign in as ${info.email}.` : 'Choose how you’ll sign in.'), form);
}

/* ---------- passkey link ---------- */

// A passkey link from the settings screen lets a person add a passkey without a step-up check;
// when nobody is signed in it first starts a short recovery session.
async function passkeyLink(root, link, ctx) {
  let info = null;
  try {
    info = await api.get('/api/passkey-link/' + encodeURIComponent(link));
  } catch (e) {
    // Reloading mid-way: the link is spent but its session is still signed in, so offer the choices again.
    const live = e.status === 404 && ctx.me() && ctx.me().recovery;
    if (!live) {
      if (e.status === 404) return notice(root, 'This link is invalid or has expired', 'Recovery links work once. Ask an admin for a new one.');
      return notice(root, 'This link isn’t working', e.message);
    }
  }
  if (info && info.signed_in_as_other) {
    const leave = h('button', { type: 'button', class: 'btn primary' }, 'Sign out');
    // Staying on the link's address draws this page again, signed out.
    leave.addEventListener('click', () => busy(leave, () => signOut(location.hash)));
    return notice(root, `This link is for ${info.name}`, `You’re signed in as someone else. Sign out first, then open the link again to set up ${info.name}’s sign-in.`, leave);
  }
  let allowed;
  try {
    const next = await api.get('/api/login/next');
    allowed = { passkeys: next.passkeys, passwordCode: next.password_code };
  } catch { allowed = { passkeys: true, passwordCode: true }; }
  if (!allowed.passkeys && !allowed.passwordCode) allowed.passkeys = true;
  const note = h('div', { class: 'form-note' });
  const name = h('input', { class: 'field', placeholder: 'This device', 'aria-label': 'Name for this passkey (optional)', maxlength: '60' });
  // The link is used up as the session starts, so the session is started once, by whichever choice comes first.
  const start = async () => {
    if (ctx.me()) return;
    await api.post('/api/passkey-link/' + encodeURIComponent(link));
    await ctx.refreshMe();
  };
  const finished = async () => { ctx.toast('Sign-in updated', { kind: 'ok' }); await ctx.refreshMe(); ctx.navigate(ctx.me() && ctx.me().recovery ? '#/settings/account' : '#/library'); };
  const goPasskey = h('button', { type: 'button', class: 'btn primary large wide' }, icon('passkey'), 'Add a passkey');
  goPasskey.addEventListener('click', () => busy(goPasskey, async () => {
    note.replaceChildren();
    try {
      await start();
      const begin = await api.post('/api/passkeys/begin?link=' + encodeURIComponent(link));
      const credential = await passkey(begin.options);
      // The other way in was chosen while the passkey was being checked.
      if (!goPasskey.isConnected) return;
      await api.post('/api/passkeys/finish', { ceremony: begin.ceremony, credential, name: name.value.trim() });
      await finished();
    } catch (e) {
      note.append(alertBox(e.message));
    }
  }));
  const goCode = h('button', { type: 'button', class: [allowed.passkeys ? 'btn' : 'btn primary', 'large wide'] }, 'Set up a new authenticator code');
  goCode.addEventListener('click', () => busy(goCode, async () => {
    note.replaceChildren();
    try {
      await start();
      const reply = await api.post('/api/totp/begin?link=' + encodeURIComponent(link));
      enrol(root, { totp: reply }, { done: finished });
    } catch (e) {
      note.append(alertBox(e.message));
    }
  }));
  root.append(h('p', { class: 'eyebrow' }, 'Your sign-in'), h('h1', { class: 'entry-title' }, 'Get back in'),
    h('p', { class: 'lede' }, 'Choose how you’ll sign in from now on. This link works once.',
      allowed.passwordCode && ' Forgotten your password? Choose either, then set a new one under Your account.'),
    h('div', { class: 'entry-form' },
      allowed.passkeys && h('div', { class: 'entry-group' },
        h('label', null, h('span', { class: 'label' }, 'Name this passkey'), name),
        h('p', { class: 't2 cl' }, 'Your device will ask for your fingerprint, face or screen lock. Archive never sees it.')),
      note, allowed.passkeys && goPasskey, allowed.passkeys && allowed.passwordCode && h('div', { class: 'or' }, 'or'), allowed.passwordCode && goCode));
}

/* ---------- recovery link ---------- */

// A recovery session may only fix sign-in, so the person lands on the sign-in settings.
async function recover(root, token, ctx) {
  try {
    await api.post('/api/recovery/' + encodeURIComponent(token));
  } catch (e) {
    const gone = e.status === 404 || e.status === 410;
    return notice(root, gone ? 'This recovery link has expired or was already used' : 'This recovery link isn’t working',
      gone ? 'Recovery links work once. Run the recover command on the server again to get a new one.' : e.message);
  }
  await ctx.refreshMe();
  ctx.toast('Signed in with a recovery link. Fix your sign-in below.', { kind: 'ok' });
  ctx.navigate('#/settings/signin');
}

export async function render(root, params, ctx) {
  await loadStyles('setup');
  if (params.recovery) return recover(root, params.recovery, ctx);
  if (params.link) return passkeyLink(root, params.link, ctx);
  const token = params.token || params.step;
  if (!token) return notice(root, 'Open your setup link', 'Archive writes a one-time setup link to its log the first time it starts. Open that link here.');
  if (params.token) return invite(root, token, ctx);
  return setup(root, token, ctx);
}
