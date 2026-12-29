// How things stand: what is wrong first, then what is left to set up, then what works. One row for each place,
// however many parts of the health report belong to it.
import { h } from '../dom.js';
import * as reads from './reads.js';
import { held } from './save.js';
import { dot } from './parts.js';
import { NAMES, standing } from './board.js';
import { midSentence } from './ui.js';
import { UNPAID, unpaid } from './advice.js';

const PLACES = { confirmations: 'email', rules: 'filing', attributes: 'filing', taxonomy: 'filing' };
const ACTS = { ai_key: 'Add a key', ai_models: 'Choose them', public_url: 'Set it', mail: 'Set it up', mail_sender: 'Say who', claude: 'Show me how' };
const UNNAMED = 'How things stand';

const place = (part) => PLACES[part.key] || part.key;
const capital = (text) => text.charAt(0).toUpperCase() + text.slice(1);

const link = (words, href, kind) => h('a', { class: ['btn', 'small', kind], href, ...(href.startsWith('https:') && { target: '_blank', rel: 'noreferrer' }) }, words);
const row = (tone, title, hint, act) => h('div', { class: ['item', tone !== 'ok' && 'wants'] }, dot(tone), h('div', null, h('b', null, title), hint && h('span', null, hint)), act);

// The worst of a place's parts comes first and names its row.
function problems(parts) {
  const by = new Map();
  for (const x of parts.filter((x) => x.state === 'bad' || x.state === 'warn').sort((a, b) => (b.state === 'bad') - (a.state === 'bad'))) {
    by.set(place(x), [...(by.get(place(x)) || []), x]);
  }
  return by;
}

// The server's sentences point to a page, which the button does.
const pageless = (text) => text.replace(/;\s*replace it in Settings, AI/, '').replace(/ (in|under) Settings, AI/, '').replace(/\.$/, '');

// What happened to the mailbox, what it means, and where it is put right. mail is what the Email tile read: the
// report says a refused password only as not connecting.
function mailFault(part, mail) {
  const means = 'New post waits there until it is right.';
  const said = mail?.status.state === 'error' ? mail.status.message : part.summary;
  const enter = (title) => ({ title, means, words: 'Enter it again', href: '#/settings/email/password' });
  const [, secret] = part.summary.match(/^Enter the (?:mail )?(password|secret access key) again/) || [];
  if (secret) return enter(`The saved ${secret} can’t be read any more`);
  if (/refused the login/.test(said)) return enter('The mailbox refused the password');
  if (/access key/.test(said)) return enter(pageless(said));
  return { title: pageless(said), means, href: '#/settings/email/mailbox' };
}

function aiFault({ summary }) {
  const [provider] = summary.match(/OpenAI|Anthropic/) || [];
  const at = provider ? `#/settings/ai/${provider.toLowerCase()}` : '#/settings/ai';
  const is = (title, means, words, href = at) => ({ title, means, words, href });
  if (/^Enter the/.test(summary)) return is(`The saved ${provider} key can’t be read any more`, 'Documents wait until it is entered again.', 'Enter it again');
  if (/^Add the/.test(summary)) return is(pageless(summary), 'Documents wait until there is one.', 'Add the key');
  if (/model/.test(summary)) return is(pageless(summary), 'Documents wait, and start again once another model is saved.', 'Choose a model', '#/settings/ai');
  if (/refused the key|refused this key|key was refused|refused access/.test(summary)) return is(pageless(summary), 'Documents wait until there is a new one.', 'Replace the key');
  if (UNPAID.test(summary)) return is(`${provider} ${unpaid(summary).is}`, `${unpaid(summary).fix}, then press Test. Documents wait until you do.`, undefined, '#/settings/ai');
  return is(pageless(summary), 'Nothing is lost; documents waiting for the AI are tried again.', undefined, '#/settings/ai');
}

const FAULTS = { email: mailFault, ai: aiFault };

function problemRow(where, [worst, ...rest], mail) {
  if (where === 'files') return row(worst.state, 'Files are not opened safely', worst.summary);
  const fault = (worst.state === 'bad' && FAULTS[worst.key]?.(worst, mail)) || { title: pageless(worst.summary) };
  const { title, means, words = `Open ${NAMES[where]}`, href = worst.link } = fault;
  const hint = [means, ...rest.map((x) => x.summary)].filter(Boolean).join(' ');
  return row(worst.state, title, hint, href && link(words, href, 'primary'));
}

// A sentence of what is left to do is told as what to do, over why.
function todoRow(todo, lead) {
  const [, title, rest] = todo.text.match(/^(.*?)(?:[.,] (.*))?$/s);
  const guide = todo.link.startsWith('https:');
  return row('warn', title, rest && capital(rest), link(guide ? 'Read how' : ACTS[todo.key] || 'Do it', todo.link, lead && !guide && 'primary'));
}

// connected: somebody has connected Claude. Unused for a month it is not told as connected, but is still listed.
function working(parts, wrong, connected) {
  const by = Object.fromEntries(parts.filter((x) => x.state === 'ok' || x.key === 'signin' || (x.key === 'claude' && x.state === 'info' && connected)).map((x) => [x.key, x]));
  const shows = (part) => link('Show', part.link, 'ghost');
  const rows = [];
  const add = (where, part, title, hint) => { if (part && !wrong.has(where)) rows.push(row('ok', title, hint, part.link && shows(part))); };
  const { email, confirmations, ai, claude, signin, files } = by;
  if (email) add('email', email, 'Post is coming in', confirmations ? `${email.summary} · confirmation emails are on` : email.summary);
  else add('email', confirmations, 'Confirmation emails are on');
  add('ai', ai, 'The AI answers', ai?.summary === 'Working' ? 'Reads, files and searches' : ai?.summary);
  add('claude', claude, claude?.state === 'ok' ? 'Claude is connected' : 'Claude', claude && [claude.summary, claude.at && midSentence(claude.at)].filter(Boolean).join(', '));
  add('signin', signin, 'Sign-in is safe', signin?.summary);
  add('files', files, 'Files open safely', files?.summary);
  return rows;
}

let title = UNNAMED;

async function fill(p) {
  const may = (where) => where !== 'users' || p.ctx.can('manage_users');
  p.onClose(() => { title = UNNAMED; });
  const told = await reads.health();
  if (!p.open) return;
  title = standing(told, may).text;
  const parts = told.parts.filter((x) => may(place(x)));
  const wrong = problems(parts);
  // What the Email tile has read, or is reading now: asked for together, a list is read once.
  const mail = wrong.has('email') ? held('mail') || await reads.mail().catch(() => undefined) : undefined;
  if (!p.open) return;
  // What a problem's row already says is not said again as something to set up.
  const left = (told.todo || []).filter((t) => !parts.some((x) => wrong.has(place(x)) && x.summary === t.text));
  p.body.append(h('div', { class: 'sb-one' }, h('div', { class: 'items' },
    [...wrong].map(([where, found]) => problemRow(where, found, mail)),
    left.map((t, i) => todoRow(t, !wrong.size && !i)),
    // The server asks for a connection only while there is none.
    working(parts, wrong, !(told.todo || []).some((t) => t.key === 'claude')))));
}

export const panel = { title: () => title, width: 620, height: 440, styles: ['overview'], fill };
