// The passkey check before deleting for good.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, passkey, session } from './api.js';

async function passkeyGrant(action) {
  const begin = await api.post('/api/stepup/begin', { action });
  const credential = await passkey(begin.options);
  return (await api.post('/api/stepup/finish', { ceremony: begin.ceremony, credential })).token;
}

// Asks for a passkey, then runs run(token, dismissed), where dismissed() says whether the sheet has been closed.
// Resolves true once run has finished, false if it failed or the person gave up first.
// body: an element saying what will go, in place of the sheet's own sentence; what then only says why it is asked again.
export function confirmStepUp(ctx, { action, title, what, body: going, run }) {
  return new Promise((resolve) => {
    let shut = false;
    let running = false;
    let sheet;
    const desc = !going && h('p', { class: 'desc' }, 'This can’t be undone, and Claude can’t do it for you. Archive asks for your passkey to be sure it’s you.');
    const head = h('h2', null, title);
    const warning = () => (going ? [what && h('p', null, h('strong', null, what)), going].filter(Boolean)
      : [h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what))]);
    const body = h('div', { class: 'panel-body' });
    const foot = h('div', { class: 'panel-foot' });
    const cancel = () => h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel');
    const waiting = (done, text, sub) => {
      clear(body).append(h('div', { class: 'passkey-wait', 'aria-live': 'polite' },
        h('div', { class: ['passkey-ring', done && 'ok'] }, done ? icon('check', 'xl') : h('span', { class: 'spinner big' })),
        h('strong', null, text), h('p', { class: 't2' }, sub)));
    };
    // refused: the passkey was not accepted, so nothing has been asked of the server yet.
    const ask = (problem, refused) => {
      if (desc) desc.hidden = false;
      clear(body).append(...warning());
      head.textContent = going && refused ? 'Your passkey wasn’t accepted' : title;
      if (problem) body.append(h('p', { class: 'step-error', role: 'alert' }, going && refused ? `Nothing was deleted. ${problem}` : problem));
      clear(foot).append(cancel(), h('button', { type: 'button', class: 'btn danger', onclick: go }, icon('passkey', 's'), problem ? 'Try again' : 'Confirm with passkey'));
    };
    const addOne = () => {
      if (going) head.textContent = 'You have no passkey yet';
      clear(body).append(...warning(), h('p', { class: 'step-error', role: 'alert' }, going
        ? 'Deleting for good needs one. Adding it takes a minute, and brings you back here.'
        : 'Deleting for good takes a passkey, and you have none that works here. Add one under Your account, and you’ll be brought back.'));
      clear(foot).append(cancel(), h('a', { class: 'btn primary', href: '#/settings/account', onclick: () => session.set('archive-back', location.hash) }, 'Add a passkey'));
    };
    async function go() {
      if (desc) desc.hidden = true;
      head.textContent = title;
      waiting(false, 'Waiting for your passkey', 'Use your fingerprint, face or security key when your device asks.');
      clear(foot).append(cancel());
      let token;
      try {
        token = await passkeyGrant(action);
      } catch (e) {
        // With no passkey to use, trying again cannot work.
        const usable = await api.get('/api/passkeys').then((r) => r.passkeys.some((k) => !k.other_address), () => true);
        return usable ? ask(e.message, true) : addOne();
      }
      // Cancelled while the passkey was being checked.
      if (shut) return;
      waiting(true, 'Confirmed', 'Deleting…');
      clear(foot);
      // From here the answer is run's own, whether or not the sheet stays open.
      running = true;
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
