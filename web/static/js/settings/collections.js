import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { sgroup, head, input, select, dialog, confirmDialog, submitter, savebar, addCleanup, reload } from './ui.js';
import { advice, noteSaved, tellCount } from './advice.js';
import { keptPlace, follow } from './saved.js';
import { replace } from '../router.js';

const RULE_KINDS = [['recipient', 'Received at an address'], ['sender', 'From an email address'], ['uploader', 'Added by'], ['ai', 'The AI checks a plain-language rule']];

// Under the name, for a screen too narrow for the column.
const seenBy = (r) => r.seen_by.length > 0 && h('div', { class: 'fn t3 seen-by' }, `Seen by ${r.seen_by.join(', ')}`);
const plain = (rules) => rules.filter((r) => r.kind === 'ai').map((r) => r.value);
const countCell = (r) => h('td', { class: 'num t2' }, r.documents.toLocaleString('en-GB'),
  r.in_trash > 0 && h('div', { class: 'fn t3 nowrap' }, `${r.in_trash.toLocaleString('en-GB')} in Trash`));
const seenCell = (r) => h('td', { class: 'hide-phone t2 wraps' }, h('div', { class: 'two-lines' }, r.seen_by.join(', ')));

const PARTIAL = 'There may be files you cannot see, so only someone who sees every collection can change what is here.';
const NO_VIEW = 'Your groups don’t let you view files, so you can’t change what is here. Someone who can view every collection can.';

// The plain-language rules a save made new, for the page drawn after it.
let fresh = [];

export async function collections(c, ctx) {
  const y = keptPlace();
  const saved = y === null ? [] : fresh;
  fresh = [];
  // From Activity: the rule with this number, opened once.
  const wanted = y === null && location.hash.split('/')[3];
  if (wanted) replace('#/settings/collections');
  const [cols, rulesReply] = await Promise.all([api.get('/api/collections'), api.get('/api/collection-rules'), loadStyles('settings/rules'), loadStyles('settings/advice')]);
  if (!(ctx.can('view') && ctx.me().all_collections)) {
    readOnly(c, ctx, cols, rulesReply.rules);
    return;
  }
  // Mail arrives at these addresses only, so no other can match a rule.
  const mail = await api.get('/api/settings/mail');
  const accepted = (mail.kind === 'ses' ? mail.ses_accept_for : mail.accept_for).split(',').map((a) => a.trim()).filter(Boolean);
  const neverMatches = (r) => r.kind === 'recipient' && !accepted.includes(r.value.toLowerCase())
    && (accepted.length ? `Never matches: mail arrives only at ${accepted.join(', ')}. Addresses are listed under Email inbox, “Addresses to accept”.`
      : 'Never matches yet: list the address under Email inbox, “Addresses to accept”.');
  let people = [];
  if (ctx.can('manage_users')) people = (await api.get('/api/users')).users;
  // What each save says it started from, so that it cannot undo what someone else made since.
  const read = { collections: cols.version, rules: rulesReply.version };
  const rows = cols.collections.map((x) => ({ ...x }));
  let defaultId = cols.default_id;
  // A collection that is not saved yet has a negative id, so rules can already point to it.
  let tempId = 0;
  const rules = rulesReply.rules.map((r) => ({ kind: r.kind, value: r.value || '', user: r.user || null, removed: Boolean(r.user_removed), collection: r.collection.id }));
  const nameOf = (id) => rows.find((x) => x.id === id)?.name.trim() || 'Unnamed collection';
  let colsDirty = false;
  let rulesDirty = false;
  const advised = advice('collection');
  addCleanup(advised.stop);
  const bar = savebar(ctx, async () => {
    let part;
    if (colsDirty) {
      const blank = rows.findIndex((r) => !r.name.trim());
      if (blank >= 0) throw Object.assign(new Error('Every collection needs a name.'), { field: nameFields()[blank] });
      const saved = await api.put('/api/collections', { version: read.collections, collections: rows.map((r) => ({ ...(r.id > 0 ? { id: r.id } : {}), name: r.name.trim() })), default_id: defaultId })
        .catch((e) => { throw rulesDirty ? Object.assign(e, { unsent: 'the rules' }) : e; });
      // The rules may follow this save only if they were read in the same state.
      if (read.rules === read.collections) read.rules = saved.version;
      read.collections = saved.version;
      for (const r of rows.filter((x) => x.id < 0)) {
        const { id } = saved.collections.find((x) => x.name.toLowerCase() === r.name.trim().toLowerCase());
        rules.forEach((rule) => { if (rule.collection === r.id) rule.collection = id; });
        r.id = id;
      }
      colsDirty = false;
      part = { saved: 'The collections were saved', rest: 'the rules' };
    }
    if (rulesDirty) {
      const sent = rules.filter((r) => !r.removed);
      try {
        await api.put('/api/collection-rules', { version: read.rules, rules: sent.map((r) => ({
          kind: r.kind, ...(r.kind === 'uploader' ? { user_id: r.user.id } : { value: r.value }), collection_id: r.collection,
        })) });
      } catch (e) { throw Object.assign(e, part); }
      tellCount();
      // A save that lands after the page was left is not news at the next visit.
      if (c.isConnected) {
        noteSaved('collection', plain(rulesReply.rules), plain(sent));
        const old = new Set(plain(rulesReply.rules).map((t) => t.trim()));
        fresh = plain(sent).map((t) => t.trim()).filter((t) => !old.has(t));
      }
    }
  }, () => reload(ctx), () => [rows.filter((r) => r.id > 0 || r.name.trim()), defaultId, rules]);
  const nameFields = () => c.querySelectorAll('.tbl.coll [aria-label="Collection name"]');
  const touchCols = () => { colsDirty = true; bar.mark(); };
  const touchRules = () => { rulesDirty = true; bar.mark(); };

  // A one-line box cuts a long name off on a phone, so there it is a box that grows with its words.
  // A phone, upright or on its side.
  const narrow = matchMedia('(width < 700px), (height < 500px)');
  const fit = (el) => { if (el.tagName === 'TEXTAREA') { el.style.height = 'auto'; el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`; } };
  const nameField = (r) => {
    const attrs = {
      'aria-label': 'Collection name', placeholder: 'Name',
      oninput: (e) => {
        const el = e.target;
        if (/\n/.test(el.value)) el.value = el.value.replace(/\n+/g, ' ');
        fit(el);
        r.name = el.value;
        touchCols();
        c.querySelectorAll(`[data-col="${r.id}"]`).forEach((x) => { x.textContent = nameOf(r.id); });
      },
    };
    if (!narrow.matches) return input({ value: r.name, ...attrs });
    const el = h('textarea', { class: 'field compact', rows: 1, ...attrs, onkeydown: (e) => { if (e.key === 'Enter') e.preventDefault(); } });
    el.value = r.name;
    return el;
  };
  // A window resized across that line takes the other box.
  const refit = () => nameFields().forEach((old, i) => {
    let el = old;
    if ((el.tagName === 'TEXTAREA') !== narrow.matches) old.replaceWith(el = nameField(rows[i]));
    fit(el);
  });
  addEventListener('resize', refit);
  addCleanup(() => removeEventListener('resize', refit));

  const removeCollection = (row) => {
    const pointing = rules.filter((r) => r.collection === row.id);
    const remove = () => {
      rows.splice(rows.indexOf(row), 1);
      touchCols();
      if (pointing.length) {
        pointing.forEach((r) => rules.splice(rules.indexOf(r), 1));
        touchRules();
      }
      draw();
    };
    if (!pointing.length) { remove(); return; }
    confirmDialog(ctx, {
      title: `Remove “${nameOf(row.id)}”?`, label: 'Remove',
      desc: pointing.length === 1 ? 'This rule files documents into it and is removed with it.' : 'These rules file documents into it and are removed with it.',
      extra: h('ul', { class: 'gone' }, pointing.map((r) => h('li', null, describeRule(r)))),
    }, remove);
  };

  // The page was drawn anew under the button pressed: the same one on the rule, else its neighbour.
  const focusRule = (i, ...names) => {
    const acts = c.querySelectorAll('.rule .acts')[i];
    const at = names.map((n) => acts?.querySelector(`[aria-label="${n}"]`)).find((b) => b && !b.disabled);
    const next = at || [...c.querySelectorAll('button')].find((b) => b.textContent === 'Add rule');
    if (!next) return;
    next.focus();
    // Clear of the app's bar above, by its scroll margin, and of the save bar below.
    next.scrollIntoView({ block: 'nearest', behavior: 'instant' });
    bar.clear(next);
  };

  // The save bar comes back to where the keyboard was when it came, which the dialog's buttons are not.
  const saveRule = (i) => {
    draw();
    queueMicrotask(() => {
      focusRule(i, 'Edit rule');
      touchRules();
      bar.clear(document.activeElement);
    });
  };

  const editRule = (rule, onsave) => dialogFor(ctx, rule, rows.map((x) => [x.id, nameOf(x.id)]), people, accepted, onsave);

  const draw = () => {
    c.replaceChildren(head('Collections', 'Every document belongs to one collection. Collections decide who can see it.',
      h('button', { type: 'button', class: 'btn primary', onclick: () => {
        rows.push({ id: --tempId, name: '', seen_by: [], documents: 0 });
        touchCols();
        draw();
        const added = nameFields()[rows.length - 1];
        added.focus();
        added.scrollIntoView({ block: 'center' });
      } }, icon('plus', 's'), 'New collection')));
    // Only what this person can do is asked of them.
    const own = ctx.can('view') ? [ctx.can('restore') && ctx.can('edit') && 'put those back and move them', ctx.can('empty_trash') && 'empty the Trash'].filter(Boolean) : [];
    const trash = own.length ? `${own.join(', or ')}.` : 'someone who can put those back and move them, or empty the Trash, has to do it.';
    c.append(sgroup('Collections', 'A collection can be removed only when it has no documents, none in Trash either: ' + trash, h('table', { class: 'tbl coll' },
      h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'hide-phone' }, 'Seen by'), h('th', { class: 'num' }, 'Documents'), h('th', { class: 'end' }))),
      h('tbody', null, rows.map((r) => h('tr', null,
        h('td', null, nameField(r), seenBy(r)),
        seenCell(r),
        countCell(r),
        h('td', { class: 'num' }, !r.documents && !r.in_trash && r.id !== defaultId && h('button', {
          type: 'button', class: 'icon-btn small', 'aria-label': `Remove ${r.name || 'collection'}`, onclick: () => removeCollection(r),
        }, icon('trash', 's')))))))));
    const ruleRows = rules.map((r, i) => {
      const row = ruleRow(r, i, nameOf(r.collection),
        r.removed ? 'This person was removed. The rule is dropped the next time the rules are saved.' : neverMatches(r),
        h('div', { class: 'acts' },
          h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move up', disabled: i === 0, onclick: () => { [rules[i - 1], rules[i]] = [rules[i], rules[i - 1]]; touchRules(); draw(); focusRule(i - 1, 'Move up', 'Move down'); } }, icon('chevron-up', 's')),
          h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move down', disabled: i === rules.length - 1, onclick: () => { [rules[i + 1], rules[i]] = [rules[i], rules[i + 1]]; touchRules(); draw(); focusRule(i + 1, 'Move down', 'Move up'); } }, icon('chevron-down', 's')),
          h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Edit rule', onclick: () => editRule(rules[i], (r2) => { rules[i] = r2; saveRule(i); }) }, icon('edit', 's')),
          h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Delete rule', onclick: () => { rules.splice(i, 1); touchRules(); draw(); focusRule(Math.min(i, rules.length - 1), 'Delete rule'); } }, icon('trash', 's'))));
      if (r.kind === 'ai') {
        advised.attach(row, r.value, (rewrite) => {
          rules[i] = { ...r, value: rewrite };
          touchRules();
          draw();
          focusRule(i, 'Edit rule');
        });
      }
      return row;
    });
    const otherwise = h('div', { class: 'rule otherwise' }, h('span', { class: 'num' }, '—'),
      h('div', { class: 'body t2' }, 'Otherwise → ', select(rows.filter((r) => r.id > 0).map((r) => [r.id, r.name]), defaultId, { 'aria-label': 'Default collection', onchange: (e) => { defaultId = Number(e.target.value); touchCols(); } })));
    c.append(sgroup('Rules', 'Checked from the top; the first that matches decides.',
      [...ruleRows, otherwise],
      h('button', { type: 'button', class: 'btn small', disabled: !rows.length, onclick: () => editRule(null, (r) => { rules.push(r); saveRule(rules.length - 1); }) }, icon('plus', 's'), 'Add rule')),
      h('p', { class: 'hint after' }, 'The AI checks plain-language rules while it classifies. Changing rules does not move documents already filed: to apply them, select those in the Library and choose Read again → File again with AI.'));
    refit();
  };
  draw();
  const loaded = advised.load().then(() => {
    const i = Number(wanted) - 1;
    if (rules[i]?.kind === 'ai' && advised.show(rules[i].value.trim())) c.querySelectorAll('.rule')[i].scrollIntoView({ block: 'center', behavior: 'instant' });
  });
  const isNew = (i) => rules[i]?.kind === 'ai' && saved.includes(rules[i].value.trim());
  if (y !== null) addCleanup(follow(y, loaded, () => [...c.querySelectorAll('.rule:not(.otherwise)')].filter((_, i) => isNew(i))));
}

// Somebody who does not see everything could not tell what a change would reach.
function readOnly(c, ctx, cols, rules) {
  const counts = ctx.can('view');
  const nameOf = (id) => cols.collections.find((x) => x.id === id)?.name || 'another collection';
  c.replaceChildren(head('Collections', 'Every document belongs to one collection. Collections decide who can see it.'),
    h('p', { class: 'hint' }, ctx.me().all_collections ? NO_VIEW : PARTIAL),
    sgroup('Collections', '', h('table', { class: 'tbl coll' },
      h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'hide-phone' }, 'Seen by'), counts && h('th', { class: 'num' }, 'Documents'))),
      h('tbody', null, cols.collections.map((r) => h('tr', null,
        h('td', { class: 'wraps' }, r.name, seenBy(r)),
        seenCell(r),
        counts && h('td', { class: 'num t2 nowrap' }, `${r.documents.toLocaleString('en-GB')} you can see`,
          r.in_trash > 0 && h('div', { class: 'fn t3' }, `${r.in_trash.toLocaleString('en-GB')} in Trash`))))))),
    sgroup('Rules', 'Checked from the top; the first that matches decides.', [
      ...rules.map((r, i) => ruleRow(r, i, r.collection.name, r.user_removed && 'This person was removed.')),
      h('div', { class: 'rule' }, h('span', { class: 'num' }, '—'), h('div', { class: 'body t2' }, 'Otherwise → ', nameOf(cols.default_id))),
    ]));
}

function ruleRow(r, i, target, note, acts) {
  return h('div', { class: 'rule' },
    h('span', { class: 'num' }, i + 1),
    h('div', { class: 'body' }, describeRule(r), h('div', { class: 's' },
      r.kind === 'ai' ? [h('span', { class: 'badge tiny accent' }, icon('sparkle', 's'), 'AI checks'), ' '] : [h('span', { class: 'badge tiny' }, 'Fixed'), ' '], '→ ', h('span', { 'data-col': r.collection.id ?? r.collection }, target)),
      note && h('div', { class: 's' }, note)),
    acts);
}

function describeRule(r) {
  if (r.kind === 'recipient') return ['Received at ', h('span', { class: 'mono' }, r.value)];
  if (r.kind === 'sender') {
    const domain = /^\*?@(.*)$/.exec(r.value)?.[1];
    return [domain ? 'Email from anyone at ' : 'Email from ', h('span', { class: 'mono' }, domain || r.value)];
  }
  if (r.kind === 'uploader') return ['Added by ', h('strong', null, r.user?.name || 'a removed person'), ', by upload, email or Claude'];
  return `“${r.value}”`;
}

function dialogFor(ctx, rule, targets, people, accepted, onsave) {
  dialog(ctx, { title: rule ? 'Edit rule' : 'Add rule' }, (close) => {
    let kind = rule ? rule.kind : 'recipient';
    const value = h('input', { class: 'field', value: rule ? rule.value : '', 'aria-label': 'Value' });
    // Without that list, an existing rule still shows who it names.
    const named = rule?.kind === 'uploader';
    const who = people.length
      ? select([['', 'Choose a person'], ...people.map((p) => [p.id, p.name])], named && !rule.removed ? rule.user.id : '', { class: 'field auto', 'aria-label': 'Person' })
      : h('input', { class: 'field', readonly: true, value: named ? rule.user.name || 'A removed person' : '', 'aria-label': 'Person' });
    const valueLabel = h('span', { class: 'label' });
    const senderHint = h('span', { class: 'hint', id: 'sender-hint' }, 'An address, or *@example.com for everyone at a domain. It counts only when your mail server has verified the sender. Mail filed before Archive kept that proof never matches, even if filed again with AI.');
    const addressHint = h('span', { class: 'hint', id: 'address-hint' }, accepted.length
      ? `One whole address that mail arrives at: ${accepted.join(', ')}. Add others under Email inbox, “Addresses to accept”.`
      : 'One whole address. Nothing matches it until it is listed under Email inbox, “Addresses to accept”.');
    const valueRow = h('label', null, valueLabel, value, senderHint, addressHint,
      h('datalist', { id: 'accepted-addresses' }, accepted.map((a) => h('option', { value: a }))));
    const whoRow = h('label', null, h('span', { class: 'label' }, 'Person'), who,
      h('span', { class: 'hint' }, 'Everything they add: what they upload, email in or have Claude file.'),
      !people.length && h('span', { class: 'hint' }, 'Only someone who may manage people can choose another person.'));
    const target = select(targets, rule ? rule.collection : targets[0][0], { 'aria-label': 'Collection' });
    const paint = () => {
      valueRow.hidden = kind === 'uploader';
      whoRow.hidden = kind !== 'uploader';
      const [label, placeholder] = {
        recipient: ['Address received at', 'name@archive.example'],
        sender: ['Sent from', 'billing@example.com'],
      }[kind] || ['Rule, in plain language', 'Payslips for Alex are private to Alex.'];
      valueLabel.textContent = label;
      value.placeholder = placeholder;
      senderHint.hidden = kind !== 'sender';
      addressHint.hidden = kind !== 'recipient';
      const hint = { sender: senderHint, recipient: addressHint }[kind];
      if (hint) value.setAttribute('aria-describedby', hint.id);
      else value.removeAttribute('aria-describedby');
      if (kind === 'recipient') value.setAttribute('list', 'accepted-addresses');
      else value.removeAttribute('list');
    };
    // Only people who manage users can list who there is to choose from.
    const noPeople = !people.length && !named;
    const kinds = RULE_KINDS.map(([k, label]) => [k, k === 'uploader' && noPeople ? `${label} (needs someone who manages people)` : label]);
    const type = select(kinds, kind, { 'aria-label': 'Kind', onchange: (e) => { kind = e.target.value; paint(); } });
    type.querySelector('[value="uploader"]').disabled = noPeople;
    paint();
    const { note, btn } = submitter('Save rule', async () => {
      const collection = Number(target.value);
      if (kind === 'uploader') {
        const p = people.find((x) => x.id === Number(who.value));
        if (people.length && !p) throw new Error('Pick the person.');
        onsave({ kind, value: '', user: p ? { id: p.id, name: p.name } : rule.user, removed: !p && rule.removed, collection });
      } else {
        if (!value.value.trim()) throw new Error('Enter the rule.');
        // A rule already there stays as it is; a new one has to be able to match.
        if (kind === 'recipient' && value.value.trim() !== rule?.value && !/^[^\s@*,]+@[^\s@*,]+$/.test(value.value.trim())) {
          throw new Error('Enter one whole address, such as name@example.com. A rule of this kind matches nothing else.');
        }
        onsave({ kind, value: value.value.trim(), user: null, removed: false, collection });
      }
      close();
    });
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'When'), type), valueRow, whoRow, h('label', null, h('span', { class: 'label' }, 'Send it to'), target), note],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
  });
}
