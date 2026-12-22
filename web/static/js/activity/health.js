// What is broken and needs someone to fix it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { act } from '../activity.js';
import { A } from './ui.js';

// Where each part's own page is, and what the person can do from here.
const PART_PAGE = { mail: ['#/settings/email', 'Open email settings'], ai_anthropic: ['#/settings/ai', 'Open AI settings'], ai_openai: ['#/settings/ai', 'Open AI settings'], connector: ['#/settings/claude', 'Open Claude settings'], signin: ['#/settings/signin', 'Open sign-in settings'] };

export function health() {
  const bad = A.st.data.warnings.filter((w) => w.state === 'bad');
  if (!bad.length) return null;
  return h('div', { class: 'sect' }, bad.map((w) => {
    const [href, label] = PART_PAGE[w.key] || [w.link || '#/settings', 'Open settings'];
    // A missing password is not helped by trying again; the person has to enter it.
    const needsPassword = w.fault === 'needs_password';
    return h('div', { class: 'callout bad', role: 'alert' }, icon('warning'), h('div', null,
      h('strong', null, w.summary || w.title),
      needsPassword
        ? h('p', { class: 'fn t2' }, 'Enter it in ', h('a', { href }, 'Settings, Email inbox'), '. Nothing is lost; mail will be read once it connects.')
        : w.explain && h('p', { class: 'fn t2' }, w.explain),
      h('div', { class: 'c-actions' },
        h('a', { class: 'btn small', href }, label),
        w.key === 'mail' && !needsPassword && h('button', { type: 'button', class: 'btn small', onclick: () => act(A.st.ctx.api.post('/api/settings/mail/poll'), 'Checking the inbox now') }, 'Try again now'))));
  }));
}
