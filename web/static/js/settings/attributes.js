// Settings, Attributes: what the AI fills in on each document.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { openMenu } from '../menu.js';
import { KINDS, kindWords } from '../attributes.js';
import { head, sgroup, toggle, checkbox, dialog, submitter, confirmDialog, holdHere } from './ui.js';
import { deleteAttribute } from './attribute-delete.js';
import { draftAdvice, noteSaved, attributeRule } from './advice.js';

const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;
const pageOf = (key) => `#/settings/attributes/${key}`;

// Asks before a fill, which the household's AI key pays for, with the number of documents the server would
// read. ask(desc, run) puts the question, and run() starts the fill.
export async function offerFill(ctx, { key, name }, ask) {
  const path = `/api/attributes/${key}/fill`;
  let waiting;
  try {
    ({ documents: waiting } = await api.get(path));
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
    return;
  }
  const none = `No document is waiting for ${name}.`;
  if (!waiting) {
    ctx.toast(none, { kind: 'ok' });
    return;
  }
  const which = waiting === 1 ? 'the 1 document without it that is' : `the ${count(waiting)} documents without it that are`;
  ask(`The AI goes through ${which} already filed, in the background and with your AI key. Nothing else on them changes.`, async () => {
    const { documents } = await api.post(path);
    ctx.toast(documents ? `Filling in ${name} on ${docs(documents)}` : none, { kind: 'ok' });
  });
}

export async function attributes(c, ctx) {
  let data = await api.get('/api/attributes');
  // The switches with a change on its way, and the offers to fill in still standing.
  const pending = new Set();
  const offers = new Map();
  let asked = 0;

  const refresh = async () => {
    const mine = asked += 1;
    const next = await api.get('/api/attributes');
    if (mine !== asked || !c.isConnected) return;
    data = next;
    holdHere();
    draw();
  };

  const forget = (key) => {
    offers.get(key)?.close();
    offers.delete(key);
  };

  const fill = (a) => offerFill(ctx, a, (desc, run) => confirmDialog(ctx, {
    title: `Fill in ${a.name} on older documents?`,
    desc,
    label: 'Fill in', danger: false,
  }, async () => {
    await run();
    return true;
  }));

  const switchedOn = (a) => {
    const text = `${a.name} is on for new documents`;
    forget(a.key);
    if (!data.filed) ctx.toast(text, { kind: 'ok' });
    else offers.set(a.key, ctx.toast(text, { kind: 'ok', sticky: true, dismiss: () => {}, action: { label: 'Fill in older ones', fn: () => fill(a) } }));
  };

  const flip = async (a, on, button) => {
    if (pending.has(a.key)) {
      button.setAttribute('aria-checked', String(!on));
      return;
    }
    pending.add(a.key);
    try {
      await api.patch(`/api/attributes/${a.key}`, { on });
      // A failure from here on says nothing of what was just done.
      await ctx.refreshMe().catch(() => {});
      await refresh().catch(() => {});
      if (on) switchedOn(a);
      else {
        forget(a.key);
        ctx.toast(`${a.name} is off. Its values are kept, and come back when you turn it on.`, { kind: 'ok' });
      }
    } catch (e) {
      button.setAttribute('aria-checked', String(!on));
      ctx.toast(e.message, { kind: 'bad' });
      await refresh().catch(() => {});
    } finally {
      pending.delete(a.key);
    }
  };

  const putBack = async (ready) => {
    const a = await api.post('/api/attributes/put-back', { builtin: ready.builtin });
    await ctx.refreshMe().catch(() => {});
    await refresh();
    if (a.on) switchedOn(a);
    else ctx.toast(`${a.name} is back, turned off: ${data.most} attributes are on already.`, { kind: 'ok' });
  };

  const offerDeleted = (anchor) => openMenu(anchor, [
    { title: 'Ready-made ones you deleted' },
    ...data.put_back.map((ready) => ({
      label: ready.name, hint: 'Comes back empty',
      fn: () => busy(anchor, () => putBack(ready)).catch((e) => ctx.toast(e.message, { kind: 'bad' })),
    })),
  ]);

  // Where a limited one applies, without counting or naming what this person cannot see.
  const where = (a) => {
    if (a.everywhere) return '';
    const names = (ctx.me().collections || []).filter((x) => a.collections.includes(x.id)).map((x) => x.name);
    if (a.other_collections) names.push('another collection');
    return names.length ? `Only in ${names.join(', ')}` : 'In no collection';
  };

  const row = (a) => {
    const only = where(a);
    const full = !a.on && data.on >= data.most;
    const sw = toggle(a.on, `Use ${a.name}`, (on) => flip(a, on, sw));
    sw.disabled = full;
    return h('div', { class: ['rule', 'attr', !a.on && 'off'], 'data-row': a.key },
      h('a', { class: 'attr-go', href: pageOf(a.key) },
        h('span', { class: 't' }, a.name,
          !a.builtin && h('span', { class: 'badge tiny' }, 'Your own'),
          only && h('span', { class: 'badge tiny' }, only)),
        h('span', { class: 's' }, a.line)),
      h('span', { class: 'n' }, a.documents ? docs(a.documents) : ''),
      h('div', { class: 'acts' },
        h('a', { class: 'icon-btn small', href: pageOf(a.key), title: 'Edit', 'aria-label': `Edit ${a.name}` }, icon('edit', 's')),
        // Deleting could reach files that somebody who sees only some collections does not know of.
        ctx.me().all_collections && h('button', {
          type: 'button', class: 'icon-btn small', title: 'Delete', 'aria-label': `Delete ${a.name}`,
          onclick: () => deleteAttribute(ctx, a, async () => { forget(a.key); await refresh(); }),
        }, icon('trash', 's'))),
      sw);
  };

  const create = () => {
    const filed = data.filed;
    let closed = false;
    dialog(ctx, { title: 'New attribute', onClose: () => { closed = true; } }, (close) => {
      const name = h('input', { class: 'field', autocomplete: 'off' });
      const kind = h('select', { class: 'field' }, KINDS.map((k) => h('option', { value: k }, kindWords(k).name)));
      const hint = h('p', { class: 'hint', id: 'kind-hint' });
      const sayKind = () => { hint.textContent = `${kindWords(kind.value).hint} You can’t change this later.`; };
      kind.setAttribute('aria-describedby', 'kind-hint');
      sayKind();
      const rule = h('textarea', { class: 'field', rows: '3' });
      const check = h('div', { class: 'make-check' });
      const older = filed > 0 && checkbox(`Also fill it in on the ${filed === 1 ? 'document' : `${count(filed)} documents`} already filed`, 'In the background, with your AI key.', false);
      const words = () => ({ name: name.value, kind: kind.value, rule: rule.value });
      const advised = draftAdvice(check, words, (rewrite) => { rule.value = rewrite; });
      const changed = (e) => {
        e.target.removeAttribute('aria-invalid');
        advised.changed();
      };
      name.addEventListener('input', changed);
      rule.addEventListener('input', changed);
      kind.addEventListener('change', () => { sayKind(); advised.changed(); });
      // A provider may take minutes to answer, and the attribute does not wait for it.
      let skip;
      const skipper = h('button', { type: 'button', class: 'btn ghost small', hidden: true, onclick: () => skip(true) }, 'Add without checking');
      check.append(skipper);
      // Resolves to whether to add it: the verdict allows it, or the person will not wait for one.
      const checked = () => {
        const skipped = new Promise((done) => { skip = done; });
        const judged = advised.check();
        skipper.hidden = false;
        return Promise.race([judged, skipped]).finally(() => { skipper.hidden = true; });
      };

      const wrong = (field, text) => {
        field.setAttribute('aria-invalid', 'true');
        field.focus();
        return new Error(text);
      };
      const { note, btn } = submitter('Add attribute', async () => {
        const wanted = name.value.trim();
        if (!wanted) throw wrong(name, 'Enter a name.');
        if (data.attributes.some((a) => a.name.toLowerCase() === wanted.toLowerCase())) throw wrong(name, 'There is already an attribute with this name.');
        if (!rule.value.trim()) throw wrong(rule, 'Say what it is, so that the AI knows what to fill in.');
        // Nothing is added while a verdict waits for a choice, or once the dialog was dismissed.
        if (!await checked() || closed) return true;
        const fillIn = older ? older.get() : false;
        const made = await api.post('/api/attributes', { name: wanted, kind: kind.value, rule: rule.value.trim(), fill: fillIn });
        noteSaved(attributeRule(made), [], [made.rule]);
        await ctx.refreshMe().catch(() => {});
        if (closed) {
          await refresh();
          return false;
        }
        close();
        ctx.toast(fillIn ? `Filling in ${made.name} on ${docs(filed)}` : `${made.name} added`, { kind: 'ok' });
        ctx.navigate(pageOf(made.key));
        return true;
      }, { creates: () => name.value.trim() });

      const field = (label, control) => h('label', null, h('span', { class: 'label' }, label), control);
      return {
        body: [field('Name', name), h('div', { class: 'kind-field' }, field('What goes in it', kind), hint),
          field('What is it, and when does it apply?', rule), check, older && older.el, note],
        foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
      };
    });
  };

  const draw = () => {
    const deleted = data.put_back.length > 0 && h('button', {
      type: 'button', class: 'btn ghost small', 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: (e) => offerDeleted(e.currentTarget),
    }, icon('undo', 's'), 'Put back a default');
    const add = h('button', { type: 'button', class: 'btn primary', disabled: data.on >= data.most, onclick: create }, icon('plus', 's'), 'New attribute');
    c.replaceChildren(
      head('Attributes', 'What the AI fills in on each document, beside its title, date and collection.', add),
      sgroup('Your attributes', `${data.on} of up to ${data.most} on`, data.attributes.map(row), deleted));
  };
  draw();
}
