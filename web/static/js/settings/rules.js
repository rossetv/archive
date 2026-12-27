import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { openMenu } from '../menu.js';
import { say, sgroup, head, savebar, addCleanup, reload } from './ui.js';
import { replace } from '../router.js';
import { reorder } from './reorder.js';
import { keptPlace, follow } from './saved.js';
import { advice, noteSaved, tellCount } from './advice.js';
import { pairAdvice } from './clash.js';

// A short name and a colon at the start, such as "Money: When a title …".
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
// The words a save made new, for the page drawn after it.
let fresh = [];

// The rule of each attribute that is on, to read here and change on the attribute's page.
function ofAttributes(list) {
  if (!list.length) return '';
  const group = sgroup('Attributes', 'Each is kept with its attribute.', list.map((a) => h('div', { class: 'rule', 'data-row': a.key },
    h('div', { class: 'body' }, h('b', null, a.name), h('div', { class: 's' }, a.rule)),
    h('a', { class: 'btn small', href: `#/settings/attributes/${a.key}`, 'aria-label': `Edit ${a.name}` }, 'Edit'))));
  group.classList.add('attr-rules');
  return group;
}

// The rule's words with those that clash marked, the name set apart as in the row.
function ruleWords(text, quote) {
  const [, name, rest] = NAMED.exec(text) || [];
  const from = quote ? text.indexOf(quote) : -1;
  const marked = (part, start) => {
    const a = Math.max(0, from - start);
    const b = Math.min(part.length, from + (quote?.length || 0) - start);
    return from < 0 || a >= b ? [part] : [part.slice(0, a), h('mark', null, part.slice(a, b)), part.slice(b)];
  };
  return name ? [h('b', null, marked(name, 0)), ' ', ...marked(rest, text.length - rest.length)] : marked(text || 'Empty rule', 0);
}

export async function rules(c, ctx) {
  const y = keptPlace();
  const saved = y === null ? [] : fresh;
  fresh = [];
  // From Activity: the rule or the clash named, opened once.
  const wanted = y === null && location.hash.split('/')[3];
  if (wanted) replace('#/settings/rules');
  const [r, { attributes }] = await Promise.all([api.get('/api/rules'), api.get('/api/attributes'), loadStyles('settings/rules'), loadStyles('settings/advice')]);
  const attributeRules = ofAttributes(attributes.filter((a) => a.on));
  const list = r.rules.map((x) => ({ ...x }));
  const was = new Map(r.rules.map((x) => [x.id, x.text]));
  let open = null;
  // A rule nobody touched goes back exactly as it came.
  const sent = () => list.filter((x) => x.text.trim()).map(({ id, text }) => ({ id, text: was.get(id) === text ? text : text.trim() }));
  const before = JSON.stringify(sent());
  // Each rule's row as it is drawn, for the clashes to colour.
  const rowOf = new Map();
  const pairs = pairAdvice({
    rules: () => list.map((x) => ({ key: x, text: x.text })),
    change(edits) {
      const earlier = list.map((x) => [x, x.text]);
      for (const { key, text, remove: goes } of edits) {
        if (goes) list.splice(list.indexOf(key), 1);
        else key.text = text;
      }
      open = null;
      draw();
      mark();
      // The proposal has folded away, which may leave the page far below the rules it changed.
      for (const { key } of [...edits].reverse()) if (list.includes(key)) reveal(rowOf.get(key).el);
      return () => {
        for (const { key, remove: goes } of edits) {
          const at = earlier.findIndex(([x]) => x === key);
          key.text = earlier[at][1];
          if (!goes) continue;
          // Back above what stood below it: the order decides which rule wins, and places may have shifted.
          const next = earlier.slice(at + 1).find(([x]) => list.includes(x));
          list.splice(next ? list.indexOf(next[0]) : list.length, 0, key);
        }
        draw();
        mark();
      };
    },
    shown(rule, { tone, open: inPair, quote, only }) {
      const { el, words, line } = rowOf.get(rule);
      line.quiet(only);
      el.classList.toggle('has-clash', tone === 'clash');
      el.classList.toggle('in-pair', inPair);
      if (!words) return;
      words.classList.remove('whole');
      words.replaceChildren(...ruleWords(rule.text, quote));
      const last = [...words.querySelectorAll('mark')].at(-1);
      words.classList.toggle('whole', Boolean(last) && last.getBoundingClientRect().bottom > words.getBoundingClientRect().bottom + 1);
    },
  });
  // A rule saved on its own has its clash opened under it.
  let lone = saved.length === 1 ? saved[0] : null;
  const advised = advice('filing', (found) => {
    pairs.set(found);
    const rule = lone && list.find((x) => x.text.trim() === lone);
    if (rule && pairs.show(null, rule)) lone = null;
  });
  addCleanup(advised.stop);
  const bar = savebar(ctx, async () => {
    const rules = sent();
    await api.put('/api/rules', { version: r.version, rules });
    tellCount();
    // A save that lands after the page was left is not news at the next visit.
    if (!c.isConnected) return;
    noteSaved('filing', r.rules.map((x) => x.text), rules.map((x) => x.text));
    const old = new Set(r.rules.map((x) => x.text.trim()));
    fresh = rules.map((x) => x.text.trim()).filter((t) => !old.has(t));
  }, () => reload(ctx), sent);
  // The bar shows itself at any mark, and an empty rule is no change yet.
  const mark = () => { if (document.querySelector('.savebar:not(.leaving)') || JSON.stringify(sent()) !== before) bar.mark(); };
  // As tall as its words, so that none are cut off on a narrow screen.
  const fit = (el) => { el.style.height = 'auto'; el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`; };
  const fitAll = () => c.querySelectorAll('textarea').forEach(fit);
  // A narrower row may hide the words marked in it.
  const resized = () => { fitAll(); pairs.refresh(); };
  addEventListener('resize', resized);
  addCleanup(() => removeEventListener('resize', resized));

  const rowAt = (i) => c.querySelectorAll('.rules-list .rule')[i];
  const missing = () => r.defaults.filter((d) => !list.some((x) => x.text.trim() === d.trim()));
  // Clear of the app's bar above, by its scroll margin, and of the save bar below.
  const reveal = (el) => {
    el.scrollIntoView({ block: 'nearest', behavior: 'instant' });
    bar.clear(el);
  };
  const shift = (from, to) => {
    list.splice(to, 0, ...list.splice(from, 1));
    draw();
    say(`Rule ${from + 1} is now rule ${to + 1}`);
  };
  const edit = (rule) => {
    open = rule;
    draw();
    const field = c.querySelector('.rules-list textarea');
    field.setSelectionRange(field.value.length, field.value.length);
    field.focus();
  };

  const move = (from, to, way) => {
    shift(from, to);
    const arrows = [...rowAt(to).querySelectorAll('[data-way]')];
    const same = arrows.find((b) => b.dataset.way === way);
    (same.disabled ? arrows.find((b) => !b.disabled) : same).focus();
    mark();
    reveal(rowAt(to).querySelector('.updown'));
  };

  const remove = (i) => {
    if (list[i] === open) open = null;
    list.splice(i, 1);
    draw();
    say(`Rule ${i + 1} deleted`);
    const next = rowAt(Math.min(i, list.length - 1));
    const button = next?.querySelector('.acts > button');
    button?.focus();
    // A phone's closed row shows no buttons.
    if (next && document.activeElement !== button) next.querySelector('.rule-say')?.focus();
    else if (!next) c.querySelector('.add-rule').focus();
    mark();
    if (next) reveal(document.activeElement);
  };

  const putBack = (texts) => {
    // At the bottom, where it gives way to the household's own rules.
    const first = list.length;
    list.push(...texts.map((text) => ({ text })));
    open = null;
    draw();
    rowAt(first).querySelector('.rule-say').focus({ preventScroll: true });
    mark();
    reveal(rowAt(first));
  };

  const offer = (anchor) => {
    const texts = missing();
    openMenu(anchor, [
      { title: 'Defaults not in your list' },
      ...texts.map((text) => ({ label: text.split(':')[0], fn: () => putBack([text]) })),
      ...(texts.length > 1 && list.length + texts.length <= r.max ? [{ sep: true }, { label: `All ${texts.length}`, fn: () => putBack(texts) }] : []),
    ]);
  };

  const row = (rule, i) => {
    const n = i + 1;
    const isOpen = rule === open;
    const [, name, rest] = NAMED.exec(rule.text) || [];
    const close = () => {
      open = null;
      draw();
      rowAt(i).querySelector('.rule-say').focus();
    };
    let line;
    const words = isOpen
      ? h('textarea', {
        class: 'field', rows: '1', maxlength: r.max_length, 'aria-label': `Rule ${n}`,
        // A rule is one line, however many rows it takes to show.
        onkeydown: (e) => {
          if (e.isComposing || (e.key !== 'Enter' && e.key !== 'Escape')) return;
          e.preventDefault();
          e.stopPropagation();
          close();
        },
        oninput: (e) => {
          rule.text = e.target.value.replace(/\s*\n\s*/g, ' ');
          line.words(rule.text);
          pairs.refresh();
          e.target.closest('.rule').dataset.row = rule.text.trim();
          fit(e.target);
          c.querySelector('.put-back').hidden = !missing().length;
          mark();
        },
      }, rule.text)
      : h('button', { type: 'button', class: ['rule-say', name && 'named'], onclick: () => edit(rule) },
        h('span', { class: 'vh' }, `Edit rule ${n}: `),
        h('span', { class: 'two-lines' }, ruleWords(rule.text)));
    const arrow = (way, to) => h('button', {
      type: 'button', class: 'icon-btn small', 'data-way': way, 'aria-label': `Move rule ${n} ${way}`,
      disabled: to < 0 || to >= list.length, onclick: () => move(i, to, way),
    }, icon(`chevron-${way}`, 's'));
    // data-row is what finds this row again once a save has drawn the page anew.
    const el = h('div', { class: ['rule', isOpen && 'open'], 'data-row': rule.text.trim() },
      h('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag to move' }, icon('grip', 's')),
      h('span', { class: 'num' }, n),
      h('div', { class: 'body' }, words),
      h('div', { class: 'acts' },
        h('div', { class: 'updown' }, arrow('up', i - 1), arrow('down', i + 1)),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Delete rule ${n}`, onclick: () => remove(i) }, icon('trash', 's'))));
    line = advised.attach(el, rule.text, (rewrite) => {
      rule.text = rewrite;
      open = null;
      draw();
      rowAt(i).querySelector('.rule-say').focus();
      mark();
    });
    el.querySelector('.body').append(pairs.element(rule));
    rowOf.set(rule, { el, words: el.querySelector('.two-lines'), line });
    return el;
  };

  const draw = () => {
    const full = list.length >= r.max;
    const group = sgroup('Rules', `${list.length} of ${r.max} · where two disagree, the one nearer the top wins`,
      list.length ? list.map(row) : h('div', { class: 'rule t2' }, 'No rules. The AI files documents by its own judgement.'),
      h('div', { class: 'put-and-add' },
        h('button', { type: 'button', class: 'btn ghost small put-back', 'aria-haspopup': 'menu', 'aria-expanded': 'false', hidden: !missing().length, disabled: full, onclick: (e) => offer(e.currentTarget) }, icon('undo', 's'), 'Put back a default'),
        h('button', { type: 'button', class: 'btn small add-rule', disabled: full, onclick: () => { const rule = { text: '' }; list.unshift(rule); edit(rule); reveal(rowAt(0)); } }, icon('plus', 's'), 'Add rule')));
    group.classList.add('rules-list');
    c.replaceChildren(head('Classification rules', 'What the AI is told when it files a document. When you save a rule, the AI also checks that it can work.'),
      group,
      attributeRules,
      h('p', { class: 'hint after' },'To apply changed rules to older documents, select them in the Library and choose Read again → File again with AI.'));
    fitAll();
    pairs.refresh();
    if (list.length) reorder(group.querySelector('.card'), { onMove: (from, to) => { shift(from, to); mark(); } });
  };
  draw();
  const loaded = advised.load().then(() => {
    if (!wanted || !c.isConnected) return;
    const rule = pairs.show(wanted) ?? list.find((x) => String(x.id) === wanted && advised.show(x.text.trim()));
    if (rule) rowOf.get(rule).el.scrollIntoView({ block: 'start', behavior: 'instant' });
  });
  if (y !== null) addCleanup(follow(y, loaded, () => [...c.querySelectorAll('.rules-list .rule')].filter((el) => saved.includes(el.dataset.row))));
}
