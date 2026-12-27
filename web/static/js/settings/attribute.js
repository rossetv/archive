// One attribute's own page (#/settings/attributes/:key).
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { kindWords } from '../attributes.js';
import { head, sgroup, srow, seg, toggle, savebar, addCleanup, notice, dialog, submitter, reload } from './ui.js';
import { keepPlace, keptPlace } from './saved.js';
import { advice, attributeRule, noteSaved } from './advice.js';
import { deleteAttribute, docs, seesTrash, senderWord, unnamed } from './attribute-delete.js';
import { offerFill, offers, forget as closeOffer } from './attributes.js';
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
  }, () => { now = read(); editing = false; paintRule(); }, state, () => { keepPlace(); reload(ctx); });
  // The bar shows itself at any mark, and what was put back is no change.
  const mark = () => { if (document.querySelector('.savebar:not(.leaving, .tax-bar)') || dirty()) bar.mark(); };
  // What is typed is dropped with the attribute, so that leaving for the list asks nothing.
  const forget = () => { now = read(); if (document.querySelector('.savebar:not(.leaving, .tax-bar)')) bar.mark(); };
  const gone = () => { forget(); ctx.navigate(LIST); };

  const headBox = h('div');
  const ruleBox = h('div');

  /* ---------- the head and what its three dots do ---------- */

  // Those that can hold its values, the household's own first.
  const targets = () => all.attributes.filter((x) => x.key !== key && x.on && (x.kind === a.kind || (a.kind === 'one' && x.kind === 'several')))
    .sort((x, y) => Boolean(x.builtin) - Boolean(y.builtin));

  const fill = () => offerFill(ctx, a, (desc, run) => dialog(ctx, { title: `Fill in ${a.name} on older documents?`, desc }, (close) => {
    const { note, btn } = submitter('Fill in', async () => {
      await run();
      close();
      await follow();
      return true;
    });
    return { body: [note], foot: [h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'), btn] };
  }));

  const turn = async (on) => {
    try {
      await api.patch(`/api/attributes/${key}`, { on });
    } catch (e) {
      ctx.toast(e.message, { kind: 'bad' });
      return;
    }
    a.on = on;
    // Turning it off ends its fill.
    if (!on) a.filling = null;
    paintHead();
    closeOffer(key);
    await ctx.refreshMe().catch(() => {});
    if (!on) ctx.toast(`${a.name} is off. Its values are kept, and come back when you turn it on.`, { kind: 'ok' });
    else if (full && !all.filed) ctx.toast(`${a.name} is on for new documents`, { kind: 'ok' });
    else offers.set(key, ctx.toast(`${a.name} is on for new documents`, { sticky: true, dismiss: () => {}, action: { label: 'Fill in older ones', fn: fill } }));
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
      noteSaved(attributeRule(a), [], [a.rule]);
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
    closeOffer(key);
    paintHead();
  });

  const menu = (anchor) => ctx.menu(anchor, [
    { label: 'Rename', icon: 'edit', fn: rename },
    // Somebody who sees only some collections may see nothing filed while others hold documents.
    ...(a.on && !a.filling && (all.filed || !full) ?[{ label: 'Fill in older documents', icon: 'sparkle', fn: fill }] : []),
    ...(full && targets().length ? [{ label: 'Merge into…', icon: 'link', fn: () => mergeDialog(ctx, a, targets(), cols, gone, senderWord(all.attributes)) }] : []),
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
      title.firstChild.append(progress);
      headBox.replaceChildren(title);
    }
    headBox.querySelector('h1').textContent = a.name;
    headBox.querySelector('.sub').textContent = sub;
    more.setAttribute('aria-label', `Actions for ${a.name}`);
    paintProgress();
  };

  // How far a fill of older documents is, looked at again while one runs and the page is in sight.
  const progress = h('p', { class: 'hint', role: 'status' });
  const paintProgress = () => {
    const f = a.on ? a.filling : null;
    progress.hidden = !f;
    if (!f) return;
    const so = f.total ? `Filling in: ${count(f.done)} of ${count(f.total)}` : 'Filling in older documents';
    const words = f.resting ? `${so}. Waiting for the AI provider, and carries on by itself.` : so;
    if (progress.textContent !== words) progress.textContent = words;
  };
  let next;
  const wait = () => {
    clearTimeout(next);
    if (a.filling && c.isConnected && !document.hidden) next = setTimeout(follow, 4000);
  };
  const follow = async () => {
    const was = a.filling;
    try {
      const found = (await api.get('/api/attributes')).attributes.find((x) => x.key === key);
      if (!found || !c.isConnected) return;
      a.filling = found.filling;
      a.documents = found.documents;
      paintHead();
      // The values it brought, and on how many documents each is.
      if (was && !a.filling) await list.reread?.();
    } catch {
      // What was read stays, and the next look tries again.
    }
    wait();
  };
  const seen = () => { if (a.filling && !document.hidden) follow(); else clearTimeout(next); };
  document.addEventListener('visibilitychange', seen);
  addCleanup(() => { clearTimeout(next); document.removeEventListener('visibilitychange', seen); });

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
      said.textContent = `${where()} · ${now.ask ? 'asks you when unsure' : 'left empty when unsure'}`;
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
      srow('When the AI is unsure', seg([['ask', 'Ask me'], ['empty', 'Leave it empty']], now.ask ? 'ask' : 'empty', 'When the AI is unsure', (x) => {
        now.ask = x === 'ask';
        tell();
        mark();
      }), unsure),
      !NO_ROWS.includes(a.builtin) && srow('Show on rows', toggle(now.onRows, 'Show on rows', (on) => { now.onRows = on; mark(); }),
        `Show it in the Library, beside the ${senderWord(all.attributes)}. Only one attribute can.`));
    fold.addEventListener('toggle', () => { unfolded.open = fold.open; });
    return fold;
  };

  const paintRule = () => {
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
    const group = sgroup('Rule', 'What the AI is told when it files a document.', [row, settings()]);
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
  c.replaceChildren(headBox, ruleBox, list);
  paintHead();
  paintRule();
  wait();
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
