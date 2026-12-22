// The passkey check before deleting for good.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { api, passkey, session } from './api.js';

async function passkeyGrant(action) {
  const begin = await api.post('/api/stepup/begin', { action });
  const credential = await passkey(begin.options);
  return (await api.post('/api/stepup/finish', { ceremony: begin.ceremony, credential })).token;
}

// The delete calls carry the step-up token in X-Archive-Stepup.
export const sendStepup = (method, path, token) => {
  const opts = { headers: { 'X-Archive-Stepup': token } };
  return method === 'DELETE' ? api.del(path, undefined, opts) : api.post(path, undefined, opts);
};

// Asks for a passkey, then runs run(token, dismissed), where dismissed() says whether the sheet has been closed.
// Resolves true once run has finished, false if it failed or the person gave up first.
export function confirmStepUp(ctx, { action, title, what, run }) {
  return new Promise((resolve) => {
    let shut = false;
    let running = false;
    let sheet;
    const desc = h('p', { class: 'desc' }, 'This can’t be undone, and Claude can’t do it for you. Archive asks for your passkey to be sure it’s you.');
    const body = h('div', { class: 'panel-body' });
    const foot = h('div', { class: 'panel-foot' });
    const cancel = () => h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel');
    const waiting = (done, text, sub) => {
      clear(body).append(h('div', { class: 'passkey-wait', 'aria-live': 'polite' },
        h('div', { class: ['passkey-ring', done && 'ok'] }, done ? icon('check', 'xl') : h('span', { class: 'spinner big' })),
        h('strong', null, text), h('p', { class: 't2' }, sub)));
    };
    const ask = (problem) => {
      desc.hidden = false;
      clear(body).append(h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what)));
      if (problem) body.append(h('p', { class: 'step-error', role: 'alert' }, problem));
      clear(foot).append(cancel(), h('button', { type: 'button', class: 'btn danger', onclick: go }, icon('passkey', 's'), problem ? 'Try again' : 'Confirm with passkey'));
    };
    const addOne = () => {
      clear(body).append(h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what)),
        h('p', { class: 'step-error', role: 'alert' }, 'Deleting for good takes a passkey, and you have none that works here. Add one under Your account, and you’ll be brought back.'));
      clear(foot).append(cancel(), h('a', { class: 'btn primary', href: '#/settings/account', onclick: () => session.set('archive-back', location.hash) }, 'Add a passkey'));
    };
    async function go() {
      desc.hidden = true;
      waiting(false, 'Waiting for your passkey', 'Use your fingerprint, face or security key when your device asks.');
      clear(foot).append(cancel());
      let token;
      try {
        token = await passkeyGrant(action);
      } catch (e) {
        // With no passkey to use, trying again cannot work.
        const usable = await api.get('/api/passkeys').then((r) => r.passkeys.some((k) => !k.other_address), () => true);
        return usable ? ask(e.message) : addOne();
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
      h('div', { class: 'panel-head' }, h('h2', null, title),
        h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'))),
      desc, body, foot);
    sheet = ctx.sheet(content, { label: title, onClose: () => { shut = true; if (!running) resolve(false); } });
    ask();
  });
}
