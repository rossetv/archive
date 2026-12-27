import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { openMenu } from '../menu.js';
import { say, sgroup, head, savebar, addCleanup, failed } from './ui.js';
import { replace } from '../router.js';
import { reorder } from './reorder.js';
import { keptPlace, restorePlace, follow } from './saved.js';
import { advice, noteSaved, tellCount } from './advice.js';
import { pairAdvice } from './clash.js';
import { attributes } from './attributes.js';
import { ask } from './ask.js';
import { ask as askFiled, offer, strips } from './reprocess.js';

// A short name and a colon at the start, such as "Money: When a title …".
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
// The words a save made new, for the page drawn after it.
let fresh = [];

// A run keeps the words it started with, so what stands in their place now is found by the heading. Without
// one, no other instruction is taken for it.
function nowFor(old, texts) {
  if (texts.includes(old)) return old;
  const head = NAMED.exec(old)?.[1];
  return (head && texts.find((t) => NAMED.exec(t)?.[1] === head)) || null;
}

// An instruction's words with those that clash marked, the name set apart as in the row.
function ruleWords(text, quote) {
  const [, name, rest] = NAMED.exec(text) || [];
  const from = quote ? text.indexOf(quote) : -1;
  const marked = (part, start) => {
    const a = Math.max(0, from - start);
    const b = Math.min(part.length, from + (quote?.length || 0) - start);
    return from < 0 || a >= b ? [part] : [part.slice(0, a), h('mark', null, part.slice(a, b)), part.slice(b)];
  };
  return name ? [h('b', null, marked(name, 0)), ' ', ...marked(rest, text.length - rest.length)] : marked(text || 'Empty instruction', 0);
}

// The instructions, drawn into box from what the server holds. y is where the person stood before a save, or
// null, saved the words that save made new, and wanted what an address from Activity names. going gives the
// instructions a run is going through, and redraw reads them anew.
function instructions(ctx, { c, box, askBox, r, y, saved, wanted, going, redraw, changed }) {
  const list = r.rules.map((x) => ({ ...x }));
  const was = new Map(r.rules.map((x) => [x.id, x.text]));
  let open = null;
  // A rule nobody touched goes back exactly as it came.
  const sent = () => list.filter((x) => x.text.trim()).map(({ id, text }) => ({ id, text: was.get(id) === text ? text : text.trim() }));
  // What the server holds, which an instruction added at once moves on under changes not saved yet.
  let before = JSON.stringify(sent());
  const unsaved = () => JSON.stringify(sent()) !== before;
  const canCheck = (rule) => Boolean(rule.id) && was.get(rule.id) === rule.text && !going().has(rule.text);
  // Each rule's row as it is drawn, for the clashes to colour.
  const rowOf = new Map();
  const pairs = pairAdvice({
    noun: 'instruction',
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
          // Places may have shifted, and the order decides which rule wins: back above what stood below it, but on its
          // old side of the rule it was merged with, whatever else moved.
          const olds = earlier.map(([x]) => x);
          const below = olds.slice(at + 1).find((x) => list.includes(x));
          let to = below ? list.indexOf(below) : list.length;
          for (const { key: partner, remove: gone } of edits) {
            if (gone || !list.includes(partner)) continue;
            to = olds.indexOf(partner) < at ? Math.max(to, list.indexOf(partner) + 1) : Math.min(to, list.indexOf(partner));
          }
          list.splice(to, 0, key);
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
      const now = h('span', { class: words.className }, ruleWords(rule.text, quote));
      // Words taken out under a press would lose it.
      if (!now.isEqualNode(words)) words.replaceChildren(...now.childNodes);
      const last = [...words.querySelectorAll('mark')].at(-1);
      words.classList.toggle('whole', Boolean(last) && last.getBoundingClientRect().bottom > words.getBoundingClientRect().bottom + 1);
    },
  });
  // A rule saved on its own has its clash opened under it.
  let lone = saved.length === 1 ? saved[0] : null;
  let advised;
  // Said of an address that could not be opened.
  let notice;
  const startAdvice = () => {
    advised?.stop();
    advised = advice('filing', (found) => {
      pairs.set(found);
      const rule = lone && list.find((x) => x.text.trim() === lone);
      if (rule && pairs.show(null, rule)) lone = null;
    }, 'instruction');
  };
  startAdvice();
  // The bar draws a page anew by going to it. Here only the instructions are, so that the box, the runs and the
  // attributes stand as they are, with whatever is typed in them.
  const barCtx = Object.create(ctx, { navigate: { value: (hash) => (c.isConnected && hash === location.hash ? redraw() : ctx.navigate(hash)) } });
  const bar = savebar(barCtx, async () => {
    const rules = sent();
    await api.put('/api/rules', { version: r.version, rules });
    tellCount();
    // Moving or deleting one asks nothing: only new words can change what is filed.
    const old = new Set(r.rules.map((x) => x.text.trim()));
    const made = rules.map((x) => x.text.trim()).filter((t) => !old.has(t));
    if (made.length) offer(ctx, { subject: { rules: made } });
    // A save that lands after the page was left is not news at the next visit.
    if (!c.isConnected) return;
    noteSaved('filing', r.rules.map((x) => x.text), rules.map((x) => x.text));
    fresh = made;
    return made.length ? 'told' : undefined;
  }, redraw, () => (unsaved() ? sent() : ''));
  // The bar shows itself at any mark, and an empty rule is no change yet.
  const mark = () => { changed(); if (document.querySelector('.savebar:not(.leaving)') || unsaved()) bar.mark(); };
  // As tall as its words, so that none are cut off on a narrow screen.
  const fit = (el) => { el.style.height = 'auto'; el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`; };
  const fitAll = () => box.querySelectorAll('textarea').forEach(fit);
  // A narrower row may hide the words marked in it.
  const resized = () => { fitAll(); pairs.refresh(); };

  const rowAt = (i) => box.querySelectorAll('.rules-list .rule')[i];
  const missing = () => r.defaults.filter((d) => !list.some((x) => x.text.trim() === d.trim()));
  // Clear of the app's bar above, by its scroll margin, and of the save bar below.
  const reveal = (el) => {
    el.scrollIntoView({ block: 'nearest', behavior: 'instant' });
    bar.clear(el);
  };
  const shift = (from, to) => {
    list.splice(to, 0, ...list.splice(from, 1));
    draw();
    say(`Instruction ${from + 1} is now number ${to + 1}`);
  };
  const edit = (rule) => {
    open = rule;
    draw();
    const field = box.querySelector('.rules-list textarea');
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
    say(`Instruction ${i + 1} deleted`);
    const next = rowAt(Math.min(i, list.length - 1));
    const button = next?.querySelector('.acts > button');
    button?.focus();
    // A phone's closed row shows no buttons.
    if (next && document.activeElement !== button) next.querySelector('.rule-say')?.focus();
    else if (!next) askBox.querySelector('textarea').focus();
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

  const offerDefaults = (anchor) => {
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
        class: 'field', rows: '1', maxlength: r.max_length, 'aria-label': `Instruction ${n}`,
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
          box.querySelector('.put-back').hidden = !missing().length;
          box.querySelector('.check-filed').hidden = !canCheck(rule);
          mark();
        },
      }, rule.text)
      : h('button', { type: 'button', class: ['rule-say', name && 'named'], onclick: () => edit(rule) },
        h('span', { class: 'vh' }, `Edit instruction ${n}: `),
        h('span', { class: 'two-lines' }, ruleWords(rule.text)));
    const arrow = (way, to) => h('button', {
      type: 'button', class: 'icon-btn small', 'data-way': way, 'aria-label': `Move instruction ${n} ${way}`,
      disabled: to < 0 || to >= list.length, onclick: () => move(i, to, way),
    }, icon(`chevron-${way}`, 's'));
    // Saved words can be checked against the documents already filed; unsaved ones are offered that at the save.
    const check = isOpen && h('button', {
      type: 'button', class: 'btn small ghost check-filed', hidden: !canCheck(rule),
      onclick: () => askFiled(ctx, { rules: [rule.text] }),
    }, 'Check the filed ones too');
    const notSaved = !isOpen && rule.text.trim() && was.get(rule.id) !== rule.text && was.get(rule.id) !== rule.text.trim();
    // A default as it came is shown in one line, so that the household's own stand out.
    const standard = r.defaults.some((d) => d.trim() === rule.text.trim());
    // data-row is what finds this row again once a save has drawn the page anew.
    const el = h('div', { class: ['rule', isOpen && 'open', standard && 'standard'], 'data-row': rule.text.trim() },
      h('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag to move' }, icon('grip', 's')),
      h('span', { class: 'num' }, n),
      h('div', { class: 'body' }, words, notSaved && h('div', { class: 'not-saved' }, 'Not saved yet'), check),
      h('div', { class: 'acts' },
        h('div', { class: 'updown' }, arrow('up', i - 1), arrow('down', i + 1)),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Delete instruction ${n}`, onclick: () => remove(i) }, icon('trash', 's'))));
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
    const group = sgroup('Instructions', [
      h('div', null, 'What the AI follows for every document, whatever the attribute.'),
      h('div', null, `${list.length} of ${r.max} · where two disagree, the one nearer the top wins`)],
    list.length ? list.map(row) : h('div', { class: 'rule t2' }, 'None yet. The AI files documents by its own judgement.'),
    h('div', { class: 'put-and-add' },
      h('button', { type: 'button', class: 'btn ghost small put-back', 'aria-haspopup': 'menu', 'aria-expanded': 'false', hidden: !missing().length, disabled: full, onclick: (e) => offerDefaults(e.currentTarget) }, icon('undo', 's'), 'Put back a default')));
    group.classList.add('rules-list');
    box.replaceChildren(group);
    fitAll();
    pairs.refresh();
    if (list.length) reorder(group.querySelector('.card'), { onMove: (from, to) => { shift(from, to); mark(); } });
  };

  // An instruction stored by the box goes to the top; every change not saved yet stays as it is, unsaved.
  const added = (now) => {
    const made = now.rules.find((x) => x.id === now.added) ?? now.rules[0];
    noteSaved('filing', r.rules.map((x) => x.text), now.rules.map((x) => x.text));
    r.version = now.version;
    r.rules = now.rules;
    was.set(made.id, made.text);
    before = JSON.stringify([{ id: made.id, text: made.text }, ...JSON.parse(before)]);
    list.unshift({ id: made.id, text: made.text });
    lone = made.text;
    startAdvice();
    // Somebody may be typing in the open instruction, which is drawn anew.
    const at = document.activeElement;
    const cursor = box.contains(at) && at.matches('textarea') && [at.selectionStart, at.selectionEnd, at.selectionDirection];
    draw();
    if (cursor) {
      const field = box.querySelector('.rules-list textarea');
      field.focus({ preventScroll: true });
      field.setSelectionRange(...cursor);
    }
    advised.load();
    mark();
  };
  draw();
  return {
    held: () => ({ version: r.version, stored: r.rules.length, texts: sent().map((x) => x.text), unsaved: unsaved() }),
    added,
    resized,
    stop: () => { notice?.close(); advised.stop(); },
    // The words a run was started with, or what replaced them, for it to be run again.
    reworded(run) {
      const now = r.rules.map((x) => x.text);
      const found = [...new Set(run.rules.map((old) => nowFor(old, now)).filter(Boolean))];
      return found.length ? { rules: found } : null;
    },
    watched() {
      const button = box.querySelector('.check-filed');
      if (button && open) button.hidden = !canCheck(open);
    },
    // Once it is on the page.
    start() {
      resized();
      const openWanted = (read) => {
        if (!wanted || !c.isConnected) return;
        const rule = pairs.show(wanted) ?? list.find((x) => String(x.id) === wanted && advised.show(x.text.trim()));
        // A clash is named by its two rules' ids.
        const what = wanted.includes('-') ? 'clash' : 'instruction';
        if (rule) rowOf.get(rule).el.scrollIntoView({ block: 'start', behavior: 'instant' });
        else if (read === false) {
          notice = ctx.toast(`The AI’s advice couldn’t be read, so the ${what} can’t be opened.`, {
            kind: 'bad', action: { label: 'Try again', fn: () => advised.load().then(openWanted) },
          });
        } else ctx.toast(`That ${what} is settled already.`);
      };
      const loaded = advised.load().then(openWanted);
      if (y !== null) addCleanup(follow(y, loaded, () => [...box.querySelectorAll('.rules-list .rule')].filter((el) => saved.includes(el.dataset.row))));
    },
  };
}

export async function rules(c, ctx, toAttributes) {
  const y = keptPlace();
  const saved = y === null ? [] : fresh;
  fresh = [];
  // From Activity: the instruction or the clash named, opened once.
  const wanted = y === null && location.hash.split('/')[3];
  if (wanted) replace('#/settings/rules');
  const askBox = h('div');
  const rulesBox = h('div');
  const attrsBox = h('div');
  let box;
  const changed = (now) => box?.listsChanged(now);
  const drawAttributes = () => attributes(attrsBox, ctx, changed);
  const [r] = await Promise.all([api.get('/api/rules'), drawAttributes()]);
  // The instructions a run is going through.
  let going = new Set();
  let part;
  const make = (from) => instructions(ctx, { c, box: rulesBox, askBox, going: () => going, redraw, changed, ...from });
  // After a save, which has kept the place, or a discard.
  async function redraw() {
    const at = keptPlace();
    restorePlace(false);
    const made = at === null ? [] : fresh;
    fresh = [];
    // What is typed now would be lost as the new list is drawn.
    rulesBox.inert = true;
    try {
      const now = await api.get('/api/rules');
      if (!c.isConnected) return;
      part.stop();
      part = make({ r: now, y: at, saved: made });
      part.start();
      changed();
    } catch (e) {
      rulesBox.replaceChildren(failed(e, redraw));
    } finally {
      rulesBox.inert = false;
    }
  }
  part = make({ r, y, saved, wanted });
  addCleanup(() => part.stop());
  const resized = () => part.resized();
  addEventListener('resize', resized);
  addCleanup(() => removeEventListener('resize', resized));
  const watched = (runs) => {
    going = new Set(runs.filter((x) => x.state === 'running' && !x.undone && !x.key).flatMap((x) => x.rules));
    part.watched();
  };
  box = ask(askBox, ctx, {
    instructions: () => part.held(),
    added: (now) => part.added(now),
    attributesChanged: drawAttributes,
  });
  c.replaceChildren(head('Classification rules', 'How the AI files your documents.'),
    askBox, strips(ctx, { onEdit: (run) => part.reworded(run), onChange: watched }), rulesBox, attrsBox);
  if (toAttributes && y === null) c.querySelector('#attributes').scrollIntoView({ block: 'start', behavior: 'instant' });
  part.start();
}
