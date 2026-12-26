import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { head, midSentence, sgroup } from './ui.js';

const PART_ICONS = { email: 'mail', confirmations: 'send', ai: 'sparkle', claude: 'plug', users: 'users', collections: 'folder', signin: 'key', rules: 'rules', attributes: 'tag', log: 'log', files: 'shield' };
const STATES = { ok: 'Working', warn: 'Warning', bad: 'Needs attention' };

export async function overview(c, ctx) {
  const { parts, todo = [] } = await api.get('/api/health');
  const shown = parts.filter((p) => p.key !== 'users' || ctx.can('manage_users'));
  c.append(head('Settings', 'Archive’s health at a glance. The only settings Claude can change are attributes and the names in them.'),
    todo.length ? sgroup('Left to do', '', todo.map((t) => h('a', { class: 'rule todo', href: t.link, ...(t.link.startsWith('https:') && { target: '_blank', rel: 'noreferrer' }) }, h('span', { class: 'body' }, t.text), icon('chevron-right', 's')))) : '',
    h('div', { class: 'overview' },
      // A phone has no list of pages beside this one, and the account has no health to report.
      h('a', { class: 'card account', href: '#/settings/account' },
        h('span', { class: 'top-line' }, icon('user', 's'), h('span', { class: 'fn' }, 'Your account')),
        h('span', { class: 'headline' }, 'Your sign-in, sessions and theme')),
      shown.map((p) => h(p.link ? 'a' : 'div', { class: 'card', ...(p.link && { href: p.link }) },
        h('span', { class: 'top-line' }, icon(PART_ICONS[p.key] || 'info', 's'), h('span', { class: 'fn' }, p.title)),
        h('span', { class: ['headline', STATES[p.state] && 'status'] },
          STATES[p.state] && h('span', { class: ['dot', p.state], role: 'img', 'aria-label': STATES[p.state] }),
          h('span', null, p.at ? `${p.summary}, ${midSentence(p.at)}` : p.summary))))));
}
