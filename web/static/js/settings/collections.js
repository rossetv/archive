// Collections: the folders, and the rules that say what goes into which. Every change saves at once; the server holds
// collections, their rules and who sees them under one version, so both lists are read again after each save.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { face, folder, heap } from '../art.js';
import { confirmDialog } from './ui.js';
import { tileHead, part, button, iconButton, textButton, menu, labelled, nameField } from './parts.js';
import { saveNow } from './save.js';
import * as reads from './reads.js';
import { advice, noteSaved, tellCount } from './advice.js';

const KINDS = [['ai', 'Anything about'], ['sender', 'Post from'], ['recipient', 'Post sent to'], ['uploader', 'Added by']];
const EXAMPLE = { ai: 'Payslips and pension letters', sender: 'school@example.com, or *@example.com', recipient: 'car@example.com' };
const GUIDE = {
  sender: 'It counts only when your mail server has verified the sender. Mail filed before Archive kept that proof never matches, even if filed again with AI.',
  recipient: 'One whole address that mail arrives at. Nothing matches it until it is listed in Email.',
};
const PARTIAL = 'There may be files you cannot see, so only someone who sees every collection can change what is here.';
const NO_VIEW = 'Your groups don’t let you view files, so you can’t change what is here. Someone who can view every collection can.';
const MANY = 12;

const documents = (n) => `${n.toLocaleString('en-GB')} ${n === 1 ? 'document' : 'documents'}`;
const art = (f) => ({ id: f.id, name: f.name, documents: f.documents });
// The usual one first, then those with most documents; with five or fewer the order is the server's.
function shelfOrder(list, usual) {
  return [...list].sort((a, b) => (b.id === usual) - (a.id === usual) || (list.length > 5 ? b.documents - a.documents : 0));
}

export const tile = {
  open: 'Open Collections',
  load: () => reads.collections(),
  draw: ({ collections, default_id: usual }, { open, ctx }) => {
    const counts = ctx.can('view');
    const more = collections.length > 5;
    const list = shelfOrder(collections, usual);
    const stand = (f) => h('button', {
      type: 'button', class: 'stand', 'aria-label': counts ? `Open ${f.name}, ${documents(f.documents)}` : `Open ${f.name}`, onclick: () => open(`in-${f.id}`),
    }, folder(art(f)), h('b', { title: f.name }, f.name), counts && h('span', null, f.documents ? f.documents.toLocaleString('en-GB') : 'Empty'));
    return [
      tileHead('Collections'),
      h('div', { class: 'shelf' }, list.slice(0, more ? 4 : 5).map(stand),
        more && h('button', { type: 'button', class: 'stand', 'aria-label': `All ${collections.length} collections`, onclick: () => open() },
          heap(collections.length - 4), h('b', null, 'All of them'), h('span', null, String(collections.length)))),
    ];
  },
};

const ruleText = (r) => {
  if (r.kind === 'uploader') return `Anything ${r.user?.name || 'a removed person'} adds`;
  if (r.kind === 'sender') return `Post from ${r.value}`;
  if (r.kind === 'recipient') return `Post sent to ${r.value}`;
  return r.value;
};
const sameRule = (a, b) => a.kind === b.kind && a.collection.id === b.collection.id && (a.kind === 'uploader' ? a.user?.id === b.user?.id : a.value === b.value);
// Where the rule is in the newest list, which may not be where it stood on screen.
function placeOf(list, i, r) {
  const at = list[i] && sameRule(list[i], r) ? i : list.findIndex((x) => sameRule(x, r));
  if (at < 0) throw new Error('This rule is gone. Someone else may have changed it.');
  return at;
}
const aiTexts = (rules) => rules.filter((r) => r.kind === 'ai').map((r) => r.value);

export const panel = {
  title: 'Collections',
  width: 1080,
  height: 700,
  styles: ['collections', 'advice'],
  fill: async (p, arg = '') => {
    const { ctx } = p;
    const may = ctx.can('view') && ctx.me().all_collections;
    const manage = ctx.can('manage_users');
    let [cols, { rules }, mail, users, groups, waiting] = await Promise.all([
      reads.collections(), reads.collectionRules(), may && reads.mail(), manage && reads.users(), manage && reads.groups(), manage && reads.invites(),
    ]);
    if (!p.open) return;

    const list = () => cols.collections;
    const find = (id) => list().find((f) => f.id === id);
    const usual = () => find(cols.default_id);
    // Mail arrives at these addresses only, so no other can match a rule.
    const accepted = mail ? (mail.kind === 'ses' ? mail.ses_accept_for : mail.accept_for).split(',').map((a) => a.trim().toLowerCase()).filter(Boolean) : [];
    const people = manage ? users.users : [];
    // An invitation that still works is somebody who will open what its groups do. Its number is not a person's.
    const invited = manage ? waiting.invites.filter((i) => !i.ended).map((i) => ({ id: i.id, name: i.name || i.email, groups: i.groups, invited: true, invite: true })) : [];
    const groupById = new Map(manage ? groups.groups.map((g) => [g.id, g]) : []);
    const opens = (who, f) => who.groups.some(({ id }) => {
      const g = groupById.get(id);
      return g && (g.all_collections || g.collections.some((c) => c.id === f.id));
    });

    const asked = /^in-(\d+)$/.exec(arg);
    let at = (asked && find(Number(asked[1]))) ? Number(asked[1]) : (usual() || list()[0])?.id;
    let open = -1; // the rule opened in place
    let draft = null; // what stands in its fields
    let adding = false; // the form for a new collection
    let fresh = -1; // the rule that has just moved or come
    let sought = '';
    const addTo = () => (list()[1] || list()[0])?.id;
    const add = { kind: 'ai', value: '', user: '', to: addTo() };

    const advised = advice('collection', undefined, 'rule', { flat: true });
    p.onClose(advised.stop);

    const root = h('div', { class: 'sb-all' });
    // Words being typed are not drawn over.
    const drawOne = () => {
      const a = document.activeElement;
      if (a?.matches('.title-field') && one.contains(a) && a.value !== a.defaultValue) return;
      one.draw();
    };
    const draw = () => { shelf.draw(); drawOne(); goes.draw(); };
    // After a save: what the server holds now, which is also what the next save says it started from.
    const again = async () => {
      let both;
      try {
        both = await Promise.all([reads.collections(), reads.collectionRules()]);
      } catch {
        both = [cols, { rules }]; // the next save reads them for itself
      }
      if (!p.open || !root.isConnected) return;
      [cols, { rules }] = both;
      if (!find(at)) at = (usual() || list()[0])?.id;
      if (!find(add.to)) add.to = addTo();
      if (open >= rules.length) { open = -1; draft = null; }
      draw();
    };

    const saveRules = async (change, how) => {
      const before = aiTexts(rules);
      const answer = await saveNow(p, 'collection-rules', change, how);
      if (!answer) return false;
      noteSaved('collection', before, aiTexts(answer.rules));
      tellCount();
      rules = answer.rules;
      await again();
      advised.load();
      return true;
    };

    const choose = (id) => {
      at = id;
      adding = false;
      p.at(`#/settings/collections/in-${id}`);
      shelf.draw();
      one.draw();
    };

    /* ---------- the folders ---------- */

    if (list().length > MANY) {
      p.extra.replaceChildren(h('input', {
        class: 'field compact find', type: 'search', placeholder: `Find in ${list().length}`, 'aria-label': 'Find a collection',
        oninput: (e) => { sought = e.target.value.trim().toLowerCase(); shelf.draw(); },
      }));
    }
    const counts = ctx.can('view');
    const shelf = part('shelf big-shelf', () => {
      const found = shelfOrder(list(), cols.default_id).filter((f) => f.name.toLowerCase().includes(sought));
      return [
        found.map((f) => h('button', {
          type: 'button', class: 'stand', 'aria-label': counts ? `${f.name}, ${documents(f.documents)}` : f.name,
          'aria-pressed': String(at === f.id && !adding), onclick: () => choose(f.id),
        }, folder(art(f), 'big'), h('b', { title: f.name }, f.name), counts && h('span', null, f.documents ? documents(f.documents) : 'Empty'))),
        !found.length && h('p', { class: 'hint' }, 'Nothing matches.'),
        may && !sought && h('button', {
          type: 'button', class: 'stand', 'aria-label': 'New collection', 'aria-pressed': String(adding),
          onclick: () => { adding = true; shelf.draw(); one.draw(); one.querySelector('input').focus(); },
        }, h('span', { class: 'art-folder art-big blank', 'aria-hidden': 'true' }, icon('plus', 'l')), h('b', null, 'New')),
      ];
    });

    /* ---------- the chosen one ---------- */

    function newOne() {
      const name = h('input', { class: 'field', maxlength: 200, autocomplete: 'off', spellcheck: 'false' });
      const why = h('p', { class: 'warn-line', role: 'alert' });
      const form = h('form', { class: 'new-one', novalidate: true },
        h('h3', { class: 'big' }, 'New collection'), labelled('Name', name), why,
        h('div', { class: 'acts' }, h('button', { type: 'submit', class: 'btn primary' }, 'Add'),
          button('Cancel', () => {
          p.clean(form);
          adding = false;
          shelf.draw();
          one.draw();
          shelf.querySelector('[aria-label="New collection"]')?.focus();
        }, 'ghost')));
      form.addEventListener('submit', async (e) => {
        e.preventDefault();
        const text = name.value.trim();
        why.textContent = text ? '' : 'Every collection needs a name.';
        if (!text) { name.focus(); return; }
        const answer = await saveNow(p, 'collections', (copy) => { copy.collections.push({ name: text }); }, { at: name });
        if (!answer) return;
        p.clean(form);
        cols = answer;
        adding = false;
        const made = answer.collections.find((f) => f.name.toLowerCase() === text.toLowerCase());
        if (made) at = made.id;
        p.at(`#/settings/collections/in-${at}`);
        await again();
        shelf.querySelector('[aria-pressed="true"]')?.focus();
      });
      return form;
    }

    async function remove(f) {
      // Read now, so that the question lists what the delete would take with it, and the save starts from that.
      try {
        [cols, { rules }] = await Promise.all([reads.collections(), reads.collectionRules()]);
      } catch (e) {
        p.refuse(e.message, one.querySelector('.del'));
        return;
      }
      if (!p.open) return;
      draw();
      const el = one.querySelector('.del');
      const now = find(f.id);
      if (!el || !now) return;
      const used = rules.filter((r) => r.collection.id === f.id);
      const desc = used.length
        ? `${now.name} is empty. ${used.length === 1 ? 'The rule that sends things to it goes' : 'The rules that send things to it go'} too: ${used.map(ruleText).join('; ')}.`
        : `${now.name} is empty.`;
      confirmDialog(p.ctx, { title: `Delete ${now.name}?`, desc, label: 'Delete it', keep: 'Cancel', at: el }, async () => {
        const answer = await saveNow(p, 'collections', (copy) => { copy.collections = copy.collections.filter((x) => x.id !== f.id); }, { at: el });
        if (!answer) return;
        cols = answer;
        at = answer.default_id || answer.collections[0]?.id;
        tellCount();
        p.at(`#/settings/collections/in-${at}`);
        await again();
        shelf.querySelector('[aria-pressed="true"]')?.focus();
      });
    }

    function openers(f) {
      if (!manage) return h('p', { class: 'openers' }, f.seen_by.join(', ') || 'Nobody');
      const who = [...people, ...invited].filter((x) => opens(x, f));
      const person = who.filter((x) => !x.invite).at(-1);
      return h('div', { class: 'openers' }, who.slice(0, 6).map((x) => h('span', null, face(x, 's', { fly: false }), x.name.split(' ')[0])),
        who.length > 6 && h('span', null, `and ${who.length - 6} more`), !who.length && h('span', null, 'Nobody'),
        textButton('Change in People', () => p.go('users', person && String(person.id))));
    }

    function foot(f) {
      if (!may) return [h('p', { class: 'hint' }, ctx.me().all_collections ? NO_VIEW : PARTIAL)];
      if (f.id === cols.default_id) return [h('p', { class: 'hint' }, 'Anything that fits nowhere else goes here.')];
      if (f.documents || f.in_trash) {
        const own = [ctx.can('restore') && ctx.can('edit') && 'restore and move those', ctx.can('empty_trash') && 'empty the Trash'].filter(Boolean);
        return [h('p', { class: 'hint' }, 'It can be deleted once it’s empty, in the Trash too.'),
          f.in_trash > 0 && h('p', { class: 'hint' }, own.length ? `For those in the Trash, ${own.join(', or ')}.` : 'Someone who can restore and move those, or empty the Trash, has to do it.')];
      }
      return [button('Delete', () => remove(f), 'ghost small del')];
    }

    const one = part('thing col', () => {
      if (adding) return newOne();
      const f = find(at);
      if (!f) return h('p', { class: 'hint' }, 'You can see no collection.');
      const name = may
        ? p.words(nameField('Name of the collection', f.name), 'collections', (copy, text) => {
          if (!text) throw new Error('Every collection needs a name.');
          const mine = copy.collections.find((x) => x.id === f.id);
          if (!mine) throw new Error('This is gone. Someone else may have deleted it.');
          mine.name = text;
        }, (answer) => { cols = answer; again(); })
        : h('h3', { class: 'big wraps' }, f.name);
      const held = !counts ? '' : `${f.documents ? documents(f.documents) : 'Empty'}${may ? '' : ' you can see'}${f.in_trash ? `, and ${f.in_trash.toLocaleString('en-GB')} in the Trash` : ''}`;
      return [name, held && h('p', { class: 'hint' }, held), h('h4', null, 'Who can open it'), openers(f), h('div', { class: 'foot' }, foot(f))];
    });

    /* ---------- what goes where ---------- */

    const wrong = (r) => {
      if (r.user_removed) return 'This person was removed, so the rule goes at the next change.';
      if (r.kind !== 'recipient' || accepted.includes(r.value.toLowerCase())) return '';
      return accepted.length ? `Never matches: post arrives only at ${accepted.join(', ')}.` : 'Never matches yet: list the address in Email.';
    };

    // The three fields of a rule: a kind, what it is, and where it goes. into is what they are typed into.
    function ruleForm(into, label, done, rule) {
      const bad = h('p', { class: 'warn-line', role: 'status' });
      const guide = h('p', { class: 'hint guide' });
      const held = h('span', { class: 'value' });
      const paint = () => {
        const { kind } = into;
        guide.textContent = GUIDE[kind] || '';
        guide.hidden = !GUIDE[kind];
        if (kind !== 'uploader') {
          const hinted = kind === 'recipient' && accepted.length > 0;
          held.replaceChildren(h('input', {
            class: 'field', 'aria-label': 'What it is', value: into.value, placeholder: EXAMPLE[kind], maxlength: 1000,
            list: hinted ? 'accepted-addresses' : null, autocomplete: 'off', oninput: (e) => { into.value = e.target.value; },
          }), ...(hinted ? [h('datalist', { id: 'accepted-addresses' }, accepted.map((a) => h('option', { value: a })))] : []));
        } else if (manage) {
          held.replaceChildren(menu('Who', [['', 'Choose a person'], ...people.filter((x) => !x.invited).map((x) => [String(x.id), x.name])], into.user,
            (v) => { into.user = v; }, ''));
        } else {
          held.replaceChildren(h('input', { class: 'field', readonly: true, 'aria-label': 'Who', value: rule?.user?.name || 'A removed person' }));
        }
      };
      paint();
      return h('form', {
        class: 'add-line route-add', novalidate: true,
        onsubmit: (e) => {
          e.preventDefault();
          const { kind } = into;
          const value = into.value.trim();
          const who = manage ? people.find((x) => String(x.id) === into.user) : rule?.user;
          let why = '';
          if (kind === 'uploader') why = who ? '' : 'Pick the person.';
          else if (!value) why = 'Say what it is.';
          // A rule already there stays as it is; a new or changed one has to be able to match.
          else if (kind === 'recipient' && value !== rule?.value && !/^[^\s@*,]+@[^\s@*,]+$/.test(value)) why = 'Enter one whole address.';
          else if (kind === 'sender' && value !== rule?.value && !/^(\*|[^\s@]+)?@[^\s@]+\.[^\s@]+$/.test(value)) why = 'Enter an address, or *@example.com for everyone at a domain.';
          bad.textContent = why;
          const field = held.querySelector('input, select');
          field.toggleAttribute('aria-invalid', Boolean(why));
          if (why) { field.focus(); return; }
          const made = { kind, value: kind === 'uploader' ? '' : value, user: kind === 'uploader' ? { id: who.id, name: who.name } : undefined, collection: { id: Number(into.to) } };
          done(made, field);
        },
      },
      menu('Kind', KINDS.filter(([k]) => k !== 'uploader' || manage || into.kind === 'uploader'), into.kind,
        (k) => { into.kind = k; into.value = ''; into.user = ''; paint(); }, 'kind'),
      held,
      menu('Goes to', list().map((f) => [String(f.id), f.name]), String(into.to), (v) => { into.to = v; }, 'to'),
      h('button', { type: 'submit', class: 'btn' }, label), bad, guide);
    }

    const draftOf = (r) => ({ kind: r.kind, value: r.value || '', user: r.user ? String(r.user.id) : '', to: r.collection.id });
    const changed = () => open >= 0 && draft && rules[open] && JSON.stringify({ ...draft, to: Number(draft.to) }) !== JSON.stringify(draftOf(rules[open]));
    p.dirty(() => changed() || Boolean(add.value.trim()));

    const openRule = (i) => {
      open = i;
      draft = draftOf(rules[i]);
      p.at(`#/settings/collections/${i + 1}`);
      goes.draw();
      goes.querySelector('li.open .value > *')?.focus();
    };
    const shut = () => {
      const li = goes.querySelector('li.open');
      p.clean(li);
      const was = open;
      open = -1;
      draft = null;
      p.at(`#/settings/collections/in-${at}`);
      goes.draw();
      goes.querySelectorAll('.routes > li')[was]?.querySelector('.route')?.focus();
    };

    // A press finds the rule by what it says, in whatever order the newest list has.
    const move = async (i, d) => {
      const r = rules[i];
      const was = open;
      if (open === i) open = i + d;
      else if (open === i + d) open = i;
      fresh = i + d;
      const moved = await saveRules((copy) => {
        const from = placeOf(copy.rules, i, r);
        const to = from + d;
        if (to < 0 || to >= copy.rules.length) return false;
        [copy.rules[from], copy.rules[to]] = [copy.rules[to], copy.rules[from]];
        return true;
      });
      fresh = -1;
      if (!moved) { open = was; goes.draw(); return; }
      // Moved to an end, the button pressed has gone.
      if (!goes.contains(document.activeElement)) goes.querySelectorAll('.routes > li')[i + d]?.querySelector('.route, button')?.focus();
    };
    const drop = async (i) => {
      const r = rules[i];
      const was = open;
      if (open === i) { p.clean(goes.querySelector('li.open')); open = -1; draft = null; } else if (open > i) open -= 1;
      if (!await saveRules((copy) => { copy.rules.splice(placeOf(copy.rules, i, r), 1); })) { open = was; return; }
      goes.querySelectorAll('.routes > li')[Math.min(i, rules.length - 1)]?.querySelector('.route')?.focus();
    };

    const arrows = (r, i, both) => {
      const text = ruleText(r);
      const labelledBy = (name) => `${name}: ${text}`;
      const up = iconButton(labelledBy('Move up'), 'chevron-up', () => move(i, -1), i ? '' : 'off');
      const down = iconButton(labelledBy('Move down'), 'chevron-down', () => move(i, 1), i < rules.length - 1 ? '' : 'off');
      up.title = 'Move up';
      down.title = 'Move down';
      const del = iconButton(labelledBy('Delete'), 'trash', () => drop(i));
      del.title = 'Delete';
      return both ? [up, down, del] : [i > 0 && up, del];
    };

    const dest = (to) => [to && folder({ id: to.id, documents: find(to.id)?.documents ?? 1 }, 'small', { fly: false }),
      h('span', { class: 'cut', title: to?.name }, to?.name || 'another collection')];

    const row = (r, i) => {
      if (open === i) {
        return h('li', { class: 'open' }, ruleForm(draft, 'Save', async (made, field) => {
          const form = goes.querySelector('li.open form');
          if (!await saveRules((copy) => { copy.rules[placeOf(copy.rules, i, r)] = made; }, { at: field })) return;
          p.clean(form);
          open = -1;
          draft = null;
          fresh = i;
          p.at(`#/settings/collections/in-${at}`);
          goes.draw();
          fresh = -1;
          goes.querySelectorAll('.routes > li')[i]?.querySelector('.route')?.focus();
        }, r), h('div', { class: 'acts' }, arrows(r, i, true), button('Cancel', shut, 'small ghost')), h('div', { class: 'advised' }));
      }
      const note = may && wrong(r);
      const li = h('li', { class: fresh === i ? 'fresh' : null },
        may ? h('button', { type: 'button', class: 'route', 'aria-label': `Change: ${ruleText(r)}`, onclick: () => openRule(i) },
          h('span', { class: 'wraps' }, ruleText(r)), note && h('small', { class: 'warnish' }, note))
          : h('span', { class: 'route' }, h('span', { class: 'wraps' }, ruleText(r)), r.user_removed && h('small', { class: 'warnish' }, 'This person was removed.')),
        h('span', { class: 'dest' }, dest(find(r.collection.id) || r.collection)),
        may && h('span', { class: 'tools' }, arrows(r, i, false)),
        h('div', { class: 'advised' }));
      if (may && r.kind === 'ai') {
        advised.attach(li.lastChild, r.value, (rewrite) => saveRules((copy) => { copy.rules[placeOf(copy.rules, i, r)].value = rewrite; }));
      }
      return li;
    };

    const goes = part('side col', () => {
      const other = may
        ? menu('Everything else goes to', list().map((f) => [String(f.id), f.name]), String(cols.default_id), async (v) => {
          const was = cols.default_id;
          const answer = await saveNow(p, 'collections', (copy) => { copy.default_id = Number(v); }, { undo: () => other.set(was), at: other });
          if (!answer) return;
          cols = answer;
          await again();
        }, 'bare')
        : h('span', { class: 'cut' }, usual()?.name || 'another collection');
      return [
        h('div', { class: 'side-head' }, h('h3', { class: 'big' }, 'What goes where'), h('span', { class: 'hint' }, 'The higher one wins')),
        h('ol', { class: 'routes' }, rules.map(row),
          h('li', { class: 'else' }, h('span', { class: 'route' }, 'Everything else'),
            h('span', { class: 'dest' }, usual() && folder(art(usual()), 'small', { fly: false }), other))),
        may && open < 0 && list().length > 0 && ruleForm(add, 'Add', async (made, field) => {
          const form = field.closest('form');
          if (!await saveRules((copy) => { copy.rules.unshift(made); }, { at: field })) return;
          p.clean(form);
          add.value = '';
          add.user = '';
          fresh = 0;
          goes.draw();
          fresh = -1;
          goes.querySelector('.route-add .value > *')?.focus();
        }),
        rules.length > 0 && h('p', { class: 'hint' }, 'A change here is for new documents. For those already filed, select them in the Library and choose Read again, then File again with AI.'),
      ];
    });

    // A number is how Activity names a rule.
    const wanted = /^\d+$/.test(arg) ? Number(arg) - 1 : -1;
    if (may && rules[wanted]) {
      open = wanted;
      draft = draftOf(rules[wanted]);
    }
    goes.draw();
    shelf.draw();
    root.append(shelf, h('div', { class: 'two even' }, one, goes));
    p.body.append(root);
    // Someone who can only read gets no advice: the server refuses it to them.
    (may ? advised.load() : Promise.resolve()).then(() => {
      const r = rules[wanted];
      if (!r || !root.isConnected) return;
      if (r.kind === 'ai') advised.show(r.value.trim());
      goes.querySelectorAll('.routes > li')[wanted]?.scrollIntoView({ block: 'nearest' });
    });
  },
};
