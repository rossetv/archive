import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { head } from './ui.js';

const PART_ICONS = { email: 'mail', ai: 'sparkle', claude: 'plug', users: 'users', collections: 'folder', signin: 'key', rules: 'rules', taxonomy: 'tag', log: 'log' };

export async function overview(c) {
  const { parts } = await api.get('/api/health');
  c.append(head('Settings', 'Archive’s health at a glance. Claude can never change anything here.'),
    h('div', { class: 'overview' }, parts.map((p) => h('a', { class: 'card', href: p.link },
      h('span', { class: 'top-line' }, icon(PART_ICONS[p.key] || 'info', 's'), h('span', { class: 'fn' }, p.title)),
      h('span', { class: 'headline' }, p.summary),
      p.state !== 'info' && h('span', { class: ['status fn', p.state === 'bad' && 'err'] }, h('span', { class: ['dot', p.state] }), p.state === 'bad' ? 'Needs attention' : p.state === 'warn' ? 'Warning' : 'Working')))));
}
