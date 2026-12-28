// The names a detail knows, or its accounts with their IDs: rename, say two are the same, or delete. Whatever
// cannot be undone says so, and how many documents it reaches, before its button works.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { fold } from '../common.js';
import { button, iconButton, menu, part, textButton } from './parts.js';
import { dialog, submitter, notice, failed } from './ui.js';
import { released } from './save.js';
import { seesTrash, docs, DEFAULTS } from './attribute-delete.js';

// What the ready-made lists are called, and one and several of what they hold.
const WORDS = {
  sender: ['Senders', 'sender', 'senders'],
  type: ['Types', 'type', 'types'],
  person: ['People', 'person', 'people'],
  tag: ['Tags', 'tag', 'tags'],
  account: ['Accounts', 'account', 'accounts'],
};
const FIND = 6; // Find shows once a list is longer than this.
const MOST_FOUND = 40; // and says how many it looks through from here on.
const AT_A_TIME = 50;
const NAMED = 10;

const count = (n) => n.toLocaleString('en-GB');
const capital = (text) => text.charAt(0).toUpperCase() + text.slice(1);

// The documents a change reaches, in words. Those in Trash are counted only for who may see it.
function affected(ctx, i) {
  if (!seesTrash(ctx)) return i.documents ? `${docs(i.documents)}, and any in the Trash,` : 'any in the Trash';
  if (!i.in_trash) return docs(i.documents);
  return i.documents ? `${docs(i.documents + i.in_trash)}, ${i.in_trash} of them in Trash,` : `${docs(i.in_trash)} in Trash`;
}

// A renamed ready-made list has the words of the household's own.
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

// detail() is the detail as it stands, {key, builtin, kind, name}; changed() follows each change, as the counts above
// may have moved. Resolves to the element, with reread() and renamed().
export async function values(p, detail, { changed }) {
  const { key, kind } = detail();
  const ctx = p.ctx;
  const base = `/api/taxonomy/${key}`;
  const isId = kind === 'id';
  // Deleting or merging could reach files somebody who sees only some collections does not know of.
  const full = ctx.me().all_collections;
  const title = h('h4');
  const say = () => { title.textContent = `${wordsFor(detail()).title} it knows`; };
  say();
  // Without View no name is ever listed.
  if (!ctx.can('view')) {
    return Object.assign(h('div', { class: 'sb-values' }, title,
      h('p', { class: 'hint' }, 'Your groups don’t let you view files, so no names are listed here. Someone who can view every collection sees all of them.')),
    { renamed: say, reread: async () => {} });
  }

  let all = [];
  let error;
  let sought = '';
  // The row being changed: { id, input, sent, refused }. Its name's field is one element from when the row is opened
  // until it is closed, over any redraw, so what is typed there stays. sent is the name last sent.
  let editing = null;
  let drawing = false;
  let adding = null; // the account a number is being typed for
  let picking = false;
  let showAll = false;
  let anchor = null; // the last row ticked by itself, where a range starts
  let asked = 0;
  let question = null;
  let number = ''; // what is typed for a new one, over any redraw
  const renaming = new Map(); // by value: a rename waits for the one before, or the older could land last
  const picked = new Set();

  const find = h('input', { class: 'field compact find', type: 'search', 'aria-label': 'Find' });
  const several = textButton('Choose several', () => {
    picking = !picking;
    picked.clear();
    editing = null;
    draw();
  });
  find.addEventListener('input', () => { sought = find.value; draw(); });
  const head = h('div', { class: 'side-head' }, h('div', null, title), find, several);
  const list = part('sb-list', () => rows());

  const paintHead = () => {
    find.hidden = all.length <= FIND && !sought;
    find.placeholder = all.length > MOST_FOUND ? `Find in ${count(all.length)}` : 'Find';
    several.hidden = !full || all.length < 2;
    several.textContent = picking ? 'Done' : 'Choose several';
  };
  const draw = () => {
    question?.close();
    question = null;
    paintHead();
    drawing = true;
    list.draw();
    drawing = false;
  };

  const stands = (v) => (isId ? v.own || v.of || '' : v.name);
  // A field nobody has typed in shows the name as it was last read.
  const follow = () => {
    const v = editing && all.find((x) => x.id === editing.id);
    if (!v || editing.input.value !== editing.input.defaultValue || editing.input.value === stands(v)) return;
    editing.sent = stands(v);
    editing.input.defaultValue = editing.sent;
    editing.input.value = editing.sent;
    p.settle(editing.input);
  };
  const load = async () => {
    const mine = ++asked;
    let got;
    let wrong;
    try {
      got = await api.get(base);
    } catch (e) {
      wrong = e;
    }
    // The rows are drawn anew.
    await released();
    if (mine !== asked || !p.open) return false;
    error = wrong;
    if (got) {
      all = got.values;
      follow();
    }
    draw();
    return true;
  };
  const after = async () => {
    picked.clear();
    picking = false;
    editing = null;
    adding = null;
    if (await load()) await changed();
    p.changed('filing');
  };

  const counted = (n) => `${docs(n)}${full ? '' : ' you can see'}`;
  const chosen = () => all.filter((v) => picked.has(v.id));
  const calledAll = (vs) => (vs.length > 3 ? `${count(vs.length)} ${wordsFor(detail()).many}` : vs.map((v) => `“${called(v)}”`).join(', '));
  const titles = (i) => {
    const shown = i.samples.slice(0, 3);
    const more = i.documents + (i.in_trash || 0) - shown.length;
    return [shown.length > 0 && h('ul', { class: 'sb-titles' }, shown.map((t) => h('li', null, t))),
      shown.length > 0 && more > 0 && h('p', { class: 'hint' }, `and ${count(more)} more`)];
  };

  // Asks in the panel what a change does, and does it on a yes. The button waits until the reach of it is shown.
  function confirm({ title: ask, at, yes, keep, danger, impact, text, extra }, act) {
    question = dialog(ctx, { title: ask, at }, (close) => {
      const box = h('div', { class: 'sb-loss', role: 'status' }, h('span', { class: 'spinner' }));
      const { note, btn } = submitter(yes, async () => {
        await act();
        close();
        return true;
      }, { danger });
      btn.disabled = true;
      impact().then((i) => {
        box.replaceChildren(h('p', null, text(i)), ...titles(i).filter(Boolean));
        btn.disabled = false;
        // It has grown: its buttons come into sight.
        box.closest('.asked')?.scrollIntoView({ block: 'nearest' });
      }).catch((e) => box.replaceChildren(notice(e.message)));
      return { body: [extra, box, note], foot: [button(keep, close, ''), btn] };
    });
  }

  const reach = (vs) => (vs.length > 1 ? api.post(`${base}/impact`, { ids: vs.map((v) => v.id) }) : api.get(`${base}/${vs[0].id}/impact`));
  const listed = (vs) => vs.length > 3 && h('p', { class: 'hint' }, vs.slice(0, NAMED).map(called).join(', '), vs.length > NAMED && ` and ${count(vs.length - NAMED)} more`);

  const merge = (vs, into, at) => {
    const moving = vs.filter((v) => v.id !== into.id);
    if (!moving.length) return;
    const many = moving.length > 1;
    confirm({
      title: `Merge ${calledAll(moving)} into “${called(into)}”?`, at, yes: 'Merge', keep: 'Keep them apart', impact: () => reach(moving), extra: listed(moving),
      text: (i) => `${capital(affected(ctx, i))} will move. ${isId ? `“${called(into)}” takes ${many ? 'their' : 'its'} IDs.` : `Archive remembers the other ${many ? 'names' : 'name'}.`} This can’t be undone.`,
    }, async () => {
      if (many) await api.post(`${base}/merge`, { ids: moving.map((v) => v.id), into_id: into.id });
      else await api.post(`${base}/${moving[0].id}/merge`, { into_id: into.id });
      ctx.toast('Merged', { kind: 'ok' });
      await after();
    });
  };

  const remove = (vs, at) => {
    const many = vs.length > 1;
    confirm({
      title: `Delete ${calledAll(vs)}?`, at, yes: 'Delete', keep: 'Keep', danger: true, impact: () => reach(vs), extra: listed(vs),
      text: (i) => `${many ? 'They are' : 'It is'} cleared from ${affected(ctx, i).replace(/,$/, '')}, which keep everything else. This can’t be undone.`,
    }, async () => {
      if (many) await api.post(`${base}/delete`, { ids: vs.map((v) => v.id) });
      else await api.del(`${base}/${vs[0].id}`);
      ctx.toast('Deleted', { kind: 'ok' });
      await after();
    });
  };

  // Takes one other name or ID off a value, with the way to put it back.
  const drop = async (v, text, at) => {
    const path = `${base}/${v.id}/${isId ? 'ids' : 'names'}`;
    const body = isId ? { id: text } : { name: text };
    try {
      await api.del(path, body);
    } catch (e) {
      // Documents print the ID, so what happens to them is shown first.
      if (!e.impact) { ctx.toast(capital(e.message), { kind: 'bad' }); return; }
      confirm({
        title: `Remove ${text}?`, at, yes: 'Remove', keep: 'Cancel', danger: true, impact: () => Promise.resolve(e.impact),
        extra: h('p', null, `It comes off ${called(v)}.`),
        text: (i) => {
          const one = seesTrash(ctx) && i.documents + (i.in_trash || 0) === 1;
          return `${capital(affected(ctx, i))} ${one ? 'prints it. It moves to an account of its own.' : 'print it. They move to an account of their own.'} To go back, merge the two accounts.`;
        },
      }, async () => {
        await api.del(`${path}?confirm=1`, { id: text });
        ctx.toast(`${text} is on an account of its own now`, { kind: 'ok' });
        await after();
      });
      return;
    }
    ctx.toast(isId ? `${text} is no longer part of ${nameOf(v)}` : `“${text}” is no longer another name for ${nameOf(v)}`, {
      undo: async () => { await api.post(path, body); if (await load()) await changed(); },
    });
    if (await load()) await changed();
  };

  const rename = async (it) => {
    const { id, input } = it;
    const typed = input.value.trim();
    if (typed === it.sent || typed === it.refused) return;
    // An account's name left empty goes back to its sender's.
    if (!typed && !(isId && all.find((v) => v.id === id)?.own)) { input.value = it.sent; p.settle(input); return; }
    it.sent = typed;
    it.refused = null;
    const sent = (renaming.get(id) || Promise.resolve()).catch(() => {}).then(() => api.post(`${base}/${id}/rename`, { name: typed })).finally(released);
    renaming.set(id, sent);
    p.sending(input, sent);
    try {
      await sent;
    } catch (e) {
      // Another name may have been sent since.
      if (it.sent === typed) it.sent = input.defaultValue;
      it.refused = typed;
      if (!p.open) return;
      if (e.unanswered) p.unsaved({ again: () => { it.refused = null; rename(it); } });
      else p.refuse(capital(e.message), input.parentElement);
      return;
    }
    p.refuse('', input.parentElement);
    input.defaultValue = typed;
    // Leaving may have been asked about while it was on its way: saved, there is nothing left to answer. What was
    // typed since is not saved.
    if (input.value.trim() === typed) p.clean(input);
    p.saved();
    p.changed('filing');
    if (await load()) await changed();
  };

  const nameIt = async (v) => {
    const { input } = editing;
    const before = input.value;
    try {
      await api.post(`${base}/${v.id}/own-name`, { name: '' });
    } catch (e) {
      ctx.toast(capital(e.message), { kind: 'bad' });
      return;
    }
    // The name that stood there is given up, but not one typed since.
    if (input.value === before) input.defaultValue = before;
    p.saved();
    p.changed('filing');
    if (await load()) await changed();
  };

  const addNumber = (v) => {
    const id = h('input', { class: 'field compact', value: number, 'aria-label': 'ID', placeholder: 'A number, such as 1234 5678', oninput: () => { number = id.value; } });
    const add = button('Add', () => busy(add, async () => {
      if (!id.value.trim()) { id.focus(); return; }
      try {
        await api.post(`${base}/${v.id}/ids`, { id: id.value.trim() });
      } catch (e) {
        p.refuse(capital(e.message), id);
        return;
      }
      p.clean(id.parentElement);
      p.saved();
      p.changed('filing');
      adding = null;
      number = '';
      if (await load()) await changed();
    }), 'small');
    return [h('div', { class: 'add-line' }, id, add, button('Cancel', () => { adding = null; number = ''; draw(); }, 'small ghost')),
      h('p', { class: 'hint' }, `Documents that carry it are filed under ${called(v)} too. Spaces and dashes make no difference.`)];
  };

  const open = (v) => {
    const input = h('input', { class: 'field compact', value: stands(v), placeholder: isId ? v.ids[0] : '', maxlength: 200, 'aria-label': 'Name' });
    const it = { id: v.id, input, sent: input.value, refused: null };
    // A redraw takes the keyboard from the field for a moment, and another window leaves it there: neither is leaving it.
    input.addEventListener('blur', () => { if (p.open && !drawing && document.activeElement !== input) rename(it); });
    input.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || e.isComposing || e.repeat) return;
      it.refused = null;
      rename(it);
    });
    editing = it;
    adding = null;
    number = '';
    draw();
    input.select();
  };

  const editRow = (v) => {
    const also = (isId ? v.ids : v.also) || [];
    const box = h('div');
    const others = all.filter((x) => x.id !== v.id);
    const same = full && others.length > 0 && menu('Same as…', [['', 'Same as…'], ...others.map((x) => [String(x.id), called(x)])], '', (id) => {
      const into = others.find((x) => String(x.id) === id);
      same.set('');
      if (into) merge([v], into, box);
    }, 'compact auto');
    box.append(...[
      h('div', { class: 'sb-edit' }, editing.input, same,
        full && iconButton(`Delete ${called(v)}`, 'trash', () => remove([v], box)),
        iconButton('Done', 'check', () => { editing = null; draw(); })),
      also.length > 0 && h('div', { class: 'sb-also' }, h('span', { class: 'hint' }, isId ? 'Its numbers' : 'Also written as'),
        also.map((t) => h('span', { class: 'chip small has-x' }, h('span', { class: 'cut' }, t),
          full && h('button', { type: 'button', class: 'x', 'aria-label': `Remove ${t}`, onclick: (e) => busy(e.currentTarget, () => drop(v, t, box)) }, icon('close', 's'))))),
      isId && v.own && v.of && h('p', { class: 'hint' }, `From ${v.of}`),
      isId && full && (adding === v.id ? addNumber(v) : h('div', { class: 'acts' },
        button('Add a number', () => { adding = v.id; draw(); list.querySelector('[aria-label="ID"]')?.focus(); }, 'small ghost'),
        v.own && v.of && button(`Name it after ${v.of}`, () => nameIt(v), 'small ghost'))),
      h('p', { class: 'hint' }, `Renaming shows the new name on ${counted(v.count)}.`),
    ].flat().filter(Boolean));
    return h('li', { class: 'sb-editing' }, box);
  };

  const row = (v, shown) => {
    const second = isId ? [(v.ids || []).join(' · '), v.own && v.of && `from ${v.of}`].filter(Boolean).join(' · ') : (v.also?.length ? `also ${v.also.join(', ')}` : '');
    if (picking) {
      return h('li', null, h('button', {
        type: 'button', role: 'checkbox', 'data-now': true, 'aria-checked': String(picked.has(v.id)), 'aria-label': called(v),
        // Shift would select the words between the two clicks.
        onmousedown: (e) => { if (e.shiftKey) e.preventDefault(); },
        onclick: (e) => {
          const ids = shown.map((x) => x.id);
          const from = ids.indexOf(anchor);
          const to = ids.indexOf(v.id);
          const on = !picked.has(v.id);
          for (const id of e.shiftKey && from >= 0 ? ids.slice(Math.min(from, to), Math.max(from, to) + 1) : [v.id]) {
            if (on) picked.add(id);
            else picked.delete(id);
          }
          anchor = v.id;
          draw();
        },
      }, h('span', { class: 'check', 'aria-hidden': 'true', 'aria-checked': String(picked.has(v.id)) }, icon('check', 's')),
      h('b', { class: 'cut' }, nameOf(v)), second && h('small', { class: 'cut' }, second), h('span', null, counted(v.count))));
    }
    if (editing?.id === v.id) return editRow(v);
    return h('li', null, h('button', { type: 'button', 'aria-label': `Change ${called(v)}`, onclick: () => open(v) },
      h('b', { class: 'cut' }, nameOf(v)), second && h('small', { class: 'cut' }, second), h('span', null, counted(v.count))));
  };

  const bar = (shown) => {
    const vs = chosen();
    const el = h('div', { class: 'sb-picked' }, h('span', { role: 'status' }, vs.length ? `${count(vs.length)} chosen` : 'Press the ones you mean'));
    if (vs.length) {
      // Those chosen come first: one of them is most often the one to keep.
      const into = [...vs, ...all.filter((x) => !picked.has(x.id))].filter((x) => vs.length > 1 || x.id !== vs[0].id);
      const same = menu('Same as…', [['', 'Same as…'], ...into.map((x) => [String(x.id), called(x)])], '', (id) => {
        const to = into.find((x) => String(x.id) === id);
        same.set('');
        if (to) merge(vs, to, el);
      }, 'compact auto');
      el.append(same, button('Delete', () => remove(vs, el), 'small ghost danger'));
    } else if (shown.length) {
      el.append(textButton('All of them', () => { shown.forEach((v) => picked.add(v.id)); draw(); }));
    }
    return el;
  };

  function rows() {
    if (error) return failed(error, load);
    // Renamed, it may no longer match, or stand further down: it stays while somebody types in it.
    const typing = (v) => editing?.id === v.id && document.activeElement === editing.input;
    const shown = all.filter((v) => typing(v) || searched(v).includes(fold(sought)));
    // What cannot be seen is not acted on.
    const here = new Set(shown.map((v) => v.id));
    for (const id of picked) if (!here.has(id)) picked.delete(id);
    return [
      !full && h('p', { class: 'hint' }, 'There may be files you cannot see, so only someone who sees every collection can merge or delete.'),
      !all.length && h('p', { class: 'hint' }, full ? 'Nothing here yet. New ones join as documents are filed.'
        : 'Names show here when they are used only on documents you can see. Someone who can view every collection sees all of them.'),
      picking && bar(shown),
      sought && !shown.length && h('p', { class: 'hint' }, 'Nothing matches.'),
      shown.length > 0 && h('ul', { class: 'names' }, shown.filter((v, i) => showAll || i < AT_A_TIME || typing(v)).map((v) => row(v, shown))),
      !showAll && shown.length > AT_A_TIME && button(`Show all ${count(shown.length)}`, () => { showAll = true; draw(); }, 'small ghost'),
    ];
  }

  const el = h('div', { class: 'sb-values' }, head, list);
  await load();
  return Object.assign(el, { renamed: () => { say(); draw(); }, reread: async () => { if (await load()) await changed(); } });
}
