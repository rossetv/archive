// What is broken and needs someone to fix it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { act, load } from '../activity.js';
import { A } from './ui.js';

// Where each part's own page is, and what the person can do from here.
const PART_PAGE = { mail: ['#/settings/email', 'Open Email inbox'], ai_anthropic: ['#/settings/ai', 'Open AI providers'], ai_openai: ['#/settings/ai', 'Open AI providers'], connector: ['#/settings/claude', 'Open Claude connector'], signin: ['#/settings/signin', 'Open sign-in settings'], confirmations: ['#/settings/confirmations', 'Open Confirmation emails'] };

export function health() {
  const bad = A.st.data.warnings.filter((w) => w.state === 'bad');
  if (!bad.length) return null;
  return h('div', { class: 'sect', 'data-key': 'health', 'data-box': true }, bad.map((w) => {
    const [href, label] = PART_PAGE[w.key] || [w.link || '#/settings', 'Open settings'];
    // A missing password is not helped by trying again; the person has to enter it.
    const needsPassword = w.fault === 'needs_password';
    return h('div', { class: 'callout bad', role: 'alert', 'data-key': w.key }, icon('warning'), h('div', null,
      h('strong', null, w.summary || w.title),
      needsPassword
        ? h('p', { class: 'fn t2' }, 'Enter it in ', h('a', { href }, 'Settings, Email inbox'), '. Nothing is lost; mail will be read once it connects.')
        : w.explain && h('p', { class: 'fn t2' }, w.explain),
      h('div', { class: 'c-actions' },
        h('a', { class: 'btn small', href }, label),
        w.key === 'mail' && !needsPassword && h('button', { type: 'button', class: 'btn small', 'data-act': 'check', 'aria-disabled': !!A.st.checking, onclick: checkMail }, checkLabel()))));
  }));
}

// How often to ask whether the inbox has been checked, and how many times. Connecting alone may take 30 s.
const CHECK_MS = 3000;
const CHECKS = 30;

const checkLabel = () => (A.st.checking ? 'Still checking…' : 'Try again now');

// The server checks the inbox in its own time: wait for a check newer than the press, then say how it ended.
async function checkMail() {
  const mine = A.st;
  if (mine.checking) return;
  const lastCheck = async () => (await mine.ctx.api.get('/api/settings/mail')).status.checked_at;
  // The card may be kept as it is while the button has the keyboard, so the button is told too.
  const say = (on) => {
    mine.checking = on;
    const button = mine.root.querySelector('[data-act="check"]');
    if (!button) return;
    button.textContent = checkLabel();
    button.setAttribute('aria-disabled', on);
  };
  say(true);
  let before;
  try {
    before = await lastCheck();
  } catch { /* any check seen later then counts as new */ }
  if (!await act(mine.ctx.api.post('/api/settings/mail/poll'), 'Checking the inbox now')) return say(false);
  let checked = false;
  for (let i = 0; i < CHECKS && !checked; i++) {
    await new Promise((resolve) => setTimeout(resolve, CHECK_MS));
    if (A.st !== mine) return;
    if (document.hidden) continue;
    try {
      const at = await lastCheck();
      checked = !!at && at !== before;
    } catch { /* ask again */ }
  }
  if (A.st !== mine) return;
  say(false);
  if (!checked) {
    mine.ctx.toast('The check is taking a long time. This page will show how it ends.');
    return;
  }
  await load();
  if (A.st !== mine || mine.stale) return;
  const still = mine.data.warnings.find((w) => w.key === 'mail' && w.state === 'bad');
  mine.ctx.toast(still ? `Still not working: ${still.summary || still.title}` : 'The inbox is connected', { kind: still ? 'bad' : 'ok' });
}
