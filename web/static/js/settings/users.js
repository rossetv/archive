import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { when, midSentence, plural, holdHere, sgroup, head, seg, checkbox, notice, failed, dialog, submitter, leaveRows, confirmDialog, showLink, permBadges, PERM_LABELS } from './ui.js';

let usersTab = 'people';
// Draws the list of the Users page opened last.
let redraw;

// A link is shown once: one that arrives after its place has gone must not be dropped in silence.
function notShown(ctx, who, button) {
  ctx.toast(`The link for ${who} wasn’t shown. Use ${button} under Users and groups.`, { kind: 'bad', sticky: true, dismiss: () => {} });
  redraw();
}

export async function users(c, ctx) {
  const tabs = () => h('div', { class: 'tabs', role: 'tablist' }, [['people', 'People'], ['groups', 'Groups']].map(([k, l]) => h('button', {
    type: 'button', role: 'tab', 'aria-selected': String(usersTab === k), onclick: (e) => {
      usersTab = k;
      for (const tab of e.currentTarget.parentNode.children) tab.setAttribute('aria-selected', String(tab === e.currentTarget));
      holdHere();
      leaveRows(c);
      // The header's button is the left tab's too.
      const add = c.querySelector('.page-head button');
      if (add) add.disabled = true;
      draw();
    },
  }, l)));
  const top = (action) => head('Users and groups', 'A person sees only the collections their groups see, and can do only what their groups allow.', action);
  let drawn = 0;
  const draw = async () => {
    const mine = ++drawn;
    let data;
    try {
      data = await Promise.all([api.get('/api/users'), api.get('/api/groups'), api.get('/api/invites')]);
    } catch (e) {
      if (mine !== drawn) return;
      c.replaceChildren(top(), tabs(), failed(e, draw));
      return;
    }
    if (mine !== drawn) return;
    const [{ users: people }, { groups, collections = [] }, { invites }] = data;
    const all = { people, groups, collections, invites, draw };
    const action = usersTab === 'people'
      ? h('button', { type: 'button', class: 'btn primary', onclick: () => inviteDialog(ctx, all) }, icon('plus', 's'), 'Invite')
      : h('button', { type: 'button', class: 'btn primary', onclick: () => groupDialog(ctx, null, all) }, icon('plus', 's'), 'New group');
    c.replaceChildren(top(action), tabs(), ...(usersTab === 'people' ? [peopleTable(ctx, all), inviteList(ctx, all)] : [groupList(ctx, all)]));
  };
  redraw = draw;
  await draw();
}

const SIGNIN_LABELS = { passkey: 'Passkey', password: 'Password + code', none: 'Gateway', needs_setup: 'Password, code lost', needs_link: 'Needs a new link' };

const sees = (g) => (g.all_collections ? 'all collections' : g.collections.map((x) => x.name).join(', ') || 'no collections');

// Whether a group gives something the signed-in person does not have, so they may not give or change it.
function beyond(ctx, g, collections) {
  return g.perms.some((p) => !ctx.can(p)) || (g.all_collections ? !ctx.me().all_collections : g.collections.some((x) => !collections.some((y) => y.id === x.id)));
}

// A change to who holds what can end invites that are still waiting, and leave a group made for one empty.
function sayEnded(ctx, answer) {
  const n = answer && answer.invites_ended;
  const gone = answer && answer.groups_deleted;
  const said = [
    gone && `${gone.map((g) => `“${g}”`).join(', ')}, made for their invite, had nobody left and ${gone.length === 1 ? 'is' : 'are'} deleted.`,
    n && `${plural(n, 'unused invite', 'unused invites')} ended. Renew the link to send a new one.`,
  ].filter(Boolean);
  if (said.length) ctx.toast(said.join(' '));
}

// Behind a gateway the link alone does not let anybody in.
const sendIt = (ctx) => (ctx.me().mode === 'sso' ? 'Send this link yourself. Your gateway must also let them in.' : 'Send this link yourself.');

// Saves a change to what people hold. Where it ends a way to sign in, that is asked first; `saved` runs once it is made.
async function saveAccess(ctx, path, body, close, saved) {
  const page = document.querySelector('.spage');
  try {
    await saved(await api.patch(path, body));
  } catch (e) {
    if (!e.newSignIn || !page.isConnected) throw e;
    close();
    confirmDialog(ctx, { title: 'Ask for a new way to sign in?', desc: e.message, label: 'Save and sign them out' },
      async () => { await saved(await api.patch(path, { ...body, end_sign_in: true })); });
  }
}

const badges = (list) => h('div', { class: 'row-flex' }, list.map((g) => h('span', { class: 'badge' }, g.name)));

function peopleTable(ctx, all) {
  return h('div', { class: 'card' }, h('table', { class: 'tbl people-tbl' },
    h('thead', null, h('tr', null, h('th', null, 'Person'), h('th', null, 'Groups'), h('th', { class: 'hide-phone' }, 'Signs in with'), h('th', { class: 'hide-phone' }, 'Last seen'))),
    h('tbody', null, all.people.map((p) => {
      const invited = () => h('span', { class: 'badge tiny accent' }, ctx.me().mode === 'sso' ? 'Not signed in yet' : 'Invited');
      const open = () => userDialog(ctx, p, all);
      return h('tr', { class: 'clickable', tabindex: '0', onclick: open, onkeydown: (e) => { if (e.key === 'Enter') open(); } },
        h('td', null, h('div', { class: 'row-flex nowrap' }, h('span', { class: 'avatar small' }, p.initials),
          h('div', { class: 'grow' }, h('div', null, p.name), h('div', { class: 'fn t3' }, p.email),
            // Phones hide the column that says so.
            p.invited && h('div', { class: 'phone-only' }, invited()),
            ['needs_setup', 'needs_link'].includes(p.signin) && h('div', { class: 'fn t2' }, 'Needs a recovery link to sign in again')))),
        h('td', null, badges(p.groups)),
        h('td', { class: 'hide-phone t2' }, p.invited ? invited() : SIGNIN_LABELS[p.signin] || p.signin),
        h('td', { class: 'hide-phone t2' }, p.last_seen_at ? when(p.last_seen_at) : '—'));
    }))));
}

function inviteList(ctx, { groups, collections, invites, draw }) {
  if (!invites.length) return '';
  return sgroup('Invites not used yet', 'Each link works once. If one was lost, renew it to get a new one.', invites.map((i) => {
    const who = i.name || i.email;
    const locked = i.groups.some((x) => groups.some((g) => g.id === x.id && beyond(ctx, g, collections)));
    const renew = h('button', { type: 'button', class: 'btn small', 'aria-label': `Renew the invite for ${who}` }, 'Renew link');
    renew.addEventListener('click', () => busy(renew, async () => {
      const page = renew.closest('.spage');
      try {
        const link = await api.post(`/api/invites/${i.id}/renew`);
        if (!page.isConnected) return notShown(ctx, who, 'Renew link');
        showLink(ctx, `New invite link for ${who}`, `${sendIt(ctx)} The old one no longer works.`, link);
        await draw();
      } catch (e) {
        if (!e.unanswered) return ctx.toast(e.message, { kind: 'bad' });
        ctx.toast(`No answer came back. The old link for ${who} may have stopped working: press Renew link again.`, { kind: 'bad', sticky: true, dismiss: () => {} });
        // A renewed invite is a new one, which the old button does not name.
        holdHere();
        redraw();
      }
    }));
    const cancel = h('button', { type: 'button', class: 'btn small ghost danger', 'aria-label': `Cancel the invite for ${who}`, onclick: () => {
      confirmDialog(ctx, { title: `Cancel the invite for ${who}?`, desc: 'The link stops working.', label: 'Cancel invite', keep: 'Keep it' },
        async () => { await api.del('/api/invites/' + i.id); await draw(); });
    } }, 'Cancel invite');
    return h('div', { class: 'invite-row' },
      h('div', { class: 'grow' }, h('div', null, who), i.name && h('div', { class: 'fn t3' }, i.email), badges(i.groups),
        h('div', { class: 'fn t2' }, i.ended ? `Ended: a group in it now gives more than when it was sent.${locked ? '' : ' Renew it to send a new link.'}` : `Expires ${midSentence(i.expires_at)}`),
        locked && h('div', { class: 'fn t2' }, 'It gives more than you have, so only someone who has as much can renew or cancel it.')),
      !locked && h('div', { class: 'row-flex' }, renew, cancel));
  }));
}

const groupBoxes = (groups, picked) => groups.map((g) => ({ id: g.id, ...checkbox(g.name, `Sees ${sees(g)}`, picked.includes(g.id)) }));
const ticked = (boxes) => boxes.filter((b) => b.get()).map((b) => b.id);
const boxList = (label, boxes, hint, cls) => (boxes.length ? h('div', null, h('span', { class: 'label' }, label), h('div', { class: cls }, boxes.map((b) => b.el)), hint && h('p', { class: 'hint' }, hint)) : '');
const field = (label, input) => h('label', null, h('span', { class: 'label' }, label), input);

// Each person picked for by collection gets a group of their own, under a name no other group has.
function ownGroupName(groups, who) {
  const taken = new Set(groups.map((g) => g.name.toLowerCase()));
  let name = `Shared with ${who}`;
  for (let n = 2; taken.has(name.toLowerCase()); n++) name = `Shared with ${who} ${n}`;
  return name;
}

function inviteDialog(ctx, { groups, collections, draw }) {
  const desc = ctx.me().mode === 'sso' ? 'They get a one-time link to join, and sign in through your gateway.' : 'They get a one-time link to set up their own passkey or password.';
  dialog(ctx, { title: 'Invite someone', desc, wide: true }, (close) => {
    const name = h('input', { class: 'field', autocomplete: 'off', 'aria-label': 'Name' });
    const email = h('input', { class: 'field', type: 'email', autocomplete: 'off', placeholder: 'name@example.com', 'aria-label': 'Email' });
    const boxes = groupBoxes(groups.filter((g) => !beyond(ctx, g, collections)), []);
    const picks = ctx.can('view') ? collections.map((x) => ({ id: x.id, ...checkbox(x.name, '', false) })) : [];
    // The group made for this invite, kept while an invite that got no answer may be using it.
    let made;
    const { note, btn } = submitter('Create invite link', async () => {
      const page = document.querySelector('.spage');
      const who = name.value.trim() || email.value.trim();
      const only = ticked(picks);
      const madeFor = JSON.stringify([who, only]);
      // Read on every press: a group may have changed since, or be there although its answer was lost.
      const now = only.length ? (await api.get('/api/groups')).groups : [];
      // The mark goes with any edit, after which the group may give other than what is ticked.
      let own = only.length && made?.madeFor === madeFor && now.some((g) => g.id === made.id && g.for_invite) ? made : null;
      const fresh = only.length > 0 && !own;
      if (fresh) {
        const group = await api.post('/api/groups', { name: ownGroupName(now, who), perms: ['view'], all_collections: false, collection_ids: only, for_invite: true })
          // Whatever became of the group, the invite was never sent.
          .catch((e) => { throw Object.assign(e, { unanswered: false }); });
        own = made = { id: group.id, madeFor };
      }
      let link;
      try {
        link = await api.post('/api/invites', { name: name.value.trim(), email: email.value.trim(), group_ids: [...ticked(boxes), ...(own ? [own.id] : [])] });
      } catch (e) {
        // An invite that may exist keeps the group made for it.
        if (e.unanswered) {
          e.advice = 'If the invite was made, its link wasn’t shown: use Renew link under Users and groups.';
          redraw();
        } else {
          made = null;
          // One kept from an earlier press may belong to the invite made then.
          if (fresh) await api.del('/api/groups/' + own.id).catch(() => {});
        }
        throw e;
      }
      close();
      if (!page.isConnected) {
        notShown(ctx, who, 'Renew link');
        // Told already, so the dialog gone with the page says no more.
        return true;
      }
      showLink(ctx, 'Invite link', sendIt(ctx), link);
      await draw();
    });
    return {
      body: [field('Name', name), field('Email', email),
        boxList('Groups', boxes, 'With no group and nothing ticked to see, they can sign in but see nothing.'),
        boxList(boxes.length ? 'Or only these collections' : 'Only these collections', picks, 'They can read the documents in these. A group is made for them, which you can change later.', 'perm-grid'), note],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
  }).panel.classList.add('people-dialog');
}

// What goes with a person, said before the button that removes them.
function goesWith(ctx, p, groups, invites) {
  // Only someone who may manage settings is told the addresses.
  const mail = !ctx.can('manage_settings') ? 'Any address allowed to email files in as them is taken off the list, and mail from it is then held.'
    : p.senders && `Mail from ${p.senders.join(', ')} is no longer filed as theirs: it is held.`;
  const sent = invites.filter((i) => i.by === p.id && !i.ended).map((i) => i.name || i.email);
  const links = sent.length && `${sent.length === 1 ? 'The invite' : 'The invites'} they sent to ${sent.join(', ')} ${sent.length === 1 ? 'stops' : 'stop'} working until renewed.`;
  const own = groups.filter((g) => g.for_invite && g.members === 1 && p.groups.some((x) => x.id === g.id)
    && !invites.some((i) => i.groups.some((x) => x.id === g.id)));
  const made = own.length && `${own.map((g) => `“${g.name}”`).join(', ')}, made when they were invited, ${own.length === 1 ? 'is' : 'are'} deleted too.`;
  return [mail, links, made].filter(Boolean);
}

function userDialog(ctx, p, { groups, collections, invites, draw }) {
  const who = p.name || p.email;
  const more = p.groups.some((mine) => groups.some((g) => g.id === mine.id && beyond(ctx, g, collections)));
  // Behind a gateway there is no link to cancel: they are removed like anybody else.
  const linked = p.invited && ctx.me().mode !== 'sso';
  const waiting = linked ? `${p.email}. Invited, hasn’t joined yet.` : `${p.email}. Not signed in yet.`;
  dialog(ctx, { title: who, desc: p.invited ? waiting : p.email }, (close) => {
    if (more) {
      return {
        body: [badges(p.groups), h('p', { class: 'hint' }, 'They have more than you do, so only someone who has as much can change or remove them.')],
        foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Done')],
      };
    }
    const name = h('input', { class: 'field', value: p.name, 'aria-label': 'Name' });
    const boxes = groupBoxes(groups.filter((g) => !beyond(ctx, g, collections)), p.groups.map((g) => g.id));
    const { note, btn } = submitter('Save', async () => {
      await saveAccess(ctx, '/api/users/' + p.id, { name: name.value.trim(), email: p.email, group_ids: ticked(boxes), version: p.version }, close, async (answer) => {
        sayEnded(ctx, answer);
        // Your own name and permissions show all over the app.
        if (p.id === ctx.me().user.id) await ctx.refreshMe();
        close();
        await draw();
      });
    }, { reload: () => { close(); draw(); } });
    const link = h('button', { type: 'button', class: 'btn small' }, 'Recovery link');
    link.addEventListener('click', () => busy(link, async () => {
      try {
        const l = await api.post(`/api/users/${p.id}/passkey-link`);
        // Dismissed, or its page left: nothing more is opened.
        if (!link.isConnected || link.closest('.leaving')) return notShown(ctx, who, 'Recovery link');
        close();
        showLink(ctx, `Recovery link for ${who}`, 'Send this link yourself. For a lost passkey or authenticator, or a forgotten password: it lets them add a passkey, set up a new authenticator and set a new password.', l);
      } catch (e) {
        note.replaceChildren(notice(e.message));
        note.scrollIntoView({ block: 'center' });
      }
    }));
    const remove = h('button', { type: 'button', class: 'btn danger', onclick: () => {
      close();
      confirmDialog(ctx, {
        title: linked ? `Cancel the invite for ${who}?` : `Remove ${who}?`,
        desc: [linked ? 'The link stops working.' : 'They lose access at once. Their documents stay. Rules on the Collections page about what they add stop applying.',
          ...goesWith(ctx, p, groups, invites)].join(' '),
        label: linked ? 'Cancel invite' : 'Remove access',
        keep: linked ? 'Keep it' : 'Cancel',
      }, async () => { sayEnded(ctx, await api.del('/api/users/' + p.id)); await draw(); });
    } }, linked ? 'Cancel invite' : 'Remove access');
    return {
      body: [h('div', null, field('Name', name), h('p', { class: 'hint' }, 'The email address can’t be changed. A new one needs a new invite.')),
        boxList('Groups', boxes), link,
        h('p', { class: 'hint' }, p.signin === 'needs_link' ? 'Their way to sign in has ended. Make this link and send it to them, so that they can set up a new one.'
          : 'For a lost passkey or authenticator, or a forgotten password.'), note, remove],
      // "Cancel" near "Cancel invite" would not say which of the two it does.
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, linked ? 'Close' : 'Cancel'), btn],
    };
  }).panel.classList.add('people-dialog');
}

function groupList(ctx, all) {
  return h('div', { class: 'group-list' }, all.groups.map((g) => {
    const locked = beyond(ctx, g, all.collections);
    return sgroup(g.name, `${plural(g.members, 'member', 'members')} · sees ${sees(g)}`,
      [h('div', { class: 'perm-badges' }, permBadges(g.perms)),
        locked && h('p', { class: 'hint group-locked' }, 'This group gives more than you have, so only someone who has as much can change it.')],
      !locked && h('button', { type: 'button', class: 'btn small', 'aria-label': `Edit ${g.name}`, onclick: () => groupDialog(ctx, g, all) }, 'Edit'));
  }));
}

function deleteGroup(ctx, g, { invites, draw }) {
  const title = `Delete “${g.name}”?`;
  if (g.members) {
    dialog(ctx, { title, desc: `${plural(g.members, 'person is', 'people are')} in it. Move them to another group first.` },
      (close) => ({ foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Done')] }));
    return;
  }
  const waiting = invites.filter((i) => i.groups.some((x) => x.id === g.id)).length;
  confirmDialog(ctx, { title, desc: waiting ? `No one is in it. ${plural(waiting, 'unused invite includes', 'unused invites include')} it and will no longer give it.` : 'No one is in it.', label: 'Delete group' },
    async () => { sayEnded(ctx, await api.del('/api/groups/' + g.id)); await draw(); });
}

// A group offered here holds nothing the signed-in person lacks, so filtering the choices to theirs drops nothing.
function groupDialog(ctx, g, everything) {
  const { collections, draw } = everything;
  dialog(ctx, { title: g ? `Group: ${g.name}` : 'New group', wide: true }, (close) => {
    const name = h('input', { class: 'field', value: g ? g.name : '', 'aria-label': 'Name' });
    const allowed = Object.keys(PERM_LABELS).filter((p) => ctx.can(p));
    const perms = allowed.map((p) => checkbox(PERM_LABELS[p], '', g ? g.perms.includes(p) : p === 'view'));
    let all = g ? g.all_collections : false;
    const picks = collections.map((x) => checkbox(x.name, '', g ? g.collections.some((y) => y.id === x.id) : false));
    const list = h('div', { class: 'perm-grid', hidden: all }, picks.map((b) => b.el));
    const scope = ctx.me().all_collections && seg([['all', 'All collections'], ['some', 'Only these']], all ? 'all' : 'some', 'Collections', (v) => { all = v === 'all'; list.hidden = all; });
    const { note, btn } = submitter(g ? 'Save' : 'Create group', async () => {
      const body = {
        name: name.value.trim(), perms: allowed.filter((_, i) => perms[i].get()), all_collections: all,
        collection_ids: all ? [] : collections.filter((_, i) => picks[i].get()).map((x) => x.id),
      };
      const saved = async (answer) => { sayEnded(ctx, answer); close(); await draw(); };
      if (g) await saveAccess(ctx, '/api/groups/' + g.id, { ...body, version: g.version }, close, saved);
      else {
        await saved(await api.post('/api/groups', body).catch((e) => {
          // A name taken may be by a group the list does not show yet.
          if (e.status === 409) draw();
          throw e;
        }));
      }
    }, { creates: g ? undefined : () => name.value.trim(), reload: () => { close(); draw(); } });
    const del = g && h('button', { type: 'button', class: 'btn danger', onclick: () => { close(); deleteGroup(ctx, g, everything); } }, 'Delete');
    return {
      body: [field('Name', name),
        h('div', null, h('span', { class: 'label' }, 'Allows'), h('div', { class: 'perm-grid' }, perms.map((b) => b.el))),
        h('div', null, h('span', { class: 'label' }, 'Sees'), scope, list), note, del],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
  }).panel.classList.add('people-dialog');
}
