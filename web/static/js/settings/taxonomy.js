import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { plural, head, select, notice, dialog, submitter } from './ui.js';

const TAX_KINDS = [['sender', 'Senders'], ['type', 'Types'], ['tag', 'Tags'], ['person', 'People']];
let taxKind = 'sender';

export async function taxonomy(c, ctx) {
  let find = '';
  const draw = async () => {
    const { values } = await api.get('/api/taxonomy/' + taxKind);
    const table = h('div', { class: 'card' });
    const paint = () => {
      const shown = values.filter((v) => v.name.toLowerCase().includes(find.toLowerCase()));
      table.replaceChildren(h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'num' }, 'Documents'), h('th'))),
        h('tbody', null, shown.length ? shown.map((v) => h('tr', null,
          h('td', null, v.name), h('td', { class: 'num t2' }, v.count.toLocaleString('en-GB')),
          h('td', { class: 'num nowrap' }, h('button', {
            type: 'button', class: 'icon-btn small', 'aria-label': `Actions for ${v.name}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false',
            onclick: (e) => ctx.menu(e.currentTarget, [
              { label: 'Rename', icon: 'edit', fn: () => taxDialog(ctx, 'rename', v, values, draw) },
              { label: 'Merge into…', icon: 'link', fn: () => taxDialog(ctx, 'merge', v, values, draw) },
              { sep: true },
              { label: 'Delete', icon: 'trash', danger: true, fn: () => taxDialog(ctx, 'delete', v, values, draw) },
            ]),
          }, icon('more', 's'))))) : h('tr', null, h('td', { class: 't2', colspan: '3' }, find ? 'Nothing matches.' : 'Nothing here yet.')))));
    };
    const search = h('input', { class: 'field compact find', type: 'search', placeholder: 'Find', 'aria-label': 'Find', value: find });
    search.addEventListener('input', () => { find = search.value; paint(); });
    c.replaceChildren(head('Tags, types and senders', 'Rename, merge or delete. You see what happens to the documents before anything changes.'),
      h('div', { class: 'tabs', role: 'tablist' }, TAX_KINDS.map(([k, l]) => h('button', {
        type: 'button', role: 'tab', 'aria-selected': String(taxKind === k), onclick: () => { taxKind = k; find = ''; draw(); },
      }, l, taxKind === k && [' ', h('span', { class: 't3 fn' }, values.length)]))),
      h('div', { class: 'row-flex toolbar' }, search), table);
    paint();
  };
  await draw();
}

function taxDialog(ctx, op, v, values, draw) {
  const base = `/api/taxonomy/${taxKind}/${v.id}`;
  const impactBox = h('div', { class: 'impact', role: 'status' }, h('span', { class: 'spinner' }));
  const showImpact = (text) => api.get(base + '/impact').then((i) => {
    impactBox.replaceChildren(h('p', null, text(i)), i.samples.length && h('ul', { class: 'samples' }, i.samples.map((t) => h('li', null, t))));
  }).catch((e) => impactBox.replaceChildren(notice(e.message)));
  const docs = (n) => plural(n, 'document', 'documents');
  const cancel = (close) => h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel');
  if (op === 'rename') {
    dialog(ctx, { title: `Rename “${v.name}”` }, (close) => {
      const name = h('input', { class: 'field', value: v.name, 'aria-label': 'New name' });
      showImpact((i) => `${docs(i.documents)} will show the new name.`);
      const { note, btn } = submitter('Rename', async () => {
        if (!name.value.trim()) throw new Error('Enter a name.');
        await api.post(base + '/rename', { name: name.value.trim() });
        close(); await draw();
      });
      return { body: [name, impactBox, note], foot: [cancel(close), btn] };
    });
  } else if (op === 'merge') {
    dialog(ctx, { title: `Merge “${v.name}”`, desc: 'Every document moves to the one you keep. This one is deleted.' }, (close) => {
      const others = values.filter((x) => x.id !== v.id);
      const into = select(others.map((x) => [x.id, `${x.name} (${x.count})`]), others[0] ? others[0].id : '', { class: 'field auto', 'aria-label': 'Merge into' });
      showImpact((i) => `${docs(i.documents)} will move.`);
      const { note, btn } = submitter('Merge', async () => {
        if (!others.length) throw new Error('There is nothing to merge into.');
        await api.post(base + '/merge', { into_id: Number(into.value) });
        close(); await draw();
      });
      return { body: [h('label', null, h('span', { class: 'label' }, 'Merge into'), into), impactBox, note], foot: [cancel(close), btn] };
    });
  } else {
    dialog(ctx, { title: `Delete “${v.name}”?`, desc: 'It is cleared from its documents; they keep their other details.' }, (close) => {
      showImpact((i) => `${docs(i.documents)} will lose this ${taxKind}.`);
      const { note, btn } = submitter('Delete', async () => { await api.del(base); close(); await draw(); }, { danger: true });
      return { body: [impactBox, note], foot: [cancel(close), btn] };
    });
  }
}
