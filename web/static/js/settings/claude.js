import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { date, midSentence, when, srow, sgroup, head, toggle, confirmDialog, savebar, reload } from './ui.js';
import { connectSteps } from './connect.js';

export async function claude(c, ctx) {
  const [k, signin] = await Promise.all([api.get('/api/connector'), api.get('/api/settings/signin')]);
  // Saved with the rest of the sign-in settings, against the version read here.
  const bar = savebar(ctx, () => api.put('/api/settings/signin', signin), () => reload(ctx), () => Boolean(signin.allow_loopback_redirects));
  const connected = h('div', { class: 'connected' });
  // Behind a gateway Archive holds no connections, only who Claude has come for.
  const gateway = k.mode === 'sso';
  const end = async (path, gone) => {
    await api.del(path);
    k.clients = k.clients.filter((x) => !gone(x));
    draw();
  };
  const row = (x) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
    h('div', { class: 'body' }, x.user.name,
      h('div', { class: 's' }, `Connected since ${date(x.since)} · ${x.last_used_at ? `last used ${midSentence(x.last_used_at)}` : 'not used yet'}`)),
    h('div', { class: 'acts' }, h('button', {
      type: 'button', class: 'btn ghost small', 'aria-label': `Disconnect ${x.user.name}`,
      onclick: () => confirmDialog(ctx, {
        title: `Disconnect Claude for ${x.user.name}?`, desc: 'Claude stops working for them at once, until they connect again.', label: 'Disconnect',
      }, () => end(`/api/connector/clients/${x.id}/users/${x.user.id}`, (y) => y === x)),
    }, 'Disconnect')));
  const person = (x) => h('div', { class: 'rule' },
    h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
    h('div', { class: 'body' }, x.user.name,
      h('div', { class: 's' }, `Connected since ${date(x.since)} · last used ${midSentence(x.at)}`)));
  const people = gateway ? (k.recent || []).map(person) : [];
  if (people.length) people.push(h('div', { class: 'rule' }, h('div', { class: 'body t2' }, 'Archive can’t end a connection made through your gateway: remove Archive from Claude’s connectors, and end the session at the gateway.')));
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
    const rows = gateway ? people : k.clients.flatMap((x, i) => {
      const last = k.clients[i + 1]?.id !== x.id;
      const sharing = last ? k.clients.filter((y) => y.id === x.id) : [];
      return [row(x), ...(sharing.length > 1 ? [shared(sharing)] : [])];
    });
    connected.replaceChildren(...(rows.length ? rows : [h('div', { class: 'rule t2' }, 'Nobody has connected yet.')]));
  };
  draw();
  c.append(head('Claude connector', 'Claude can find, read and file your documents. Everyone does these steps once, in their own Claude, and Claude then acts with their permissions.'),
    sgroup('Connect Claude', '', connectSteps(ctx, k)),
    sgroup('Who is connected', '', [
      connected,
      srow('Claude can', h('span', { class: 't2' }, 'Search, read, upload, edit details, move to Trash and put back, and change attributes and the names in them.'), 'Claude asks before changing an attribute itself. It can never change other settings or users, or empty the Trash.'),
    ]),
    sgroup('Recent changes by Claude', '', k.activity.length ? k.activity.map((a) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
      h('div', { class: 'body' }, a.what, h('div', { class: 's' }, `For ${a.for} · ${when(a.at)}`)))) : h('div', { class: 'rule t2' }, 'No changes by Claude to show yet. Searching and reading are not listed.')),
    sgroup('Claude Code', '', srow('Claude Code on this computer', toggle(Boolean(signin.allow_loopback_redirects), 'Allow Claude clients on the same computer', (v) => { signin.allow_loopback_redirects = v; bar.mark(); }),
      'Lets Claude Code, which listens on a local port, connect. Leave off unless you use it.', 'inline')));
}
