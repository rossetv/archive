// One attribute's own page (#/settings/attributes/:key).
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { kindWords } from '../attributes.js';
import { head, sgroup, srow, seg, toggle, savebar, addCleanup, notice, dialog, submitter, reload } from './ui.js';
import { ask, offer, dismiss, strips } from './reprocess.js';
import { keepPlace, keptPlace } from './saved.js';
import { advice, attributeRule, noteSaved } from './advice.js';
import { deleteAttribute, docs, seesTrash, senderWord, unnamed } from './attribute-delete.js';
import { values, affected } from './values.js';

const LISTED = ['one', 'several', 'id'];
// These five have their own places on a row already.
const NO_ROWS = ['sender', 'type', 'person', 'tag', 'note'];
const LIST = '#/settings/attributes';

const count = (n) => n.toLocaleString('en-GB');

// Whether the settings' panel stood open, kept over the redraw that follows a save.
let unfolded = { key: null, open: false };

export async function attribute(c, ctx, key) {
  const [all, cols] = await Promise.all([api.get('/api/attributes'), api.get('/api/collections').then((r) => r.collections).catch(() => [])]);
  const a = all.attributes.find((x) => x.key === key);
  if (!a) throw new Error('There is no such attribute. It may have been deleted.');
  // Whether what is wrong with the rule is still to be told: once a visit, not again after a save.
  let untold = keptPlace() === null;
  if (unfolded.key !== key || untold) unfolded = { key, open: false };
  // Deleting or merging could reach files somebody who sees only some collections does not know of.
  const full = ctx.me().all_collections;
  // Without the right to view, the count of filed documents is none whatever is filed.
  const counted = full && ctx.can('view');
  const others = a.other_collections || 0;
  const showCollections = cols.length > 1 || !a.everywhere || !full;

  // The rule and settings as they stand on the page.
  const read = () => ({ rule: a.rule, everywhere: a.everywhere, collections: [...a.collections], ask: a.ask, onRows: a.on_rows });
  let now = read();
  let editing = false;
  const state = () => ({
    rule: now.rule.trim(), everywhere: now.everywhere,
    collections: now.everywhere ? [] : [...now.collections].sort((x, y) => x - y), ask: now.ask, onRows: now.onRows,
  });
  const saved = JSON.stringify(state());
  const dirty = () => JSON.stringify(state()) !== saved;

  const bar = savebar(ctx, async () => {
    const next = state();
    const patch = {};
    // The rule it was made from goes with it, so that another's newer one is not written over.
    if (next.rule !== a.rule) Object.assign(patch, { rule: next.rule, rule_was: a.rule });
    if (next.everywhere !== a.everywhere || (!next.everywhere && String(next.collections) !== String([...a.collections].sort((x, y) => x - y)))) {
      patch.everywhere = next.everywhere;
      if (!next.everywhere) patch.collections = next.collections;
    }
    if (next.ask !== a.ask) patch.ask = next.ask;
    if (next.onRows !== a.on_rows) patch.on_rows = next.onRows;
    const was = a.rule;
    const after = await api.patch(`/api/attributes/${key}`, patch);
    await ctx.refreshMe().catch(() => {});
    // A save that lands after the page was left is not news at the next visit.
    if (c.isConnected) noteSaved(attributeRule(after), [was], [after.rule]);
    if (!c.isConnected || !after.on || a.by_archive || after.rule === was) return undefined;
    // A run over this attribute stops with the save, and its row makes the offer.
    if (running) { dismiss(key); return undefined; }
    offer(ctx, { subject: { key, way: 'redo' }, documents: all.filed, name: a.name });
    return 'told';
  }, () => { now = read(); editing = false; paintRule(); }, state, () => { keepPlace(); reload(ctx); });
  // The bar shows itself at any mark, and what was put back is no change.
  const mark = () => { paintCheck(); if (document.querySelector('.savebar:not(.leaving, .tax-bar)') || dirty()) bar.mark(); };
  // What is typed is dropped with the attribute, so that leaving for the list asks nothing.
  const forget = () => { now = read(); if (document.querySelector('.savebar:not(.leaving, .tax-bar)')) bar.mark(); };
  const gone = () => { forget(); ctx.navigate(LIST); };

  const headBox = h('div');
  const ruleBox = h('div');

  /* ---------- the head and what its three dots do ---------- */

  // Those that can hold its values, the household's own first.
  const targets = () => all.attributes.filter((x) => x.key !== key && x.on && !x.by_archive && (x.kind === a.kind || (a.kind === 'one' && x.kind === 'several')))
    .sort((x, y) => Boolean(x.builtin) - Boolean(y.builtin));

  const fill = () => ask(ctx, { key, way: 'fill' }, { name: a.name });

  const turn = async (on) => {
    try {
      await api.patch(`/api/attributes/${key}`, { on });
    } catch (e) {
      ctx.toast(e.message, { kind: 'bad' });
      return;
    }
    a.on = on;
    if (on) a.rule_edited = false;
    paintHead();
    paintCheck();
    dismiss(key);
    await ctx.refreshMe().catch(() => {});
    if (!on) ctx.toast(`${a.name} is off. Its values are kept, and come back when you turn it on.`, { kind: 'ok' });
    else offer(ctx, { subject: { key, way: 'fill' }, documents: all.filed, text: `${a.name} is on for new documents`, label: 'Fill in older ones', name: a.name });
  };

  const rename = () => dialog(ctx, { title: `Rename “${a.name}”` }, (close) => {
    const name = h('input', { class: 'field', value: a.name, 'aria-label': 'New name' });
    // What is typed takes the old name's place.
    name.addEventListener('focus', () => name.select(), { once: true });
    const impact = h('div', { class: 'impact', role: 'status' }, h('span', { class: 'spinner' }));
    api.get(`/api/attributes/${key}/impact`).then((i) => {
      if (!i.documents && !i.in_trash) impact.remove();
      else impact.replaceChildren(h('p', null, `${affected(ctx, i)} will show the new name.`));
    }).catch((e) => impact.replaceChildren(notice(e.message)));
    const { note, btn } = submitter('Rename', async () => {
      const typed = name.value.trim();
      if (!typed) throw new Error('Enter a name.');
      if (typed === a.name) { close(); return true; }
      const renamed = await api.patch(`/api/attributes/${key}`, { name: typed });
      Object.assign(a, { name: renamed.name, advice: renamed.advice });
      list.renamed?.();
      // Its name is part of what the AI checks, so the rule is checked again.
      if (!a.by_archive) noteSaved(attributeRule(a), [], [a.rule]);
      close();
      paintHead();
      paintRule();
      ctx.toast('Renamed', { kind: 'ok' });
      await ctx.refreshMe().catch(() => {});
      return true;
    });
    return { body: [name, impact, note], foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn] };
  });

  const remove = () => deleteAttribute(ctx, { key, builtin: a.builtin, name: a.name, kind: a.kind, on: a.on }, (what) => {
    if (what === 'deleted') { gone(); return; }
    a.on = false;
    dismiss(key);
    paintHead();
    paintCheck();
  });

  const menu = (anchor) => ctx.menu(anchor, [
    { label: 'Rename', icon: 'edit', fn: rename },
    // Somebody who sees only some collections may see nothing filed while others hold documents.
    ...(a.on && !running && (all.filed || !counted) ? [{ label: 'Fill in older documents', icon: 'sparkle', fn: fill }] : []),
    ...(full && !a.by_archive && targets().length ? [{ label: 'Merge into…', icon: 'link', fn: () => mergeDialog(ctx, a, targets(), cols, gone, senderWord(all.attributes)) }] : []),
    { label: a.on ? 'Turn off' : 'Turn on', icon: a.on ? 'close' : 'check', fn: () => turn(!a.on) },
    ...(full ? [{ sep: true }, { label: 'Delete', icon: 'trash', danger: true, fn: remove }] : []),
  ]);

  // Built once and then written into: what has the keyboard stays.
  let more;
  const paintHead = () => {
    const where = !a.on ? 'off' : a.documents ? `on ${docs(a.documents)}` : 'on, for new documents';
    const sub = `${kindWords(a.kind).name} · ${where}`;
    if (!more) {
      more = h('button', { type: 'button', class: 'icon-btn', 'aria-haspopup': 'menu', 'aria-expanded': 'false', onclick: (e) => menu(e.currentTarget) }, icon('more'));
      const title = head(a.name, sub, more);
      title.classList.add('attr-head');
      headBox.replaceChildren(title);
    }
    headBox.querySelector('h1').textContent = a.name;
    headBox.querySelector('.sub').textContent = sub;
    more.setAttribute('aria-label', `Actions for ${a.name}`);
  };

  /* ---------- going through the filed documents again ---------- */

  let running = false;
  let ran = null;
  // Where the offer was passed over, it is had from the Rule's heading. Until the rule is edited nothing
  // filed holds an older one's answers, so what is offered is to fill the documents that have none.
  const check = h('button', { type: 'button', class: 'btn small', onclick: () => (a.rule_edited ? ask(ctx, { key, way: 'redo' }, { name: a.name }) : fill()) });
  const paintCheck = () => {
    check.textContent = !a.rule_edited ? 'Fill in older documents'
      : !counted ? 'Check filed ones too' : `Check the ${count(all.filed)} filed ${all.filed === 1 ? 'one' : 'ones'} too`;
    // A stopped run's row may offer the same, and one such button is enough.
    check.hidden = !a.on || running || (counted && !all.filed) || now.rule.trim() !== a.rule || Boolean(jobs.querySelector('[data-k$="-check"]'));
  };
  const jobs = strips(ctx, {
    key,
    onChange: async (runs) => {
      running = runs.some((r) => r.state === 'running');
      paintCheck();
      const seen = JSON.stringify(runs.map((r) => [r.id, r.state, r.undone]));
      const moved = ran !== null && ran !== seen;
      ran = seen;
      // The values it brought or took back, and on how many documents each is.
      if (!moved || running) return;
      if (list.reread) await list.reread(); else await recount();
    },
  });

  /* ---------- the rule and the settings beneath it ---------- */

  let advised = null;
  addCleanup(() => advised?.stop());
  // As tall as its words, so that none are cut off on a narrow screen.
  const fit = (el) => { el.style.height = 'auto'; el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`; };
  const refit = () => ruleBox.querySelectorAll('textarea').forEach(fit);
  addEventListener('resize', refit);
  addCleanup(() => removeEventListener('resize', refit));

  const where = () => {
    if (now.everywhere) return 'In every collection';
    const names = cols.filter((x) => now.collections.includes(x.id)).map((x) => x.name);
    if (others) names.push('another collection');
    return names.length ? `Only in ${names.join(' and ')}` : 'In no collection';
  };

  const settings = () => {
    const said = h('span');
    const unsure = h('span');
    const tell = () => {
      said.textContent = a.by_archive ? where() : `${where()} · ${now.ask ? 'asks you when unsure' : 'left empty when unsure'}`;
      unsure.textContent = now.ask ? 'The document waits under Needs a look until you answer.' : 'You can still fill it in yourself.';
    };
    const chips = h('div', { class: 'chips', hidden: now.everywhere }, cols.map((x) => h('button', {
      type: 'button', class: ['chip small', now.collections.includes(x.id) && 'on'], 'aria-pressed': String(now.collections.includes(x.id)),
      onclick: (e) => {
        const on = !now.collections.includes(x.id);
        now.collections = on ? [...now.collections, x.id] : now.collections.filter((id) => id !== x.id);
        e.currentTarget.classList.toggle('on', on);
        e.currentTarget.setAttribute('aria-pressed', String(on));
        tell();
        mark();
      },
    }, x.name)));
    tell();
    const fold = h('details', { class: 'attr-more', open: unfolded.open },
      h('summary', null, said, icon('chevron-down', 's')),
      showCollections && srow('Where it applies', [seg([['all', 'Every collection'], ['some', 'Only some']], now.everywhere ? 'all' : 'some', 'Where it applies', (x) => {
        now.everywhere = x === 'all';
        chips.hidden = now.everywhere;
        tell();
        mark();
      }), chips]),
      !a.by_archive && srow('When the AI is unsure', seg([['ask', 'Ask me'], ['empty', 'Leave it empty']], now.ask ? 'ask' : 'empty', 'When the AI is unsure', (x) => {
        now.ask = x === 'ask';
        tell();
        mark();
      }), unsure),
      !NO_ROWS.includes(a.builtin) && srow('Show on rows', toggle(now.onRows, 'Show on rows', (on) => { now.onRows = on; mark(); }),
        `Show it in the Library, beside the ${senderWord(all.attributes)}. Only one attribute can.`));
    fold.addEventListener('toggle', () => { unfolded.open = fold.open; });
    return fold;
  };

  // Archive fills this one in from the file, so there is no rule to word or to check.
  const itsOwn = () => {
    const [digital, scanned] = a.values.map((v) => v.name);
    ruleBox.replaceChildren(sgroup('Rule', 'Archive does this itself, so no AI is used.', [
      h('p', { class: 'by-archive' }, `${digital} when the file was made on a computer, ${scanned} when its pages are pictures of paper. Archive sees this in the file itself. A scanner’s PDF that carries its own text counts as ${digital}.`),
      settings(),
    ]));
  };

  const paintRule = () => {
    if (a.by_archive) { itsOwn(); return; }
    advised?.stop();
    advised = advice(attributeRule(a));
    const words = h('div');
    const acts = h('div', { class: 'acts' });
    const row = h('div', { class: 'rule' }, h('div', { class: 'body' }, words), acts);
    let line;
    const paintWords = () => {
      row.classList.toggle('open', editing);
      const say = editing
        ? h('textarea', {
          class: 'field', rows: '1', maxlength: 1000, 'aria-label': 'Rule',
          onkeydown: (e) => {
            if (e.isComposing || (e.key !== 'Enter' && e.key !== 'Escape')) return;
            e.preventDefault();
            e.stopPropagation();
            editing = false;
            paintWords();
            words.firstChild.focus();
          },
          // A rule is one line, however many rows it takes to show.
          oninput: (e) => {
            now.rule = e.target.value.replace(/\s*\n\s*/g, ' ');
            line.words(now.rule);
            fit(e.target);
            mark();
          },
        }, now.rule)
        : h('button', { type: 'button', class: 'rule-say', onclick: () => edit() }, h('span', { class: 'vh' }, 'Edit the rule: '), now.rule || 'Empty rule');
      words.replaceChildren(say);
      acts.replaceChildren(...(editing ? [] : [h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Edit the rule', onclick: () => edit() }, icon('edit', 's'))]));
    };
    const edit = () => {
      editing = true;
      paintWords();
      const field = words.firstChild;
      fit(field);
      field.focus();
      field.setSelectionRange(field.value.length, field.value.length);
    };
    paintWords();
    line = advised.attach(row, a.rule, (rewrite) => {
      now.rule = rewrite;
      editing = false;
      paintWords();
      line.words(rewrite);
      words.firstChild.focus();
      mark();
    });
    line.words(now.rule);
    const group = sgroup('Rule', ['What the AI is told about this attribute only. For all of them at once, ',
      h('a', { href: '#/settings/rules' }, 'write an instruction'), '.'], [row, settings()], check);
    paintCheck();
    group.classList.add('rules-list');
    ruleBox.replaceChildren(group);
    refit();
    // A list of rules keeps quiet about a good one; here the one rule's verdict is always said.
    const held = a.advice;
    if (held?.verdict === 'works' && !held.due && !held.failed) advised.accept(a.rule.trim());
    const tell = untold;
    untold = false;
    // The page has one rule, so what is wrong with it is told at once.
    advised.load().then(() => { if (tell) advised.show(a.rule.trim()); });
  };

  // A change to the values may change on how many documents the attribute is.
  const recount = async () => {
    try {
      const found = (await api.get('/api/attributes')).attributes.find((x) => x.key === key);
      if (!found) return;
      a.documents = found.documents;
      paintHead();
    } catch {
      // The count stays as it was read; the change itself has been told of.
    }
  };

  const list = LISTED.includes(a.kind) ? await values(ctx, a, recount, senderWord(all.attributes)) : '';
  // In the page before the rule is drawn: its advice is kept only for rows that are there.
  // Nothing joins Origin's two values but what Archive sees in a file.
  if (a.by_archive && full) list.querySelector?.('.sgroup-h .subt')?.remove();
  c.replaceChildren(headBox, jobs, ruleBox, list);
  paintHead();
  paintRule();
}

// Folds the attribute a into one of targets; done() leaves the page once it has gone.
function mergeDialog(ctx, a, targets, cols, done, sender) {
  dialog(ctx, { title: `Merge “${a.name}”`, desc: `What it holds moves to the attribute you keep. ${a.name} is deleted.` }, (close) => {
    let into = null;
    let asked = 0;
    const impact = h('div', { class: 'impact', role: 'status', hidden: true });
    const { note, btn } = submitter('Merge', async () => {
      await api.post(`/api/attributes/${a.key}/merge`, { into: into.key });
      close();
      ctx.toast(`Merged into ${into.name}. You can undo this in Activity.`, { kind: 'ok' });
      // What is on has changed; a failure here says nothing of what was just done.
      await ctx.refreshMe().catch(() => {});
      done();
      return true;
    });
    // Its label holds a name of any length.
    btn.classList.add('merge-go');
    btn.disabled = true;

    // Where x applies in fewer collections than a, in words; '' where it covers them.
    const narrower = (x) => {
      if (x.everywhere) return '';
      if (!a.everywhere && !a.other_collections && a.collections.every((id) => x.collections.includes(id))) return '';
      const names = cols.filter((col) => x.collections.includes(col.id)).map((col) => col.name);
      if (x.other_collections) names.push('another collection');
      return `The AI fills in ${x.name} ${names.length ? `only in ${names.join(' and ')}` : 'in no collection'}. Values on documents elsewhere stay and still show.`;
    };
    const paint = (x, i) => {
      const has = (n) => (n === 1 ? 'has' : 'have');
      // Whoever may not see the Trash cannot be told that it holds none.
      const sees = seesTrash(ctx);
      const lines = [i.documents
        ? `${docs(i.documents)} ${has(i.documents)} ${a.name} filled in${sees ? '' : ', and there may be more in the Trash'}.`
        : `No document has ${a.name} filled in${sees ? '' : ', though some in the Trash may'}.`];
      if (i.both) lines.push(`${count(i.both)} of them also ${has(i.both)} ${x.name}: ${x.kind === 'several' ? 'they keep both.' : `there, ${x.name} stays as it is.`}`);
      else if (i.documents) lines.push(`None of them has ${x.name} yet.`);
      lines.push(narrower(x), i.names_accounts && unnamed(sender));
      impact.replaceChildren(...lines.filter(Boolean).map((t) => h('p', null, t)));
    };
    const choose = (x) => {
      into = x;
      const mine = ++asked;
      btn.disabled = true;
      btn.textContent = `Merge into “${x.name}”`;
      impact.hidden = false;
      impact.replaceChildren(h('span', { class: 'spinner' }));
      api.get(`/api/attributes/${a.key}/merge-impact?into=${encodeURIComponent(x.key)}`).then((i) => {
        if (mine !== asked) return;
        paint(x, i);
        btn.disabled = false;
      }).catch((e) => { if (mine === asked) impact.replaceChildren(notice(e.message)); });
    };

    const copy = h('button', { type: 'button', class: 'btn small' }, icon('copy', 's'), 'Copy');
    copy.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(a.rule);
      } catch {
        ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
        return;
      }
      copy.replaceChildren(icon('check', 's'), 'Copied');
    });

    return {
      body: [
        h('div', { class: 'picks', role: 'radiogroup', 'aria-label': 'Merge into' }, targets.map((x) => h('label', { class: 'pick' },
          h('input', { type: 'radio', name: 'into', onchange: () => choose(x) }), h('span', null, x.name), h('span', { class: 't3' }, x.documents ? count(x.documents) : '')))),
        impact,
        h('div', { class: 'lost-rule' }, h('div', { class: 'adv-k' }, `${a.name}’s rule is not kept`), h('div', { class: 'adv-fix' }, h('span', null, a.rule), copy)),
        h('p', { class: 'hint' }, 'You can undo this in Activity for 30 days.'),
        note,
      ],
      foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn],
    };
  });
}
