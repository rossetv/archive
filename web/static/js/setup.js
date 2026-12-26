// First-run setup (a one-time link creates the first admin) and invite acceptance. Both end with
// the person enrolling a passkey or an authenticator code.
import { h, codeField } from './dom.js';
import { icon } from './icons.js';
import { api, busy, passkey, recoverCommand, session, CHANGED, SAVE_LIMIT } from './api.js';
import { loadStyles, signOut } from './shell.js';
import { keyRow, methods, onward } from './signin.js';
import { qrSvg } from './qr.js';
import { checkbox } from './settings/ui.js';

// qrSvg throws when the text is too long for a code (a very long email); the key and link still work.
const qrBox = (uri) => {
  try { return h('div', { class: 'qr-box' }, qrSvg(uri, 'QR code for your authenticator app')); }
  catch { return h('p', { class: 't2 cl' }, 'Too long for a QR code; type the key into your app.'); }
};

const STEPS = 6;

// One stepper for every step, so that its bars fill where they are instead of being drawn anew.
const stepper = h('div', { class: 'stepper' }, Array.from({ length: STEPS }, () => h('i')));

// Empties the column for the next step: n is its number, where it is one of the numbered ones.
function redraw(root, n) {
  for (const node of [...root.childNodes]) if (node !== stepper || !n) node.remove();
  if (!n) return;
  stepper.setAttribute('aria-label', `Step ${n} of ${STEPS}`);
  [...stepper.children].forEach((bar, i) => bar.classList.toggle('done', i < n));
  if (stepper.parentNode !== root) root.prepend(stepper);
}

const alertBox = (message, way) => h('p', { class: 'alert', role: 'alert' }, message, way && [' ', way], message === TOO_LATE && keyRow(recoverCommand()));

// Sends what uses up a one-time link. Once an answer is lost, the server's "invalid link" may be about the
// person's own press, so from then on that refusal says what the lost answer did.
function linkSpender(said, way, spent = 404) {
  let doubt = false;
  return (send) => send().catch((e) => {
    doubt ||= !!e.unanswered;
    if (e.unanswered || (doubt && e.status === spent)) Object.assign(e, { message: said, way: way() });
    throw e;
  });
}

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
  // Only the chosen one is in the tab order; the arrows move the choice, as they do between radio buttons.
  const paint = (at) => [...group.children].forEach((el, i) => {
    el.setAttribute('aria-checked', String(i === at));
    el.tabIndex = i === at ? 0 : -1;
  });
  items.forEach((it, i) => group.append(choice(it.title, it.sub, i === selected, () => { paint(i); pick(i); }, it.badge)));
  paint(selected);
  group.addEventListener('keydown', (e) => {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const all = [...group.children];
    const next = all[(all.indexOf(e.target.closest('[role=radio]')) + step + all.length) % all.length];
    next.focus();
    next.click();
  });
  return group;
}

function fmtExpiry(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const day = d.toDateString() === new Date().toDateString() ? 'today' : d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
  return `${day}${day === 'today' ? '' : ','} ${d.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' })}`;
}

const MIN_PASSWORD = 12;

// Tells a password manager whose password or code this is.
const username = (email) => h('input', { class: 'vh', type: 'email', autocomplete: 'username', name: 'email', value: email, readonly: true, tabindex: '-1', 'aria-hidden': 'true' });

const newPassword = () => h('input', { class: 'field', type: 'password', autocomplete: 'new-password', name: 'password', minlength: String(MIN_PASSWORD), 'aria-label': 'Password', 'aria-describedby': 'password-rule' });

// The field with a button that shows what is in it, and a rule that says how far there is to go.
function passwordRow(field) {
  const show = h('button', { type: 'button', class: 'btn small ghost', 'aria-label': 'Show the password' }, 'Show');
  show.addEventListener('click', () => {
    const hidden = field.type === 'password';
    field.type = hidden ? 'text' : 'password';
    show.textContent = hidden ? 'Hide' : 'Show';
    show.setAttribute('aria-label', `${show.textContent} the password`);
  });
  const rule = h('p', { class: 'hint', id: 'password-rule' });
  const count = () => {
    // Counted as minlength counts it.
    const left = MIN_PASSWORD - field.value.length;
    const met = left <= 0;
    rule.classList.toggle('met', met);
    if (met) rule.replaceChildren(icon('check', 's'), `At least ${MIN_PASSWORD} characters`);
    else rule.textContent = field.value ? `${left} more character${left === 1 ? '' : 's'}` : `At least ${MIN_PASSWORD} characters`;
  };
  field.addEventListener('input', count);
  count();
  return h('div', { class: 'field-row' },
    h('div', { class: 'password' }, h('label', null, h('span', { class: 'label' }, 'Password'), field), show),
    rule);
}

// Which step of first-run setup was reached, so that reloading or coming back carries on from it.
const reached = {
  get() { try { return localStorage.getItem('archive-setup') || ''; } catch { return ''; } },
  set(step) { try { localStorage.setItem('archive-setup', step); } catch { /* starts over after a reload */ } },
};

// A step drawn over the one before leaves the focus on nothing, and a screen reader silent. Where the step
// has no control of its own to start on, its heading takes it.
function arrive(root) {
  // WebKit focuses the column itself on a press of a button inside it, which is no place to start either.
  if (document.activeElement !== root && root.contains(document.activeElement)) return;
  const title = root.querySelector('h1');
  title.tabIndex = -1;
  title.focus({ focusVisible: false, preventScroll: true });
  window.scrollTo(0, 0);
}

function notice(root, title, text, action) {
  root.append(h('h1', { class: 'entry-title' }, title), h('p', { class: 'lede' }, text),
    h('div', { class: 'entry-form' }, h('div', { class: 'actions' }, action || h('a', { class: 'btn primary', href: '#/login' }, 'Go to sign-in'))));
  arrive(root);
}

/* ---------- choosing and finishing a sign-in method ---------- */

// Picks between a passkey and a password with a code. onSubmit(method, password) must return the enrolment reply.
// What was chosen and typed is left in `kept`, for a form drawn again.
function methodForm({ submitLabel, back, onSubmit, withFields, kept = {}, on = { passkeys: true, passwordCode: true } }) {
  const note = h('div', { class: 'form-note' });
  const passkeys = on.passkeys && !!window.PublicKeyCredential;
  let method = passkeys && kept.method !== 'password' || !on.passwordCode ? 'passkey' : 'password';
  const secret = newPassword();
  secret.value = kept.password || '';
  secret.addEventListener('input', () => { kept.password = secret.value; });
  const secretRow = passwordRow(secret);
  const submit = h('button', { class: 'btn primary end', type: 'submit' });
  const show = () => {
    kept.method = method;
    secretRow.hidden = secret.disabled = method !== 'password';
    secret.required = !secret.disabled;
    submit.textContent = method === 'passkey' ? submitLabel : 'Continue';
  };
  show();
  const options = on.passkeys && on.passwordCode && choices([
    { title: 'A passkey', badge: 'Recommended', sub: 'Fingerprint, face or screen lock. Nothing to remember.' },
    { title: 'Password + 6-digit code', sub: 'You’ll add an authenticator app next.' },
  ], method === 'passkey' ? 0 : 1, (i) => { method = i === 0 ? 'passkey' : 'password'; note.replaceChildren(); show(); });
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
        await onSubmit(method, secret.value, note);
      } catch (err) {
        note.append(alertBox(err.message, err.way));
        // The question that was answered to get here is gone, and its button with it: on to the field the
        // refusal names, else back to the button. The hidden email of an invite is not one to mend.
        const field = [['email', /email/i], ['public_url', /address/i], ['password', /password/i]]
          .map(([name, named]) => named.test(err.message) && form.querySelector(`[name=${name}]:not(.vh, :disabled)`))
          .find(Boolean);
        field?.setAttribute('aria-invalid', 'true');
        (field || submit).focus();
      }
    });
  });
  form.addEventListener('input', (e) => e.target.removeAttribute('aria-invalid'));
  return form;
}

// The enrolment reply holds either passkey options or an authenticator secret; this runs the matching step.
function enrol(root, reply, { n, done, other, email }) {
  redraw(root, n);
  const note = h('div', { class: 'form-note' });
  const another = other && h('button', { type: 'button', class: 'btn ghost', onclick: other }, 'Choose another way');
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
    root.append(h('p', { class: 'eyebrow' }, 'Your passkey'), h('h1', { class: 'entry-title' }, 'Create your passkey'),
      h('p', { class: 'lede' }, 'Your device will ask for your fingerprint, face or screen lock. Archive never sees it.'),
      h('div', { class: 'entry-form' }, h('div', { class: 'entry-group' }, h('label', null, h('span', { class: 'label' }, 'Name this passkey'), name)), note, go, another && h('div', { class: 'actions' }, another)));
    arrive(root);
    return;
  }
  const { secret, uri } = reply.totp;
  const code = codeField({ name: 'code', required: true });
  const submit = h('button', { class: 'btn primary end', type: 'submit' }, 'Confirm');
  // A phone cannot scan its own screen, so the app is opened from a link first.
  const phone = matchMedia('(width < 700px)').matches;
  const open = h('a', { class: phone ? 'btn large wide' : 'btn small', href: uri }, 'Open in authenticator app');
  const scan = [qrBox(uri), keyRow(secret.match(/.{1,4}/g).join(' '), secret)];
  const form = h('form', { class: 'entry-form' },
    h('div', { class: 'entry-group' },
      h('h3', null, 'Add it to an authenticator app'),
      phone
        ? [h('p', { class: 't2 cl' }, 'Open it in the authenticator app on this phone, then type the 6 digits it shows.'), open,
          h('details', { class: 'other-device' }, h('summary', null, 'The app is on another device', icon('chevron-down', 's')),
            h('p', { class: 't2 cl' }, 'Scan the code with your app, or choose “enter a setup key” and type this key.'), scan)]
        : [h('p', { class: 't2 cl' }, 'Scan the code with your app, or choose “enter a setup key” and type this key.'), scan, open]),
    h('div', { class: 'entry-group' }, email && username(email), h('label', null, h('span', { class: 'label' }, 'Then enter the 6-digit code it shows'), code)),
    note,
    h('div', { class: 'actions' }, another, submit));
  code.addEventListener('complete', () => form.requestSubmit());
  form.addEventListener('submit', (e) => {
    e.preventDefault();
    busy(submit, async () => {
      note.replaceChildren();
      try {
        await api.post('/api/totp/confirm', { code: code.value });
        await done();
      } catch (err) {
        // Unanswered, the code may well have been right.
        if (!err.unanswered) {
          code.setAttribute('aria-invalid', 'true');
          code.focus();
          code.select();
        }
        note.append(alertBox(err.message));
      }
    });
  });
  root.append(h('p', { class: 'eyebrow' }, 'Your authenticator code'), h('h1', { class: 'entry-title' }, 'Set up your code'), form);
  window.scrollTo(0, 0);
  // Focusing a box on a phone, or below the fold, would scroll past what comes before it.
  if (phone || code.getBoundingClientRect().bottom > window.innerHeight) arrive(root);
  else code.focus();
}

// alertBox shows the command after it.
const TOO_LATE = 'It’s been too long since you signed in to do this here. Ask an admin for a recovery link; if you are the only admin, run this on the server:';

// For someone signed in who has no way to sign in again: they left before finishing their passkey or code.
async function secureIt(root, ctx, { n, done }) {
  const on = await methods();
  const { email } = ctx.me().user;
  // A passkey only works at the public address, which an admin can read.
  const saved = ctx.can('manage_settings') ? await api.get('/api/settings/signin').then((r) => r.public_url, () => '') : '';
  const elsewhere = saved && new URL(saved).origin !== window.location.origin;
  const kept = {};
  const draw = () => {
    redraw(root, n);
    const form = methodForm({
      submitLabel: 'Create passkey',
      withFields: [username(email), elsewhere && h('p', { class: 'hint' }, `A passkey can’t be made on this page: it only works at ${saved}. You can add one there later.`)],
      kept,
      on: { ...on, passkeys: on.passkeys && !(elsewhere && on.passwordCode) },
      back: h('a', { class: 'btn ghost', href: '#/library', onclick: () => session.drop('archive-next') }, 'Not now'),
      async onSubmit(method, password) {
        let reply;
        try {
          if (method === 'passkey') reply = { passkey: await api.post('/api/passkeys/begin') };
          else {
            await api.put('/api/password', { password });
            await ctx.refreshMe();
            // A code made earlier is enough to go with it.
            if (!ctx.me()?.needs_method) return await done();
            reply = { totp: await api.post('/api/totp/begin') };
          }
        } catch (e) {
          if (e.status !== 403) throw e;
          throw new Error(TOO_LATE);
        }
        // A passkey, or the password just set and its code, is a whole way in: after a recovery link the
        // account page, which comes next, can say that the person is set.
        const whole = () => {
          if (ctx.me().recovery) session.set('archive-secured', '1');
          return done();
        };
        enrol(root, reply, { n, done: whole, other: draw, email });
      },
    });
    root.append(h('p', { class: 'eyebrow' }, 'One more thing'), h('h1', { class: 'entry-title' }, 'Set up how you sign in'),
      h('p', { class: 'lede' }, `Your account (${email}) is ready, but you can’t sign in to it again yet.`), form);
    arrive(root);
  };
  draw();
}

// An address that will not last: passkeys made for it stop working when it changes.
function temporary(address) {
  try {
    const { hostname } = new URL(address);
    return hostname === 'localhost' || hostname.startsWith('[') || /^[\d.]+$/.test(hostname);
  } catch { return false; }
}

/* ---------- first-run setup ---------- */

async function setup(root, token, ctx) {
  let info;
  try {
    // No token: someone signed in who has no way to sign in again, perhaps in the middle of setup.
    info = token ? await api.get('/api/setup/' + encodeURIComponent(token)) : { valid: false };
  } catch (e) {
    return notice(root, 'This link isn’t working', e.message);
  }
  const view = (render, n) => { redraw(root, n); render(); arrive(root); };

  // An admin made by a press that got no answer may have no way in yet, which only the server's command gives.
  const spend = linkSpender('No answer came back, so your account may be ready.',
    () => [h('a', { href: '#/login' }, 'Go to sign-in'), '. If you can’t sign in, run this on the server:', keyRow(recoverCommand())], 409);

  // What was typed on the way, for going back and forth.
  const kept = { name: '', email: '', address: window.location.origin };

  const intro = () => view(() => root.append(h('p', { class: 'eyebrow' }, 'First-run setup'), h('h1', { class: 'entry-title' }, 'Set up Archive'),
    h('p', { class: 'lede' }, 'This one-time link creates the first admin. It works once' + (info.expires_at ? `, and expires ${fmtExpiry(info.expires_at)}.` : '.')),
    h('div', { class: 'entry-form' },
      h('div', { class: 'entry-group' }, h('h3', null, 'You’ll choose'), h('p', { class: 't2 cl' }, 'Who you are and how you sign in · how everyone signs in · which AI reads and files documents')),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn primary end', onclick: admin }, 'Start')))), 1);

  const afterSignIn = async () => {
    await ctx.refreshMe();
    // Sign-in was asked for by another page, which is still waiting.
    if (session.get('archive-next')) await onward(ctx);
    else await mode();
  };

  const admin = () => view(() => {
    const field = (key, attrs) => {
      const el = h('input', { class: 'field', value: kept[key], ...attrs });
      el.addEventListener('input', () => { kept[key] = el.value; });
      return el;
    };
    const name = field('name', { name: 'name', autocomplete: 'name', required: true, 'aria-label': 'Name' });
    const email = field('email', { name: 'email', type: 'email', autocomplete: 'username', required: true, 'aria-label': 'Email' });
    const address = field('address', { name: 'public_url', type: 'url', autocomplete: 'url', required: true, 'aria-label': 'Public address', spellcheck: 'false' });
    // The address that was asked about and accepted.
    let accepted = '';
    const form = methodForm({
      submitLabel: 'Create passkey',
      kept,
      back: h('button', { type: 'button', class: 'btn ghost', onclick: intro }, 'Back'),
      withFields: h('div', { class: 'entry-group' },
        h('label', null, h('span', { class: 'label' }, 'Name'), name),
        h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('label', null, h('span', { class: 'label' }, 'Public address'), address),
        h('p', { class: 'hint' }, 'The address everyone will type to reach Archive, also used by Claude. Passkeys are tied to it: change it later and they stop working.')),
      async onSubmit(method, password, note) {
        const url = address.value.trim();
        const there = method === 'passkey' && new URL(url).origin;
        if (there && there !== window.location.origin) {
          // A passkey is made for the address of the page that makes it, so it has to be made there.
          const instead = h('button', { type: 'button', class: 'btn', onclick: () => {
            form.querySelectorAll('[role=radio]')[1].click();
            form.querySelector('[name=password]').focus();
          } }, 'Use a password');
          note.append(h('div', { class: 'entry-group address-ask', role: 'alert' },
            h('p', null, `A passkey only works at the address it is made at, and this page is not at ${there}.`),
            h('p', null, 'To carry on there, in the address bar replace everything before ', h('code', { class: 'mono' }, '/#/'),
              ' with ', h('code', { class: 'mono' }, there), ', leave the rest as it is, and press Enter.'),
            h('p', null, 'If nothing answers there yet, use a password for now and add a passkey later.'),
            h('div', { class: 'row-flex' }, instead)));
          instead.focus();
          return;
        }
        if (there && temporary(url) && accepted !== url) {
          const go = h('button', { type: 'button', class: 'btn', onclick: () => { accepted = url; form.requestSubmit(); } }, 'Use it anyway');
          note.append(h('div', { class: 'entry-group address-ask', role: 'alert' },
            h('p', null, `${url} looks temporary. If Archive will live at another address, enter that one: a passkey made now would not work there.`),
            h('div', { class: 'row-flex' }, go, h('button', { type: 'button', class: 'btn ghost', onclick: () => { note.replaceChildren(); address.focus(); } }, 'Change it'))));
          go.focus();
          return;
        }
        const body = { token, name: name.value.trim(), email: email.value.trim(), method, public_url: url };
        if (method === 'password') body.password = password;
        let reply;
        try {
          reply = await spend(() => api.post('/api/setup', body));
        } catch (e) {
          if (e.way || e.status !== 409) throw e;
          // The admin exists but the link is spent: carry on from sign-in settings if there is a session, else sign in.
          await ctx.refreshMe();
          ctx.toast(e.message, { kind: 'bad' });
          ctx.navigate(ctx.me() ? '#/settings/signin' : '#/login');
          return;
        }
        // Reloading from here on comes back to this step.
        reached.set('mode');
        // The link is spent, so a failed read must not keep the person from the next step.
        await ctx.refreshMe().catch(() => {});
        enrol(root, reply, { n: 2, done: afterSignIn, email: body.email, other: () => secureIt(root, ctx, { n: 2, done: afterSignIn }) });
      },
    });
    root.append(h('p', { class: 'eyebrow' }, 'Step 2 of 6'), h('h1', { class: 'entry-title' }, 'Create the admin'), form);
    name.focus();
  }, 2);

  const mode = async () => {
    reached.set('mode');
    let current;
    try {
      current = await api.get('/api/settings/signin');
    } catch (e) {
      return view(() => notice(root, 'Couldn’t load the sign-in settings', e.message));
    }
    view(() => {
      let pick = current.mode === 'sso' ? 1 : 0;
      const input = (value, label, attrs) => h('input', { class: 'field', value, 'aria-label': label, spellcheck: 'false', autocapitalize: 'off', autocomplete: 'off', ...attrs });
      const row = (label, field, hint) => h('div', { class: 'field-row' }, h('label', null, h('span', { class: 'label' }, label), field), h('p', { class: 'hint' }, hint));
      const saved = current.gateway.audiences || [];
      const team = input(current.gateway.team_name, 'Team domain', { placeholder: 'yourteam.cloudflareaccess.com' });
      const web = input(saved[0] || '', 'Web app AUD tag', { class: 'field mono' });
      const mcp = input(saved[1] || '', 'Claude (/mcp) AUD tag (optional)', { class: 'field mono' });
      const gateway = h('div', { class: 'entry-group', hidden: pick !== 1 },
        row('Team domain', team, 'In Cloudflare Zero Trust, under Settings. Enter it in full, ending in .cloudflareaccess.com.'),
        row('Web app AUD tag', web, 'In Zero Trust, under Access, Applications: open Archive’s application and copy its AUD tag.'),
        row('Claude (/mcp) AUD tag (optional)', mcp, 'The same, from the application for /mcp, if you made one for Claude.'),
        h('a', { class: 'btn small ghost self-start', href: 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md', target: '_blank', rel: 'noreferrer' }, 'Setup guide'));
      const note = h('div', { class: 'form-note' });
      const next = h('button', { type: 'button', class: 'btn primary end' }, 'Continue');
      const options = choices([
        { title: 'Archive’s own sign-in', sub: 'Each person uses a passkey, or a password with a code. Best for a home server.' },
        { title: 'A gateway in front of Archive', sub: 'If a gateway already sits in front of Archive. You’ll need its team domain and audience tag.' },
      ], pick, (i) => { pick = i; gateway.hidden = i !== 1; });
      next.addEventListener('click', () => busy(next, async () => {
        note.replaceChildren();
        const want = pick === 1 ? 'sso' : 'own';
        const [first, second] = [web.value.trim(), mcp.value.trim()];
        const audiences = second ? [first, second] : [first].filter(Boolean);
        try {
          if (want !== current.mode || (want === 'sso' && (team.value.trim() !== current.gateway.team_name || audiences.join() !== (current.gateway.audiences || []).join()))) {
            await api.put('/api/settings/signin', { ...current, mode: want, gateway: { team_name: team.value.trim(), audiences } });
          }
          await ai();
        } catch (e) {
          note.append(alertBox(e.stale ? CHANGED : e.message));
        }
      }));
      root.append(h('p', { class: 'eyebrow' }, 'Step 3 of 6'), h('h1', { class: 'entry-title' }, 'How will everyone sign in?'),
        h('div', { class: 'entry-form' }, options, gateway, h('p', { class: 'hint' }, 'You can change this later in Settings → Sign-in.'), note,
          h('div', { class: 'actions' }, next)));
    }, 3);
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
      const none = { provider: '', model: '' };
      const { read: now, classify: then, embed: meaning } = await api.get('/api/settings/ai');
      // A second key adds search by meaning and leaves who reads and files as it was.
      if (now.model && then.model) {
        if (embed && !meaning.model) await api.put('/api/settings/ai', { read: now, classify: then, embed: step(embed) });
        return;
      }
      await api.put('/api/settings/ai', { read: step(read), classify: step(classify), embed: embed ? step(embed) : none });
    } catch { /* choose them in Settings */ }
  };

  const ai = async () => {
    reached.set('ai');
    try {
      await api.get('/api/settings/ai', { ask: false });
      // Signing out has to know by now whether a gateway signs people in.
      await ctx.refreshMe().catch(() => {});
    } catch (e) {
      // Sign-in has just moved to a gateway that this page did not come through.
      if (e.status === 401) return view(() => notice(root, 'Carry on behind your gateway', ['Sign-in now goes through the gateway, and this page did not come through it. Open Archive at the address the gateway protects to finish in Settings. If the gateway values were wrong, run this on the server:', keyRow(recoverCommand())], []));
      return view(() => notice(root, 'Couldn’t load the AI settings', e.message));
    }
    view(() => {
      let provider = 'anthropic';
      const key = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', placeholder: 'sk-ant-…', 'aria-label': 'API key', spellcheck: 'false' });
      const status = h('p', { class: 'note hint', role: 'status' });
      const hint = h('p', { class: 'hint' }, 'Anthropic reads scans and files documents. Without an OpenAI key, search matches keywords only; add one in Settings to search by meaning.');
      const save = h('button', { type: 'button', class: 'btn primary end' }, 'Save and test');
      let tested = false;
      // What was tested is no longer what is typed or picked.
      const retest = () => { tested = false; save.textContent = 'Save and test'; status.replaceChildren(); };
      key.addEventListener('input', retest);
      const seg = h('div', { class: 'seg start', role: 'group', 'aria-label': 'Provider' },
        [['anthropic', 'Anthropic'], ['openai', 'OpenAI']].map(([v, label]) => h('button', {
          type: 'button', 'aria-pressed': String(v === provider),
          onclick: (e) => {
            provider = v;
            seg.querySelectorAll('button').forEach((b) => b.setAttribute('aria-pressed', String(b === e.currentTarget)));
            key.placeholder = v === 'anthropic' ? 'sk-ant-…' : 'sk-…';
            retest();
            hint.textContent = v === 'anthropic' ? 'Anthropic reads scans and files documents. Without an OpenAI key, search matches keywords only; add one in Settings to search by meaning.' : 'OpenAI can read, file and power search by meaning.';
          },
        }, label)));
      const say = (ok, message) => status.replaceChildren(h('span', { class: ['status', !ok && 'err'] }, h('span', { class: ['dot', ok ? 'ok' : 'bad'] }), h('span', null, message)));
      save.addEventListener('click', () => busy(save, async () => {
        if (tested) return attributes();
        status.replaceChildren();
        if (!key.value.trim()) return say(false, 'Paste a key first, or skip for now.');
        const picked = provider;
        try {
          const had = (await api.get('/api/settings/ai'))[picked + '_key'].set;
          // The server keeps a saved key when the provider refuses this one.
          await api.put('/api/settings/ai', { [picked + '_key']: key.value.trim() });
          const r = await api.post('/api/settings/ai/test', { provider: picked });
          if (!r.ok) {
            // A key that does not work must not stay saved; it stays in the field to be put right.
            if (!had) await api.put('/api/settings/ai', { [picked + '_key']: null });
            const why = r.message || 'The key didn’t work.';
            return say(false, had ? why : `${why} The key was not saved: paste it again in a few minutes, or skip for now and add it in Settings.`);
          }
          await chooseSteps(picked);
          key.value = '';
          say(true, r.message || 'The key works.');
          tested = true;
          save.textContent = 'Continue';
        } catch (e) {
          say(false, e.message);
        }
      }));
      root.append(h('p', { class: 'eyebrow' }, 'Step 4 of 6'), h('h1', { class: 'entry-title' }, 'Connect an AI provider'),
        h('p', { class: 'lede' }, 'It reads scans and files documents. The key is stored encrypted and never shown again.'),
        h('div', { class: 'entry-form' },
          h('div', { class: 'entry-group' }, seg, h('label', null, h('span', { class: 'label' }, 'API key'), key), status, hint),
          h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn ghost', onclick: (e) => busy(e.currentTarget, attributes) }, 'Skip for now'), save)));
      key.focus();
    }, 4);
  };

  const attributes = async () => {
    reached.set('attributes');
    let all, filed;
    try {
      ({ attributes: all, filed } = await api.get('/api/attributes'));
    } catch (e) {
      return view(() => notice(root, 'Couldn’t load the attributes', e.message));
    }
    // With documents filed the household is past setting up, and the server refuses the choice.
    if (filed > 0) return done();
    view(() => {
      const ready = all.filter((a) => a.builtin).map((a) => ({ builtin: a.builtin, on: a.on, box: checkbox(a.name, a.line, a.on) }));
      const card = (on, title) => {
        const lines = ready.filter((r) => r.on === on);
        return lines.length > 0 && h('div', { class: 'entry-group attr-picks' }, title && h('h3', null, title), lines.map((r) => r.box.el));
      };
      const note = h('div', { class: 'form-note' });
      const next = h('button', { type: 'button', class: 'btn primary end' }, 'Continue');
      next.addEventListener('click', () => busy(next, async () => {
        note.replaceChildren();
        try {
          await api.put('/api/attributes/setup', { on: ready.filter((r) => r.box.get()).map((r) => r.builtin) });
          await ctx.refreshMe().catch(() => {});
          await done();
        } catch (e) {
          note.append(alertBox(e.message));
        }
      }));
      root.append(h('p', { class: 'eyebrow' }, 'Step 5 of 6'), h('h1', { class: 'entry-title' }, 'What should the AI fill in?'),
        h('p', { class: 'lede' }, 'Every document gets a title, a date and a collection. Tick the other attributes you want on yours.'),
        h('div', { class: 'entry-form' }, card(true), card(false, 'Handy for some homes'),
          h('p', { class: 'hint' }, 'You can change this later in Settings → Attributes, and make attributes of your own.'),
          note, h('div', { class: 'actions' }, next)));
    }, 5);
  };

  // What is left to do, each with its link.
  const done = async () => {
    reached.set('done');
    // A reload comes back to this step; going anywhere from it ends setup.
    addEventListener('hashchange', () => reached.set(''), { once: true });
    let ready = false;
    let filed = false;
    let mail = false;
    let claude = false;
    let invited = false;
    try {
      const { parts, todo: left = [] } = await api.get('/api/health');
      const part = (key) => parts.find((p) => p.key === key);
      const asked = (...keys) => left.some((t) => keys.includes(t.key));
      ready = !asked('ai_key', 'ai_models') && part('ai')?.state !== 'bad';
      mail = !asked('mail', 'mail_sender') && ['ok', 'info'].includes(part('email')?.state);
      claude = part('claude')?.state === 'ok';
      // The card counts the people and the invites still waiting; one person alone is whoever is reading.
      invited = !['1 person', undefined].includes(part('users')?.summary);
      filed = (await api.get('/api/documents?limit=1')).total > 0;
    } catch { /* listed as still to do */ }
    const todo = [
      !ready && ['sparkle', 'Add an AI key, so that documents get read and filed', '#/settings/ai'],
      [filed ? 'check' : 'upload', 'Upload or photograph your first document', '#/library', filed],
      [mail ? 'check' : 'mail', 'Set up the email inbox, to forward documents to', '#/settings/email', mail],
      [claude ? 'check' : 'plug', 'Connect Claude', '#/settings/claude', claude],
      [invited ? 'check' : 'users', 'Invite the rest of the household', '#/settings/users', invited],
    ].filter(Boolean);
    view(() => root.append(h('p', { class: 'eyebrow' }, 'Done'), h('h1', { class: 'entry-title' }, 'Archive is ready'),
      h('p', { class: 'lede' }, 'Here is what’s left to do, now or later.'),
      h('div', { class: 'entry-form' },
        h('ul', { class: 'entry-group todo' }, todo.map(([name, text, href, ticked]) => h('li', { class: ticked && 'ticked' },
          h('a', { href }, icon(name, 's'), ticked && h('span', { class: 'vh' }, 'Done: '), h('span', null, text))))),
        h('div', { class: 'actions' }, h('a', { class: 'btn primary end', href: '#/library' }, 'Open the library')))), 6);
  };

  if (info.valid) {
    reached.set('');
    return intro();
  }
  const me = ctx.me();
  const isAdmin = me && ctx.can('manage_settings');
  if (me?.needs_method) return secureIt(root, ctx, isAdmin && !me.recovery && reached.get() ? { n: 2, done: afterSignIn } : { done: () => goOn(ctx) });
  const step = isAdmin && { mode, ai, attributes, done }[reached.get()];
  if (step) return step();
  // Setup is over for someone signed in; replaced, so that Back does not come round again.
  if (me) return isAdmin && !me.recovery ? done() : location.replace('#/library');
  // One notice for a link that ran out and one that was used, so it says both ways on.
  return notice(root, 'This link has expired or was already used', ['Setup links work once. If no admin has been made, ask whoever runs this server for a fresh one. If one has, sign in, or if you can’t sign in, run this on the server:', keyRow(recoverCommand())]);
}

/* ---------- invite ---------- */

const goOn = async (ctx) => { await ctx.refreshMe(); await onward(ctx); };

// A link that is someone else's: signing out stays on its address, which then draws it again.
function signOutFirst(root, title, text) {
  const leave = h('button', { type: 'button', class: 'btn primary' }, 'Sign out');
  leave.addEventListener('click', () => busy(leave, () => signOut(location.hash)));
  notice(root, title, text, leave);
}

async function invite(root, token, ctx) {
  let info;
  try {
    info = await api.get('/api/invites/' + encodeURIComponent(token));
  } catch (e) {
    return notice(root, 'This invite isn’t working', e.message);
  }
  const me = ctx.me();
  if (!info.valid) {
    if (me?.needs_method) return secureIt(root, ctx, { done: () => goOn(ctx) });
    // The server does not say whose the invite was, so the words must be true for anyone signed in.
    if (me) {
      ctx.toast('You’re signed in. That invite was already used or has expired.');
      return location.replace('#/library');
    }
    return notice(root, 'This invite has expired or was already used', 'Ask an admin to send you a new one, or sign in if you already have an account.');
  }
  if (me && me.user.email.toLowerCase() !== (info.email || '').toLowerCase()) {
    return signOutFirst(root, `This invite is for ${info.email}`, `You’re signed in as ${me.user.email}. Sign out first, then open the link again to set up ${info.email}’s sign-in.`);
  }
  const on = await methods();
  const first = (info.name || '').split(/\s+/)[0];
  const greet = (lede, content) => {
    root.append(h('p', { class: 'eyebrow' }, 'You’re invited'), h('h1', { class: 'entry-title' }, first ? `Welcome, ${first}` : 'Welcome'),
      h('p', { class: 'lede' }, lede), content);
    arrive(root);
  };
  if (on.mode === 'sso') {
    const spend = linkSpender('No answer came back, so your account may be ready. If Archive won’t let you in, ask an admin.',
      () => h('a', { href: '/' }, 'Open Archive'));
    const note = h('div', { class: 'form-note' });
    const join = h('button', { type: 'button', class: 'btn primary large wide' }, 'Join');
    join.addEventListener('click', () => busy(join, async () => {
      note.replaceChildren();
      try {
        await spend(() => api.post(`/api/invites/${encodeURIComponent(token)}/accept`, {}));
        // Loading anew goes through the gateway, which says who this is.
        location.assign('/');
      } catch (e) {
        note.append(alertBox(e.message, e.way));
      }
    }));
    return greet(`You’ll sign in through your gateway as ${info.email}, so there is no password or passkey to set up here.`, h('div', { class: 'entry-form' }, note, join));
  }
  const done = () => goOn(ctx);
  const spend = linkSpender('No answer came back, so your account may be ready. Try signing in; if you can’t, ask an admin for a recovery link.',
    () => h('a', { href: '#/login' }, 'Go to sign-in'));
  const form = methodForm({
    on,
    submitLabel: 'Create passkey',
    back: h('a', { class: 'btn ghost', href: '#/login' }, 'Sign in instead'),
    withFields: info.email && username(info.email),
    async onSubmit(method, password) {
      const body = { method };
      if (method === 'password') body.password = password;
      const reply = await spend(() => api.post(`/api/invites/${encodeURIComponent(token)}/accept`, body));
      await ctx.refreshMe().catch(() => {});
      enrol(root, reply, { done, email: info.email, other: () => secureIt(root, ctx, { done }) });
    },
  });
  greet(info.email ? `Choose how you’ll sign in as ${info.email}.` : 'Choose how you’ll sign in.', form);
}

/* ---------- passkey link ---------- */

// A passkey link from the settings screen lets a person add a passkey without a step-up check;
// when nobody is signed in it first starts a short recovery session.
async function passkeyLink(root, link, ctx) {
  session.drop('archive-secured');
  let info = null;
  try {
    info = await api.get('/api/passkey-link/' + encodeURIComponent(link));
  } catch (e) {
    // Reloading mid-way: the link is spent but its session is still signed in, so offer the choices again.
    const live = e.status === 404 && ctx.me() && ctx.me().recovery;
    if (!live) {
      if (e.status === 404) return notice(root, 'This link is invalid or has expired', 'A recovery link works once. Ask an admin to make you a new one (Settings → Users and groups → your name → Recovery link).');
      return notice(root, 'This link isn’t working', e.message);
    }
  }
  if (info && info.signed_in_as_other) {
    return signOutFirst(root, `This link is for ${info.name}`, `You’re signed in as someone else. Sign out first, then open the link again to set up ${info.name}’s sign-in.`);
  }
  const allowed = await methods();
  if (!allowed.passkeys && !allowed.passwordCode) allowed.passkeys = true;
  const note = h('div', { class: 'form-note' });
  const name = h('input', { class: 'field', placeholder: 'This device', 'aria-label': 'Name for this passkey (optional)', maxlength: '60' });
  // The link is used up as the session starts, so the session is started once, by whichever choice comes first.
  const spend = linkSpender('No answer came back, so this link may be used up. Sign in if you can; if not, ask an admin for a new recovery link.',
    () => h('a', { href: '#/login' }, 'Go to sign-in'));
  const start = async (query = '') => {
    // The tab may not have heard that its session ended. Any failure but that one leaves the link unused.
    if (ctx.me()) {
      try {
        await api.get('/api/me', { ask: false, timeout: SAVE_LIMIT });
        return;
      } catch (e) {
        if (e.status !== 401) throw e.status ? e : Object.assign(e, { message: 'Archive didn’t answer, so your link is still unused. Try again.' });
      }
    }
    // Said first, so that the server can refuse a passkey at the wrong address before the link is used up.
    await spend(() => api.post('/api/passkey-link/' + encodeURIComponent(link) + query));
    await ctx.refreshMe();
  };
  const finished = async () => {
    await ctx.refreshMe();
    // A code without a password, or the other way round, is not yet a way in.
    if (ctx.me()?.needs_method) return ctx.navigate('#/setup');
    ctx.toast('Sign-in updated', { kind: 'ok' });
    ctx.navigate(ctx.me()?.recovery ? '#/settings/account' : '#/library');
  };
  // The account page, which comes next, says the person is set only for a way in known to work: a new
  // passkey, or a password and code they have just set or said they still have.
  const secured = () => session.set('archive-secured', '1');
  let passwordSet = false;
  // An old sign-in is not sent to set up what is missing, so a code alone must not pass for done.
  const codeSaved = async () => {
    if (passwordSet) secured();
    await ctx.refreshMe();
    const me = ctx.me();
    if (me?.needs_method || me?.mode === 'sso') return finished();
    const { has_password: hasPassword, no_way_in: noWayIn } = await api.get('/api/passkeys');
    if (hasPassword) return finished();
    redraw(root);
    notice(root, 'You still need a password', noWayIn
      ? ['Your code is saved, but it only works together with a password, so you can’t sign in yet. Ask an admin for a new recovery link to set one; if you are the only admin, run this on the server:', keyRow(recoverCommand())]
      : 'Your code is saved, but it only works together with a password. You can set one under Your account.',
    h('a', { class: 'btn primary', href: '#/settings/account' }, 'Your account'));
  };
  // Someone with no way in must not be told to sign in again.
  const why = async (e) => (e.status === 403 && (await api.get('/api/passkeys')).no_way_in ? TOO_LATE : e.message);
  const goPasskey = h('button', { type: 'button', class: 'btn primary large wide' }, icon('passkey'), 'Add a passkey');
  goPasskey.addEventListener('click', () => busy(goPasskey, async () => {
    note.replaceChildren();
    try {
      await start('?for=passkey');
      const begin = await api.post('/api/passkeys/begin?link=' + encodeURIComponent(link));
      const credential = await passkey(begin.options);
      // The other way in was chosen while the passkey was being checked.
      if (!goPasskey.isConnected) return;
      await api.post('/api/passkeys/finish', { ceremony: begin.ceremony, credential, name: name.value.trim() });
      secured();
      await finished();
    } catch (e) {
      note.append(alertBox(await why(e), e.way));
    }
  }));
  const goCode = h('button', { type: 'button', class: [allowed.passkeys ? 'btn' : 'btn primary', 'large wide'] }, 'Set up a new authenticator code');
  goCode.addEventListener('click', () => busy(goCode, async () => {
    note.replaceChildren();
    await newCode(note);
  }));
  const newCode = async (at) => {
    try {
      await start();
      const reply = await api.post('/api/totp/begin?link=' + encodeURIComponent(link));
      enrol(root, { totp: reply }, { done: codeSaved, email: ctx.me()?.user.email });
    } catch (e) {
      at.append(alertBox(await why(e), e.way));
    }
  };

  // The password is one half of signing in with it; the other is the code, which may have been lost too.
  const saved = (connections) => {
    redraw(root);
    const after = h('div', { class: 'form-note' });
    const keep = h('button', { type: 'button', class: 'btn primary large wide', onclick: (e) => busy(e.currentTarget, () => { secured(); return finished(); }) }, 'I still have my code');
    const code = h('button', { type: 'button', class: 'btn large wide', onclick: (e) => busy(e.currentTarget, async () => { after.replaceChildren(); await newCode(after); }) }, 'Set up a new authenticator code');
    root.append(h('p', { class: 'eyebrow' }, 'Your sign-in'), h('h1', { class: 'entry-title' }, 'Password saved'),
      h('p', { class: 'lede' }, 'You’ll sign in with it and the 6-digit code from your authenticator app. Other browsers were signed out.'),
      h('div', { class: 'entry-form' },
        connections > 0 && h('p', { class: 'hint' }, 'Claude stays connected: a new password doesn’t disconnect it. An admin can, in Settings → Claude connector.'),
        after, keep, code));
    keep.focus();
  };

  const password = () => {
    redraw(root);
    const secret = newPassword();
    secret.required = true;
    const after = h('div', { class: 'form-note' });
    const submit = h('button', { type: 'submit', class: 'btn primary end' }, 'Save password');
    const form = h('form', { class: 'entry-form' },
      h('div', { class: 'entry-group' }, username(ctx.me()?.user.email || ''), passwordRow(secret)),
      after,
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn ghost', onclick: () => { redraw(root); passkeyLink(root, link, ctx); } }, 'Back'), submit));
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      busy(submit, async () => {
        after.replaceChildren();
        try {
          await start();
          const r = await api.put('/api/password?link=' + encodeURIComponent(link), { password: secret.value });
          passwordSet = true;
          await ctx.refreshMe();
          // An account may sign in by passkey alone and never have had a code.
          if ((await api.get('/api/passkeys')).has_code) saved(r?.claude_connections || 0);
          else await newCode(after);
        } catch (err) {
          after.append(alertBox(await why(err), err.way));
        }
      });
    });
    root.append(h('p', { class: 'eyebrow' }, 'Your sign-in'), h('h1', { class: 'entry-title' }, 'Set a new password'), form);
    secret.focus();
  };
  const goPassword = allowed.passwordCode && h('button', { type: 'button', class: 'btn large wide', onclick: password }, 'Set a new password');

  root.append(h('p', { class: 'eyebrow' }, 'Your sign-in'), h('h1', { class: 'entry-title' }, 'Get back in'),
    h('p', { class: 'lede' }, 'Choose how you’ll sign in from now on. This link works once.'),
    h('div', { class: 'entry-form' },
      allowed.passkeys && h('div', { class: 'entry-group' },
        h('label', null, h('span', { class: 'label' }, 'Name this passkey'), name),
        h('p', { class: 't2 cl' }, 'Your device will ask for your fingerprint, face or screen lock. Archive never sees it.')),
      note, allowed.passkeys && goPasskey, allowed.passkeys && allowed.passwordCode && h('div', { class: 'or' }, 'or'), goPassword, allowed.passwordCode && goCode));
  arrive(root);
}

/* ---------- recovery link ---------- */

// A recovery session may only fix sign-in, so the person lands where that is done.
async function recover(root, token, ctx) {
  session.drop('archive-secured');
  try {
    await api.post('/api/recovery/' + encodeURIComponent(token));
  } catch (e) {
    if (e.unanswered) {
      return notice(root, 'No answer came back', ['Your recovery link may be used up. Sign in if you can. If not, reload this page to try the link again; if it says it was used, run this on the server for a new one:', keyRow(recoverCommand())]);
    }
    const gone = e.status === 404 || e.status === 410;
    return notice(root, gone ? 'This recovery link has expired or was already used' : 'This recovery link isn’t working',
      gone ? ['Recovery links work once. Run this on the server to get a new one:', keyRow(recoverCommand())] : e.message);
  }
  await ctx.refreshMe();
  ctx.toast('Signed in with a recovery link. Fix your sign-in below.', { kind: 'ok' });
  // Behind a gateway it is the gateway that needs fixing; otherwise the person's own passkey or code.
  const me = ctx.me();
  if (me?.mode === 'sso') ctx.navigate('#/settings/signin');
  else ctx.navigate(me?.needs_method ? '#/setup' : '#/settings/account');
}

// Some browsers drop Secure cookies over plain http even on localhost, so ask this one with a throwaway.
function keepsSecureCookie() {
  const probe = '__Host-archive-probe';
  const attrs = 'Path=/; Secure; SameSite=Lax';
  document.cookie = `${probe}=1; ${attrs}`;
  const kept = document.cookie.split('; ').includes(`${probe}=1`);
  document.cookie = `${probe}=; Max-Age=0; ${attrs}`;
  return kept;
}

// Over plain http away from localhost, and in some browsers on it, the sign-in cookies are dropped, so a
// link opened there would be used up for nothing. local says the address is this machine's own.
function needsHttps(root, mine, local) {
  const { hostname, port, hash, href } = window.location;
  const say = (text) => h('p', { class: 't2 cl' }, text);
  let way;
  if (local) way = [say('Open this same address in Chrome or Firefox, or put Archive behind HTTPS and open that address.'), keyRow(href), say('If this browser blocks all cookies, allow them.')];
  else if (mine) {
    way = [say('Put Archive behind HTTPS and open that address. To set up before that, run this on your own computer:'),
      h('code', { class: 'setup-key mono' }, `ssh -L 8080:localhost:${port || 80} you@${hostname}`),
      say('then open this in Chrome or Firefox (Safari won’t keep you signed in there):'),
      h('code', { class: 'setup-key mono' }, `http://localhost:8080/${hash}`)];
  } else way = say('Ask whoever sent you this link for the address that starts with https://.');
  notice(root, 'Open Archive over HTTPS', local
    ? 'This browser won’t keep you signed in over plain http, even on this computer. Your link has not been used.'
    : 'Browsers won’t keep you signed in over plain http, and passkeys need https. Your link has not been used.',
  h('div', { class: 'entry-group' }, way));
}

export async function render(root, params, ctx) {
  await loadStyles('setup');
  const usesLink = params.recovery || params.link || params.token || params.step;
  if (usesLink && (!window.isSecureContext || (window.location.protocol === 'http:' && !keepsSecureCookie()))) {
    // Setup and recovery links come from the server itself, so whoever holds one can reach the machine.
    return needsHttps(root, !!(params.recovery || params.step), window.isSecureContext);
  }
  if (params.recovery) return recover(root, params.recovery, ctx);
  if (params.link) return passkeyLink(root, params.link, ctx);
  const token = params.token || params.step;
  if (!token && ctx.me()?.needs_method) return setup(root, '', ctx);
  if (!token) return notice(root, 'Open your setup link', 'Archive writes a one-time setup link to its log the first time it starts. Open that link here.');
  if (params.token) return invite(root, token, ctx);
  return setup(root, token, ctx);
}
