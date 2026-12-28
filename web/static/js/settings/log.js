// The security log: its tile says the last thing that happened, its panel lists who did what.
import { h } from '../dom.js';
import { busy } from '../api.js';
import { face } from '../art.js';
import * as reads from './reads.js';
import { tileHead, quiet } from './parts.js';
import { date, leaveRows, midSentence } from './ui.js';

const KINDS = [['', 'All'], ['signin', 'Sign-ins'], ['settings', 'Settings'], ['users', 'People'], ['upload_links', 'Links'], ['trash', 'Trash'], ['claude', 'Claude']];
const CLOCK = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });
const SHORT = new Intl.DateTimeFormat('en-GB', { weekday: 'short' });
const LONG = new Intl.DateTimeFormat('en-GB', { weekday: 'long' });
const DAY = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' });

// How many days of the reader's calendar ago.
function daysAgo(d) {
  const day = (x) => new Date(x.getFullYear(), x.getMonth(), x.getDate());
  return Math.round((day(new Date()) - day(d)) / 86_400_000);
}

// "today 08:40", "yesterday 21:10", "Sat 11:26", then the date.
export function ago(iso) {
  const d = new Date(iso);
  const n = daysAgo(d);
  if (n > 6) return midSentence(iso);
  return `${n === 0 ? 'today' : n === 1 ? 'yesterday' : SHORT.format(d)} ${CLOCK.format(d)}`;
}

function heading(iso) {
  const d = new Date(iso);
  const n = daysAgo(d);
  if (n === 0) return 'Today';
  if (n === 1) return 'Yesterday';
  if (n < 7) return LONG.format(d);
  return d.getFullYear() === new Date().getFullYear() ? DAY.format(d) : date(iso);
}

export const tile = {
  open: 'Open Log',
  load: async () => (await reads.log('limit=1')).entries[0] || null,
  draw: (last) => {
    const time = last && h('time', { class: 'aside', datetime: last.at }, daysAgo(new Date(last.at)) === 0 ? CLOCK.format(new Date(last.at)) : heading(last.at));
    return [tileHead('Log', time), quiet(last ? last.what : 'Nothing logged here yet.')];
  },
};

let kind = '';

async function fill(p) {
  const list = h('div', { class: 'log-list' });
  const more = h('div');
  let cursor = '';
  let drawn = 0;
  let back = () => {};
  // The filter whose rows are on show.
  let shown = kind;
  let day = '';
  let rows;

  const row = (e) => {
    const who = e.who_id ? face({ id: e.who_id, name: e.who }, 's', { fly: false }) : h('span', { class: 'art-face art-s art-plus', 'aria-hidden': 'true' }, '?');
    who.title = e.who;
    // A line that counts an hour's refusals also says when the last one was.
    const detail = [e.last_at && `last at ${CLOCK.format(new Date(e.last_at))}`, e.subject].filter(Boolean).join(', ');
    return h('li', null, h('time', { datetime: e.at }, CLOCK.format(new Date(e.at))), who,
      h('div', null, h('b', null, e.what), detail && h('small', null, detail)),
      h('span', null, [e.who, e.where].filter(Boolean).join(' · ')));
  };
  const add = (entries) => {
    for (const e of entries) {
      const at = heading(e.at);
      if (at !== day) {
        day = at;
        rows = h('ul');
        list.append(h('h4', null, at), rows);
      }
      rows.append(row(e));
    }
  };

  const load = async (append) => {
    const mine = ++drawn;
    const wanted = kind;
    const q = new URLSearchParams({ limit: '50' });
    if (wanted) q.set('kind', wanted);
    if (append && cursor) q.set('cursor', cursor);
    let r;
    try {
      r = await reads.log(q.toString());
    } catch (e) {
      if (mine !== drawn) return;
      back();
      // The chip goes back to the rows still there, which "Show more" carries on from.
      kind = shown;
      press();
      throw e;
    }
    // A filter pressed since has the list.
    if (mine !== drawn || !p.open) return;
    back();
    shown = wanted;
    if (!append) {
      list.replaceChildren();
      day = '';
    }
    add(r.entries);
    if (!list.children.length) list.append(h('p', { class: 'hint' }, wanted ? 'Nothing like that yet.' : 'Nothing logged here yet.'));
    cursor = r.next_cursor;
    const held = more.contains(document.activeElement);
    const next = cursor && h('button', { type: 'button', class: 'btn small', onclick: (ev) => busy(ev.currentTarget, () => load(true).catch(failed)) }, 'Show more');
    more.replaceChildren(...(next ? [next] : []));
    if (held) next?.focus({ preventScroll: true });
  };
  const failed = (e) => p.ctx.toast(e.message, { kind: 'bad' });

  const press = () => chips.querySelectorAll('button').forEach((b, i) => {
    const on = KINDS[i][0] === kind;
    b.classList.toggle('on', on);
    b.setAttribute('aria-pressed', String(on));
  });
  const chips = h('div', { class: 'chips kinds', role: 'group', 'aria-label': 'Show' }, KINDS.map(([k, label]) => h('button', {
    type: 'button', class: 'chip small',
    onclick: () => {
      kind = k;
      press();
      back = leaveRows(one);
      load(false).catch(failed);
    },
  }, label)));
  const one = h('div', { class: 'sb-one' }, chips, list, more);
  press();
  await load(false);
  p.body.append(one);
}

export const panel = { title: 'Log', sub: 'Who did what, for the last year.', width: 820, height: 700, styles: ['log'], fill };
