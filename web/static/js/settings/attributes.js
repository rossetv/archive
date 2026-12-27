// The attributes, as a section of a settings page: what the AI fills in on each document.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { openMenu } from '../menu.js';
import { loadStyles } from '../shell.js';
import { KINDS, kindWords } from '../attributes.js';
import { sgroup, toggle, dialog, submitter, holdHere } from './ui.js';
import { which, offer, dismiss, start } from './reprocess.js';
import { deleteAttribute } from './attribute-delete.js';
import { draftAdvice, noteSaved, attributeRule } from './advice.js';

const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;
const pageOf = (key) => `#/settings/attributes/${key}`;
// Long enough that a word being typed is not costed letter by letter.
const PAUSE = 500;
const NO_COST = 'The cost isn’t shown yet. Wait for it, or choose “New ones from now on”.';

// The drawing each element shows, so that an older one does not write over a newer.
const drawings = new WeakMap();

// Draws into el, and may be asked again to draw anew. Nothing else on the page is touched.
export async function attributes(el, ctx, changed) {
  const turn = {};
  drawings.set(el, turn);
  let [data] = await Promise.all([api.get('/api/attributes'), ...['rules', 'advice', 'reprocess', 'attributes'].map((s) => loadStyles(`settings/${s}`))]);
  if (drawings.get(el) !== turn) return;
  // The switches with a change on its way.
  const pending = new Set();
  let asked = 0;

  const refresh = async () => {
    const mine = asked += 1;
    const next = await api.get('/api/attributes');
    if (mine !== asked || !el.isConnected || drawings.get(el) !== turn) return;
    data = next;
    holdHere();
    draw();
    changed?.(data);
  };

  // Turned on, it fills in for new documents at once; the filed ones are offered, with the cost first.
  const switchedOn = (a) => {
    offer(ctx, { subject: { key: a.key, way: 'fill' }, documents: data.filed, text: `${a.name} is on for new documents`, label: 'Fill in older ones', name: a.name });
  };

  const flip = async (a, on, button) => {
    if (pending.has(a.key)) {
      button.setAttribute('aria-checked', String(!on));
      return;
    }
    pending.add(a.key);
    try {
      await api.patch(`/api/attributes/${a.key}`, { on });
      dismiss(a.key);
      // A failure from here on says nothing of what was just done.
      await ctx.refreshMe().catch(() => {});
      await refresh().catch(() => {});
      if (on) switchedOn(a);
      else ctx.toast(`${a.name} is off. Its values are kept, and come back when you turn it on.`, { kind: 'ok' });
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
          only && h('span', { class: 'badge tiny' }, only),
          a.on && !a.advice?.kept && a.advice?.verdict === 'improve' && h('span', { class: 'badge tiny accent' }, 'Rule could be better'),
          a.on && !a.advice?.kept && a.advice?.verdict === 'broken' && h('span', { class: 'badge tiny bad' }, 'Rule can’t work')),
        h('span', { class: 's' }, a.line)),
      h('span', { class: 'n' }, a.documents ? docs(a.documents) : ''),
      h('div', { class: 'acts' },
        h('a', { class: 'icon-btn small', href: pageOf(a.key), title: 'Edit', 'aria-label': `Edit ${a.name}` }, icon('edit', 's')),
        // Deleting could reach files that somebody who sees only some collections does not know of.
        ctx.me().all_collections && h('button', {
          type: 'button', class: 'icon-btn small', title: 'Delete', 'aria-label': `Delete ${a.name}`,
          onclick: () => deleteAttribute(ctx, a, async () => { dismiss(a.key); await refresh(); }),
        }, icon('trash', 's'))),
      sw);
  };

  const create = () => {
    let closed = false;
    let timer;
    dialog(ctx, { title: 'New attribute', onClose: () => { closed = true; clearTimeout(timer); } }, (close) => {
      const name = h('input', { class: 'field', autocomplete: 'off', maxlength: 40 });
      const kind = h('select', { class: 'field' }, KINDS.map((k) => h('option', { value: k }, kindWords(k).name)));
      const hint = h('p', { class: 'hint', id: 'kind-hint' });
      const sayKind = () => { hint.textContent = `${kindWords(kind.value).hint} You can’t change this later.`; };
      kind.setAttribute('aria-describedby', 'kind-hint');
      sayKind();
      const rule = h('textarea', { class: 'field', rows: '3' });
      const check = h('div', { class: 'make-check' });

      // Which documents? Asked once there is enough to cost: the name, the kind and the rule.
      const older = h('div', { class: 'make-older', hidden: true });
      let choice;
      let costed = '';
      const chosen = () => Boolean(!older.hidden && choice?.chosen());
      const relabel = () => { btn.textContent = chosen() ? choice.label('Add') : 'Add attribute'; };
      const touched = { toString: () => `Only ${name.value.trim()} is filled in.` };
      const cost = () => {
        // Somebody who sees every collection is not asked about documents that are not there.
        if (ctx.me().all_collections && ctx.can('view') && !data.filed) return;
        const draft = { name: name.value.trim(), kind: kind.value, rule: rule.value.trim() };
        const next = draft.name && draft.rule ? JSON.stringify(draft) : '';
        if (next === costed) return;
        costed = next;
        clearTimeout(timer);
        older.hidden = !next || !choice;
        relabel();
        if (!next) return;
        const subjects = { way: 'fill', draft };
        choice?.hold();
        timer = setTimeout(() => {
          if (closed) return;
          if (!choice) {
            choice = which(ctx, { subjects, touched, onchange: () => queueMicrotask(relabel), filed: data.filed });
            older.append(choice.el);
          } else choice.refresh(subjects);
          older.hidden = false;
          relabel();
        }, PAUSE);
      };

      const words = () => ({ name: name.value, kind: kind.value, rule: rule.value });
      const rewrite = (text) => { rule.value = text; cost(); };
      // Keeping the rule is the choice the save waited for, so it is added at once.
      const advised = draftAdvice(check, words, rewrite, () => { if (!closed) btn.click(); });
      const changed = (e) => {
        e.target.removeAttribute('aria-invalid');
        advised.changed();
        cost();
      };
      name.addEventListener('input', changed);
      rule.addEventListener('input', changed);
      kind.addEventListener('change', () => { sayKind(); advised.changed(); cost(); });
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
        // Refused here as by the server, before a check is paid for.
        const own = ['Title', 'Date', 'Collection'].find((n) => n.toLowerCase() === wanted.toLowerCase());
        if (own) throw wrong(name, `“${own}” is one of Archive’s own. Choose another name.`);
        if (data.attributes.some((a) => a.name.toLowerCase() === wanted.toLowerCase())) throw wrong(name, 'There is already an attribute with this name.');
        if (!rule.value.trim()) throw wrong(rule, 'Say what it is, so that the AI knows what to fill in.');
        // Money is spent only on a cost that was on the screen.
        const unseen = () => chosen() && !choice.ready();
        if (unseen()) throw new Error(NO_COST);
        // Nothing is added while a verdict waits for a choice, or once the dialog was dismissed.
        if (!await checked() || closed) return true;
        if (unseen()) throw new Error(NO_COST);
        const agreed = chosen() ? choice.agreed() : '';
        const made = await api.post('/api/attributes', { name: wanted, kind: kind.value, rule: rule.value.trim() });
        noteSaved(attributeRule(made), [], [made.rule]);
        await ctx.refreshMe().catch(() => {});
        const dismissed = closed;
        if (!dismissed) close();
        const runs = agreed && !dismissed ? await start(ctx, [{ key: made.key, way: 'fill' }], agreed) : null;
        if (dismissed) {
          await refresh();
          return false;
        }
        // Somebody who has something unsaved may stay here, and then has to see it in the list.
        await refresh().catch(() => {});
        ctx.toast(runs ? `${made.name} added` : `${made.name} added for new documents`, { kind: 'ok' });
        ctx.navigate(pageOf(made.key));
        return true;
      }, { creates: () => name.value.trim() });

      const field = (label, control) => h('label', null, h('span', { class: 'label' }, label), control);
      return {
        body: [field('Name', name), h('div', { class: 'kind-field' }, field('What goes in it', kind), hint),
          field('What is it, and when does it apply?', rule), check, older, note],
        foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
      };
    });
  };

  const draw = () => {
    const deleted = data.put_back.length > 0 && h('button', {
      type: 'button', class: 'btn ghost small', 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: (e) => offerDeleted(e.currentTarget),
    }, icon('undo', 's'), 'Put back a default');
    const add = h('button', { type: 'button', class: 'btn small', disabled: data.on >= data.most, onclick: create }, icon('plus', 's'), 'New attribute');
    const group = sgroup('Attributes', [
      h('div', null, 'What the AI fills in on each document. Each has its own rule; your instructions hold for all of them, and win.'),
      h('div', null, `${data.on} of up to ${data.most} on${data.on >= data.most ? '. Turn one off to add another.' : ''}`)],
    data.attributes.map(row), h('div', { class: 'put-and-add' }, deleted, add));
    group.id = 'attributes';
    group.classList.add('attrs');
    el.replaceChildren(group);
  };
  draw();
}
