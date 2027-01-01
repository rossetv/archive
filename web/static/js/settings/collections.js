// Collections: the folders, and the rules that say what goes into which. Every change saves at once; the server holds
// collections, their rules and who sees them under one version, so both lists are read again after each save.
import { h } from '../dom.js';
import { shortName } from '../names.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { face, folder, heap } from '../art.js';
import { askLeave, confirmDialog } from './ui.js';
import { tileHead, part, button, iconButton, textButton, menu, labelled, nameField } from './parts.js';
import { saveNow } from './save.js';
import * as reads from './reads.js';
import { advice, noteSaved, tellCount } from './advice.js';

const KINDS = [['ai', 'Anything about'], ['sender', 'Post from'], ['recipient', 'Post sent to'], ['uploader', 'Added by']];
const EXAMPLE = { ai: 'Payslips and pension letters', sender: 'school@example.com, or *@example.com', recipient: 'car@example.com' };
const GUIDE = {
  sender: 'It counts only when your mail server has verified the sender. While Turn away forged senders is off in Email, that takes Amazon SES, iCloud, Gmail, Fastmail or a server you named there. Mail filed before Archive kept that proof never matches, even if filed again with AI.',
  recipient: 'One whole address that mail arrives at. Nothing matches it until it is listed in Email.',
};
const PARTIAL = 'There may be files you cannot see, so only someone who sees every collection can change what is here.';
const NO_VIEW = 'Your groups don’t let you view files, so you can’t change what is here. Someone who can view every collection can.';
const MANY = 12;

const documents = (n) => `${n.toLocaleString('en-GB')} ${n === 1 ? 'document' : 'documents'}`;
const art = (f) => ({ id: f.id, name: f.name, documents: f.documents });
// The usual one first, then those with most documents. The same number, or none told, leaves the server's order.
function shelfOrder(list, usual) {
  return [...list].sort((a, b) => (b.id === usual) - (a.id === usual) || b.documents - a.documents);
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
// Where the rule is in a list, which may not be where it stood: there, if it still is, as two can say the same.
const whereIs = (list, i, r) => (list[i] && sameRule(list[i], r) ? i : list.findIndex((x) => sameRule(x, r)));
function placeOf(list, i, r) {
  const at = whereIs(list, i, r);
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
    const shelved = () => shelfOrder(list(), cols.default_id);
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
    let at = (asked && find(Number(asked[1]))) ? Number(asked[1]) : shelved()[0]?.id;
    // The rule opened in place is known by what it says, never by where it stands: the list changes under it.
    // rule: as the server last had it. at: where it last stood, which tells two that say the same apart. draft: what
    // stands in its fields. gone: deleted here.
    let opened = null;
    const sending = {}; // which press is saving a rule's words, in the open rule and in the form that adds one
    let adding = false; // the form for a new collection
    let fresh = -1; // the rule that has just moved or come
    let sought = '';
    const addTo = () => (shelved()[1] || shelved()[0])?.id;
    const add = { kind: 'ai', value: '', user: '', to: addTo() };

    const advised = advice('collection', undefined, 'rule', { flat: true });
    p.onClose(advised.stop);

    const root = h('div', { class: 'sb-all' });
    const openAt = () => (!opened || opened.gone ? -1 : whereIs(rules, opened.at, opened.rule));
    // Words being typed are not drawn over.
    const drawOne = () => {
      const a = document.activeElement;
      if (adding && one.querySelector('.new-one')) return;
      if (a?.matches('.title-field') && one.contains(a) && a.value !== a.defaultValue) return;
      if (!adding && find(at) && refusedName()?.dataset.of === String(at)) return;
      one.draw();
    };
    const drawChosen = () => { drawOne(); slot.draw(); };
    const draw = () => { shelf.draw(); drawChosen(); goes.draw(); };
    // After a save: what the server holds now, which is also what the next save says it started from.
    // By now the person may be typing elsewhere, or on in the same form. So all that a save closes or moves is done by
    // land(), in one go with the drawing, from what stands there then. It returns { from, to } for the keyboard, which
    // goes to to() only from nowhere, from the title or from the part that was acted on.
    const again = async (land) => {
      let both;
      try {
        both = await Promise.all([reads.collections(), reads.collectionRules()]);
      } catch {
        both = [cols, { rules }]; // the next save reads them for itself
      }
      if (!p.open || !root.isConnected) return;
      [cols, { rules }] = both;
      const next = land?.();
      const held = document.activeElement;
      const follows = next && (held === document.body || held.id === 'panel-title' || next.from?.contains(held));
      if (!find(at)) at = shelved()[0]?.id;
      // Its folder deleted under a rule half typed, it is asked again: another is not picked for the person.
      if (!find(Number(add.to))) add.to = add.value.trim() || add.user ? '' : addTo();
      draw();
      fresh = -1;
      if (follows) next.to()?.focus();
    };

    // then(place) runs as soon as it is saved, before any other save is made; place(r) is where a rule of the copy is
    // now. land() is again()'s. Both run also when the save only lands by "Try again". from: the opened rule whose own
    // fields are being saved.
    const saveRules = (change, { at: beside, then, land, from, send } = {}) => {
      const before = aiTexts(rules);
      let version;
      let was;
      let now;
      return saveNow(p, 'collection-rules', (copy) => {
        // Tried again, it may have been made the first time: the server refuses it then, and does not make it twice.
        version ??= copy.version;
        copy.version = version;
        was = copy.rules.map((r) => ({ r, before: { ...r } }));
        const changes = change(copy);
        // Those of somebody removed go with any save.
        now = copy.rules.filter((r) => !r.user_removed);
        return changes;
      }, {
        at: beside,
        send,
        done: async (answer) => {
          noteSaved('collection', before, aiTexts(answer.rules));
          tellCount();
          rules = answer.rules;
          const place = (r) => now.indexOf(r);
          const mine = opened && !opened.gone && was[opened.at];
          if (mine && sameRule(mine.before, opened.rule)) {
            const to = place(mine.r);
            if (to < 0) opened.gone = true;
            else {
              // What was not touched in its fields follows the rule.
              const old = draftOf(opened.rule);
              const next = draftOf(rules[to]);
              if (opened !== from) for (const k of Object.keys(next)) if (String(opened.draft[k]) === String(old[k])) opened.draft[k] = next[k];
              opened.at = to;
              opened.rule = rules[to];
            }
          }
          then?.(place);
          await again(land);
          advised.load();
        },
      });
    };
    // One at a time, or a form would save the words it had over those just saved. what tells a second press of the same,
    // which needs no answer, from another, which is told that nothing came of it.
    const alone = async (form, what, send) => {
      if (sending[form]) {
        if (sending[form] !== what) p.ctx.toast('Not saved: the change before it was still being saved. Press again.', { kind: 'bad' });
        return;
      }
      sending[form] = what;
      try { await send(); } finally { sending[form] = ''; }
    };
    // As leaving the panel does, before something typed here is dropped. A second press closes the first question.
    let asks = 0;
    // stay() runs when the answer is to go on editing, not when a newer question has taken this one's place.
    const mayDrop = async (beside, stay) => {
      const mine = ++asks;
      const yes = await askLeave(p.ctx, 'What you typed here is not saved.', undefined, { at: beside }).answer;
      if (!yes && mine === asks) stay();
      return yes;
    };

    // The field of a collection's name that was refused, while the refused words stand in it.
    const refusedName = () => {
      const field = one.querySelector('.title-field[aria-invalid]');
      return field && field.value.trim() !== field.defaultValue ? field : null;
    };
    // Resolves to whether a name typed here, for a new collection or refused for this one, may go.
    const leaveName = async () => {
      const field = adding ? one.querySelector('.new-one input') : refusedName();
      if (!field?.value.trim()) return true;
      if (!await mayDrop(slot, () => field.focus())) return false;
      p.clean(one);
      // Or the refused words still count as typed, and are not drawn over.
      field.removeAttribute('aria-invalid');
      return true;
    };
    const choose = async (id) => {
      if (!await leaveName()) return;
      at = id;
      adding = false;
      p.at(`#/settings/collections/in-${id}`);
      shelf.draw();
      drawChosen();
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
      const found = shelved().filter((f) => f.name.toLowerCase().includes(sought));
      return [
        found.map((f) => h('button', {
          type: 'button', class: 'stand', 'aria-label': counts ? `${f.name}, ${documents(f.documents)}` : f.name,
          'aria-pressed': String(at === f.id && !adding), onclick: () => choose(f.id),
        }, folder(art(f), 'big'), h('b', { title: f.name }, f.name), counts && h('span', null, f.documents ? documents(f.documents) : 'Empty'))),
        !found.length && h('p', { class: 'hint' }, 'Nothing matches.'),
        may && !sought && h('button', {
          type: 'button', class: 'stand', 'aria-label': 'New collection', 'aria-pressed': String(adding),
          onclick: async () => {
            if (!adding) {
              if (!await leaveName()) return;
              adding = true;
              shelf.draw();
              drawChosen();
            }
            one.querySelector('.new-one input').focus();
          },
        }, h('span', { class: 'art-folder art-big blank', 'aria-hidden': 'true' }, icon('plus', 'l')), h('b', null, 'New')),
      ];
    });

    const chosen = () => shelf.querySelector('[aria-pressed="true"]');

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
            drawChosen();
            shelf.querySelector('[aria-label="New collection"]')?.focus();
          }, 'ghost')));
      let busy = false;
      // Saved although no answer came, "Try again" is refused its own name: the one found is the one made.
      let unheard = '';
      const put = (text) => (body) => api.put('/api/collections', body).catch(async (e) => {
        if (e.unanswered) unheard = text;
        else if (unheard === text) {
          const now = await reads.collections();
          if (now.collections.some((f) => f.name.toLowerCase() === text.toLowerCase())) return now;
        }
        throw e;
      });
      form.addEventListener('submit', async (e) => {
        e.preventDefault();
        if (busy) return;
        const text = name.value.trim();
        why.textContent = text ? '' : 'Every collection needs a name.';
        if (!text) { name.focus(); return; }
        busy = true;
        await saveNow(p, 'collections', (copy) => { copy.collections.push({ name: text }); }, {
          at: name,
          send: put(text),
          done: async (answer) => {
            cols = answer;
            await again(() => {
              // Left meanwhile, or typed on in for another.
              if (!form.isConnected || name.value.trim() !== text) return null;
              p.clean(form);
              adding = false;
              const made = list().find((f) => f.name.toLowerCase() === text.toLowerCase());
              if (made) at = made.id;
              p.at(`#/settings/collections/in-${at}`);
              return { from: form, to: chosen };
            });
          },
        });
        busy = false;
      });
      return form;
    }

    async function remove(f) {
      // Read now, so that the question lists what the delete would take with it, and the save starts from that.
      try {
        [cols, { rules }] = await Promise.all([reads.collections(), reads.collectionRules()]);
      } catch (e) {
        p.refuse(e.message, slot.querySelector('.del'));
        return;
      }
      if (!p.open) return;
      draw();
      const el = slot.querySelector('.del');
      const now = find(f.id);
      if (!el || !now) return;
      const used = rules.filter((r) => r.collection.id === f.id);
      const desc = used.length
        ? `${now.name} is empty. ${used.length === 1 ? 'The rule that sends things to it goes' : 'The rules that send things to it go'} too: ${used.map(ruleText).join('; ')}.`
        : `${now.name} is empty.`;
      // The question closes first: the save redraws what it stands on.
      confirmDialog(p.ctx, { title: `Delete ${now.name}?`, desc, label: 'Delete it', keep: 'Cancel', at: slot }, () => {
        saveNow(p, 'collections', (copy) => { copy.collections = copy.collections.filter((x) => x.id !== f.id); }, {
          at: el,
          done: async (answer) => {
            cols = answer;
            tellCount();
            // Its rules went with it.
            const stays = (r) => r.collection.id !== f.id;
            if (opened) opened.at = rules.slice(0, opened.at).filter(stays).length;
            rules = rules.filter(stays);
            await again(() => {
              if (at === f.id) {
                at = shelved()[0]?.id;
                p.at(`#/settings/collections/in-${at}`);
              }
              return { from: slot, to: chosen };
            });
          },
        });
      });
    }

    function openers(f) {
      if (!manage) return h('p', { class: 'openers' }, f.seen_by.join(', ') || 'Nobody');
      const who = [...people, ...invited].filter((x) => opens(x, f));
      const person = who.filter((x) => !x.invite).at(-1);
      const names = [...people, ...invited].map((x) => x.name);
      return h('div', { class: 'openers' }, who.slice(0, 6).map((x) => h('span', null, face(x, 's', { fly: false }), shortName(x.name, names))),
        who.length > 6 && h('span', null, `and ${who.length - 6} more`), !who.length && h('span', null, 'Nobody'),
        textButton('Change in People', () => p.go('users', person && String(person.id))));
    }

    function foot(f) {
      if (!may) return [h('p', { class: 'hint' }, ctx.me().all_collections ? NO_VIEW : PARTIAL)];
      if (f.id === cols.default_id) return [h('p', { class: 'hint' }, 'Anything that fits nowhere else goes here.')];
      if (f.documents || f.in_trash) {
        const own = [ctx.can('restore') && ctx.can('edit') && 'put those back and move them', ctx.can('empty_trash') && 'empty the Trash'].filter(Boolean);
        return [h('p', { class: 'hint' }, 'It can be deleted once it’s empty, in the Trash too.'),
          f.in_trash > 0 && h('p', { class: 'hint' }, own.length ? `For those in the Trash, ${own.join(', or ')}.` : 'Someone who can put those back and move them, or empty the Trash, has to do it.')];
      }
      return [button('Delete', () => remove(f), 'ghost small del')];
    }

    const one = part('chosen', () => {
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
      if (may) name.dataset.of = f.id;
      const held = !counts ? '' : `${f.documents ? documents(f.documents) : 'Empty'}${may ? '' : ' you can see'}${f.in_trash ? `, and ${f.in_trash.toLocaleString('en-GB')} in the Trash` : ''}`;
      return [name, held && h('p', { class: 'hint' }, held), h('h4', null, 'Who can open it'), openers(f)];
    });
    // Apart from the rest, so that a question asked in its place is not drawn over.
    const slot = part('foot', () => (!adding && find(at) ? foot(find(at)) : []));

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
      const gone = () => !find(Number(into.to));
      if (into.to !== '' && gone()) into.to = '';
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
          held.replaceChildren(menu('Who', [['', 'Choose a person'], ...people.map((x) => [String(x.id), x.name])], into.user,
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
          if (!why && gone()) why = 'Pick where it goes.';
          bad.textContent = why;
          const field = held.querySelector('input, select');
          field.toggleAttribute('aria-invalid', Boolean(why));
          if (why) { field.focus(); return; }
          const made = { kind, value: kind === 'uploader' ? '' : value, user: kind === 'uploader' ? { id: who.id, name: who.name } : undefined, collection: { id: Number(into.to) } };
          alone(into === add ? 'add' : 'open', `${label} ${said(into)}`, () => done(made, field));
        },
      },
      menu('Kind', KINDS.filter(([k]) => k !== 'uploader' || manage || into.kind === 'uploader'), into.kind,
        (k) => { into.kind = k; into.value = ''; into.user = ''; paint(); }, 'kind'),
      held,
      menu('Goes to', [...(into.to === '' ? [['', 'Choose where']] : []), ...list().map((f) => [String(f.id), f.name])], String(into.to), (v) => { into.to = v; }, 'to'),
      h('button', { type: 'submit', class: 'btn' }, label), bad, guide);
    }

    const draftOf = (r) => ({ kind: r.kind, value: r.value || '', user: r.user ? String(r.user.id) : '', to: r.collection.id });
    const said = (d) => JSON.stringify([d.kind, d.value.trim(), d.user, Number(d.to)]);
    const changed = () => Boolean(opened) && said(opened.draft) !== said(draftOf(opened.rule));
    p.dirty(() => changed() || Boolean(add.value.trim()));

    const rowAt = (i) => goes.querySelectorAll('.routes > li:not(.lost)')[i];
    // The line that says it on screen, wherever that stands.
    const lineOf = (r) => [...goes.querySelectorAll('.routes > li')].find((li) => li.rule && sameRule(li.rule, r));
    const openRule = async (i, r) => {
      if (changed()) {
        if (!await mayDrop(undefined, () => goes.querySelector('li.open .value > *')?.focus())) return;
        p.clean(goes.querySelector('li.open'));
      }
      const now = whereIs(rules, i, r);
      if (now < 0) return;
      opened = { rule: rules[now], at: now, draft: draftOf(rules[now]), gone: false };
      p.at(`#/settings/collections/${now + 1}`);
      goes.draw();
      goes.querySelector('li.open .value > *')?.focus();
    };
    const shut = () => {
      p.clean(goes.querySelector('li.open'));
      const was = openAt();
      opened = null;
      p.at(`#/settings/collections/in-${at}`);
      goes.draw();
      rowAt(was)?.querySelector('.route')?.focus();
    };

    // A press finds the rule by what it says, in whatever order the newest list has.
    const move = (i, d, r) => {
      let to = i;
      return saveRules((copy) => {
        const from = placeOf(copy.rules, i, r);
        to = from + d;
        if (to < 0 || to >= copy.rules.length) { to = from; return false; }
        [copy.rules[from], copy.rules[to]] = [copy.rules[to], copy.rules[from]];
        return true;
      }, {
        land: () => {
          fresh = to;
          // Moved to an end, the button pressed has gone.
          return { from: lineOf(r), to: () => (goes.contains(document.activeElement) ? null : rowAt(to)?.querySelector('.route, button')) };
        },
      });
    };
    const drop = (i, r) => {
      const to = find(r.collection.id)?.name || r.collection.name;
      confirmDialog(p.ctx, { title: 'Delete this rule?', desc: `${ruleText(r)}, which goes to ${to}.`, label: 'Delete it', keep: 'Cancel' }, () => {
        const open = opened;
        const words = open && said(open.draft);
        const lost = open?.gone;
        // The question closes first: the save redraws what it stands on.
        saveRules((copy) => { copy.rules.splice(placeOf(copy.rules, i, r), 1); }, {
          land: () => {
            const from = lineOf(r);
            // Only the one deleted closes, and not over words typed in it since.
            if (opened?.gone && !(opened === open && lost)) {
              if (opened === open ? said(opened.draft) !== words : changed()) return null;
              opened = null;
            }
            return { from, to: () => rowAt(Math.min(i, rules.length - 1))?.querySelector('.route') };
          },
        });
      });
    };

    const arrows = (r, i, both) => {
      const text = ruleText(r);
      const labelledBy = (name) => `${name}: ${text}`;
      const up = iconButton(labelledBy('Move up'), 'chevron-up', () => move(i, -1, r), i ? '' : 'off');
      const down = iconButton(labelledBy('Move down'), 'chevron-down', () => move(i, 1, r), i < rules.length - 1 ? '' : 'off');
      up.title = 'Move up';
      down.title = 'Move down';
      const del = iconButton(labelledBy('Delete'), 'trash', () => drop(i, r));
      del.title = 'Delete';
      return both ? [up, down, del] : [i > 0 && up, del];
    };

    const dest = (to) => [to && folder({ id: to.id, documents: find(to.id)?.documents ?? 1 }, 'small', { fly: false }),
      h('span', { class: 'cut', title: to?.name }, to?.name || 'another collection')];

    // Closes the one opened, once it is saved.
    const saved = (it) => {
      const from = goes.querySelector('li.open');
      opened = null;
      p.clean(from);
      p.at(`#/settings/collections/in-${at}`);
      return { from, to: () => rowAt(whereIs(rules, it.at, it.rule))?.querySelector('.route') };
    };

    // "Use this" under a rule. it: the opened one, or { rule, at } of one that is not.
    // Told apart by the rule as it stood when its button was drawn: saved, the rule has new words.
    const use = (it) => {
      const what = `Use ${said(draftOf(it.rule))}`;
      return (rewrite) => alone('open', what, () => suggest(it, rewrite, what));
    };
    // what: held while this is sent, also when "Try again" sends it.
    const suggest = (it, rewrite, what) => {
      const was = it.rule;
      let mine;
      let rule;
      let spot;
      return saveRules((copy) => {
        mine = copy.rules[placeOf(copy.rules, it.at, it.rule)];
        mine.value = rewrite;
      }, {
        send: (body) => {
          const before = sending.open;
          sending.open = what;
          return api.put('/api/collection-rules', body).finally(() => { sending.open = before; });
        },
        then: (place) => {
          spot = place(mine);
          rule = rules[spot];
        },
        land: () => {
          if (opened === it && !changed()) return saved(it);
          // Another is open by now.
          if (opened && opened.rule !== rule) return null;
          return { from: lineOf(was), to: () => (goes.contains(document.activeElement) ? null : rowAt(whereIs(rules, spot, rule))?.querySelector('.value > *, .route')) };
        },
      });
    };

    // The open rule's three fields. gone: it is no longer in the list, and what was typed can only be added.
    const openRow = (i, gone) => {
      const it = opened;
      const form = ruleForm(it.draft, gone ? 'Add' : 'Save', async (made, field) => {
        const sent = said(it.draft);
        let lost = false;
        let mine;
        await saveRules((copy) => {
          if (gone) { copy.rules.unshift(made); mine = made; return true; }
          try {
            mine = copy.rules[placeOf(copy.rules, it.at, it.rule)];
          } catch (e) {
            lost = true;
            throw e;
          }
          Object.assign(mine, made, { user_removed: false });
          return true;
        }, {
          at: field,
          from: it,
          then: (place) => {
            it.at = place(mine);
            it.rule = rules[it.at];
            it.gone = false;
          },
          land: () => {
            fresh = whereIs(rules, it.at, it.rule);
            // Another is open by now, or more was typed in this one.
            if (opened !== it || said(it.draft) !== sent) return null;
            return saved(it);
          },
        });
        // Gone from the newest list: show that, with what was typed.
        if (lost) await again();
      }, it.rule);
      const li = h('li', { class: ['open', gone && 'lost'] },
        gone && h('p', { class: 'warn-line', role: 'alert' }, 'This rule is gone: it was changed or deleted. What you typed is still here, and Add puts it in as a new rule.'),
        form, h('div', { class: 'acts' }, !gone && arrows(rules[i], i, true), button('Cancel', shut, 'small ghost')), h('div', { class: 'advised' }));
      li.rule = it.rule;
      if (!gone && it.rule.kind === 'ai') {
        // The verdict is on the words as saved, so it stands only while they do.
        const judged = () => (it.draft.kind === 'ai' && it.draft.value.trim() === it.rule.value.trim() ? it.rule.value : '');
        const line = advised.attach(li.lastChild, judged(), use(it));
        for (const type of ['input', 'change']) form.addEventListener(type, () => line.words(judged()));
      }
      return li;
    };

    const row = (r, i) => {
      if (openAt() === i) {
        opened.at = i;
        return openRow(i, false);
      }
      const note = may && wrong(r);
      const li = h('li', { class: fresh === i ? 'fresh' : null },
        may ? h('button', { type: 'button', class: 'route', 'aria-label': `Change: ${ruleText(r)}`, onclick: () => openRule(i, r) },
          h('span', { class: 'wraps' }, ruleText(r)), note && h('small', { class: 'warnish' }, note))
          : h('span', { class: 'route' }, h('span', { class: 'wraps' }, ruleText(r)), r.user_removed && h('small', { class: 'warnish' }, 'This person was removed.')),
        h('span', { class: 'dest' }, dest(find(r.collection.id) || r.collection)),
        may && h('span', { class: 'tools' }, arrows(r, i, false)),
        h('div', { class: 'advised' }));
      li.rule = r;
      if (may && r.kind === 'ai') {
        advised.attach(li.lastChild, r.value, use({ rule: r, at: i }));
      }
      return li;
    };

    const goes = part('col goes', () => {
      const other = may
        ? menu('Everything else goes to', list().map((f) => [String(f.id), f.name]), String(cols.default_id), async (v) => {
          const was = cols.default_id;
          await saveNow(p, 'collections', (copy) => { copy.default_id = Number(v); }, {
            undo: () => other.set(was), at: other, done: async (answer) => { cols = answer; await again(); },
          });
        }, 'bare')
        : h('span', { class: 'cut' }, usual()?.name || 'another collection');
      const rows = rules.map(row);
      if (opened && openAt() < 0) rows.splice(Math.min(opened.at, rows.length), 0, openRow(opened.at, true));
      return [
        h('div', { class: 'side-head' }, h('h3', { class: 'big' }, 'What goes where'), h('span', { class: 'hint' }, 'The higher one wins')),
        h('ol', { class: 'routes' }, rows,
          h('li', { class: 'else' }, h('span', { class: 'route' }, 'Everything else'),
            h('span', { class: 'dest' }, usual() && folder(art(usual()), 'small', { fly: false }), other))),
        may && !opened && list().length > 0 && ruleForm(add, 'Add', async (made, field) => {
          const { user } = add;
          await saveRules((copy) => { copy.rules.unshift(made); }, {
            at: field,
            land: () => {
              fresh = 0;
              const from = goes.querySelector(':scope > form');
              // What was typed meanwhile is another rule.
              if (add.value.trim() !== made.value || add.user !== user) return null;
              add.value = '';
              add.user = '';
              if (from) p.clean(from);
              return { from, to: () => goes.querySelector(':scope > form .value > *') };
            },
          });
        }),
        rules.length > 0 && h('p', { class: 'hint' }, 'A change here is for new documents. For those already filed, pick them in the Library and choose File again with AI under the three dots.'),
      ];
    });

    // A number is how Activity names a rule.
    const wanted = /^\d+$/.test(arg) ? Number(arg) - 1 : -1;
    if (may && rules[wanted]) {
      opened = { rule: rules[wanted], at: wanted, draft: draftOf(rules[wanted]), gone: false };
    }
    goes.draw();
    shelf.draw();
    // Each side stands still while its parts are drawn anew, so that a question asked in one stays.
    root.append(shelf, h('div', { class: 'two even' }, h('div', { class: 'thing col' }, one, slot), h('div', { class: 'side col' }, goes)));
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
