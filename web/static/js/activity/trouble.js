// What is broken and needs someone to fix it: in the line at the top right, in the panel that opens from there, on the
// letterbox when it is the inbox, and in the pile's place when nothing else is left.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { act, load, redraw } from '../activity.js';
import { grow, shrink } from './grow.js';
import { pictureOf, still } from './motion.js';
import { A } from './ui.js';

// Where each part's own page is.
const PART_PAGE = { mail: ['#/settings/email', 'Open Email'], ai_anthropic: ['#/settings/ai', 'Open AI'], ai_openai: ['#/settings/ai', 'Open AI'], connector: ['#/settings/claude', 'Open Claude'], signin: ['#/settings/signin', 'Open sign-in settings'], confirmations: ['#/settings/confirmations', 'Open Email'] };

const problems = () => A.st.data.warnings.filter((w) => w.state === 'bad');
const headline = (w) => w.summary || w.title;
// A missing password is not helped by trying again; the person has to enter it.
const needsPassword = (w) => w.fault === 'needs_password';
// Built anew when this changes, also with the keyboard in it.
const drawnFrom = (what) => JSON.stringify([what, Boolean(A.st.checking)]);

const explained = (w, cls) => (needsPassword(w)
  ? h('p', { class: cls }, 'Enter it in ', h('a', { href: '#/settings/email' }, 'Settings, Email'), '. Nothing is lost; mail will be read once it connects.')
  : w.explain && h('p', { class: cls }, w.explain));

const tryButton = (cls) => h('button', { type: 'button', class: ['btn', cls], 'data-act': 'check', 'data-f': 'try', 'aria-disabled': A.st.checking ? 'true' : false, onclick: checkMail }, checkLabel());

// The large one in the pile's place says it all, and has the buttons.
const standsAlone = () => A.st.stands === 'trouble';

function acts(w, main) {
  const [href, label] = PART_PAGE[w.key] || [w.link || '#/settings', 'Open settings'];
  return h('div', { class: 'dk-acts' },
    h('a', { class: 'btn primary', href, 'data-f': `page-${w.key}`, 'data-main': main }, label),
    w.key === 'mail' && !needsPassword(w) && tryButton());
}

export function trouble() {
  // The desk is drawn again after every read, which the open panel has to follow.
  queueMicrotask(paint);
  const bad = problems();
  if (!bad.length) return null;
  // Nothing beside the large one, not even that nothing needs anybody.
  if (standsAlone() && bad.length === 1) return h('span', { 'data-key': 'untold' });
  const said = bad.length === 1 ? headline(bad[0]) : `${bad.length} things need attention`;
  return h('button', { type: 'button', class: 'dk-state bad', 'data-key': 'problem', 'data-f': 'wrong', 'data-as': said, 'aria-haspopup': 'dialog', onclick: (e) => openWrong(e.currentTarget) },
    icon('warning', 's'), h('span', null, said));
}

export function troubleLarge() {
  const [w] = problems();
  return w && h('section', { class: 'dk-clear dk-trouble', 'data-key': 'trouble', 'data-k': 'clear', 'data-as': drawnFrom(w) },
    h('span', { class: 'dk-bang' }, icon('warning')), h('h2', null, headline(w)), explained(w), acts(w, true));
}

// What goes under a letterbox that says the inbox cannot connect.
export function mailActs() {
  const bad = problems();
  const w = bad.find((p) => p.key === 'mail');
  if (!w || (standsAlone() && w === bad[0])) return null;
  return [
    needsPassword(w) ? h('a', { class: 'btn small', href: '#/settings/email', 'data-f': 'try' }, 'Enter the password') : tryButton('small'),
    h('button', { type: 'button', class: 'btn small ghost', 'data-f': 'wrong2', 'aria-haspopup': 'dialog', onclick: (e) => openWrong(e.currentTarget) }, 'What to do'),
  ];
}

/* ---------- the panel ---------- */

let open = null;

function openWrong(from) {
  const mine = A.st;
  // Safari leaves a pressed button without the keyboard, and the panel gives it back to what had it.
  from.focus({ preventScroll: true });
  const content = h('div', { class: 'dk-wrong' });
  const box = mine.ctx.sheet(h('div', null, content), { label: 'What is wrong', stay: true, onClose: () => closed(mine, box.panel, from) });
  const { panel } = box;
  panel.append(h('button', { type: 'button', class: 'icon-btn dk-x', 'aria-label': 'Close', onclick: () => box.close() }, icon('close')));
  panel.parentElement.classList.add('dk', 'dk-wronglayer');
  panel.classList.add('dk-wrongpanel');
  open = { box, content, as: '' };
  paint();
  // After the sheet has had its own say about where the keyboard starts.
  queueMicrotask(() => panel.focus({ preventScroll: true }));
  grow({ box: panel, dim: panel.previousElementSibling }, from);
}

function paint() {
  if (!open || !A.st?.data) return;
  const { box, content } = open;
  const bad = problems();
  if (!bad.length) { box.close(); return; }
  const as = drawnFrom(bad);
  if (as === open.as) return;
  open.as = as;
  const at = content.contains(document.activeElement) && document.activeElement.dataset.f;
  clear(content).append(...bad.map((w) => h('section', null, h('h2', null, headline(w)), explained(w, 'dk-why'), acts(w))));
  if (at) (content.querySelector(`[data-f="${CSS.escape(at)}"]`) ?? box.panel).focus({ preventScroll: true });
}

function closed(mine, panel, from) {
  open = null;
  // A link in the panel has led elsewhere.
  if (A.st !== mine || !location.hash.startsWith('#/activity')) return;
  // It goes back to what it grew from: a picture of it does, as the sheet itself leaves sooner.
  if (!still.matches && from.isConnected) {
    const layer = panel.parentElement;
    const ghost = pictureOf(layer, (copy) => document.body.append(copy));
    layer.hidden = true;
    shrink({ layer: ghost, box: ghost.querySelector('.dk-wrongpanel'), dim: ghost.querySelector('.scrim') }, from);
  }
  const at = document.activeElement;
  if (at && at !== document.body && at.id !== 'page') return;
  const desk = mine.desk;
  let to = desk.querySelector('[data-f="wrong"], .dk-main [data-main]');
  if (!to) {
    to = desk.querySelector('h1');
    to.tabIndex = -1;
  }
  to.focus({ preventScroll: true });
}

/* ---------- checking the inbox ---------- */

// How often to ask whether the inbox has been checked, and how many times. Connecting alone may take 30 s.
const CHECK_MS = 3000;
const CHECKS = 30;

const checkLabel = () => (A.st.checking ? 'Still checking…' : 'Try again now');

// The server checks the inbox in its own time: wait for a check newer than the press, then say how it ended.
async function checkMail() {
  const mine = A.st;
  if (mine.checking) return;
  const lastCheck = async () => (await mine.ctx.api.get('/api/settings/mail')).status.checked_at;
  const say = (on) => {
    mine.checking = on;
    if (A.st !== mine) return;
    // The desk may keep what has the keyboard as it is, so the buttons are told too.
    for (const button of document.querySelectorAll('[data-act="check"]')) {
      button.textContent = checkLabel();
      button.setAttribute('aria-disabled', on);
    }
    redraw();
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
  const broken = mine.data.warnings.find((w) => w.key === 'mail' && w.state === 'bad');
  mine.ctx.toast(broken ? `Still not working: ${headline(broken)}` : 'The inbox is connected', { kind: broken ? 'bad' : 'ok' });
}
