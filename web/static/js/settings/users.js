// People: the tile's faces, and the panel with a person, an invitation or a group. What a chip saves is saved by the
// press, so what a change would cost is worked out here first and asked about. The server has the last word.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { face, folder, inviteFace, others } from '../art.js';
import { askLeave, dialog, midSentence, plural, submitter } from './ui.js';
import { button, choice, copyButton, folderPicker, nameField, part, quiet, tileHead } from './parts.js';
import { shortName } from '../names.js';
import * as reads from './reads.js';
import { saveNow } from './save.js';

const CAN = {
  view: 'Read documents', download: 'Download them', upload: 'Add new ones', edit: 'Change details', trash: 'Throw away',
  restore: 'Put back from Trash', empty_trash: 'Empty the Trash', manage_settings: 'Change settings', manage_users: 'Manage people',
};
const SIGNS = { passkey: 'Signs in with a passkey', password: 'Signs in with a password and a code', none: 'Signs in through your gateway' };
const NEEDS_LINK = ['needs_link', 'needs_setup'];

const whole = (p) => p.name || p.email;
// all: the users and invitations, among which a first name may be shared.
const short = (p, all) => shortName(whole(p), all.map(whole));
const andList = (list) => (list.length > 1 ? `${list.slice(0, -1).join(', ')} and ${list.at(-1)}` : list[0]);
const quoted = (names) => names.map((g) => `“${g}”`).join(', ');
// An invitation is shown like a person who is not one yet. Its number is not a person's.
const asPerson = (i) => ({ id: i.id, name: i.name || i.email, email: i.email, invited: true });
const art = (x, size, opts) => face({ id: x.id, name: whole(x), initials: x.initials, invited: x.invited }, size, opts);

// You first, then whoever was here last.
const inOrder = (users, me) => [...users].sort((a, b) => (b.id === me) - (a.id === me) || String(b.last_seen_at || '').localeCompare(String(a.last_seen_at || '')));

/* ---------- what somebody holds ---------- */

// What the groups of these numbers give together. A collection this person is not told of has the number 0.
function holds(groups, ids) {
  const mine = groups.filter((g) => ids.includes(g.id));
  return {
    perms: new Set(mine.flatMap((g) => g.perms)),
    all: mine.some((g) => g.all_collections),
    cols: new Set(mine.flatMap((g) => g.collections.map((c) => c.id))),
  };
}
// Whether someone holding this holds all that the group gives.
const covers = (held, g) => g.perms.every((x) => held.perms.has(x)) && (held.all || (!g.all_collections && g.collections.every((c) => held.cols.has(c.id))));
const idsOf = (p) => p.groups.map((g) => g.id);

// The server's rule: an invitation ends when whoever made it no longer manages people or no longer holds all that
// its groups give. One that names no maker ends when a group of it comes to give more.
function makerStillMay(state, invite) {
  if (!invite.by) return true;
  const maker = state.users.find((u) => u.id === invite.by);
  if (!maker) return false;
  const held = holds(state.groups, idsOf(maker));
  return held.perms.has('manage_users') && invite.groups.every((x) => {
    const g = state.groups.find((y) => y.id === x.id);
    return !g || covers(held, g);
  });
}

// What a change to somebody's groups, or to a group, would cost: what it takes from `me`, the invitations it ends
// and the groups it deletes. Only what can be worked out here: the server may end more.
function costs(state, me, change) {
  const after = { users: state.users, groups: state.groups };
  let gone = [];
  let gained = null;
  if (change.user) {
    const { user, ids } = change;
    after.users = state.users.map((u) => (u.id === user ? { ...u, groups: ids.map((id) => ({ id })) } : u));
    const left = idsOf(state.users.find((u) => u.id === user)).filter((id) => !ids.includes(id));
    gone = state.groups.filter((g) => left.includes(g.id) && g.for_invite && g.members <= 1
      && !state.invites.some((i) => i.groups.some((x) => x.id === g.id)));
  } else {
    const before = state.groups.find((g) => g.id === change.group.id);
    after.groups = state.groups.map((g) => (g.id === before.id ? change.group : g));
    const was = holds([before], [before.id]);
    if (!covers(was, change.group)) gained = before.id;
  }
  const ends = state.invites.filter((i) => !i.ended && ((makerStillMay(state, i) && !makerStillMay(after, i))
    || (!i.by && i.groups.some((x) => x.id === gained))));
  const mine = (s) => holds(s.groups, idsOf(s.users.find((u) => u.id === me) || { groups: [] }));
  const was = mine(state);
  const now = mine(after);
  return {
    perms: [...was.perms].filter((x) => !now.perms.has(x)),
    allCollections: was.all && !now.all,
    collections: was.all || now.all ? [] : [...was.cols].filter((id) => !now.cols.has(id)),
    ends, gone,
  };
}

// The question's words, or null when the change costs nobody anything.
function toll(cost, collections) {
  const lines = [];
  if (cost.perms.length) lines.push(`You will no longer be allowed to: ${cost.perms.map((x) => CAN[x].toLowerCase()).join(', ')}.`);
  if (cost.allCollections) lines.push('You will stop seeing every collection, so ones made later stay closed to you.');
  if (cost.collections.length) {
    const names = cost.collections.map((id) => collections.find((c) => c.id === id)?.name || 'another collection');
    lines.push(`You will no longer be able to open: ${names.join(', ')}.`);
  }
  if (cost.ends.length) {
    const who = andList(cost.ends.map((i) => i.name || i.email));
    lines.push(`Among what it ends: ${cost.ends.length === 1 ? `the invitation waiting for ${who}, which then needs` : `the invitations waiting for ${who}, which then need`} a new link.`);
  }
  if (cost.gone.length) lines.push(`${quoted(cost.gone.map((g) => g.name))}, made for an invitation, ${cost.gone.length === 1 ? 'is' : 'are'} deleted.`);
  if (!lines.length) return null;
  const title = cost.perms.length || cost.allCollections || cost.collections.length ? 'Take this from yourself?'
    : cost.ends.length ? 'End a waiting invitation?' : 'Delete the group made for an invitation?';
  return { title, text: lines.join(' ') };
}

// What the server says it ended or deleted on the way.
function ended(answer) {
  const gone = answer?.groups_deleted;
  return [
    gone && `${quoted(gone)}, made for their invite, had nobody left and ${gone.length === 1 ? 'is' : 'are'} deleted.`,
    answer?.invites_ended && `${plural(answer.invites_ended, 'unused invite', 'unused invites')} ended. Renew the link to send a new one.`,
  ].filter(Boolean).join(' ');
}

/* ---------- the tile ---------- */

export const tile = {
  open: 'Open People',
  load: () => Promise.all([reads.users(), reads.invites()]).then(([{ users }, { invites }]) => ({ users, invites })),
  draw({ users, invites }, { ctx, open }) {
    const faces = [...inOrder(users, ctx.me().user.id).map((u) => ({ who: String(u.id), p: u })),
      ...invites.map((i) => ({ who: `invite-${i.id}`, p: asPerson(i) }))];
    const many = faces.length > 4;
    const who = (label, press, picture, name) => h('button', { type: 'button', class: 'who', 'aria-label': label, onclick: press }, picture, h('span', null, name));
    const everyone = [...users, ...invites];
    const here = users.filter((u) => !u.invited).length;
    const waiting = [...users.filter((u) => u.invited), ...invites];
    const notYet = waiting.length > 2 ? ` · ${waiting.length} haven’t joined yet`
      : waiting.length ? ` · ${waiting.map((p) => short(p, everyone)).join(' and ')} ${waiting.length > 1 ? 'haven’t' : 'hasn’t'} joined yet` : '';
    return [
      tileHead('People'),
      h('div', { class: 'faces' },
        faces.slice(0, many ? 3 : 4).map((f) => who(`Open ${whole(f.p)}`, () => open(f.who), art(f.p, 'l'), short(f.p, everyone))),
        many && who(`All ${faces.length} people`, () => open(), others(faces.length - 3), 'Everyone'),
        who('Invite someone', () => open('invite'), inviteFace('l'), 'Invite')),
      quiet(here === 1 && !waiting.length ? 'Only you so far' : `${plural(here, 'person', 'people')} here${notYet}`),
    ];
  },
};

/* ---------- the panel ---------- */

export const panel = {
  title: 'People', width: 1080, height: 730, styles: ['users'],
  fill,
};

// Saves under way, which go on although their panel is closed.
const underway = new Set();

async function load(ctx) {
  const listed = ctx.can('view') || ctx.can('manage_settings');
  const [{ users }, { groups, collections = [] }, { invites }, counted] = await Promise.all([
    reads.users(), reads.groups(), reads.invites(), listed ? reads.collections() : null]);
  const counts = new Map((counted?.collections || []).map((c) => [c.id, c.documents]));
  return { users, groups, invites, collections: collections.map((c) => ({ ...c, documents: counts.get(c.id) })) };
}

async function fill(p, arg) {
  const { ctx } = p;
  const me = ctx.me().user.id;
  const sso = ctx.me().mode === 'sso';
  // What the server last said, and the same with every press on top that is not saved yet: that is what is shown.
  let last = await load(ctx);
  let state;
  // Changes made here, so that a list read before one of them does not come over it.
  let changes = 0;
  // Such presses, by resource, in their order: { change, own }. A change says what is wanted, such as this folder open,
  // so it can be made on any copy and more than once. own: it takes something from the person signed in.
  const wishes = new Map();
  // The folders a group opened when it last opened only some, for when "Everything" is taken back.
  const had = new Map();
  const wished = (kind, x) => {
    const copy = structuredClone(x);
    if (copy.all_collections) copy.before = had.get(x.id);
    for (const w of wishes.get(`${kind}/${x.id}`) || []) w.change(copy);
    return copy;
  };
  function take(next = last) {
    last = next;
    for (const g of last.groups) if (!g.all_collections) had.set(g.id, g.collections);
    state = { ...last, users: last.users.map((u) => wished('user', u)), groups: last.groups.map((g) => wished('group', g)) };
  }
  take();
  // What a save has answered.
  function answered(resource, answer) {
    changes += 1;
    const [kind, id] = resource.split('/');
    const list = `${kind}s`;
    take(answer.name ? { ...last, [list]: last[list].map((x) => (x.id === Number(id) ? answer : x)) } : last);
  }

  const groupOf = (id) => state.groups.find((g) => g.id === id);
  // Whether a group gives something the signed-in person does not have, so they may not give or change it.
  const beyond = (g) => !g || g.perms.some((x) => !ctx.can(x))
    || (g.all_collections ? !ctx.me().all_collections : g.collections.some((x) => !state.collections.some((c) => c.id === x.id)));

  const people = () => [...inOrder(state.users, me).map((u) => ({ key: String(u.id), user: u, p: u })),
    ...state.invites.map((i) => ({ key: `invite-${i.id}`, invite: i, p: asPerson(i) }))];
  const first = (p) => short(p, [...state.users, ...state.invites]);
  const known = (key) => key === 'invite' || people().some((x) => x.key === key);
  const usual = () => (people().find((x) => x.user && x.user.id !== me && !x.user.invited) || people()[0]).key;

  let view = arg === 'groups' ? 'groups' : 'people';
  let who = known(arg) ? arg : usual();
  let chosen = state.groups[0]?.id;
  let link = null; // shown once: kept only while the face it was made for stays chosen
  let told = ''; // what a change ended, under the group
  let asking = null;
  // A group that opens everything, being narrowed: nothing is saved until a folder is pressed.
  let narrowing = null;
  let sought = '';
  // The new-group form, or the invitation form.
  let form = null;
  let making = false;

  const address = () => p.at(`#/settings/users${view === 'groups' ? '/groups' : who ? `/${who}` : ''}`);

  const notShown = (name, label) => ctx.toast(`The link for ${name} wasn’t shown. Use ${label} under People.`, { kind: 'bad', sticky: true, dismiss: () => {} });

  // A link that goes before it was ever on the screen is told of.
  const dropLink = () => {
    if (link && !link.seen) notShown(link.name, link.label);
    link = null;
  };
  p.onClose(dropLink);

  // What was typed in a form is asked about before it goes.
  let keepEditing; // answers the question below as "Keep editing" does
  async function mayDrop() {
    if (!form?.typed()) return true;
    // An invitation on its way may be made while this is asked, and the form is then gone.
    const { el } = form;
    const { answer, stay } = askLeave(p.ctx, 'What you typed here is not saved.', undefined, { foot: true });
    keepEditing = stay;
    const yes = await answer;
    if (yes) p.clean(el);
    return yes;
  }
  const dropForm = () => { if (form) p.clean(form.el); form = null; making = false; };
  p.dirty(() => Boolean(form?.el.isConnected && form.typed()));
  // A press that got no answer is forgotten with the panel.
  p.dirty(() => doubted.size > 0);

  /* ----- questions ----- */

  function ask(at, { title, text, yes, kind = 'primary', act, leave }) {
    let said = false;
    asking = dialog(p.ctx, {
      title, desc: text, at, onClose: () => {
        asking = null;
        if (!said) leave?.();
        queueMicrotask(askNext);
      },
    }, (close) => ({
      body: [],
      foot: [button('Keep it as it was', close), button(yes, () => { said = true; close(); act(); }, kind)],
    }));
  }

  // Questions about signing somebody out wait for whatever question stands, or each would drop the one before it.
  const owed = [];
  function askNext() {
    while (!asking && p.open && owed.length) owed.shift()();
  }

  // A button that asks in its own place first. The question stands among what is drawn, so nothing is drawn anew until
  // it is answered.
  function sure(label, { title, desc, yes, keep = 'Cancel' }, act) {
    const el = button(label, () => {
      // Safari leaves a pressed button unfocused, and the keyboard goes back to whatever had it.
      el.focus({ preventScroll: true });
      asking = dialog(p.ctx, { title, desc, at: el, onClose: () => { asking = null; drawAll(); queueMicrotask(askNext); } }, (close) => {
        const { note, btn } = submitter(yes, async () => { await act(); close(); }, { danger: true });
        return { body: [note], foot: [button(keep, close), btn] };
      });
    }, 'ghost small');
    return el;
  }

  /* ----- saving ----- */

  async function again() {
    const mine = changes;
    if (!ctx.can('manage_users')) return;
    const next = await load(ctx).catch(() => null);
    if (!next || !p.open || mine !== changes) return;
    take(next);
    if (view === 'people' && !known(who)) who = usual();
    drawAll();
    return true;
  }

  const spot = h('div', { class: 'sb-spot' });
  const groupSpot = h('div', { class: 'sb-spot' });

  // The places for a reason and for a question, under the chips.
  const PLACES = { user: [spot, h('span', { class: 'sb-spot' })], group: [groupSpot, h('span', { class: 'sb-spot' })] };
  const placesOf = (resource) => PLACES[resource.split('/')[0]];

  // only: the presses to drop, those that were sent. Without it, all of them.
  function unwish(resource, only) {
    wishes.set(resource, only ? (wishes.get(resource) || []).filter((w) => !only.includes(w)) : []);
    doubted.delete(resource);
    showDoubt();
    take();
    drawAll();
  }

  // A press on a person's or a group's chips: the question first where it costs something. change(copy) sets what is
  // wanted, decided from what was on the screen, and never the opposite of what it finds.
  function press(resource, change) {
    // Taken back with its question is what that would have changed.
    asking?.close();
    const [kind, id] = resource.split('/');
    const now = state[`${kind}s`].find((x) => x.id === Number(id));
    if (!now) { drawAll(); return; }
    const next = structuredClone(now);
    change(next);
    if (JSON.stringify(next) === JSON.stringify(now)) { drawAll(); return; }
    const cost = costs(state, me, kind === 'user' ? { user: now.id, ids: idsOf(next) } : { group: next });
    const before = wishes.get(resource) || [];
    const wish = { change, own: cost.perms.length > 0 || cost.allCollections || cost.collections.length > 0 };
    const go = () => {
      wishes.set(resource, [...(wishes.get(resource) || []), wish]);
      told = '';
      take();
      drawAll();
      send(resource);
    };
    const q = toll(cost, state.collections);
    if (!q) { go(); return; }
    // The chips stand as they would be while it is asked.
    wishes.set(resource, [...before, wish]);
    take();
    drawAll();
    wishes.set(resource, before);
    take();
    ask(placesOf(resource)[1], { ...q, yes: 'Make the change', act: go, leave: drawAll });
  }

  const going = new Set();
  const doubted = new Set(); // no answer came to their last save
  // The panel's own line about a save gives way to the next one and goes with a name that is saved. This one stands for
  // as long as a press may be unsaved and is not on its way.
  let doubt = null;
  function showDoubt() {
    doubt?.remove();
    doubt = null;
    const left = [...doubted].filter((x) => !going.has(x));
    if (!left.length || !p.open) return;
    const names = left.map((x) => {
      const [kind, id] = x.split('/');
      const one = state[`${kind}s`].find((y) => y.id === Number(id));
      return one && whole(one);
    }).filter(Boolean);
    const act = (label, fn, kind) => button(label, () => {
      document.getElementById('panel-title')?.focus({ preventScroll: true });
      fn();
    }, kind);
    doubt = h('div', { class: 'notice', role: 'alert' }, icon('warning'),
      h('p', null, h('b', null, 'No answer came back.'), ` What you pressed${names.length ? ` for ${andList(names)}` : ''} may or may not have been saved.`),
      h('div', { class: 'acts' }, act('Try again', () => left.forEach((x) => send(x)), 'small'),
        act('Show what Archive holds', async () => { if (await again()) left.forEach((x) => unwish(x)); }, 'small ghost')));
    p.body.before(doubt);
  }
  p.onClose(() => doubt?.remove());
  // Saves what is wished of one person or group, all of it at once and one request at a time: what is pressed meanwhile
  // goes with the next. only: the wishes that somebody has said yes to signing people out for.
  function send(resource, only) {
    const run = deliver(resource, only);
    underway.add(run);
    const done = () => underway.delete(run);
    run.then(done, done);
    return run;
  }
  async function deliver(resource, only) {
    if (going.has(resource) || !wishes.get(resource)?.length) return;
    going.add(resource);
    showDoubt();
    const [kind] = resource.split('/');
    const [where, at] = placesOf(resource);
    let sent = [];
    let asSent;
    let refused;
    const inDoubt = doubted.has(resource);
    changes += 1;
    try {
      // Whether the last one was made has to be known, or the same wishes would look like somebody else's change.
      if (doubted.has(resource)) {
        try { await reads[`${kind}s`](); } catch {
          if (!p.open) sayClosed('No answer: People. What you pressed may or may not have been saved.');
          return;
        }
      }
      const answer = await saveNow(p, resource, (copy) => {
        sent = only || [...wishes.get(resource) || []];
        if (copy.all_collections) copy.before = had.get(copy.id);
        const was = JSON.stringify(copy);
        for (const w of sent) w.change(copy);
        asSent = copy;
        if (only) copy.end_sign_in = true;
        return JSON.stringify(copy) !== was;
      }, {
        at: where,
        ask: (e) => {
          if (e.unanswered) {
            doubted.add(resource);
            p.changed('users', 'account');
            // Or a name saved next would meet this save as somebody else's.
            again();
            return true;
          }
          doubted.delete(resource);
          // Refused, it is off the screen at once: the line that says so may give way to another.
          // Its line says that it drops yours.
          if (e.stale) { unwish(resource); return false; }
          if (!e.newSignIn) {
            // Said once what was pressed since is saved, which would otherwise take the reason away.
            refused = e;
            // Nothing was sent where what is there now could not be read: then all of it is refused.
            unwish(resource, sent.length ? sent : undefined);
            return true;
          }
          const asked = sent;
          owed.push(() => {
            // Taken back meanwhile, there is nothing left to ask about.
            if (asked.some((w) => wishes.get(resource).includes(w))) {
              ask(at, { title: 'Ask for a new way to sign in?', text: e.message, yes: 'Save and sign them out', act: () => send(resource, asked), leave: () => unwish(resource) });
            }
          });
          askNext();
          return true;
        },
      });
      if (!answer && !refused) return;
      if (answer) {
        doubted.delete(resource);
        wishes.set(resource, (wishes.get(resource) || []).filter((w) => !sent.includes(w)));
        if (asSent.before) had.set(asSent.id, asSent.before);
        answered(resource, answer);
        told = ended(answer) || told;
        drawAll();
        // What this person may see has changed: Settings is drawn anew by it.
        if (sent.some((w) => w.own)) await ctx.refreshMe().catch(() => {});
      }
    } finally {
      going.delete(resource);
      showDoubt();
    }
    if (wishes.get(resource)?.length) await send(resource);
    // A press before a refused one that got no answer may be saved all the same, and the screen was never told. Read
    // before the reason is said, which the drawing would take away.
    else if (p.open && (!refused || inDoubt)) await again();
    if (refused && p.open) p.refuse(`${otherName(resource)}${refused.message}`, where);
    else if (refused) sayClosed(`Not saved: People. ${otherName(resource)}${refused.message}`);
  }

  const sayClosed = (text) => ctx.toast(text, { kind: 'bad', sticky: true, dismiss: () => {} });

  // "Name: " for a reason about a person or group who is no longer the one on show.
  function otherName(resource) {
    const [kind, id] = resource.split('/');
    const shown = kind === 'user' ? view === 'people' && who === id : view === 'groups' && !making && chosen === Number(id);
    const one = !shown && state[`${kind}s`].find((x) => x.id === Number(id));
    return one ? `${whole(one)}: ` : '';
  }

  /* ----- people ----- */

  const findBox = h('input', {
    class: 'field compact find', type: 'search', 'aria-label': 'Find a person',
    oninput: (e) => { sought = e.target.value; drawCrowd(); },
  });
  const crowd = h('div', { class: 'crowd' });

  const status = (x) => {
    if (x.invite) return x.invite.ended ? 'Invite ended' : 'Invited';
    const u = x.user;
    if (NEEDS_LINK.includes(u.signin)) return 'Needs a new link';
    if (u.id === me) return 'You';
    if (u.invited) return 'Invited';
    return u.groups.map((g) => g.name).join(', ') || 'No group';
  };

  function drawCrowd() {
    const all = people();
    const held = crowd.contains(document.activeElement) && document.activeElement.getAttribute('aria-label');
    const word = sought.trim().toLowerCase();
    crowd.classList.toggle('many', all.length > 7);
    if (all.length > 12) {
      findBox.placeholder = `Find in ${all.length} people`;
      if (!findBox.isConnected) crowd.prepend(findBox);
    } else findBox.remove();
    crowd.querySelectorAll('.who').forEach((el) => el.remove());
    crowd.append(...all.filter((x) => !word || whole(x.p).toLowerCase().includes(word)).map((x) => h('button', {
      type: 'button', class: 'who', 'aria-label': `${whole(x.p)}, ${status(x)}`, 'aria-pressed': String(who === x.key), onclick: () => pick(x.key),
    }, art(x.p, 'xl'), h('span', { title: whole(x.p) }, first(x.p)), h('small', null, status(x)))),
    h('button', { type: 'button', class: 'who', 'aria-label': 'Invite someone', 'aria-pressed': String(who === 'invite'), onclick: () => pick('invite') },
      inviteFace('xl'), h('span', null, 'Invite'), h('small', null, 'Someone new')));
    if (held) [...crowd.querySelectorAll('.who')].find((x) => x.getAttribute('aria-label') === held)?.focus({ preventScroll: true });
    if (shownWho !== who) reveal();
  }

  // A face just chosen is brought into the row. Only the row moves, and only when the choice changes: whoever has
  // swiped on is left where they are.
  let shownWho;
  function reveal() {
    const on = crowd.querySelector('[aria-pressed="true"]');
    const row = crowd.getBoundingClientRect();
    if (!on || !row.width) return;
    shownWho = who;
    const at = on.getBoundingClientRect();
    // The panel may still be growing open: measured on the screen, the way to go is as much too short. Rounded away
    // from where it is, since a scroll may drop the fraction.
    const drawn = row.width / crowd.offsetWidth;
    const way = (past, before) => Math.ceil(Math.max(0, past) / drawn) + Math.floor(Math.min(0, before) / drawn);
    crowd.scrollLeft += way(at.right - row.right, at.left - row.left);
    crowd.scrollTop += way(at.bottom - row.bottom, at.top - row.top);
  }

  async function pick(key) {
    if (key === who && !(key === 'invite' && link)) return;
    asking?.close();
    if (!await mayDrop()) return;
    dropForm();
    dropLink();
    who = key;
    told = '';
    address();
    drawCrowd();
    card.draw();
    card.classList.remove('turned');
    void card.offsetWidth;
    card.classList.add('turned');
    if (key === 'invite') card.querySelector('input')?.focus();
  }

  const linkBox = (l) => {
    const el = h('div', { class: 'link-once', role: 'status' }, h('code', null, l.url), copyButton(ctx, l.url), h('p', null, l.text));
    // Not when it is drawn only to go with the panel, as when closing answers a question that stood over it.
    requestAnimationFrame(() => { l.seen ||= el.isConnected && !p.closing; });
    return el;
  };
  const shown = (key) => (link && link.key === key ? link : null);

  // What the groups let somebody open and do.
  function reach(ids) {
    const held = holds(state.groups, ids);
    const open = state.collections.filter((c) => held.all || held.cols.has(c.id));
    const many = state.collections.length > 12;
    const hidden = !held.all && held.cols.has(0);
    // Of many, only those that are open: all of them.
    const list = many ? open : state.collections;
    const every = held.all || (open.length === state.collections.length && ctx.me().all_collections);
    return h('div', { class: 'col' },
      h('h4', null, every ? 'Can open everything' : open.length || hidden ? 'Can open' : 'Can’t open anything yet'),
      h('div', { class: 'keys' }, list.map((c) => {
        const on = open.includes(c);
        return h('div', { class: ['keyed', !on && 'dim'], title: c.name }, folder(c, 'mid', { fly: false }), h('span', { class: 'two-lines' }, c.name), !on && h('span', { class: 'vh' }, 'not open'));
      })),
      hidden && h('p', { class: 'hint' }, 'And collections you can’t see.'),
      h('h4', null, 'Is allowed to'),
      h('ul', { class: 'ticks' }, Object.entries(CAN).map(([k, text]) => h('li', { class: held.perms.has(k) ? '' : 'no' },
        icon(held.perms.has(k) ? 'check' : 'close', 's'), h('span', { class: 'vh' }, held.perms.has(k) ? 'May: ' : 'May not: '), text))));
  }

  const chip = (g, on, disabled, press) => h('button', {
    type: 'button', class: ['chip', on && 'on'], 'aria-pressed': String(on), 'aria-label': g.name, disabled, onclick: press,
  }, on && icon('check', 's'), h('span', { class: 'cut' }, g.name));

  // Why some of the chips cannot be pressed.
  const tooMuch = (some) => some && h('p', { class: 'hint' }, 'The faded groups give more than you have, so only someone who has as much can give them.');
  const notYours = () => Object.keys(CAN).some((k) => !ctx.can(k)) && h('p', { class: 'hint' }, 'You can’t give or take away what you aren’t allowed to do yourself.');

  // The list with x in it, or without.
  const withOne = (list, x, on) => (on ? (list.some((y) => y.id === x.id) ? list : [...list, x]) : list.filter((y) => y.id !== x.id));

  function nameWords(field, resource) {
    // The fourth is run once the words are saved.
    p.words(field, resource, (copy, text) => { copy.name = text; }, (answer) => {
      answered(resource, answer);
      field.defaultValue = field.value;
      drawCrowd();
      again();
    });
    return field;
  }

  function signs(u) {
    const last = u.last_seen_at ? ` · last here ${midSentence(u.last_seen_at)}` : '';
    if (NEEDS_LINK.includes(u.signin)) return `${u.signin === 'needs_setup' ? 'Password, code lost. ' : ''}Needs a recovery link to sign in again${last}`;
    if (u.invited) return sso ? 'Not signed in yet' : 'Invited, hasn’t joined yet';
    return `${SIGNS[u.signin] || u.signin}${last}`;
  }

  function removal(u) {
    // Only someone who may manage settings is told the addresses.
    const mail = !ctx.can('manage_settings') ? 'Any address allowed to email files in as them is taken off the list, and mail from it is then held.'
      : u.senders && `Mail from ${u.senders.join(', ')} is no longer filed as theirs: it is held.`;
    const sent = state.invites.filter((i) => i.by === u.id && !i.ended).map((i) => i.name || i.email);
    const links = sent.length && `${sent.length === 1 ? 'The invite' : 'The invites'} they sent to ${sent.join(', ')} ${sent.length === 1 ? 'stops' : 'stop'} working until renewed.`;
    const own = state.groups.filter((g) => g.for_invite && g.members === 1 && u.groups.some((x) => x.id === g.id)
      && !state.invites.some((i) => i.groups.some((x) => x.id === g.id)));
    const made = own.length && `${quoted(own.map((g) => g.name))}, made when they were invited, ${own.length === 1 ? 'is' : 'are'} deleted too.`;
    return [mail, links, made].filter(Boolean);
  }

  // Removes, then reads the lists anew. The answer says what went with it.
  async function remove(path) {
    changes += 1;
    const answer = await api.del(path);
    const said = ended(answer);
    if (said) ctx.toast(said);
    // It was theirs, and has gone with them.
    link = null;
    p.changed('users');
    who = '';
    if (!p.open) return;
    await again();
    address();
  }

  function helpBack(u) {
    const el = button('Help them back in', () => busy(el, async () => {
      const key = String(u.id);
      try {
        const got = await api.post(`/api/users/${u.id}/passkey-link`);
        if (!p.open || who !== key || view !== 'people') return notShown(whole(u), 'Help them back in');
        link = { key, name: whole(u), label: 'Help them back in', url: got.url, text: `Works once, for 24 hours, and is shown only now. Send it to ${first(u)} yourself: it lets them add a passkey, set up a new authenticator and set a new password.` };
        p.changed('users');
        drawAll();
        card.querySelector('.copy')?.focus();
      } catch (e) {
        if (!p.open) return notShown(whole(u), 'Help them back in');
        p.refuse(e.message, spot);
      }
    }), 'small', 'link');
    return el;
  }

  function aboutUser(u) {
    const locked = u.groups.some((x) => beyond(groupOf(x.id)));
    const mine = u.id === me;
    // Behind a gateway there is no link to cancel: they are removed like anybody else.
    const linked = u.invited && !sso;
    const removeLabel = linked ? 'Cancel invite' : 'Remove';
    const name = locked ? h('h3', { class: 'big wraps' }, u.name) : nameWords(nameField('Name', u.name), `user/${u.id}`);
    return [
      h('div', { class: 'col' },
        name, h('p', { class: 'hint wraps' }, u.email), h('p', { class: 'hint' }, signs(u)),
        h('h4', null, 'Belongs to'),
        h('div', { class: 'chips' }, state.groups.map((g) => {
          const on = u.groups.some((x) => x.id === g.id);
          return chip(g, on, locked || (!on && beyond(g)), () => press(`user/${u.id}`, (copy) => { copy.groups = withOne(copy.groups, { id: g.id, name: g.name }, !on); }));
        })),
        PLACES.user,
        !locked && tooMuch(state.groups.some(beyond)),
        locked && h('p', { class: 'hint' }, 'They have more than you do, so only someone who has as much can change or remove them.'),
        told && h('p', { class: 'hint', role: 'status' }, told),
        !locked && h('div', { class: 'foot' },
          shown(String(u.id)) ? linkBox(link) : [
            helpBack(u),
            sure(removeLabel, {
              title: linked ? `Cancel the invite for ${whole(u)}?` : `Remove ${whole(u)}?`,
              desc: [linked ? 'The link stops working.' : `${mine ? 'You lose' : `${first(u)} loses`} access at once. Their documents stay. Rules on the Collections page about what they add stop applying.`, ...removal(u)].join(' '),
              yes: linked ? 'Cancel invite' : `Remove ${first(u)}`, keep: linked ? 'Keep it' : `Keep ${first(u)}`,
            }, () => remove(`/api/users/${u.id}`)),
          ])),
      reach(idsOf(u)),
    ];
  }

  function renew(i) {
    const el = button('New invite link', () => busy(el, async () => {
      const key = `invite-${i.id}`;
      const name = i.name || i.email;
      changes += 1;
      try {
        const got = await api.post(`/api/invites/${i.id}/renew`);
        p.changed('users');
        if (!p.open || who !== key || view !== 'people') return notShown(name, 'New invite link');
        const mine = link = { key, name, label: 'New invite link', url: got.url, text: `The old link has stopped working. This one works once, for 7 days. Send it to ${first({ name })} yourself.${sso ? ' Your gateway must also let them in.' : ''}` };
        // A renewed invitation is a new one.
        const next = await load(ctx).catch(() => null);
        if (!p.open) return;
        const made = next?.invites.find((x) => x.email === i.email);
        if (next) take(next);
        // Somebody else was chosen meanwhile, and they stay chosen.
        if (made && link === mine) {
          who = `invite-${made.id}`;
          mine.key = who;
          address();
        }
        drawAll();
        card.querySelector('.copy')?.focus();
      } catch (e) {
        if (!e.unanswered) return p.open ? p.refuse(e.message, spot) : ctx.toast(e.message, { kind: 'bad' });
        ctx.toast(`No answer came back. The old link for ${name} may have stopped working: press New invite link again.`, { kind: 'bad', sticky: true, dismiss: () => {} });
        await again();
      }
    }), 'small', 'link');
    return el;
  }

  function aboutInvite(i) {
    const key = `invite-${i.id}`;
    const name = i.name || i.email;
    const ids = i.groups.map((g) => g.id);
    const locked = i.groups.some((x) => beyond(groupOf(x.id)));
    const own = state.groups.filter((g) => ids.includes(g.id) && g.for_invite && !g.members
      && !state.invites.some((x) => x.id !== i.id && x.groups.some((y) => y.id === g.id)));
    return [
      h('div', { class: 'col' },
        h('h3', { class: 'big wraps named' }, name), h('p', { class: 'hint wraps' }, i.email),
        h('p', { class: 'hint' }, i.ended ? `The invite has ended: a group in it now gives more than when it was sent.${locked ? '' : ' Make a new link to send it again.'}`
          : `Hasn’t used the invite yet. It ends ${midSentence(i.expires_at)}.`),
        h('h4', null, 'Belongs to'),
        h('div', { class: 'chips' }, state.groups.map((g) => chip(g, ids.includes(g.id), true))),
        h('p', { class: 'hint' }, `What an invite gives can’t be changed.${locked ? '' : ' Cancel it and invite them again, or change it once they have joined.'}`),
        spot,
        locked && h('p', { class: 'hint' }, 'It gives more than you have, so only someone who has as much can renew or cancel it.'),
        told && h('p', { class: 'hint', role: 'status' }, told),
        !locked && h('div', { class: 'foot' },
          shown(key) ? linkBox(link) : [
            renew(i),
            sure('Cancel invite', {
              title: `Cancel the invite for ${name}?`,
              desc: ['The link stops working.', own.length && `${quoted(own.map((g) => g.name))}, made for this invite, is deleted.`].filter(Boolean).join(' '),
              yes: 'Cancel invite', keep: 'Keep it',
            }, () => remove(`/api/invites/${i.id}`)),
          ])),
      reach(ids),
    ];
  }

  /* ----- inviting ----- */

  // The group made for an invite, kept while an invite that got no answer may be using it.
  let made;
  // Each person picked for by collection gets a group of their own, under a name no other group has.
  const ownGroupName = (groups, name) => {
    const taken = new Set(groups.map((g) => g.name.toLowerCase()));
    let next = `Shared with ${name}`;
    for (let n = 2; taken.has(next.toLowerCase()); n++) next = `Shared with ${name} ${n}`;
    return next;
  };

  function inviteForm() {
    let how = 'groups';
    const picked = new Set();
    const only = new Set();
    const nameBox = h('input', { class: 'field', 'aria-label': 'Their name', autocomplete: 'off' });
    const emailBox = h('input', { class: 'field', type: 'email', 'aria-label': 'Their email', autocomplete: 'off' });
    const bad = h('p', { class: 'warn-line', role: 'alert' });
    const what = part('sb-what', () => (how === 'groups'
      ? [h('div', { class: 'chips' }, state.groups.map((g) => chip(g, picked.has(g.id), beyond(g), () => {
        if (!picked.delete(g.id)) picked.add(g.id);
        what.draw();
        weigh();
      }))), tooMuch(state.groups.some(beyond))]
      : [folderPicker(state.collections, (id) => only.has(id), (id) => { if (!only.delete(id)) only.add(id); weigh(); }),
        h('p', { class: 'hint' }, 'They can read the documents in these, and nothing else.')]));
    // Its button comes after the choice, outside the form, so that Enter in the choice's own search sends nothing.
    const send = h('button', { type: 'submit', form: 'sb-invite', class: 'btn primary', 'aria-describedby': 'sb-invite-nothing' }, 'Make their link');
    const nothing = h('p', { class: 'hint', id: 'sb-invite-nothing' });
    let bare = null; // the question about an invite that opens nothing
    const opens = () => {
      if (how === 'only') return only.size > 0;
      const { perms, all, cols } = holds(state.groups, [...picked]);
      return perms.has('view') && (all || cols.size > 0);
    };
    const weigh = () => {
      if (opens()) bare?.close();
      nothing.textContent = opens() || bare ? '' : 'They can’t open anything yet.';
    };
    // Enter in a field sends the form too, perhaps before the choice was ever seen.
    function askBare(name) {
      asking = bare = dialog(p.ctx, {
        title: `Invite ${name} with access to nothing?`,
        desc: 'They can join, but can’t open anything until you give them something to see.',
        at: send, onClose: () => { asking = bare = null; weigh(); drawAll(); queueMicrotask(askNext); },
      }, (close) => ({
        body: [],
        foot: [button('Choose what they may see', () => { close(); what.querySelector('button:enabled, input')?.focus(); }),
          button('Invite with no access', () => { close(); busy(send, () => invite(true)); }, 'primary')],
      }));
      weigh();
    }
    weigh();
    const el = h('form', {
      id: 'sb-invite', class: 'col', novalidate: true, onsubmit: (e) => {
        e.preventDefault();
        busy(send, () => invite());
      },
    }, h('h3', { class: 'big' }, 'Who’s joining?'),
    h('label', { class: 'labelled' }, h('span', null, 'Their name'), nameBox),
    h('label', { class: 'labelled' }, h('span', null, 'Their email'), emailBox, h('small', null, 'It can’t be changed later.')),
    h('p', { class: 'hint' }, sso ? 'They get a one-time link to join, and sign in through your gateway.' : 'They get a one-time link to set up their own passkey or password.'),
    bad);

    form = { el, typed: () => Boolean(nameBox.value.trim() || emailBox.value.trim() || picked.size || only.size) };

    async function invite(agreed) {
      bad.textContent = '';
      const missing = [nameBox, emailBox].find((x) => !x.value.trim());
      for (const x of [nameBox, emailBox]) x.setAttribute('aria-invalid', String(x === missing));
      if (missing) {
        bad.textContent = missing === emailBox ? 'Enter their email address.' : 'Enter their name.';
        missing.focus();
        return;
      }
      const name = nameBox.value.trim();
      if (!opens() && !agreed) { askBare(name); return; }
      const to = emailBox.value.trim();
      const chosenOnly = how === 'only' ? [...only] : [];
      const groups = how === 'groups' ? [...picked] : [];
      const madeFor = JSON.stringify([name, chosenOnly]);
      changes += 1;
      const work = (async () => {
        // Read on every press: a group may have changed since, or be there although its answer was lost.
        const now = chosenOnly.length ? (await api.get('/api/groups')).groups : [];
        // The mark goes with any edit, after which the group may give other than what is ticked.
        let own = chosenOnly.length && made?.madeFor === madeFor && now.some((g) => g.id === made.id && g.for_invite) ? made : null;
        const fresh = chosenOnly.length > 0 && !own;
        if (fresh) {
          const group = await api.post('/api/groups', { name: ownGroupName(now, name), perms: ['view'], all_collections: false, collection_ids: chosenOnly, for_invite: true })
            // Whatever became of the group, the invite was never sent.
            .catch((e) => { throw Object.assign(e, { unanswered: false }); });
          own = made = { id: group.id, madeFor };
        }
        try {
          return await api.post('/api/invites', { name, email: to, group_ids: [...groups, ...(own ? [own.id] : [])] });
        } catch (e) {
          // An invite that may exist keeps the group made for it.
          if (!e.unanswered) {
            made = null;
            // One kept from an earlier press may belong to the invite made then.
            if (fresh) await api.del('/api/groups/' + own.id).catch(() => {});
          }
          throw e;
        }
      })();
      p.sending(el, work);
      let got;
      try {
        got = await work;
      } catch (e) {
        const why = e.unanswered ? 'No answer came back, so it may or may not have been saved. If the invite was made, its link wasn’t shown: use New invite link on their face.' : e.message;
        if (!p.open || form?.el !== el) {
          ctx.toast(`${e.unanswered ? 'No answer' : 'Not invited'}: ${name}. ${why}`, { kind: 'bad', sticky: true, dismiss: () => {} });
          return;
        }
        bad.textContent = why.charAt(0).toUpperCase() + why.slice(1);
        bad.scrollIntoView({ block: 'nearest' });
        if (e.unanswered) await again();
        return;
      }
      p.changed('users');
      if (!p.open || form?.el !== el) { notShown(name, 'New invite link'); return; }
      p.clean(el);
      p.saved();
      const mine = link = { key: 'invite', name, label: 'New invite link', url: got.url, text: `Works once, for 7 days, and is shown only now. Send it to ${first({ name })} yourself.${sso ? ' Your gateway must also let them in.' : ''}` };
      form = null;
      const next = await load(ctx).catch(() => null);
      if (!p.open) return;
      const sent = next?.invites.find((x) => x.email.toLowerCase() === to.toLowerCase());
      if (next) take(next);
      if (sent && link === mine) {
        who = `invite-${sent.id}`;
        mine.key = who;
        address();
      }
      drawAll();
      card.querySelector('.copy')?.focus();
    }

    return [el, h('div', { class: 'col' }, h('h4', null, 'What may they see?'),
      ctx.can('view') && choice('What may they see?', [['groups', 'The same as a group'], ['only', 'Only some collections']], how, (v) => { how = v; what.draw(); weigh(); }, { form: true }),
      what), h('div', { class: 'foot' }, send, nothing)];
  }

  let invited = null; // the invitation form as drawn, which a list read anew leaves as typed
  const card = part('about', () => {
    if (who === 'invite') {
      if (shown('invite')) return [h('div', { class: 'col' }, h('h3', { class: 'big' }, 'Their link'), linkBox(link))];
      if (!form || invited?.[0] !== form.el) invited = inviteForm();
      return invited;
    }
    const x = people().find((y) => y.key === who);
    return x?.invite ? aboutInvite(x.invite) : x ? aboutUser(x.user) : [];
  });

  /* ----- groups ----- */

  const members = (id) => state.users.filter((u) => u.groups.some((g) => g.id === id));
  const list = part('group-list', () => [
    state.groups.map((g) => {
      const m = members(g.id);
      return h('button', { type: 'button', class: 'sb-group', 'aria-label': g.name, 'aria-pressed': String(!making && chosen === g.id), onclick: () => choose(g.id) },
        h('b', { class: 'cut' }, g.name), h('span', { class: 'overlap' }, m.slice(0, 4).map((u) => art(u, 's', { fly: false })), m.length > 4 && h('span', { class: 'art-face art-s art-rest', 'aria-hidden': 'true' }, `+${m.length - 4}`)));
    }),
    button('New group', async () => {
      if (making) return;
      asking?.close();
      making = true;
      told = '';
      drawAll();
      one.querySelector('input')?.focus();
    }, 'small', 'plus')]);

  async function choose(id) {
    if (id === chosen && !making) return;
    asking?.close();
    if (!await mayDrop()) return;
    dropForm();
    narrowing = null;
    chosen = id;
    told = '';
    drawAll();
  }

  const scopes = (g) => [...(ctx.me().all_collections || g?.all_collections ? [['all', 'Everything']] : []), ['some', 'Only these']];
  const permChips = (on, disabled, press) => h('div', { class: 'chips' }, Object.entries(CAN).map(([k, text]) => h('button', {
    type: 'button', class: ['chip', 'small', on(k) && 'on'], 'aria-label': text, 'aria-pressed': String(on(k)), disabled: disabled(k), onclick: () => press(k),
  }, on(k) && icon('check', 's'), text)));

  function newGroup() {
    const perms = new Set(ctx.can('view') ? ['view'] : []);
    const picks = new Set();
    let all = false;
    const name = h('input', { class: 'field', 'aria-label': 'Name', autocomplete: 'off', maxlength: 200 });
    const bad = h('p', { class: 'warn-line', role: 'alert' });
    const folders = h('div', null, folderPicker(state.collections, (id) => picks.has(id), (id) => { if (!picks.delete(id)) picks.add(id); }));
    const allowed = h('div');
    const paint = () => allowed.replaceChildren(permChips((k) => perms.has(k), (k) => !ctx.can(k), (k) => {
      if (!perms.delete(k)) perms.add(k);
      paint();
      allowed.querySelector(`[aria-label="${CAN[k]}"]`).focus();
    }));
    paint();
    const make = h('button', { type: 'submit', class: 'btn primary' }, 'Make group');
    const el = h('form', {
      class: 'sb-new', novalidate: true, onsubmit: (e) => {
        e.preventDefault();
        busy(make, async () => {
          bad.textContent = '';
          if (!name.value.trim()) {
            bad.textContent = 'A group needs a name.';
            name.focus();
            return;
          }
          changes += 1;
          const sent = api.post('/api/groups', {
            name: name.value.trim(), perms: Object.keys(CAN).filter((k) => perms.has(k)), all_collections: all,
            collection_ids: all ? [] : [...picks],
          });
          p.sending(el, sent);
          let got;
          try {
            got = await sent;
          } catch (e) {
            const why = e.unanswered ? 'No answer came back, so it may or may not have been saved.' : e.message;
            if (!p.open || form?.el !== el) return ctx.toast(`Group not made. ${why}`, { kind: 'bad' });
            bad.textContent = why.charAt(0).toUpperCase() + why.slice(1);
            // A name taken may be by a group the list does not show yet.
            await again();
            return;
          }
          p.changed('users');
          if (!p.open || form?.el !== el) return;
          p.clean(el);
          p.saved();
          form = null;
          making = false;
          chosen = got.id;
          take({ ...last, groups: [...last.groups, got] });
          drawAll();
          await again();
        });
      },
    }, h('h3', { class: 'big' }, 'New group'), h('label', { class: 'labelled' }, h('span', null, 'Name'), name),
    h('h4', null, 'Can open'),
    choice('Can open', scopes(), 'some', (v) => { all = v === 'all'; folders.hidden = all; }, { form: true }), folders,
    h('h4', null, 'Is allowed to'), allowed, notYours(), bad,
    h('div', { class: 'foot' }, make, button('Cancel', () => choose(chosen), 'ghost')));
    const start = [...perms].join();
    form = { el, typed: () => Boolean(name.value.trim() || picks.size || all || [...perms].join() !== start) };
    return el;
  }

  let creating = null;
  const one = part('one-group', () => {
    if (making) {
      if (!form || creating !== form.el) creating = newGroup();
      return creating;
    }
    const g = groupOf(chosen);
    if (!g) return [];
    const m = members(g.id);
    const locked = beyond(g);
    const waiting = state.invites.filter((i) => i.groups.some((x) => x.id === g.id)).length;
    const drafting = narrowing === g.id && g.all_collections;
    const resource = `group/${g.id}`;
    const scope = (v) => {
      narrowing = null;
      if (v === 'all') {
        press(resource, (copy) => {
          if (copy.all_collections) return;
          copy.before = copy.collections;
          copy.all_collections = true;
          copy.collections = [];
        });
        return;
      }
      const back = g.before?.filter((x) => state.collections.some((c) => c.id === x.id));
      // With no list to put back, or none of it left, a folder has to be chosen first.
      if (!back || (g.before.length && !back.length)) {
        narrowing = g.id;
        drawAll();
        return;
      }
      press(resource, (copy) => {
        // Narrowed by somebody else meanwhile, it keeps their list.
        if (!copy.all_collections) return;
        copy.all_collections = false;
        // What the group had on the server, where "Everything" goes with this save, is newer than the screen's.
        copy.collections = (copy.before || back).filter((x) => state.collections.some((c) => c.id === x.id));
      });
    };
    const flip = (id) => {
      const on = !g.collections.some((x) => x.id === id);
      press(resource, (copy) => {
        // On a group that opens everything it means the folders as they stood here, and this press.
        copy.collections = withOne(copy.all_collections ? g.collections : copy.collections, { id }, on);
        copy.all_collections = false;
      });
    };
    return [
      locked ? h('h3', { class: 'big wraps' }, g.name) : nameWords(nameField('Group name', g.name), `group/${g.id}`),
      h('p', { class: 'hint' }, m.length > 6 ? `${m.slice(0, 5).map(first).join(', ')} and ${m.length - 5} more` : m.map(first).join(', ') || 'Nobody is in it yet'),
      locked && h('p', { class: 'hint' }, 'This group gives more than you have, so only someone who has as much can change it.'),
      told && h('p', { class: 'hint', role: 'status' }, told),
      h('h4', null, 'Can open'),
      !locked && choice('Can open', scopes(g), g.all_collections && !drafting ? 'all' : 'some', scope),
      drafting && h('p', { class: 'hint', role: 'status' }, 'This group still opens everything until you choose a folder.'),
      g.all_collections && !drafting ? locked && h('p', null, 'Everything')
        : folderPicker(state.collections, (id) => g.collections.some((x) => x.id === id), flip, { disabled: locked }),
      h('h4', null, 'Is allowed to'),
      permChips((k) => g.perms.includes(k), (k) => locked || !ctx.can(k), (k) => {
        const on = !g.perms.includes(k);
        press(resource, (copy) => { copy.perms = on ? [...new Set([...copy.perms, k])] : copy.perms.filter((x) => x !== k); });
      }),
      !locked && notYours(),
      PLACES.group,
      !locked && h('div', { class: 'foot' }, g.members ? h('p', { class: 'hint' }, 'To delete this group, move its people to another one first.')
        : sure('Delete group', {
          title: `Delete “${g.name}”?`,
          desc: waiting ? `No one is in it. ${plural(waiting, 'unused invite includes', 'unused invites include')} it and will no longer give it.` : 'No one is in it.',
          yes: 'Delete group',
        }, async () => {
          changes += 1;
          const answer = await api.del(`/api/groups/${g.id}`);
          told = ended(answer);
          p.changed('users');
          if (!p.open) return;
          take({ ...last, groups: last.groups.filter((x) => x.id !== g.id) });
          chosen = state.groups[0]?.id;
          drawAll();
          await again();
        })),
    ];
  });

  /* ----- the whole of it ----- */

  const peopleView = h('div', { class: 'people-view' }, crowd, card);
  const groupsView = h('div', { class: 'groups' }, list, one);

  // A name half typed is not drawn over.
  const beingTyped = (el) => {
    const at = document.activeElement;
    return el.contains(at) && at.matches('.title-field') && at.value !== at.defaultValue;
  };

  function drawAll() {
    // A question stands among what would be drawn anew.
    if (asking || !p.open) return;
    if (view === 'people') {
      drawCrowd();
      // The form keeps what is typed.
      if (!(who === 'invite' && form?.el.isConnected) && !beingTyped(card)) card.draw();
    } else {
      if (!groupOf(chosen)) chosen = state.groups[0]?.id;
      list.draw();
      if (!(making && form?.el.isConnected) && !beingTyped(one)) one.draw();
    }
  }

  const switcher = choice('People or groups', [['people', 'People'], ['groups', 'Groups']], view, async (v) => {
    // Back to the view still on show while leaving it is asked about: that is the answer.
    if (v === view) { keepEditing?.(); return; }
    asking?.close();
    if (!await mayDrop()) { switcher.set(view); return; }
    dropForm();
    view = v;
    narrowing = null;
    dropLink();
    told = '';
    address();
    show(true);
  });
  p.extra.replaceChildren(switcher);

  function show(moved) {
    const el = view === 'people' ? peopleView : groupsView;
    p.body.replaceChildren(el);
    drawAll();
    el.classList.toggle('turned', Boolean(moved));
    const first = view === 'people' && who === 'invite' && card.querySelector('input');
    if (first) p.focus(first, {});
  }
  show();
  // What was read here is from before the saves still on their way from a panel since closed.
  if (underway.size) Promise.allSettled([...underway]).then(again);
}
