// The passkey check before deleting for good.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, passkey, session } from './api.js';

async function passkeyGrant(action) {
  const begin = await api.post('/api/stepup/begin', { action });
  // A browser without passkeys never asks for one.
  const credential = await passkey(begin.options).catch((e) => { throw Object.assign(e, { refused: Boolean(navigator.credentials) }); });
  const checked = await api.post('/api/stepup/finish', { ceremony: begin.ceremony, credential })
    // Archive's own no to the passkey, not a sign-in that has ended or a gateway in the way.
    .catch((e) => { throw Object.assign(e, { refused: e.ours && (e.status === 400 || e.status === 403) }); });
  return checked.token;
}

// Asks for a passkey, then runs run(token, dismissed), where dismissed() says whether the sheet has been closed.
// Resolves true once run has finished, false if it failed or the person gave up first.
// body: an element saying what will go, in place of the sheet's own sentence; what then only says why it is asked again.
// With it, a passkey that was refused or is missing is drawn in its place.
export function confirmStepUp(ctx, { action, title, what, body: going, run }) {
  return new Promise((resolve) => {
    let shut = false;
    let running = false;
    // Whether a delete may already have been made: one was sent from here, or before the question was asked again.
    let sent = Boolean(going && what);
    let sheet;
    const desc = !going && h('p', { class: 'desc' }, 'This can’t be undone, and Claude can’t do it for you. Archive asks for your passkey to be sure it’s you.');
    const head = h('h2', { class: going ? 'td-ask-title' : null }, title);
    const why = going && what ? h('strong', null, what) : null;
    if (why) going.querySelector('p').prepend(why, ' ');
    const warning = () => (going || h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what)));
    const failed = (what, more) => h('div', { class: 'passkey-wait td-wait', role: 'alert' },
      h('div', { class: 'passkey-ring bad' }, icon('passkey', 'xl')), h('strong', null, what), h('p', null, more));
    const body = h('div', { class: 'panel-body' });
    const foot = h('div', { class: 'panel-foot' });
    const cancel = () => h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel');
    const waiting = (done, text, sub) => {
      clear(body).append(h('div', { class: 'passkey-wait', 'aria-live': 'polite' },
        h('div', { class: ['passkey-ring', done && 'ok'] }, done ? icon('check', 'xl') : h('span', { class: 'spinner big' })),
        h('strong', null, text), h('p', { class: 't2' }, sub)));
    };
    // refused: the passkey was not accepted, by the device or the server, rather than never checked.
    const ask = (problem, refused) => {
      if (desc) desc.hidden = false;
      const drawn = going && refused;
      if (drawn) clear(body).append(failed('Your passkey wasn’t accepted', sent ? problem : `Nothing was deleted. ${problem}`));
      else clear(body).append(warning());
      if (problem && !drawn) body.append(h('p', { class: 'step-error', role: 'alert' }, problem));
      const again = h('button', { type: 'button', class: ['btn', drawn ? 'primary' : 'danger'], onclick: go }, icon('passkey', 's'), problem ? 'Try again' : 'Confirm with passkey');
      clear(foot).append(cancel(), again);
      if (problem) again.focus();
    };
    // elsewhere: there is one, made for another address.
    const addOne = (elsewhere) => {
      if (going) clear(body).append(failed(elsewhere ? 'You have no passkey that works here' : 'You have no passkey yet', 'Deleting for good needs one. Adding it takes a minute, and brings you back here.'));
      else clear(body).append(warning(), h('p', { class: 'step-error', role: 'alert' }, 'Deleting for good takes a passkey, and you have none that works here. Add one under Settings, You, and you’ll be brought back.'));
      const add = h('a', { class: 'btn primary', href: '#/settings/account', onclick: () => session.set('archive-back', location.hash) }, going && icon('passkey', 's'), 'Add a passkey');
      clear(foot).append(cancel(), add);
      if (going) add.focus();
    };
    async function go() {
      if (desc) desc.hidden = true;
      waiting(false, 'Waiting for your passkey', 'Use your fingerprint, face or security key when your device asks.');
      clear(foot).append(cancel());
      let token;
      try {
        token = await passkeyGrant(action);
      } catch (e) {
        if (shut) return;
        // With no passkey to use, trying again cannot work.
        const passkeys = await api.get('/api/passkeys').then((r) => r.passkeys, () => null);
        return !passkeys || passkeys.some((k) => !k.other_address) ? ask(e.message, e.refused) : addOne(passkeys.length > 0);
      }
      // Cancelled while the passkey was being checked.
      if (shut) return;
      waiting(true, 'Confirmed', 'Deleting…');
      clear(foot);
      // From here the answer is run's own, whether or not the sheet stays open.
      running = true;
      sent = true;
      // It told of the Trash before this delete, which may now have changed it.
      why?.nextSibling?.remove();
      why?.remove();
      try {
        await run(token, () => shut);
      } catch (e) {
        running = false;
        if (!shut) return ask(e.message);
        ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
        return resolve(false);
      }
      resolve(true);
      sheet.close();
    }
    const content = document.createDocumentFragment();
    content.append(
      h('div', { class: 'panel-head' }, head,
        h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'))),
      ...[desc, body, foot].filter(Boolean));
    sheet = ctx.sheet(content, { label: title, onClose: () => { shut = true; if (!running) resolve(false); } });
    ask();
  });
}
