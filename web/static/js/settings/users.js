import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { when, plural, sgroup, head, seg, checkbox, notice, dialog, submitter, confirmDialog, showLink, PERM_LABELS } from './ui.js';

let usersTab = 'people';

export async function users(c, ctx) {
  const draw = async () => {
    const [{ users: people }, { groups }, cols] = await Promise.all([api.get('/api/users'), api.get('/api/groups'), api.get('/api/collections')]);
    const collections = cols.collections;
    const tabs = h('div', { class: 'tabs', role: 'tablist' }, [['people', 'People'], ['groups', 'Groups']].map(([k, l]) => h('button', {
      type: 'button', role: 'tab', 'aria-selected': String(usersTab === k), onclick: () => { usersTab = k; draw(); },
    }, l)));
    const action = usersTab === 'people'
      ? h('button', { type: 'button', class: 'btn primary', onclick: () => inviteDialog(ctx, groups, draw) }, icon('plus', 's'), 'Invite')
      : h('button', { type: 'button', class: 'btn primary', onclick: () => groupDialog(ctx, null, collections, draw) }, icon('plus', 's'), 'New group');
    c.replaceChildren(head('Users and groups', 'A person sees only the collections their groups see, and can do only what their groups allow.', action), tabs,
      usersTab === 'people' ? peopleTable(ctx, people, groups, draw) : groupList(ctx, groups, collections, draw));
  };
  await draw();
}

const SIGNIN_LABELS = { passkey: 'Passkey', password: 'Password + code', none: 'Not set up', needs_setup: 'Password, code lost' };

function peopleTable(ctx, people, groups, draw) {
  return h('div', { class: 'card' }, h('table', { class: 'tbl' },
    h('thead', null, h('tr', null, h('th', null, 'Person'), h('th', null, 'Groups'), h('th', { class: 'hide-phone' }, 'Signs in with'), h('th', { class: 'hide-phone' }, 'Last seen'))),
    h('tbody', null, people.map((p) => {
      const open = () => userDialog(ctx, p, groups, draw);
      const tr = h('tr', { class: 'clickable', tabindex: '0', onclick: open, onkeydown: (e) => { if (e.key === 'Enter') open(); } },
        h('td', null, h('div', { class: 'row-flex nowrap' }, h('span', { class: 'avatar small' }, p.initials),
          h('div', { class: 'grow' }, h('div', null, p.name), h('div', { class: 'fn t3' }, p.email),
            p.signin === 'needs_setup' && h('div', { class: 'fn t2' }, 'Needs a recovery link to sign in again')))),
        h('td', null, h('div', { class: 'row-flex' }, p.groups.map((g) => h('span', { class: 'badge' }, g.name)))),
        h('td', { class: 'hide-phone t2' }, p.invited ? h('span', { class: 'badge tiny accent' }, 'Invited') : SIGNIN_LABELS[p.signin] || p.signin),
        h('td', { class: 'hide-phone t2' }, p.last_seen_at ? when(p.last_seen_at) : '—'));
      return tr;
    }))));
}

function groupBoxes(groups, picked) {
  return groups.map((g) => checkbox(g.name, g.all_collections ? 'Sees all collections' : `Sees ${g.collections.map((x) => x.name).join(', ') || 'no collections'}`, picked.includes(g.id)));
}

function inviteDialog(ctx, groups, draw) {
  dialog(ctx, { title: 'Invite someone', desc: 'They get a one-time link to set up their own passkey or password.' }, (close) => {
    const name = h('input', { class: 'field', autocomplete: 'off', 'aria-label': 'Name' });
    const email = h('input', { class: 'field', type: 'email', autocomplete: 'off', placeholder: 'name@example.com', 'aria-label': 'Email' });
    const boxes = groupBoxes(groups, []);
    const { note, btn } = submitter('Create invite link', async () => {
      const link = await api.post('/api/invites', {
        name: name.value.trim(), email: email.value.trim(), group_ids: groups.filter((_, i) => boxes[i].get()).map((g) => g.id),
      });
      close();
      showLink(ctx, 'Invite link', 'Send this link yourself.', link);
      await draw();
    });
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name), h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('div', null, h('span', { class: 'label' }, 'Groups'), boxes.map((b) => b.el)), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

function userDialog(ctx, p, groups, draw) {
  dialog(ctx, { title: p.name, desc: p.invited ? 'Invited, hasn’t joined yet.' : p.email }, (close) => {
    const name = h('input', { class: 'field', value: p.name, 'aria-label': 'Name' });
    const email = h('input', { class: 'field', type: 'email', value: p.email, 'aria-label': 'Email' });
    const boxes = groupBoxes(groups, p.groups.map((g) => g.id));
    const { note, btn } = submitter('Save', async () => {
      await api.patch('/api/users/' + p.id, { name: name.value.trim(), email: email.value.trim(), group_ids: groups.filter((_, i) => boxes[i].get()).map((g) => g.id) });
      close();
      await draw();
    });
    const link = h('button', { type: 'button', class: 'btn small' }, 'Recovery link');
    link.addEventListener('click', () => busy(link, async () => {
      try {
        const l = await api.post(`/api/users/${p.id}/passkey-link`);
        close();
        showLink(ctx, `Recovery link for ${p.name}`, 'Send this link yourself. It lets them add a passkey and set up a new authenticator.', l);
      } catch (e) { note.replaceChildren(notice(e.message)); }
    }));
    const remove = h('button', { type: 'button', class: 'btn ghost danger push', onclick: () => {
      close();
      confirmDialog(ctx, { title: p.invited ? `Cancel the invite for ${p.name}?` : `Remove ${p.name}?`, desc: p.invited ? 'The link stops working.' : 'They lose access at once. Their documents stay.', label: p.invited ? 'Cancel invite' : 'Remove access' },
        async () => { await api.del('/api/users/' + p.id); await draw(); });
    } }, p.invited ? 'Cancel invite' : 'Remove access');
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name), h('label', null, h('span', { class: 'label' }, 'Email'), email),
        h('div', null, h('span', { class: 'label' }, 'Groups'), boxes.map((b) => b.el)), link,
        h('p', { class: 'hint' }, 'Lets them add a passkey and set up a new authenticator.'), note],
      foot: [remove, h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

function groupList(ctx, groups, collections, draw) {
  return h('div', null, groups.map((g) => sgroup(g.name,
    `${plural(g.members, 'member', 'members')} · sees ${g.all_collections ? 'all collections' : (g.collections.map((x) => x.name).join(', ') || 'no collections')}`,
    h('div', { class: 'perm-badges' }, Object.keys(PERM_LABELS).map((p) => h('span', { class: ['badge', g.perms.includes(p) ? 'accent' : 'off'] }, PERM_LABELS[p]))),
    h('button', { type: 'button', class: 'btn small', onclick: () => groupDialog(ctx, g, collections, draw) }, 'Edit'))));
}

function groupDialog(ctx, g, collections, draw) {
  dialog(ctx, { title: g ? `Group: ${g.name}` : 'New group', wide: true }, (close) => {
    const name = h('input', { class: 'field', value: g ? g.name : '', 'aria-label': 'Name' });
    const perms = Object.keys(PERM_LABELS).map((p) => checkbox(PERM_LABELS[p], '', g ? g.perms.includes(p) : p === 'view'));
    let all = g ? g.all_collections : false;
    const picks = collections.map((x) => checkbox(x.name, '', g ? g.collections.some((y) => y.id === x.id) : false));
    const list = h('div', { class: 'perm-grid', hidden: all }, picks.map((b) => b.el));
    const scope = seg([['all', 'All collections'], ['some', 'Only these']], all ? 'all' : 'some', 'Collections', (v) => { all = v === 'all'; list.hidden = all; });
    const { note, btn } = submitter(g ? 'Save' : 'Create group', async () => {
      const body = {
        name: name.value.trim(), perms: Object.keys(PERM_LABELS).filter((_, i) => perms[i].get()), all_collections: all,
        collection_ids: all ? [] : collections.filter((_, i) => picks[i].get()).map((x) => x.id),
      };
      if (g) await api.patch('/api/groups/' + g.id, body); else await api.post('/api/groups', body);
      close();
      await draw();
    });
    const del = g && h('button', { type: 'button', class: 'btn ghost danger push', onclick: () => {
      close();
      confirmDialog(ctx, { title: `Delete “${g.name}”?`, desc: g.members ? `${plural(g.members, 'person is', 'people are')} in it. Move them to another group first.` : 'No one is in it.', label: 'Delete group' },
        async () => { await api.del('/api/groups/' + g.id); await draw(); });
    } }, 'Delete');
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'Name'), name),
        h('div', null, h('span', { class: 'label' }, 'Allows'), h('div', { class: 'perm-grid' }, perms.map((b) => b.el))),
        h('div', null, h('span', { class: 'label' }, 'Sees'), scope, list), note],
      foot: [del, h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}
