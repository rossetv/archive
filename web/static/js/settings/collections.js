import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { sgroup, head, input, select, dialog, submitter, savebar, reload } from './ui.js';

const RULE_KINDS = [['recipient', 'Received at an address'], ['uploader', 'Uploaded by'], ['ai', 'The AI checks a plain-language rule']];

export async function collections(c, ctx) {
  const [cols, rulesReply] = await Promise.all([api.get('/api/collections'), api.get('/api/collection-rules')]);
  let people = [];
  if (ctx.can('manage_users')) people = (await api.get('/api/users')).users.filter((p) => !p.invited);
  const rows = cols.collections.map((x) => ({ ...x }));
  let defaultId = cols.default_id;
  const rules = rulesReply.rules.map((r) => ({ kind: r.kind, value: r.value || '', user: r.user || null, collection: r.collection }));
  let colsDirty = false;
  let rulesDirty = false;
  const bar = savebar(ctx, async () => {
    if (colsDirty) {
      if (rows.some((r) => !r.name.trim())) throw new Error('Every collection needs a name.');
      await api.put('/api/collections', { collections: rows.map((r) => ({ ...(r.id ? { id: r.id } : {}), name: r.name.trim() })), default_id: defaultId });
    }
    if (rulesDirty) {
      await api.put('/api/collection-rules', { rules: rules.map((r) => ({
        kind: r.kind, ...(r.kind === 'uploader' ? { user_id: r.user.id } : { value: r.value }), collection_id: r.collection.id,
      })) });
    }
    reload(ctx);
  }, () => reload(ctx));
  const touchCols = () => { colsDirty = true; bar.mark(); };
  const touchRules = () => { rulesDirty = true; bar.mark(); };
  const saved = () => rows.filter((r) => r.id);

  const draw = () => {
    c.replaceChildren(head('Collections', 'Every document belongs to one collection. Collections decide who can see it.',
      h('button', { type: 'button', class: 'btn', onclick: () => { rows.push({ name: '', seen_by: [], documents: 0 }); touchCols(); draw(); } }, icon('plus', 's'), 'New collection')));
    c.append(sgroup('Collections', 'A collection can be removed only when it has no documents.', h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'hide-phone' }, 'Seen by'), h('th', { class: 'num' }, 'Documents'), h('th'))),
      h('tbody', null, rows.map((r, i) => h('tr', null,
        h('td', null, input({ value: r.name, 'aria-label': 'Collection name', placeholder: 'Name', oninput: (e) => { r.name = e.target.value; touchCols(); } })),
        h('td', { class: 'hide-phone t2' }, r.seen_by.join(', ')),
        h('td', { class: 'num t2' }, r.documents.toLocaleString('en-GB')),
        h('td', { class: 'num' }, !r.documents && r.id !== defaultId && h('button', {
          type: 'button', class: 'icon-btn small', 'aria-label': `Remove ${r.name || 'collection'}`,
          onclick: () => { rows.splice(i, 1); touchCols(); draw(); },
        }, icon('trash', 's')))))))));
    const ruleRows = rules.map((r, i) => h('div', { class: 'rule' },
      h('span', { class: 'num' }, i + 1),
      h('div', { class: 'body' }, describeRule(r), h('div', { class: 's' },
        r.kind === 'ai' ? [h('span', { class: 'badge tiny accent' }, icon('sparkle', 's'), 'AI checks'), ' '] : [h('span', { class: 'badge tiny' }, 'Fixed'), ' '], `→ ${r.collection.name}`)),
      h('div', { class: 'acts' },
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move up', disabled: i === 0, onclick: () => { [rules[i - 1], rules[i]] = [rules[i], rules[i - 1]]; touchRules(); draw(); } }, icon('chevron-up', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Move down', disabled: i === rules.length - 1, onclick: () => { [rules[i + 1], rules[i]] = [rules[i], rules[i + 1]]; touchRules(); draw(); } }, icon('chevron-down', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Edit rule', onclick: () => ruleDialog(ctx, rules[i], saved(), people, (r2) => { rules[i] = r2; touchRules(); draw(); }) }, icon('edit', 's')),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Delete rule', onclick: () => { rules.splice(i, 1); touchRules(); draw(); } }, icon('trash', 's')))));
    const otherwise = h('div', { class: 'rule' }, h('span', { class: 'num' }, '—'),
      h('div', { class: 'body t2' }, 'Otherwise → ', select(saved().map((r) => [r.id, r.name]), defaultId, { 'aria-label': 'Default collection', onchange: (e) => { defaultId = Number(e.target.value); touchCols(); } })));
    c.append(sgroup('Rules', 'Checked in order; the first that matches decides. Fixed rules run first, then the AI checks the plain-language rules while it classifies.',
      [...ruleRows, otherwise],
      h('button', { type: 'button', class: 'btn small', disabled: !saved().length, onclick: () => ruleDialog(ctx, null, saved(), people, (r) => { rules.push(r); touchRules(); draw(); }) }, icon('plus', 's'), 'Add rule')));
  };
  draw();
}

function describeRule(r) {
  if (r.kind === 'recipient') return ['Received at ', h('span', { class: 'mono' }, r.value)];
  if (r.kind === 'uploader') return ['Uploaded by ', h('strong', null, r.user ? r.user.name : '')];
  return `“${r.value}”`;
}

function ruleDialog(ctx, rule, cols, people, onsave) {
  dialog(ctx, { title: rule ? 'Edit rule' : 'Add rule' }, (close) => {
    let kind = rule ? rule.kind : 'recipient';
    const value = h('input', { class: 'field', value: rule ? rule.value : '', 'aria-label': 'Value' });
    const who = select(people.map((p) => [p.id, p.name]), rule && rule.user ? rule.user.id : (people[0] ? people[0].id : ''), { class: 'field auto', 'aria-label': 'Person' });
    const valueLabel = h('span', { class: 'label' });
    const valueRow = h('label', null, valueLabel, value);
    const whoRow = h('label', null, h('span', { class: 'label' }, 'Person'), who);
    const target = select(cols.map((x) => [x.id, x.name]), rule ? rule.collection.id : (cols[0] ? cols[0].id : ''), { 'aria-label': 'Collection' });
    const paint = () => {
      valueRow.hidden = kind === 'uploader';
      whoRow.hidden = kind !== 'uploader';
      valueLabel.textContent = kind === 'recipient' ? 'Address received at' : 'Rule, in plain language';
      value.placeholder = kind === 'recipient' ? 'name@archive.example' : 'Payslips for Alex are private to Alex.';
    };
    const type = select(kinds(people), kind, { 'aria-label': 'Kind', onchange: (e) => { kind = e.target.value; paint(); } });
    paint();
    const { note, btn } = submitter('Save rule', async () => {
      const col = cols.find((x) => x.id === Number(target.value));
      if (kind === 'uploader') {
        const p = people.find((x) => x.id === Number(who.value));
        if (!p) throw new Error('Pick the person.');
        onsave({ kind, value: '', user: { id: p.id, name: p.name }, collection: { id: col.id, name: col.name } });
      } else {
        if (!value.value.trim()) throw new Error('Enter the rule.');
        onsave({ kind, value: value.value.trim(), user: null, collection: { id: col.id, name: col.name } });
      }
      close();
    });
    return {
      body: [h('label', null, h('span', { class: 'label' }, 'When'), type), valueRow, whoRow, h('label', null, h('span', { class: 'label' }, 'Send it to'), target), note],
      foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn],
    };
  });
}

// Choosing a person needs the user list, which only people who manage users can read.
const kinds = (people) => RULE_KINDS.filter(([k]) => k !== 'uploader' || people.length);
