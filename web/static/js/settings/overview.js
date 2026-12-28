// How things stand: what is wrong first, then what is left to set up, then what works. One row for each place,
// however many parts of the health report belong to it.
import { h } from '../dom.js';
import * as reads from './reads.js';
import { dot } from './parts.js';
import { NAMES, standing } from './board.js';
import { midSentence } from './ui.js';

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

function problemRow(where, [worst, ...rest]) {
  if (where === 'files') return row(worst.state, 'Files are not opened safely', worst.summary);
  const hint = [worst.explain, ...rest.flatMap((x) => [x.summary, x.explain])].filter(Boolean).join(' ');
  const words = worst.fault === 'needs_password' ? 'Enter it again' : `Open ${NAMES[where]}`;
  return row(worst.state, worst.summary, hint || NAMES[where], worst.link && link(words, worst.link, 'primary'));
}

// A sentence of what is left to do is told as what to do, over why.
function todoRow(todo, lead) {
  const [, title, rest] = todo.text.match(/^(.*?)(?:[.,] (.*))?$/s);
  const guide = todo.link.startsWith('https:');
  return row('warn', title, rest && capital(rest), link(guide ? 'Read how' : ACTS[todo.key] || 'Do it', todo.link, lead && !guide && 'primary'));
}

function working(parts, wrong) {
  const by = Object.fromEntries(parts.filter((x) => x.state === 'ok' || x.key === 'signin').map((x) => [x.key, x]));
  const shows = (part) => link('Show', part.link, 'ghost');
  const rows = [];
  const add = (where, part, title, hint) => { if (part && !wrong.has(where)) rows.push(row('ok', title, hint, part.link && shows(part))); };
  const { email, confirmations, ai, claude, signin, files } = by;
  if (email) add('email', email, 'Post is coming in', confirmations ? `${email.summary} · confirmation emails are on` : email.summary);
  else add('email', confirmations, 'Confirmation emails are on');
  add('ai', ai, 'The AI answers', ai?.summary === 'Working' ? 'Reads, files and searches' : ai?.summary);
  add('claude', claude, 'Claude is connected', claude && [claude.summary, claude.at && midSentence(claude.at)].filter(Boolean).join(', '));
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
  // What a problem's row already says is not said again as something to set up.
  const left = (told.todo || []).filter((t) => !parts.some((x) => wrong.has(place(x)) && x.summary === t.text));
  p.body.append(h('div', { class: 'sb-one' }, h('div', { class: 'items' },
    [...wrong].map(([where, found]) => problemRow(where, found)),
    left.map((t, i) => todoRow(t, !wrong.size && !i)),
    working(parts, wrong))));
}

export const panel = { title: () => title, width: 620, height: 440, styles: ['overview'], fill };
