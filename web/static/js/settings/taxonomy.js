import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { fold } from '../common.js';
import { addCleanup, plural, holdHere, head, notice, failed, dialog, submitter, leaveRows } from './ui.js';

const TAX_KINDS = [['sender', 'Senders'], ['type', 'Types'], ['tag', 'Tags'], ['person', 'People']];
const MANY = { sender: 'senders', type: 'types', tag: 'tags', person: 'people' };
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
  const picked = new Set();
  let anchor = null; // the last row ticked by itself, where a range starts
  let bar = null;
  let gone = false;
  const drop = () => { bar?.remove(); bar = null; };
  addCleanup(() => { gone = true; drop(); });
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
    if (mine !== drawn || gone) return;
    let shown = [];
    let all = null;
    const act = (op) => taxDialog(ctx, kind, op, values.filter((v) => picked.has(v.id)), values, async () => {
      picked.clear();
      await draw();
      // The bar went with the keyboard's place on it. Not the search box: that would raise a phone's keyboard.
      if ([document.body, document.getElementById('page')].includes(document.activeElement)) (c.querySelector('.tax .check') || c.querySelector('[aria-selected="true"]'))?.focus({ preventScroll: true });
    });
    const clear = () => { picked.clear(); mark(); all.focus({ preventScroll: true }); };
    // Ticks change on the rows as they are: drawing them again would lose the focus.
    const mark = () => {
      for (const box of table.querySelectorAll('[data-pick]')) box.setAttribute('aria-checked', String(picked.has(Number(box.dataset.pick))));
      all?.setAttribute('aria-checked', String(shown.length > 0 && shown.every((v) => picked.has(v.id))));
      if (!picked.size) return drop();
      if (!bar) {
        bar = h('div', { class: 'savebar glass tax-bar', role: 'region', 'aria-label': 'Selection' },
          h('span', { class: 'msg', role: 'status' }),
          h('button', { type: 'button', class: 'btn ghost small', onclick: clear }, 'Clear'),
          h('button', { type: 'button', class: 'btn small', onclick: () => act('merge') }, 'Merge into…'),
          h('button', { type: 'button', class: 'btn danger small', onclick: () => act('delete') }, 'Delete'));
        ctx.barHost.append(bar);
      }
      bar.querySelector('.msg').textContent = `${picked.size.toLocaleString('en-GB')} selected`;
    };
    const tick = (id, range) => {
      const ids = shown.map((v) => v.id);
      const from = ids.indexOf(anchor);
      const to = ids.indexOf(id);
      const on = !picked.has(id);
      const reach = range && from >= 0 ? ids.slice(Math.min(from, to), Math.max(from, to) + 1) : [id];
      for (const x of reach) {
        if (on) picked.add(x);
        else picked.delete(x);
      }
      anchor = id;
      mark();
    };
    const tickAll = () => {
      const on = !shown.every((v) => picked.has(v.id));
      picked.clear();
      if (on) shown.forEach((v) => picked.add(v.id));
      mark();
    };
    const box = (label, attrs) => h('button', {
      type: 'button', class: 'check', role: 'checkbox', 'aria-checked': 'false', 'aria-label': label,
      // Shift would select the words between the two clicks.
      onmousedown: (e) => { if (e.shiftKey) e.preventDefault(); }, ...attrs,
    }, icon('check', 's'));
    const table = h('div', { class: 'card tax' });
    const paint = () => {
      if (error) {
        table.replaceChildren(failed(error, draw));
        drop();
        return;
      }
      // Somebody who does not see every collection is not shown what is used on the rest.
      const empty = full ? 'Nothing here yet.' : 'Names show here when they are used only on documents you can see. Someone who can view every collection sees all of them.';
      shown = values.filter((v) => fold(v.name).includes(fold(find)));
      // What cannot be seen is not acted on.
      const here = new Set(shown.map((v) => v.id));
      for (const id of picked) if (!here.has(id)) picked.delete(id);
      all = full && shown.length ? box('Select all shown', { onclick: tickAll }) : null;
      table.replaceChildren(h('table', { class: 'tbl' },
        h('thead', null, h('tr', null, full && h('th', { class: 'tick' }, all), h('th', null, 'Name'), h('th', { class: 'num' }, 'Documents'), h('th'))),
        h('tbody', null, shown.length ? shown.map((v) => h('tr', { 'data-row': v.id },
          full && h('td', { class: 'tick' }, box(`Select ${v.name}`, { 'data-pick': v.id, onclick: (e) => tick(v.id, e.shiftKey) })),
          h('td', null, v.name), h('td', { class: 'num t2 nowrap' }, v.count.toLocaleString('en-GB'), !full && ' you can see'),
          h('td', { class: 'num nowrap' }, h('button', {
            type: 'button', class: 'icon-btn small', 'aria-label': `Actions for ${v.name}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false',
            onclick: (e) => ctx.menu(e.currentTarget, [
              { label: 'Rename', icon: 'edit', fn: () => taxDialog(ctx, kind, 'rename', [v], values, draw) },
              ...(full ? [
                { label: 'Merge into…', icon: 'link', fn: () => taxDialog(ctx, kind, 'merge', [v], values, draw) },
                { sep: true },
                { label: 'Delete', icon: 'trash', danger: true, fn: () => taxDialog(ctx, kind, 'delete', [v], values, draw) },
              ] : []),
            ]),
          }, icon('more', 's'))))) : h('tr', null, h('td', { class: 't2', colspan: full ? '4' : '3' }, find ? 'Nothing matches.' : empty)))));
      mark();
    };
    const search = h('input', { class: 'field compact find', type: 'search', placeholder: 'Find', 'aria-label': 'Find', value: find });
    search.addEventListener('input', () => { find = search.value; paint(); });
    c.replaceChildren(head('Tags, types and senders', full ? 'Rename, merge or delete. You see what happens to the documents before anything changes.'
      : 'There may be files you cannot see, so only someone who sees every collection can merge or delete.'),
      h('div', { class: 'tabs', role: 'tablist' }, TAX_KINDS.map(([k, l]) => h('button', {
        type: 'button', role: 'tab', 'aria-selected': String(taxKind === k), onclick: (e) => {
          taxKind = k;
          find = '';
          picked.clear();
          drop();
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

// vs: the values to change, more than one only for a merge or a delete.
function taxDialog(ctx, kind, op, vs, values, draw) {
  const [v] = vs;
  const many = vs.length > 1;
  const list = `/api/taxonomy/${kind}`;
  const base = `${list}/${v.id}`;
  const count = `${vs.length.toLocaleString('en-GB')} ${MANY[kind]}`;
  const NAMED = 10;
  const names = many && h('p', { class: 't2 names' }, vs.slice(0, NAMED).map((x) => x.name).join(', '),
    vs.length > NAMED && ` and ${(vs.length - NAMED).toLocaleString('en-GB')} more`);
  const impactBox = h('div', { class: 'impact', role: 'status' }, h('span', { class: 'spinner' }));
  let asked = 0;
  // ready() runs once the person can see what the change will do. Only the last one asked for is shown.
  const showImpact = (text, ready, ids = vs.map((x) => x.id)) => {
    const mine = ++asked;
    return (many ? api.post(`${list}/impact`, { ids }) : api.get(`${base}/impact`)).then((i) => {
      if (mine === asked) paintImpact(i, text, ready);
    }).catch((e) => { if (mine === asked) impactBox.replaceChildren(notice(e.message)); });
  };
  const paintImpact = (i, text, ready) => {
    const shown = i.samples.slice(0, 3);
    const more = i.documents + (i.in_trash || 0) - shown.length;
    impactBox.replaceChildren(h('p', null, text(i)), shown.length > 0 ? h('ul', { class: 'samples' }, shown.map((t) => h('li', null, t))) : '',
      shown.length > 0 && more > 0 ? h('p', { class: 'fn t3' }, `and ${more.toLocaleString('en-GB')} more`) : '');
    ready?.();
  };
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
    dialog(ctx, { title: many ? `Merge ${count}` : `Merge “${v.name}”`, desc: `Every document moves to the one you keep. ${many ? 'The others are' : 'This one is'} deleted.` }, (close) => {
      let into = null;
      let seen = false;
      const { note, btn } = submitter('Merge', async () => {
        if (!many) await api.post(base + '/merge', { into_id: into.id });
        else await api.post(`${list}/merge`, { ids: moving(), into_id: into.id });
        return done(close, 'Merged');
      });
      // Its label holds a name of any length.
      btn.classList.add('merge-go');
      const ready = () => {
        btn.disabled = !(seen && into);
        btn.textContent = into ? `Merge into “${into.name}”` : 'Merge';
      };
      // One of those selected may be the one to keep.
      const moving = () => vs.map((x) => x.id).filter((id) => id !== into?.id);
      let told = '';
      const choose = (x) => {
        into = x;
        if (told !== String(moving())) {
          told = String(moving());
          seen = false;
          showImpact((i) => `${affected(i)} will move.`, () => { seen = true; ready(); }, moving());
        }
        ready();
      };
      choose(null);
      // Those selected come first: one of them is most often the one to keep.
      const others = many ? [...vs, ...values.filter((x) => !vs.includes(x))] : values.filter((x) => x.id !== v.id);
      // Enter chooses; only the button merges.
      const enter = (pick) => (e) => {
        if (e.key !== 'Enter') return;
        e.preventDefault();
        const x = pick();
        if (!x) return;
        choices[others.indexOf(x)].querySelector('input').checked = true;
        choose(x);
      };
      const choices = others.map((x) => h('label', { class: 'pick' },
        h('input', { type: 'radio', name: 'into', onchange: () => choose(x), onkeydown: enter(() => x) }),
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
            if (choices[i].hidden && into === x) { choices[i].querySelector('input').checked = false; choose(null); }
          });
          if (others.length) none.textContent = choices.some((el) => !el.hidden) ? '' : 'Nothing matches.';
        },
      });
      return { body: [names, search, h('div', { class: 'picks', role: 'radiogroup', 'aria-label': 'Merge into' }, choices, none), impactBox, note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else {
    dialog(ctx, { title: many ? `Delete ${count}?` : `Delete “${v.name}”?`, desc: `${many ? 'They are cleared from their' : 'It is cleared from its'} documents, which keep their other details.` }, (close) => {
      const { note, btn } = submitter('Delete', async () => {
        if (!many) await api.del(base);
        else await api.post(`${list}/delete`, { ids: vs.map((x) => x.id) });
        return done(close, 'Deleted');
      }, { danger: true });
      btn.disabled = true;
      showImpact((i) => `${affected(i)} will lose ${many ? `these ${MANY[kind]}` : `this ${kind}`}.`, () => { btn.disabled = false; });
      return { body: [names, impactBox, note], foot: [cancel(close), btn] };
    });
  }
}
