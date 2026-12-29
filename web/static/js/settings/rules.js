// The sheet of filing instructions: every change saves by itself, the whole list with its version.
import { h, svg } from '../dom.js';
import { sheet as overlaySheet } from '../sheet.js';
import { say } from './ui.js';
import * as reads from './reads.js';
import { held, post, saveNow } from './save.js';
import { advice, noteSaved, tellCount } from './advice.js';
import { pairAdvice } from './clash.js';
import { firstLook } from './ask.js';
import { reorder } from './reorder.js';
import { ask as askFiled, offer } from './reprocess.js';

// A short name and a colon at the start, such as "Money: When a title …".
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
const WARNED_FROM = 30;

// A run keeps the words it started with, so what stands in their place now is found by the heading. Without
// one, no other instruction is taken for it.
function nowFor(old, texts) {
  if (texts.includes(old)) return old;
  const head = NAMED.exec(old)?.[1];
  return (head && texts.find((t) => NAMED.exec(t)?.[1] === head)) || null;
}

const oneLine = (text) => text.replace(/\s*\n\s*/g, ' ').trim();
const split = (text) => {
  const [, name, rest] = NAMED.exec(text) || [];
  return name ? { name, rest } : { name: '', rest: text };
};

// An instruction's words with those that clash marked.
function marked(text, quote, at) {
  const from = quote ? text.indexOf(quote) : -1;
  if (from < 0) return [at.text];
  const a = Math.max(0, from - at.start);
  const b = Math.min(at.text.length, from + quote.length - at.start);
  return a >= b ? [at.text] : [at.text.slice(0, a), h('mark', null, at.text.slice(a, b)), at.text.slice(b)];
}

export async function sheet(el, p, { arg, changed, askBox } = {}) {
  // What is asked about after the panel has closed, which takes its own questions with it, is asked over the page.
  const asking = { ...p.ctx, sheet: (content, options) => (p.open ? p.ctx.sheet(content, options) : overlaySheet(content, options)) };
  // The line on top says at once whether an AI works, or it would push the sheet down as that came.
  await Promise.all([reads.rules(), askBox && firstLook(askBox)]);
  const first = held('rules');
  const { defaults, max, max_length: most } = first;
  let list = first.rules;
  let open = null;
  let openNode = null;
  // Lines deleted while the panel is open, each { line, text, under, over }: what stood below and above it.
  let deleted = [];
  let puttingBack = false;
  let going = new Set();
  const rowOf = new Map();

  const ol = h('ol');
  const headCount = h('span');
  const foot = h('div');
  const slot = h('div', { class: 'offer-slot' });
  const paper = h('div', { class: 'sheet-of' }, h('div', { class: 'sheet-top' }, h('h3', null, 'How to file'), headCount), ol, foot);
  el.replaceChildren(slot, paper);
  // Where a settled clash leaves its way back, under the list.
  const settled = h('div', { class: ['struck', 'settled'] });
  foot.before(settled);

  const texts = () => list.map((r) => r.text);
  const stored = () => held('rules').rules.map((r) => r.text);
  // A line stored but no longer on the sheet is on its way out: a check sent for it now may be refused.
  const holdGone = () => {
    const here = new Set(texts().map((t) => t.trim()));
    advised.hold(stored().filter((t) => !here.has(t.trim())));
  };

  /* ---------- saving ---------- */

  // The sheet shows what the server holds with the changes not answered yet made on it, oldest first. A change is
  // (rules) => {…}, made on the sheet as it is pressed and on the newest copy when its turn to be saved comes, so it
  // finds its lines and their places by indexOf and placeOf, never by a number.
  let waiting = [];
  // Each line is one object as long as the sheet is open: the advice, the clashes and the changes go by it. The server
  // gives a line put back another id, and may give the id of a deleted line to a new one.
  let byId = new Map(list.map((r) => [r.id, r]));
  // Lines put on the sheet that have no id yet, with the words they were sent with.
  let unnumbered = new Map();
  const indexOf = (rules, line) => rules.findIndex((x) => x === line || byId.get(x.id) === line);
  const placeOf = (rules, { under, over }) => {
    const found = (lines) => lines.map((x) => indexOf(rules, x)).filter((i) => i >= 0);
    return found(under)[0] ?? (found(over).pop() ?? -1) + 1;
  };
  const put = (rules, { line, text }, at) => {
    if (rules !== list) {
      rules.splice(at, 0, { text });
      return;
    }
    unnumbered.set(line, text);
    rules.splice(at, 0, Object.assign(line, { id: undefined, text }));
  };
  // What stands below and above a line, with the deleted ones where they stood, so that several find their order again.
  const around = (line) => {
    const all = [...list];
    for (const gone of deleted) if (!all.includes(gone.line)) all.splice(placeOf(all, gone), 0, gone.line);
    const at = all.indexOf(line);
    return { under: all.slice(at + 1), over: all.slice(0, at) };
  };

  const show = (change) => {
    // One that cannot be made is refused, and told of, in its turn.
    try { change(list); } catch { /* nothing to show */ }
  };
  const adopt = () => {
    const sent = [...unnumbered];
    unnumbered = new Map();
    list = held('rules').rules.map((r) => {
      const at = byId.has(r.id) ? -1 : sent.findIndex(([, text]) => text.trim() === r.text);
      const line = byId.get(r.id) || (at >= 0 ? sent.splice(at, 1)[0][0] : r);
      return Object.assign(line, r);
    });
    byId = new Map(list.map((r) => [r.id, r]));
    for (const { change } of waiting) show(change);
  };
  let drawn = []; // each line on screen with its words
  // Once a save is answered. An earlier one that got no answer is shown from here on only if the server has it.
  const landed = () => {
    waiting = waiting.filter((x) => x.sending);
    adopt();
    holdGone();
    if (open && !list.includes(open)) open = openNode = null;
    changed?.();
    // Drawn anew only for what differs, or it would take the keyboard, or a line being dragged, from the person.
    if (list.length !== drawn.length || list.some((r, i) => r !== drawn[i][0] || r.text !== drawn[i][1])) draw();
    else {
      openNode?.place(list.indexOf(open));
      drawFoot();
    }
  };

  // Every wording the advice has been given at this visit, and the one line just saved on its own.
  const judged = new Set(first.rules.map((r) => r.text));
  let lone = null;
  // New words are checked once. Words that stood here before, as an undo brings back, are read anew: the advice
  // would else take what it last heard of them for today's.
  const check = (before) => {
    const now = stored();
    advised.only(now);
    // Not what has been deleted or changed again since.
    const made = now.filter((t) => !before.includes(t) && texts().includes(t));
    if (!made.length) return made;
    noteSaved('filing', before, now);
    if (made.length === 1) [lone] = made;
    if (made.some((t) => judged.has(t))) advised.forget();
    for (const t of [...before, ...now]) judged.add(t);
    advised.load();
    return made;
  };
  // The offer stays at the top of what is in sight, so the line in hand is brought out from under it.
  const uncover = () => {
    const box = slot.nextElementSibling;
    const line = openNode || document.activeElement.closest('.sb-line');
    if (!line || !box.matches('.rp-offer')) return;
    const { top, bottom } = line.getBoundingClientRect();
    const over = box.getBoundingClientRect();
    if (top < over.bottom && bottom > over.top) line.scrollIntoView({ block: 'nearest', behavior: 'instant' });
  };
  // And offered for the documents already filed; a move or a delete is neither.
  const written = (before) => {
    tellCount();
    const made = check(before);
    if (made.length) offer(asking, { subject: { rules: made }, at: p.open ? slot : undefined }).then(uncover);
  };

  const save = async (change) => {
    const mine = { change, sending: true };
    waiting.push(mine);
    show(change);
    holdGone();
    draw();
    let before;
    let version;
    const over = () => { mine.sending = false; landed(); };
    await saveNow(p, 'rules', (copy) => {
      // The list may have been read anew since, with ids for lines put back.
      adopt();
      // Tried again, it may have been made the first time: then there is nothing left to do, or the server refuses it.
      before ??= copy.rules.map((r) => r.text);
      version ??= copy.version;
      copy.version = version;
      const was = JSON.stringify(copy.rules);
      return change(copy.rules) !== false && JSON.stringify(copy.rules) !== was;
    }, { done: () => { over(); written(before); }, undo: over });
    mine.sending = false;
  };

  /* ---------- the changes ---------- */

  const move = (rule, to, say_ = true) => {
    const from = list.indexOf(rule);
    if (to === from || to < 0 || to >= list.length) return;
    const next = list.filter((x) => x !== rule);
    const place = { under: next.slice(to), over: next.slice(0, to) };
    save((rules) => {
      const at = indexOf(rules, rule);
      if (at < 0) return false;
      const [line] = rules.splice(at, 1);
      rules.splice(placeOf(rules, place), 0, line);
      return true;
    });
    if (say_) say(`Line ${from + 1} is now number ${to + 1}`);
  };

  const remove = (rule, text) => {
    const at = list.indexOf(rule);
    const gone = { line: rule, text, ...around(rule) };
    deleted = [...deleted.filter((g) => g.line !== rule), gone];
    open = openNode = null;
    p.at('#/settings/rules');
    save((rules) => {
      const i = indexOf(rules, rule);
      if (i < 0) return false;
      // Words typed just before may have been refused: what was stored comes back.
      if (rules !== list) gone.text = rules[i].text;
      rules.splice(i, 1);
      return true;
    });
    say(`Line ${at + 1} deleted`);
    const undo = [...foot.querySelectorAll('.put-it-back')].pop();
    undo?.focus({ preventScroll: true });
    // Under the last line, which a long sheet has off screen.
    undo?.scrollIntoView({ block: 'nearest' });
  };

  // lines are [{ line, text }], put back where the first of them says it stood, or at the end.
  const putBack = (lines) => {
    const { line: first, under } = lines[0];
    save((rules) => {
      // It never went, as its deletion was refused, or it is back already.
      if (indexOf(rules, first) >= 0) return false;
      if (rules.length + lines.length > max) throw new Error(`You have all ${max} instructions. Delete one to put this back.`);
      const at = under ? placeOf(rules, lines[0]) : rules.length;
      lines.forEach((x, i) => put(rules, x, at + i));
      return true;
    });
    const row = rowOf.get(first);
    row?.el.querySelector('.ink')?.focus({ preventScroll: true });
    row?.el.classList.add('fresh');
    row?.el.scrollIntoView({ block: 'nearest' });
  };

  // What the AI thinks should change in a line, and what two lines that clash say in its place.
  const changeWords = (edits) => {
    const earlier = edits.map(({ key }) => ({ line: key, text: key.text, ...around(key) }));
    open = openNode = null;
    save((rules) => {
      for (const { key, text, remove: goes } of edits) {
        const i = indexOf(rules, key);
        // Tried again after a lost answer, the line to remove is gone and the merged words stand.
        if (i < 0 && goes && edits.some((x) => !x.remove && rules.some((r) => r.text === x.text))) continue;
        if (i < 0) throw new Error('One of these lines is gone. Someone else may have deleted it.');
        if (goes) rules.splice(i, 1);
        else rules[i].text = text;
      }
      return true;
    });
    return () => {
      save((rules) => {
        for (const [n, was] of earlier.entries()) {
          const i = indexOf(rules, was.line);
          if (i >= 0) rules[i].text = was.text;
          else if (edits[n].remove) put(rules, was, placeOf(rules, was));
          else throw new Error('One of these lines is gone. Someone else may have deleted it.');
        }
        return true;
      });
    };
  };

  /* ---------- the advice ---------- */

  const pairs = pairAdvice({
    rules: () => list.map((r) => ({ key: r, text: r.text })),
    change: changeWords,
    shown(rule, { tone, open: inPair, quote, only }) {
      const row = rowOf.get(rule);
      if (!row) return;
      row.line?.quiet(only);
      row.el.classList.toggle('has-clash', tone === 'clash');
      row.el.classList.toggle('in-pair', inPair);
      if (!row.words) return;
      const { name, rest } = split(rule.text);
      row.words[0].replaceChildren(...(name ? marked(rule.text, quote, { text: name, start: 0 }) : ['Note']));
      row.words[1].replaceChildren(...marked(rule.text, quote, { text: rest, start: rule.text.length - rest.length }));
    },
  });
  const back = pairs.foot?.();
  if (back) settled.append(back);
  const advised = advice('filing', (found) => {
    pairs.set(found);
    // A line saved on its own has its clash opened under it.
    const rule = lone && list.find((x) => x.text.trim() === lone);
    if (rule && pairs.show(null, rule)) lone = null;
  }, 'line', { flat: true });
  p.onClose(() => advised.stop());

  /* ---------- the lines ---------- */

  const canCheck = (rule) => Boolean(rule.id) && !going.has(rule.text);
  const inkButton = (label, onclick, cls) => h('button', { type: 'button', class: cls, onclick }, label);

  const attachAdvice = (li, rule) => {
    const under = li.querySelector('.under-line');
    const line = advised.attach(under, rule.text, (rewrite) => {
      const text = oneLine(rewrite);
      open = openNode = null;
      save((rules) => {
        const i = indexOf(rules, rule);
        if (i < 0) throw new Error('This line is gone. Someone else may have deleted it.');
        rules[i].text = text;
        return true;
      });
      rowOf.get(rule)?.el.querySelector('.ink')?.focus({ preventScroll: true });
    });
    under.prepend(pairs.element(rule));
    return line;
  };

  const openLine = async (rule, focus = true) => {
    if (open && !(await leaveOpen())) return;
    open = rule;
    openNode = null;
    p.at(rule.id ? `#/settings/rules/${rule.id}` : '#/settings/rules');
    draw();
    if (!focus) return;
    const field = openNode.querySelector('textarea');
    field.focus({ preventScroll: true });
    field.setSelectionRange(field.value.length, field.value.length);
    openNode.scrollIntoView({ block: 'nearest' });
  };

  // Words that are not saved yet are saved before their line is closed; refused, the line stays open with them.
  const leaveOpen = async () => {
    const wrap = openNode?.querySelector('.ink');
    if (!wrap || wrap.value === open.text || wrap.untouched()) return true;
    const answer = await wrap.settle();
    return Boolean(answer?.rules.some((x) => x.text === wrap.value));
  };
  const closeLine = async () => {
    const rule = open;
    if (!rule || !(await leaveOpen()) || open !== rule) return;
    open = openNode = null;
    p.at('#/settings/rules');
    draw();
    rowOf.get(rule)?.el.querySelector('.ink')?.focus({ preventScroll: true });
  };

  const fit = (area) => { area.style.height = 'auto'; area.style.height = `${area.scrollHeight}px`; };

  // One field to save, made of the heading and the words under it, so that writing in both saves once.
  const editor = (rule) => {
    const { name, rest } = split(rule.text);
    const heading = h('input', { class: 'ink-name', value: name, maxlength: 40, placeholder: 'Heading', 'aria-label': 'Heading', autocomplete: 'off' });
    const words = h('textarea', { class: 'ink-text', rows: '2', 'aria-label': 'Instruction' }, rest);
    const wrap = h('div', { class: 'ink', 'data-now': true }, heading, words);
    const joined = () => {
      const text = oneLine(words.value);
      const head = oneLine(heading.value).replace(/[:.!?]+$/, '').trim();
      // Emptied, it keeps what it said: Delete is how a line goes.
      return !text ? rule.text : head ? `${head}: ${text}` : text;
    };
    const room = () => { words.maxLength = Math.max(1, most - (heading.value ? heading.value.length + 2 : 0)); };
    Object.defineProperty(wrap, 'value', { get: joined });
    // A heading written otherwise than "Name: words" is joined back differently from how it is stored.
    const [began, beganAs] = [joined(), rule.text];
    wrap.untouched = () => joined() === began && rule.text === beganAs;
    wrap.focus = (o) => words.focus(o);
    let before;
    p.words(wrap, 'rules', (copy, text) => {
      adopt();
      before = copy.rules.map((x) => x.text);
      const i = indexOf(copy.rules, rule);
      if (i < 0) throw new Error('This line is gone. Someone else may have deleted it.');
      if (!text || copy.rules[i].text === text) return false;
      copy.rules[i].text = text;
      return true;
    }, () => { landed(); written(before); });
    // Behind the save just asked for, so it resolves once that is done with.
    wrap.settle = () => post('rules', (copy) => Promise.resolve(copy)).catch(() => null);
    wrap.addEventListener('focusout', (e) => {
      if (wrap.contains(e.relatedTarget)) return;
      // What p.words listens for, which a box of two fields never gets by itself.
      wrap.dispatchEvent(new FocusEvent('blur'));
    });
    wrap.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || e.isComposing) return;
      e.preventDefault();
      closeLine();
    });
    wrap.addEventListener('input', () => { room(); fit(words); });
    room();
    return wrap;
  };

  const openRow = (rule) => {
    const wrap = editor(rule);
    const up = inkButton('Up', () => move(rule, list.indexOf(rule) - 1));
    const down = inkButton('Down', () => move(rule, list.indexOf(rule) + 1));
    const check = inkButton('Check filed ones too', () => askFiled(asking, { rules: [wrap.value] }, { at: slot }), 'check-filed');
    const num = h('span', { class: 'num' });
    const li = h('li', { class: ['sb-line', 'open'] }, num, h('div', { class: 'ink-box' }, wrap, h('div', { class: 'under-line' }),
      h('div', { class: 'ink-acts' }, inkButton('Done', closeLine), up, down, check, inkButton('Delete', () => remove(rule, wrap.value), 'out'))));
    li.place = (i) => {
      num.textContent = i + 1;
      // Disabled under the keyboard it would drop the focus.
      for (const [b, off] of [[up, i === 0], [down, i === list.length - 1]]) b.setAttribute('aria-disabled', String(off));
      check.hidden = !canCheck(rule);
    };
    const line = attachAdvice(li, rule);
    wrap.addEventListener('input', () => { line.words(wrap.value); pairs.refresh(); });
    li.line = line;
    return li;
  };

  const gripDots = () => svg('svg', { class: 'i s', viewBox: '0 0 24 24' }, svg('path', { d: 'M9 6h.01M15 6h.01M9 12h.01M15 12h.01M9 18h.01M15 18h.01' }));

  const row = (rule, i) => {
    if (rule === open) {
      openNode ||= openRow(rule);
      openNode.place(i);
      rowOf.set(rule, { el: openNode, line: openNode.line });
      return openNode;
    }
    const { name, rest } = split(rule.text);
    const b = h('b', null, name || 'Note');
    const span = h('span', null, rest);
    const li = h('li', { class: 'sb-line' }, h('span', { class: 'num' }, i + 1), h('div', { class: 'ink-box' },
      h('button', { type: 'button', class: 'ink', onclick: () => openLine(rule) }, h('span', { class: 'vh' }, `Change line ${i + 1}: `), b, span),
      h('div', { class: 'under-line' })),
      h('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag to move' }, gripDots()));
    rowOf.set(rule, { el: li, words: [b, span], line: attachAdvice(li, rule) });
    return li;
  };

  const missing = () => defaults.filter((d) => !list.some((x) => x.text.trim() === d.trim()));

  const drawFoot = () => {
    const room = max - list.length;
    const lost = missing();
    const at = foot.contains(document.activeElement) && document.activeElement.textContent;
    foot.replaceChildren(
      ...(!list.length ? [h('p', { class: 'struck' }, 'None yet. The AI files documents by its own judgement.')] : []),
      ...deleted.filter((g) => !list.includes(g.line)).map((g) => h('p', { class: 'struck' }, `“${split(g.text).name || 'Note'}” is off the sheet. `, inkButton('Put it back', () => putBack([g]), 'put-it-back'))),
      ...(lost.length ? [h('div', { class: 'struck' }, puttingBack
        ? [h('p', null, 'Archive’s own that are not on your sheet:'), h('div', { class: 'ink-acts' },
          lost.map((d) => inkButton(`+ ${split(d).name || d}`, () => putBack([{ line: {}, text: d }]))),
          lost.length > 1 && lost.length <= room && inkButton(`All ${lost.length}`, () => putBack(lost.map((d) => ({ line: {}, text: d }))))),
        room < 1 && h('p', null, `You have all ${max}. Delete one to put one back.`)]
        : inkButton('Put back one of Archive’s own', () => { puttingBack = true; drawFoot(); foot.querySelector('.ink-acts button')?.focus({ preventScroll: true }); }))] : []));
    if (at) [...foot.querySelectorAll('button')].find((x) => x.textContent === at)?.focus({ preventScroll: true });
  };

  function draw() {
    const active = document.activeElement;
    const [near] = active?.matches('button.ink') ? [...rowOf].find(([, x]) => x.el.contains(active)) || [] : [];
    const nodes = list.map((r, i) => row(r, i));
    drawn = list.map((r) => [r, r.text]);
    for (const [key] of rowOf) if (!list.includes(key)) rowOf.delete(key);
    // The line being written is never taken off the page, which would take the keyboard from it.
    const kept = openNode && openNode.parentNode === ol && nodes.includes(openNode) ? openNode : null;
    if (kept) {
      for (const child of [...ol.children]) if (child !== kept) child.remove();
      const at = nodes.indexOf(kept);
      kept.before(...nodes.slice(0, at));
      kept.after(...nodes.slice(at + 1));
    } else ol.replaceChildren(...nodes);
    if (kept?.contains(active) && document.activeElement !== active) active.focus({ preventScroll: true });
    else if (near && near !== open) rowOf.get(near)?.el.querySelector('.ink').focus({ preventScroll: true });
    headCount.textContent = list.length > WARNED_FROM ? `${list.length} of ${max} · the higher line wins` : 'The higher line wins';
    openNode?.querySelectorAll('textarea').forEach(fit);
    pairs.refresh();
    drawFoot();
    reorder(ol, { onMove: (from, to) => move(list[from], to) });
  }

  const sized = () => openNode?.querySelectorAll('textarea').forEach(fit);
  addEventListener('resize', sized);
  p.onClose(() => removeEventListener('resize', sized));

  draw();
  // Once it is on the page.
  queueMicrotask(sized);

  // From Activity, or the address: the clash or the line named.
  // Said of an address that could not be opened.
  let notice;
  p.onClose(() => notice?.close());
  const openNamed = (read) => {
    if (!arg || !p.open) return;
    const clash = arg.includes('-');
    const rule = clash ? pairs.show(arg) : list.find((x) => String(x.id) === arg);
    if (rule) {
      if (clash) rowOf.get(rule).el.scrollIntoView({ block: 'start' });
    } else if (clash && read === false) {
      notice = p.ctx.toast('The AI’s advice couldn’t be read, so the clash can’t be opened.', {
        kind: 'bad', action: { label: 'Try again', fn: () => advised.load().then(openNamed) },
      });
    } else p.ctx.toast(clash ? 'That clash is settled already.' : 'That line is gone.');
  };
  advised.load().then(openNamed);
  const wanted = arg && !arg.includes('-') && list.find((x) => String(x.id) === arg);
  if (wanted) openLine(wanted, false).then(() => queueMicrotask(() => { sized(); openNode?.scrollIntoView({ block: 'center' }); }));

  return {
    held: () => ({ version: held('rules').version, stored: held('rules').rules.length, texts: texts(), unsaved: false }),
    // An instruction the line on top has stored: the server's own list, which it put at the top.
    added: async (now) => {
      // The keeper holds the new line already, the sheet does not.
      const before = drawn.map(([, text]) => text);
      await post('rules', () => Promise.resolve(now));
      landed();
      check(before);
      rowOf.get(list[0])?.el.classList.add('fresh');
    },
    // The instructions a run is going through cannot be checked again while it does.
    watched(runs) {
      going = new Set(runs.filter((x) => x.state === 'running' && !x.undone && !x.key).flatMap((x) => x.rules));
      openNode?.place(list.indexOf(open));
    },
    // The words a run was started with, or what replaced them, for it to be run again.
    reworded(run) {
      const found = [...new Set(run.rules.map((old) => nowFor(old, texts())).filter(Boolean))];
      return found.length ? { rules: found } : null;
    },
  };
}
