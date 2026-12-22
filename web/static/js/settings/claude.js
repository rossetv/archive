import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { date, when, srow, sgroup, head, copyline, confirmDialog } from './ui.js';

const GUIDE = 'https://github.com/rossetv/archive/blob/main/docs/cloudflare.md';

const step = (n, ...body) => h('div', { class: 'rule' }, h('span', { class: 'num' }, n), h('div', { class: 'body' }, body));
const value = (ctx, label, text) => h('div', { class: 'value' }, h('span', { class: 't2' }, label), copyline(ctx, text, label.toLowerCase()));

export async function claude(c, ctx) {
  const k = await api.get('/api/connector');
  const connected = h('div', { class: 'connected' });
  const recent = k.recent || [];
  const end = async (path, gone) => {
    await api.del(path);
    k.clients = k.clients.filter((x) => !gone(x));
    draw();
  };
  const row = (x) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
    h('div', { class: 'body' }, x.user.name,
      h('div', { class: 's' }, `Connected since ${date(x.since)} · ${x.last_used_at ? `last used ${when(x.last_used_at)}` : 'not used yet'}`)),
    h('div', { class: 'acts' }, h('button', {
      type: 'button', class: 'btn ghost small', 'aria-label': `Disconnect ${x.user.name}`,
      onclick: () => confirmDialog(ctx, {
        title: `Disconnect Claude for ${x.user.name}?`, desc: 'Claude stops working for them at once, until they connect again.', label: 'Disconnect',
      }, () => end(`/api/connector/clients/${x.id}/users/${x.user.id}`, (y) => y === x)),
    }, 'Disconnect')));
  // Several people can share one connection, which can then be ended for all of them.
  const shared = (people) => {
    const names = new Intl.ListFormat('en-GB').format(people.map((x) => x.user.name));
    return h('div', { class: 'rule' },
      h('div', { class: 'body t2' }, `${names} share one connection.`),
      h('div', { class: 'acts' }, h('button', {
        type: 'button', class: 'btn ghost small',
        onclick: () => confirmDialog(ctx, {
          title: 'Disconnect everybody on this connection?', desc: `Claude stops working at once for ${names}, until each connects again.`, label: 'Disconnect everybody',
        }, () => end('/api/connector/clients/' + people[0].id, (y) => y.id === people[0].id)),
      }, 'Disconnect everybody')));
  };
  const draw = () => {
    // The list is ordered by connection, so those who share one stand together.
    const rows = k.clients.flatMap((x, i) => {
      const last = k.clients[i + 1]?.id !== x.id;
      const people = last ? k.clients.filter((y) => y.id === x.id) : [];
      return [row(x), ...(people.length > 1 ? [shared(people)] : [])];
    });
    connected.replaceChildren(...(rows.length ? rows : [h('div', { class: 'rule t2' }, k.mode === 'sso' && recent.length ? 'No one has connected here.' : 'Nobody has connected yet.')]));
  };
  draw();
  const address = k.url || location.origin + '/mcp';
  c.append(head('Claude connector', 'Claude can find, read and file your documents. Everyone does these steps once, in their own Claude, and Claude then acts with their permissions.'),
    sgroup('Connect Claude', '', [
      step(1, 'In Claude, on claude.ai or in its app, open Settings, then Connectors, and choose Add custom connector.'),
      step(2, 'Give it this name and address, then choose Add.',
        value(ctx, 'Name', 'Archive'),
        value(ctx, 'Address', address),
        !k.url && h('div', { class: 's' }, 'This is the address you are using now. Set the public address under Sign-in so Claude gets one that works from anywhere.')),
      step(3, 'Choose Connect next to it, sign in to Archive as yourself and allow Claude.',
        k.mode === 'sso' && h('div', { class: 's' }, 'Your gateway signs Claude in. It needs extra set-up there: see the ', h('a', { href: GUIDE, target: '_blank', rel: 'noreferrer' }, 'guide'), '.')),
      step(4, 'So that Claude can add files, open Claude’s settings for code execution and file creation (under Capabilities), turn it on, and add this domain to the allowed domains.',
        value(ctx, 'Upload domain', new URL(address).hostname),
        h('div', { class: 's' }, 'Claude’s menus change now and then: search its settings for “allowed domains”.')),
      step(5, 'Try it: ask Claude “What is in my Archive?”'),
    ]),
    sgroup('Who is connected', '', [
      connected,
      k.mode === 'sso' && srow('Used recently', recent.length ? h('div', { class: 'row-flex' }, recent.map((x) => h('span', { class: 'badge ok client' }, `${x.user.name} · ${when(x.at)}`)))
        : h('span', { class: 't2' }, 'No one in the last 30 days.'), 'Your gateway signs Claude in, so people appear here once Claude has done something for them.'),
      srow('Claude can', h('span', { class: 't2' }, 'Search, read, upload, edit details, and move to Trash.'), 'Claude can never change settings or users, and never empties the Trash.'),
    ]),
    sgroup('Recent Claude activity', '', k.activity.length ? k.activity.map((a) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
      h('div', { class: 'body' }, a.what, h('div', { class: 's' }, `For ${a.for} · ${when(a.at)}`)))) : h('div', { class: 'rule t2' }, 'Nothing yet.')));
}
