import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { fold } from '../common.js';
import { plural, holdHere, head, notice, failed, dialog, submitter, leaveRows } from './ui.js';

const TAX_KINDS = [['sender', 'Senders'], ['type', 'Types'], ['tag', 'Tags'], ['person', 'People']];
let taxKind = 'sender';

export async function taxonomy(c, ctx) {
  // The touch sizes of the buttons in the table live with the rules' styles.
  await loadStyles('settings/rules');
  // Without View no name is ever listed.
  if (!ctx.can('view')) {
    c.replaceChildren(head('Tags, types and senders', 'Your groups don’t let you view files, so no names are listed here. Someone who can view every collection sees all of them.'));
    return;
  }
  let find = '';
  // Deleting or merging could reach files somebody who sees only some collections does not know of.
  const full = ctx.me().all_collections;
  let drawn = 0;
  const draw = async () => {
    const mine = ++drawn;
    const kind = taxKind;
    let values;
    let error;
    try {
      ({ values } = await api.get('/api/taxonomy/' + kind));
    } catch (e) {
      error = e;
    }
    if (mine !== drawn) return;
    const table = h('div', { class: 'card tax' });
    const paint = () => {
      if (error) {
        table.replaceChildren(failed(error, draw));
        return;
      }
      // Somebody who does not see every collection is not shown what is used on the rest.
      const empty = full ? 'Nothing here yet.' : 'Names show here when they are used only on documents you can see. Someone who can view every collection sees all of them.';
      const shown = values.filter((v) => fold(v.name).includes(fold(find)));
      table.replaceChildren(h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, h('th', null, 'Name'), h('th', { class: 'num' }, 'Documents'), h('th'))),
        h('tbody', null, shown.length ? shown.map((v) => h('tr', { 'data-row': v.id },
          h('td', null, v.name), h('td', { class: 'num t2 nowrap' }, v.count.toLocaleString('en-GB'), !full && ' you can see'),
          h('td', { class: 'num nowrap' }, h('button', {
            type: 'button', class: 'icon-btn small', 'aria-label': `Actions for ${v.name}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false',
            onclick: (e) => ctx.menu(e.currentTarget, [
              { label: 'Rename', icon: 'edit', fn: () => taxDialog(ctx, kind, 'rename', v, values, draw) },
              ...(full ? [
                { label: 'Merge into…', icon: 'link', fn: () => taxDialog(ctx, kind, 'merge', v, values, draw) },
                { sep: true },
                { label: 'Delete', icon: 'trash', danger: true, fn: () => taxDialog(ctx, kind, 'delete', v, values, draw) },
              ] : []),
            ]),
          }, icon('more', 's'))))) : h('tr', null, h('td', { class: 't2', colspan: '3' }, find ? 'Nothing matches.' : empty)))));
    };
    const search = h('input', { class: 'field compact find', type: 'search', placeholder: 'Find', 'aria-label': 'Find', value: find });
    search.addEventListener('input', () => { find = search.value; paint(); });
    c.replaceChildren(head('Tags, types and senders', full ? 'Rename, merge or delete. You see what happens to the documents before anything changes.'
      : 'There may be files you cannot see, so only someone who sees every collection can merge or delete.'),
      h('div', { class: 'tabs', role: 'tablist' }, TAX_KINDS.map(([k, l]) => h('button', {
        type: 'button', role: 'tab', 'aria-selected': String(taxKind === k), onclick: (e) => {
          taxKind = k;
          find = '';
          for (const tab of e.currentTarget.parentNode.children) tab.setAttribute('aria-selected', String(tab === e.currentTarget));
          holdHere();
          leaveRows(c);
          draw();
        },
      }, l, taxKind === k && values && [' ', h('span', { class: 't3 fn' }, values.length)]))),
      h('div', { class: 'row-flex toolbar' }, search), table);
    paint();
  };
  await draw();
}

function taxDialog(ctx, kind, op, v, values, draw) {
  const base = `/api/taxonomy/${kind}/${v.id}`;
  const impactBox = h('div', { class: 'impact', role: 'status' }, h('span', { class: 'spinner' }));
  // ready() runs once the person can see what the change will do.
  const showImpact = (text, ready) => api.get(base + '/impact').then((i) => {
    const shown = i.samples.slice(0, 3);
    const more = i.documents + (i.in_trash || 0) - shown.length;
    impactBox.replaceChildren(h('p', null, text(i)), shown.length > 0 ? h('ul', { class: 'samples' }, shown.map((t) => h('li', null, t))) : '',
      shown.length > 0 && more > 0 ? h('p', { class: 'fn t3' }, `and ${more.toLocaleString('en-GB')} more`) : '');
    ready?.();
  }).catch((e) => impactBox.replaceChildren(notice(e.message)));
  const docs = (n) => plural(n, 'document', 'documents');
  const seesTrash = ctx.can('view') && ['trash', 'restore', 'empty_trash'].some((p) => ctx.can(p));
  // Those in Trash change too.
  const affected = (i) => {
    if (!seesTrash) return i.documents ? `${docs(i.documents)}, and any in the Trash,` : 'Any in the Trash';
    if (!i.in_trash) return docs(i.documents);
    return i.documents ? `${docs(i.documents + i.in_trash)}, ${i.in_trash} of them in Trash,` : `${docs(i.in_trash)} in Trash`;
  };
  const cancel = (close, cls) => h('button', { type: 'button', class: ['btn', cls], onclick: close }, 'Cancel');
  const done = async (close, text) => { close(); ctx.toast(text, { kind: 'ok' }); await draw(); return true; };
  if (op === 'rename') {
    dialog(ctx, { title: `Rename “${v.name}”` }, (close) => {
      const name = h('input', { class: 'field', value: v.name, 'aria-label': 'New name' });
      // What is typed takes the old name's place.
      name.addEventListener('focus', () => name.select(), { once: true });
      showImpact((i) => `${affected(i)} will show the new name.`);
      const { note, btn } = submitter('Rename', async () => {
        if (!name.value.trim()) throw new Error('Enter a name.');
        await api.post(base + '/rename', { name: name.value.trim() });
        return done(close, 'Renamed');
      });
      return { body: [name, impactBox, note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else if (op === 'merge') {
    dialog(ctx, { title: `Merge “${v.name}”`, desc: 'Every document moves to the one you keep. This one is deleted.' }, (close) => {
      let into = null;
      let seen = false;
      const { note, btn } = submitter('Merge', async () => {
        await api.post(base + '/merge', { into_id: into.id });
        return done(close, 'Merged');
      });
      // Its label holds a name of any length.
      btn.classList.add('merge-go');
      const ready = () => {
        btn.disabled = !(seen && into);
        btn.textContent = into ? `Merge into “${into.name}”` : 'Merge';
      };
      ready();
      showImpact((i) => `${affected(i)} will move.`, () => { seen = true; ready(); });
      const others = values.filter((x) => x.id !== v.id);
      // Enter chooses; only the button merges.
      const enter = (pick) => (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault();
        const x = pick();
        if (!x) return;
        choices[others.indexOf(x)].querySelector('input').checked = true;
        into = x;
        ready();
      };
      const choices = others.map((x) => h('label', { class: 'pick' },
        h('input', { type: 'radio', name: 'into', onchange: () => { into = x; ready(); }, onkeydown: enter(() => x) }),
        h('span', null, x.name), h('span', { class: 't3' }, x.count.toLocaleString('en-GB'))));
      // Always there, so that a screen reader hears it fill.
      const none = h('p', { class: 't2 none', role: 'status' }, others.length ? '' : 'There is nothing to merge into.');
      const search = h('input', {
        class: 'field', type: 'search', placeholder: 'Type to find the one to keep', 'aria-label': 'Find the one to keep',
        onkeydown: enter(() => {
          const left = others.filter((x, i) => !choices[i].hidden);
          return left.length === 1 ? left[0] : null;
        }),
        oninput: () => {
          const q = fold(search.value.trim());
          others.forEach((x, i) => {
            choices[i].hidden = !fold(x.name).includes(q);
            // What cannot be seen is not chosen.
            if (choices[i].hidden && into === x) { choices[i].querySelector('input').checked = false; into = null; ready(); }
          });
          if (others.length) none.textContent = choices.some((el) => !el.hidden) ? '' : 'Nothing matches.';
        },
      });
      return { body: [search, h('div', { class: 'picks', role: 'radiogroup', 'aria-label': 'Merge into' }, choices, none), impactBox, note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else {
    dialog(ctx, { title: `Delete “${v.name}”?`, desc: 'It is cleared from its documents; they keep their other details.' }, (close) => {
      const { note, btn } = submitter('Delete', async () => { await api.del(base); return done(close, 'Deleted'); }, { danger: true });
      btn.disabled = true;
      showImpact((i) => `${affected(i)} will lose this ${kind}.`, () => { btn.disabled = false; });
      return { body: [impactBox, note], foot: [cancel(close), btn] };
    });
  }
}
