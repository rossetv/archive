import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { date, when, srow, sgroup, head, copyline, confirmDialog } from './ui.js';

export async function claude(c, ctx) {
  const k = await api.get('/api/connector');
  const clients = h('div', { class: 'row-flex' });
  const recent = k.recent || [];
  const draw = () => {
    clients.replaceChildren(...(k.clients.length ? k.clients.map((x) => h('span', { class: 'badge ok client' },
      `${x.user.name} · since ${date(x.since)}`,
      h('button', { type: 'button', class: 'x', 'aria-label': `Disconnect ${x.user.name}`, onclick: () => confirmDialog(ctx, {
        title: `Disconnect Claude for ${x.user.name}?`, desc: 'Claude stops working for them until they connect again.', label: 'Disconnect',
      }, async () => { await api.del('/api/connector/clients/' + x.id); k.clients = k.clients.filter((y) => y.id !== x.id); draw(); }) }, icon('close', 's')))) : [h('span', { class: 't2' }, k.mode === 'sso' && recent.length ? 'No one has connected here.' : 'Nobody has connected yet.')]));
  };
  draw();
  const address = k.url || location.origin + '/mcp';
  c.append(head('Claude connector', 'Add this address in Claude as a connector. Each person connects with their own account and Claude acts with their permissions.'),
    sgroup('Connector', '', [
      srow('Address', copyline(ctx, address), k.url ? '' : 'This is the address you are using now. Set the public address under Sign-in so Claude gets one that works from anywhere.'),
      srow('Connected', clients),
      k.mode === 'sso' && srow('Used recently', recent.length ? h('div', { class: 'row-flex' }, recent.map((x) => h('span', { class: 'badge ok client' }, `${x.user.name} · ${when(x.at)}`)))
        : h('span', { class: 't2' }, 'No one in the last 30 days.'), 'Your gateway signs Claude in, so people appear here once Claude has done something for them.'),
      srow('Claude can', h('span', { class: 't2' }, 'Search, read, upload, edit details, and move to Trash.'), 'Claude can never change settings or users, and never empties the Trash.'),
    ]),
    sgroup('Recent Claude activity', '', k.activity.length ? k.activity.map((a) => h('div', { class: 'rule' },
      h('span', { class: 'avatar small claude' }, icon('sparkle', 's')),
      h('div', { class: 'body' }, a.what, h('div', { class: 's' }, `For ${a.for} · ${when(a.at)}`)))) : h('div', { class: 'rule t2' }, 'Nothing yet.')));
}
