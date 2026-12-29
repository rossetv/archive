// Claude: connecting your own, who has connected, and what it did. Somebody who may not change settings is shown
// their own connection alone, from their own address of it.
import { h } from '../dom.js';
import { api } from '../api.js';
import { bubble, face, talk } from '../art.js';
import { shortName } from '../names.js';
import * as reads from './reads.js';
import { saveNow } from './save.js';
import { copyButton, fold, part, switchRow, textButton, tileHead, toggle } from './parts.js';
import { confirmDialog, date, dialog, submitter } from './ui.js';
import { ago } from './log.js';

const GUIDE = 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md';
const ASK = 'Ask it “What is in my Archive?”';

const listed = (names) => new Intl.ListFormat('en-GB').format(names);
// Behind a gateway Archive holds no connections, only who Claude has come for.
const connected = (k) => (k.mode === 'sso' ? k.recent || [] : k.clients);
const people = (rows) => [...new Map(rows.map((x) => [x.user.id, x.user])).values()];
// For whom a change was made, told apart from everybody else: all users, where this person is told of them.
const forWhom = (k, a) => shortName(a.for, [...(k.users || []), ...people(connected(k)), ...k.activity.map((x) => ({ id: x.for_id, name: x.for }))]
  .filter((u) => u.id !== a.for_id).map((u) => u.name));

const usedLine = (x) => {
  const used = x.at || x.last_used_at;
  const since = x.since && `Since ${date(x.since)}`;
  return [since, used ? `last used ${ago(used)}` : 'not used yet'].filter(Boolean).join(' · ');
};

const says = (text, small) => talk(bubble(text, small));

function faces(rows) {
  const all = people(rows);
  if (!all.length) return h('span', { class: 'aside' }, 'Nobody has connected yet');
  const names = listed(all.map((x) => x.name));
  return h('span', { class: 'aside overlap', role: 'img', title: names, 'aria-label': `Connected: ${names}` },
    all.slice(0, 4).map((x) => face(x, 's', { fly: false })));
}

// What an admin is shown, with the users where they manage them. Without them the tile and panel still stand.
async function withUsers(ctx) {
  const [k, all] = await Promise.all([reads.connector(), ctx.can('manage_users') ? reads.users().catch(() => null) : null]);
  return { ...k, users: all?.users };
}

export const tile = {
  open: 'Open Claude',
  load: async (ctx) => (ctx.can('manage_settings') ? withUsers(ctx) : reads.myClaude()),
  draw(data, { ctx, state }) {
    if (!ctx.can('manage_settings')) {
      const mine = data.connection || data.clients[0];
      const used = mine && (mine.at || mine.last_used_at);
      const text = used ? `last used ${ago(used)}` : 'not used yet';
      return [tileHead('Claude'), mine
        ? says('I’m connected to you', mine.since ? `Since ${date(mine.since)}, ${text}` : text)
        : data.set_up ? says('Connect me, then ask what is in your Archive', 'I see only what you can')
          : says('I can’t be connected yet', 'An admin has to set Archive up for it first')];
    }
    const lately = data.activity.slice(0, 2).reverse();
    const head = tileHead('Claude', faces(connected(data)));
    if (state.problem) return [head, says(state.problem.summary)];
    if (lately.length) {
      const said = lately.map((a, i) => bubble(a.what, `for ${forWhom(data, a)}, ${ago(a.at)}`, { last: i === lately.length - 1 }));
      // On the bubble itself, which leaves the tile as it travels.
      if (said.length > 1) said.forEach((el) => el.classList.add('of-two'));
      return [head, talk(...said)];
    }
    return [head, connected(data).length ? says(ASK, 'No changes by me yet') : says('Connect me, then ask “What is in my Archive?”', 'I see only what you can')];
  },
};

const copyLine = (ctx, text) => h('div', { class: 'copy-line' }, h('code', null, text), copyButton(ctx, text));

function steps(p, { url, mode }, admin) {
  const address = url || location.origin + '/mcp';
  const host = new URL(address).hostname;
  return [
    h('ol', { class: 'howto' },
      h('li', null, 'In Claude, open Customize, Connectors, then Add custom connector.'),
      h('li', null, 'Give it this address, and call it Archive.', copyLine(p.ctx, address),
        !url && h('p', { class: 'hint' }, 'This is the address you are using now. ', admin ? textButton('Set the public address', () => p.go('signin', 'address')) : 'Ask an admin for one that works from anywhere.')),
      h('li', null, 'Press Connect and sign in.', mode === 'sso' && h('p', { class: 'hint' }, 'Your gateway signs Claude in. It needs extra set-up there: see the ',
        h('a', { href: GUIDE, target: '_blank', rel: 'noreferrer' }, 'guide'), '.')),
      h('li', null, `To let it add files, allow ${host} under Capabilities.`),
      h('li', null, ASK)),
    fold('More about these steps', h('ul', { class: 'more-steps' },
      h('li', null, 'On a Team or Enterprise plan an owner first adds it for everyone, under Organization settings, Connectors (Add, Custom, Web), with this address and name. Then find it under Customize, Connectors and press Connect.'),
      h('li', null, 'The name:', copyLine(p.ctx, 'Archive')),
      h('li', null, 'The address has to be public and start with https://, or Claude cannot reach it.'),
      h('li', null, 'For files, open Claude’s own settings (not Archive’s), then Capabilities. Turn on Code execution and file creation (also called Create and edit files) and Allow network egress, and add this domain under Additional allowed domains.', copyLine(p.ctx, host)),
      h('li', null, 'Claude’s menus change now and then: search its settings for “allowed domains”.'))),
  ];
}

// A row for each person, or one for all who share a connection, which asks for whom to end it.
function rows(p, k, me, { admin, draw }) {
  const gateway = k.mode === 'sso';
  const gone = (keep) => {
    k.clients = k.clients.filter(keep);
    draw();
    p.saved();
    p.changed('claude');
  };
  const end = ({ words, name = words, at, title, desc, path, keep }) => h('button', {
    type: 'button', class: 'btn ghost small', 'aria-label': name,
    onclick: () => confirmDialog(p.ctx, { title, desc, label: words, at: at() }, async () => {
      await api.del(path);
      gone(keep);
    }),
  }, words);

  const one = (x) => {
    const own = x.user.id === me;
    const el = h('div', { class: 'item wrap' }, face(x.user, 'm', { fly: false }),
      h('div', null, h('b', { class: 'cut', title: x.user.name }, x.user.name), h('span', null, usedLine(x))),
      !gateway && end({
        words: 'Disconnect', name: `Disconnect ${x.user.name}`, at: () => el,
        title: own ? 'Disconnect Claude?' : `Disconnect Claude for ${x.user.name}?`,
        desc: own ? 'Claude stops working with your documents at once. To connect it again, sign in from Claude.' : `Claude stops working for ${shortName(x.user.name, people(connected(k)).map((u) => u.name))} at once, until they connect again.`,
        path: admin ? `/api/connector/clients/${x.id}/users/${x.user.id}` : `/api/me/claude/${x.id}`, keep: (y) => y !== x,
      }));
    return el;
  };
  const shared = (group) => {
    const names = group.map((x) => x.user.name);
    const all = listed(names);
    const short = names.length > 3 ? `${names.slice(0, 2).join(', ')} and ${names.length - 2} more` : all;
    const el = h('div', { class: 'item wrap' },
      h('span', { class: 'overlap', 'aria-hidden': 'true' }, group.map((x) => face(x.user, 'm', { fly: false }))),
      h('div', null, h('b', { title: all }, short), h('span', null, usedLine(group[0]))),
      h('button', { type: 'button', class: 'btn ghost small', 'aria-label': `Disconnect ${all}`, onclick: () => whom(group, el) }, 'Disconnect'));
    return el;
  };
  const whom = (group, at) => dialog(p.ctx, { title: 'Who should Claude stop working for?', at }, (close) => {
    const path = `/api/connector/clients/${group[0].id}`;
    const choice = (words, url, keep) => submitter(words, async () => {
      await api.del(url);
      close();
      gone(keep);
    }, { danger: true });
    const choices = [
      ...group.map((x) => choice(x.user.name, `${path}/users/${x.user.id}`, (y) => y !== x)),
      choice('Everybody', path, (y) => y.id !== group[0].id),
    ];
    return {
      body: [
        h('p', null, 'One person: Claude stops working for them at once, until they connect again.'),
        h('p', null, 'Everybody: Claude stops working for all of them at once, until they connect again.'),
        ...choices.map((c) => c.note),
      ],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), ...choices.map((c) => c.btn)],
    };
  });
  if (gateway) return (admin ? k.recent || [] : [k.connection].filter(Boolean)).map(one);
  const groups = new Map();
  for (const x of k.clients) groups.set(x.id, [...(groups.get(x.id) || []), x]);
  return [...groups.values()].flatMap((group) => (group.length > 1 ? [shared(group)] : group.map(one)));
}

async function fill(p) {
  const admin = p.ctx.can('manage_settings');
  const [k, signin] = await Promise.all([admin ? withUsers(p.ctx) : reads.myClaude(), admin && reads.signin()]);
  const me = p.ctx.me().user.id;
  // Claude is signed in only at an address that has been set up, which an admin has to do first.
  const ready = admin || k.set_up;

  const sw = admin && toggle('Allow Claude Code on the same computer', signin.allow_loopback_redirects, (on) => saveNow(p, 'signin', (copy) => { copy.allow_loopback_redirects = on; }, { undo: () => sw.set(!on), at: sw }));
  const left = h('div', { class: 'side' }, h('h3', { class: 'big' }, 'Connect yours'),
    ready ? steps(p, k, admin) : h('p', { class: 'hint' }, 'Claude can’t be connected yet: an admin has to set Archive up for it first.'),
    h('p', { class: 'hint' }, 'Claude can do what you can do with documents: search, read, upload, edit details, move to Trash and put back. ', admin
      ? 'It can also change the details noted on them and their names, and asks before it changes a detail itself. It never changes any other setting or user, or empties the Trash.'
      : 'It never changes any setting or user, or empties the Trash.'),
    admin && fold('For whoever runs the server', switchRow('Allow Claude Code on the same computer', 'Lets Claude Code, which listens on a local port, connect. Leave it off unless you use it.', sw)));

  const right = part('side', () => {
    const list = rows(p, k, me, { admin, draw: () => right.draw() });
    const lately = admin && [...k.activity].reverse();
    return [
      h('h3', { class: 'big' }, admin ? 'Who has it' : 'Yours'),
      h('div', { class: 'items' }, list.length ? list : h('p', { class: 'hint' }, admin ? 'Nobody has connected yet.' : 'Claude has not connected yet.')),
      k.mode === 'sso' && list.length > 0 && h('p', { class: 'hint' }, 'Archive can’t end a connection made through your gateway: remove Archive from Claude’s connectors, and end the session at the gateway.'),
      admin && h('h3', { class: 'big' }, 'What it did lately'),
      admin && (lately.length
        ? talk(...lately.map((a, i) => bubble(a.what, `for ${forWhom(k, a)}, ${ago(a.at)}`, { last: i === lately.length - 1 })))
        : h('p', { class: 'hint' }, 'No changes by Claude to show yet. Searching and reading are not listed.')),
    ];
  });
  p.body.append(h('div', { class: 'two even' }, left, right));
}

export const panel = { title: 'Claude', sub: 'Ask Claude about your documents, and let it file them.', width: 1040, height: 630, styles: ['claude'], fill };
