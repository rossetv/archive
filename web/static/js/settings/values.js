// The values of an attribute that keeps a list of them: names, or accounts with their IDs.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { fold } from '../common.js';
import { addCleanup, holdHere, notice, failed, dialog, submitter } from './ui.js';
import { seesTrash, docs, DEFAULTS } from './attribute-delete.js';

// What the ready-made lists are called, and one and several of what they hold.
const WORDS = {
  sender: ['Senders', 'sender', 'senders'],
  type: ['Types', 'type', 'types'],
  person: ['People', 'person', 'people'],
  tag: ['Tags', 'tag', 'tags'],
  account: ['Accounts', 'account', 'accounts'],
};
// Find shows once a list is longer than this.
const SHORT = 8;

// The documents a change reaches, in words. Those in Trash are counted only for who may see it.
export function affected(ctx, i) {
  if (!seesTrash(ctx)) return i.documents ? `${docs(i.documents)}, and any in the Trash,` : 'Any in the Trash';
  if (!i.in_trash) return docs(i.documents);
  return i.documents ? `${docs(i.documents + i.in_trash)}, ${i.in_trash} of them in Trash,` : `${docs(i.in_trash)} in Trash`;
}

const capital = (text) => text.charAt(0).toUpperCase() + text.slice(1);

// The words of one list: what it is headed, and what one and several of its values are. A renamed
// ready-made one has the words of the household's own.
function wordsFor({ builtin, kind, name }) {
  const ready = name === DEFAULTS[builtin] && WORDS[builtin];
  const [title, one, many] = ready || (kind === 'id' ? ['IDs', 'account', 'accounts'] : ['Names', 'name', 'names']);
  return { title, one, many };
}

// An account is called by its own name, else its sender's, else its ID.
const nameOf = (v) => (v.ids ? v.own || v.of || v.ids[0] : v.name);
// Where one account is asked about, its ID tells it from another of the same name.
const called = (v) => (v.ids && nameOf(v) !== v.ids[0] ? `${nameOf(v)} · ${v.ids[0]}` : nameOf(v));
const searched = (v) => fold([nameOf(v), v.of, ...(v.also || []), ...(v.ids || [])].filter(Boolean).join('\n'));

// attribute is {key, builtin, kind, name}; changed() is called after each change, as the counts above may have moved.
// sender is what a sender is called. The section's renamed() is for when the attribute has a new name.
export async function values(ctx, attribute, changed, sender) {
  const { key, kind } = attribute;
  const list = `/api/taxonomy/${key}`;
  const isId = kind === 'id';
  let words = wordsFor(attribute);
  const title = h('div', { class: 'ttl' }, words.title);
  const renamed = () => {
    words = wordsFor(attribute);
    title.textContent = words.title;
  };
  // Deleting or merging could reach files somebody who sees only some collections does not know of.
  const full = ctx.me().all_collections;
  const head = (sub) => h('div', { class: 'sgroup-h' }, h('div', null, title, h('div', { class: 'subt' }, sub)));
  // Without View no name is ever listed.
  if (!ctx.can('view')) {
    return Object.assign(h('section', { class: 'sgroup attr-values' },
      head('Your groups don’t let you view files, so no names are listed here. Someone who can view every collection sees all of them.')), { renamed });
  }

  let all = [];
  let error;
  let find = '';
  let opened = null;
  let drawn = 0;
  const picked = new Set();
  let anchor = null; // the last row ticked by itself, where a range starts
  let bar = null;
  let gone = false;
  let shown = [];
  let allBox = null;
  const drop = () => { bar?.remove(); bar = null; };
  addCleanup(() => { gone = true; drop(); });

  const table = h('div', { class: 'card tax' });
  const search = h('input', { class: 'field compact find', type: 'search', placeholder: 'Find', 'aria-label': 'Find' });
  const toolbar = h('div', { class: 'row-flex toolbar' }, search);
  const section = h('section', { class: 'sgroup attr-values' },
    head(!full ? 'There may be files you cannot see, so only someone who sees every collection can merge or delete.'
      : isId ? `Each is named after the ${sender} its documents share, until you give it a name of your own.`
        : 'New ones join as documents are filed. Merge two that are the same, and Archive remembers both names.'),
    toolbar, table);

  const load = async () => {
    const mine = ++drawn;
    let got;
    let wrong;
    try {
      got = await api.get(list);
    } catch (e) {
      wrong = e;
    }
    if (mine !== drawn || gone) return false;
    error = wrong;
    if (got) all = got.values;
    paint();
    return true;
  };
  const redraw = async () => {
    if (await load()) await changed();
  };
  const after = async () => {
    picked.clear();
    await redraw();
    // The bar went with the keyboard's place on it. Not the search box: that would raise a phone's keyboard.
    // With no row left, it is the page's own menu.
    if ([document.body, document.getElementById('page')].includes(document.activeElement)) (table.querySelector('.check') || document.querySelector('.attr-head button'))?.focus({ preventScroll: true });
  };
  const act = (op, vs, taken) => valueDialog(ctx, { key, isId, words, sender }, op, vs, all, after, taken);

  // Ticks change on the rows as they are: drawing them again would lose the focus.
  const mark = () => {
    for (const box of table.querySelectorAll('[data-pick]')) box.setAttribute('aria-checked', String(picked.has(Number(box.dataset.pick))));
    allBox?.setAttribute('aria-checked', String(shown.length > 0 && shown.every((v) => picked.has(v.id))));
    if (!picked.size) return drop();
    if (!bar) {
      const chosen = () => all.filter((v) => picked.has(v.id));
      bar = h('div', { class: 'savebar glass tax-bar', role: 'region', 'aria-label': 'Selection' },
        h('span', { class: 'msg', role: 'status' }),
        h('button', { type: 'button', class: 'btn ghost small', onclick: () => { picked.clear(); mark(); allBox.focus({ preventScroll: true }); } }, 'Clear'),
        h('button', { type: 'button', class: 'btn small', onclick: () => act('merge', chosen()) }, 'Merge into…'),
        h('button', { type: 'button', class: 'btn danger small', onclick: () => act('delete', chosen()) }, 'Delete'));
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

  // Takes one other name or ID off a value, with the way to put it back.
  const remove = async (v, text) => {
    const path = `${list}/${v.id}/${isId ? 'ids' : 'names'}`;
    const body = isId ? { id: text } : { name: text };
    try {
      await api.del(path, body);
    } catch (e) {
      // Documents print the ID, so what happens to them is shown first.
      if (e.impact) act('removeId', [v], { id: text, impact: e.impact });
      else ctx.toast(capital(e.message), { kind: 'bad' });
      return;
    }
    ctx.toast(isId ? `${text} is no longer part of ${nameOf(v)}` : `“${text}” is no longer another name for ${nameOf(v)}`, {
      undo: async () => { await api.post(path, body); await redraw(); },
    });
    holdHere();
    await redraw();
  };

  const open = (id) => {
    opened = id;
    holdHere();
    paint();
  };
  // What else a value is written as, or an account's IDs.
  const under = (v) => {
    const items = isId ? v.ids || [] : v.also || [];
    if (!items.length && !isId) return null;
    const from = v.own && v.of ? ` · from ${v.of}` : '';
    const isOpen = opened === v.id;
    const line = (text, chevron) => h('button', {
      type: 'button', class: 'also', 'aria-expanded': String(isOpen), onclick: () => open(isOpen ? null : v.id),
    }, h('span', null, text), icon(chevron, 's'));
    if (!isOpen) return line(isId ? items.join(' · ') + from : `Also written as ${items.join(', ')}`, 'chevron-down');
    return [
      line(isId ? `Its ${items.length > 1 ? 'IDs' : 'ID'}${from}` : 'Also written as', 'chevron-up'),
      h('div', { class: 'chips' }, items.map((text) => h('span', { class: 'chip small has-x' }, text, full && h('button', {
        type: 'button', class: 'x', 'aria-label': `Remove ${text}`, onclick: (e) => busy(e.currentTarget, () => remove(v, text)),
      }, icon('close', 's')))),
      isId && full && h('button', { type: 'button', class: 'chip small outline', onclick: () => act('addId', [v]) }, icon('plus', 's'), 'Add an ID')),
    ];
  };

  const menu = (v, anchorEl) => ctx.menu(anchorEl, [
    { label: 'Rename', icon: 'edit', fn: () => act('rename', [v]) },
    ...(full ? [
      ...(isId && v.own && v.of ? [{
        label: `Name it after ${v.of}`,
        icon: 'undo',
        fn: async () => {
          try {
            await api.post(`${list}/${v.id}/own-name`, { name: '' });
          } catch (e) {
            ctx.toast(capital(e.message), { kind: 'bad' });
            return;
          }
          ctx.toast('Renamed', { kind: 'ok' });
          await after();
        },
      }] : []),
      { label: 'Merge into…', icon: 'link', fn: () => act('merge', [v]) },
      ...(isId ? [{ label: 'Add an ID', icon: 'plus', fn: () => act('addId', [v]) }] : []),
      { sep: true },
      { label: 'Delete', icon: 'trash', danger: true, fn: () => act('delete', [v]) },
    ] : []),
  ]);

  const paint = () => {
    toolbar.hidden = Boolean(error) || (all.length <= SHORT && !find);
    if (error) {
      table.replaceChildren(failed(error, load));
      drop();
      return;
    }
    // Somebody who does not see every collection is not shown what is used on the rest.
    const empty = full ? 'Nothing here yet.' : 'Names show here when they are used only on documents you can see. Someone who can view every collection sees all of them.';
    shown = all.filter((v) => searched(v).includes(fold(find)));
    // What cannot be seen is not acted on.
    const here = new Set(shown.map((v) => v.id));
    for (const id of picked) if (!here.has(id)) picked.delete(id);
    allBox = full && shown.length ? box('Select all shown', { onclick: tickAll }) : null;
    table.replaceChildren(h('table', { class: 'tbl' },
      h('thead', null, h('tr', null, full && h('th', { class: 'tick' }, allBox), h('th', { class: 'of' }, 'Name'), h('th', { class: 'num' }, 'Documents'), h('th'))),
      h('tbody', null, shown.length ? shown.map((v) => h('tr', { 'data-row': v.id },
        full && h('td', { class: 'tick' }, box(`Select ${nameOf(v)}`, { 'data-pick': v.id, onclick: (e) => tick(v.id, e.shiftKey) })),
        h('td', null, nameOf(v), under(v)),
        h('td', { class: 'num t2 nowrap' }, v.count.toLocaleString('en-GB'), !full && ' you can see'),
        h('td', { class: 'num nowrap' }, h('button', {
          type: 'button', class: 'icon-btn small', 'aria-label': `Actions for ${nameOf(v)}`, 'aria-haspopup': 'menu', 'aria-expanded': 'false',
          onclick: (e) => menu(v, e.currentTarget),
        }, icon('more', 's'))))) : h('tr', null, h('td', { class: 't2', colspan: full ? '4' : '3' }, find ? 'Nothing matches.' : empty)))));
    mark();
  };
  search.addEventListener('input', () => { find = search.value; paint(); });
  await load();
  return Object.assign(section, { renamed, reread: redraw });
}

// vs: the values to change, more than one only for a merge or a delete. taken: the ID to remove that documents
// print, with what the server said of them.
function valueDialog(ctx, { key, isId, words, sender }, op, vs, all, draw, taken) {
  const [v] = vs;
  const many = vs.length > 1;
  const list = `/api/taxonomy/${key}`;
  const base = `${list}/${v.id}`;
  const count = `${vs.length.toLocaleString('en-GB')} ${words.many}`;
  const NAMED = 10;
  const names = many && h('p', { class: 't2 names' }, vs.slice(0, NAMED).map(called).join(', '),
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
  const cancel = (close, cls) => h('button', { type: 'button', class: ['btn', cls], onclick: close }, 'Cancel');
  const done = async (close, text) => { close(); ctx.toast(text, { kind: 'ok' }); await draw(); return true; };

  if (op === 'rename') {
    const was = isId ? v.own || v.of || '' : v.name;
    const desc = isId && !v.own && v.of ? `It is named after its ${sender}. Your own name takes over from that.` : undefined;
    dialog(ctx, { title: `Rename “${called(v)}”`, desc }, (close) => {
      const name = h('input', { class: 'field', value: was, 'aria-label': 'New name' });
      // What is typed takes the old name's place.
      name.addEventListener('focus', () => name.select(), { once: true });
      showImpact((i) => `${affected(ctx, i)} will show the new name.`);
      const { note, btn } = submitter('Rename', async () => {
        const typed = name.value.trim();
        // An account's name left empty goes back to its sender's.
        if (!typed && !(isId && v.own)) throw new Error('Enter a name.');
        // Saved as it stands, a sender's name would not become the account's own.
        if (isId && typed === was) { close(); return true; }
        await api.post(base + '/rename', { name: typed });
        return done(close, 'Renamed');
      });
      return { body: [name, impactBox, note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else if (op === 'addId') {
    dialog(ctx, { title: 'Add an ID', desc: `Documents that carry it are filed under ${called(v)} too.` }, (close) => {
      const id = h('input', { class: 'field', 'aria-label': 'ID' });
      const { note, btn } = submitter('Add', async () => {
        if (!id.value.trim()) throw new Error('Enter an ID.');
        await api.post(base + '/ids', { id: id.value.trim() });
        return done(close, 'Added');
      });
      return { body: [id, h('p', { class: 'hint' }, 'Numbers, letters or both. Spaces and dashes make no difference.'), note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else if (op === 'removeId') {
    dialog(ctx, { title: `Remove ${taken.id}?`, desc: `It comes off ${called(v)}.` }, (close) => {
      const { note, btn } = submitter('Remove', async () => {
        await api.del(`${base}/ids?confirm=1`, { id: taken.id });
        holdHere();
        return done(close, `${taken.id} is on an account of its own now`);
      }, { danger: true });
      paintImpact(taken.impact, (i) => {
        const one = seesTrash(ctx) && i.documents + (i.in_trash || 0) === 1;
        return `${affected(ctx, i)} ${one ? 'prints it. It moves to an account of its own.' : 'print it. They move to an account of their own.'}`;
      });
      const back = h('p', { class: 'hint' }, 'To go back, merge the two accounts.');
      return { body: [impactBox, back, note], foot: [cancel(close), btn] };
    });
  } else if (op === 'merge') {
    const kept = isId ? 'takes the IDs of the others' : 'remembers the other names';
    dialog(ctx, { title: many ? `Merge ${count}` : `Merge “${called(v)}”`, desc: `Every document moves to the one you keep, which ${kept}.` }, (close) => {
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
        btn.textContent = into ? `Merge into “${called(into)}”` : 'Merge';
      };
      // One of those selected may be the one to keep.
      const moving = () => vs.map((x) => x.id).filter((id) => id !== into?.id);
      let told = '';
      const choose = (x) => {
        into = x;
        if (told !== String(moving())) {
          told = String(moving());
          seen = false;
          showImpact((i) => `${affected(ctx, i)} will move.`, () => { seen = true; ready(); }, moving());
        }
        ready();
      };
      choose(null);
      // Those selected come first: one of them is most often the one to keep.
      const others = many ? [...vs, ...all.filter((x) => !vs.includes(x))] : all.filter((x) => x.id !== v.id);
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
        h('span', null, nameOf(x), isId && nameOf(x) !== x.ids[0] && ` · ${x.ids[0]}`), h('span', { class: 't3' }, x.count.toLocaleString('en-GB'))));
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
            choices[i].hidden = !searched(x).includes(q);
            // What cannot be seen is not chosen.
            if (choices[i].hidden && into === x) { choices[i].querySelector('input').checked = false; choose(null); }
          });
          if (others.length) none.textContent = choices.some((el) => !el.hidden) ? '' : 'Nothing matches.';
        },
      });
      return { body: [names, search, h('div', { class: 'picks', role: 'radiogroup', 'aria-label': 'Merge into' }, choices, none), impactBox, note], foot: [cancel(close, 'dlg-cancel'), btn] };
    });
  } else {
    dialog(ctx, { title: many ? `Delete ${count}?` : `Delete “${called(v)}”?`, desc: `${many ? 'They are cleared from their' : 'It is cleared from its'} documents, which keep everything else.` }, (close) => {
      const { note, btn } = submitter('Delete', async () => {
        if (!many) await api.del(base);
        else await api.post(`${list}/delete`, { ids: vs.map((x) => x.id) });
        return done(close, 'Deleted');
      }, { danger: true });
      btn.disabled = true;
      showImpact((i) => `${affected(ctx, i)} will lose ${many ? `these ${words.many}` : `this ${words.one}`}.`, () => { btn.disabled = false; });
      return { body: [names, impactBox, note], foot: [cancel(close), btn] };
    });
  }
}
