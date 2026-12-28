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
// A rule just put back has no id of its own until the server has answered.
const indexOf = (rules, r) => rules.findIndex((x) => (r.id ? x.id === r.id : x.text === r.text));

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
  // Lines deleted while the panel is open, each with what stood beside it, to be put back there.
  const deleted = [];
  let puttingBack = false;
  let pending = 0;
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

  /* ---------- saving ---------- */

  // Takes on what the server holds, keeping each line's own object: the advice and the clashes go by it.
  const adopt = () => {
    const now = held('rules').rules;
    const left = [...list];
    list = now.map((r) => {
      let at = left.findIndex((x) => x.id === r.id);
      if (at < 0) at = left.findIndex((x) => !x.id && x.text === r.text);
      return at < 0 ? r : Object.assign(left.splice(at, 1)[0], r);
    });
    if (open && !list.includes(open)) open = openNode = null;
    changed?.();
  };

  // Every wording the advice has been given at this visit, and the one line just saved on its own.
  const judged = new Set(first.rules.map((r) => r.text));
  let lone = null;
  // New words are checked once. Words that stood here before, as an undo brings back, are read anew: the advice
  // would else take what it last heard of them for today's.
  const check = (before) => {
    const made = texts().filter((t) => !before.includes(t));
    if (!made.length) return made;
    noteSaved('filing', before, texts());
    if (made.length === 1) [lone] = made;
    if (made.some((t) => judged.has(t))) advised.forget();
    for (const t of [...before, ...texts()]) judged.add(t);
    advised.load();
    return made;
  };
  // And offered for the documents already filed; a move or a delete is neither.
  const written = (before) => {
    tellCount();
    const made = check(before);
    if (made.length) offer(asking, { subject: { rules: made }, at: p.open ? slot : undefined });
  };

  // change(copy) is made on the newest list; show() draws it here at once. then() follows once it is made, refused()
  // once it is taken back.
  const save = async (change, show, before = texts(), then, refused) => {
    pending += 1;
    show?.();
    draw();
    // Until the first try is over, this one is among those counted; a later "Try again" is not.
    let counted = 1;
    const done = () => {
      if (pending <= counted) {
        adopt();
        draw();
        written(before);
      }
      then?.();
    };
    const answer = await saveNow(p, 'rules', change, { done, undo: () => { adopt(); refused?.(); draw(); } });
    counted = 0;
    pending -= 1;
    return Boolean(answer);
  };

  /* ---------- the changes ---------- */

  const move = (rule, to, say_ = true) => {
    const from = list.indexOf(rule);
    if (to === from || to < 0 || to >= list.length) return;
    const next = list.filter((x) => x !== rule);
    const after = next[to - 1];
    const under = next[to];
    save((copy) => {
      const at = indexOf(copy.rules, rule);
      if (at < 0) return false;
      const [line] = copy.rules.splice(at, 1);
      const beside = under ? indexOf(copy.rules, under) : -1;
      copy.rules.splice(beside >= 0 ? beside : after ? indexOf(copy.rules, after) + 1 : copy.rules.length, 0, line);
      return true;
    }, () => { list = [...next.slice(0, to), rule, ...next.slice(to)]; });
    if (say_) say(`Line ${from + 1} is now number ${to + 1}`);
  };

  const remove = (rule, text) => {
    const at = list.indexOf(rule);
    const gone = { text, under: list[at + 1], over: list[at - 1] };
    deleted.push(gone);
    open = openNode = null;
    p.at('#/settings/rules');
    save((copy) => {
      const i = indexOf(copy.rules, rule);
      if (i < 0) return false;
      gone.text = copy.rules[i].text;
      copy.rules.splice(i, 1);
      return true;
    }, () => list.splice(at, 1), texts(), undefined, () => {
      // The line is on the sheet again, so putting it back would add it twice.
      if (deleted.includes(gone)) deleted.splice(deleted.indexOf(gone), 1);
    }).then(draw);
    say(`Line ${at + 1} deleted`);
    [...foot.querySelectorAll('.put-it-back')].pop()?.focus({ preventScroll: true });
  };

  const putBack = (lines, gone) => {
    let at;
    const change = (copy) => {
      if (copy.rules.length + lines.length > max) throw new Error(`You have all ${max} instructions. Delete one to put this back.`);
      let i = copy.rules.length;
      if (gone?.under && indexOf(copy.rules, gone.under) >= 0) i = indexOf(copy.rules, gone.under);
      else if (gone?.over && indexOf(copy.rules, gone.over) >= 0) i = indexOf(copy.rules, gone.over) + 1;
      copy.rules.splice(i, 0, ...lines.map((text) => ({ text })));
      return true;
    };
    save(change, () => {
      const under = list.indexOf(gone?.under);
      const over = list.indexOf(gone?.over);
      at = under >= 0 ? under : over >= 0 ? over + 1 : list.length;
      list.splice(at, 0, ...lines.map((text) => ({ text })));
    }, texts(), () => {
      if (deleted.includes(gone)) deleted.splice(deleted.indexOf(gone), 1);
      draw();
      const row = rowOf.get(list.find((x) => x.text === lines[0]));
      row?.el.querySelector('.ink')?.focus({ preventScroll: true });
      row?.el.classList.add('fresh');
      row?.el.scrollIntoView({ block: 'nearest' });
    });
  };

  // What the AI thinks should change in a line, and what two lines that clash say in its place.
  const changeWords = (edits) => {
    const earlier = list.map((r) => [r, r.text]);
    const before = texts();
    const apply = (changes) => (copy) => {
      for (const { rule, text, remove: goes, back } of changes) {
        if (back) {
          const at = back.under && indexOf(copy.rules, back.under);
          copy.rules.splice(at >= 0 ? at : copy.rules.length, 0, { text });
          continue;
        }
        const i = indexOf(copy.rules, rule);
        if (i < 0) throw new Error('One of these lines is gone. Someone else may have deleted it.');
        if (goes) copy.rules.splice(i, 1);
        else copy.rules[i].text = text;
      }
      return true;
    };
    const show = (changes) => () => {
      for (const { rule, text, remove: goes, back } of changes) {
        if (back) list.splice(list.indexOf(back.under) >= 0 ? list.indexOf(back.under) : list.length, 0, rule);
        else if (goes) list.splice(list.indexOf(rule), 1);
        else rule.text = text;
      }
    };
    const changes = edits.map((e) => ({ rule: e.key, text: e.text, remove: e.remove }));
    const undo = changes.map(({ rule, remove: goes }) => {
      const i = earlier.findIndex(([x]) => x === rule);
      // Above the line that stood below it, so that it stays on its side of the others.
      return goes ? { rule, text: earlier[i][1], back: { under: earlier[i + 1]?.[0] } } : { rule, text: earlier[i][1] };
    });
    open = openNode = null;
    save(apply(changes), show(changes), before);
    return () => { save(apply(undo), show(undo)); };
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
      save((copy) => {
        const i = indexOf(copy.rules, rule);
        if (i < 0) throw new Error('This line is gone. Someone else may have deleted it.');
        copy.rules[i].text = text;
        return true;
      }, () => { rule.text = text; });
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
    if (!wrap || wrap.value === open.text) return true;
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
    wrap.focus = (o) => words.focus(o);
    let before;
    p.words(wrap, 'rules', (copy, text) => {
      before = copy.rules.map((x) => x.text);
      const i = indexOf(copy.rules, rule);
      if (i < 0) throw new Error('This line is gone. Someone else may have deleted it.');
      if (!text || copy.rules[i].text === text) return false;
      copy.rules[i].text = text;
      return true;
    }, () => { adopt(); draw(); written(before); });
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
      ...deleted.map((g) => h('p', { class: 'struck' }, `“${split(g.text).name || 'Note'}” is off the sheet. `, inkButton('Put it back', () => putBack([g.text], g), 'put-it-back'))),
      ...(lost.length ? [h('div', { class: 'struck' }, puttingBack
        ? [h('p', null, 'Archive’s own that are not on your sheet:'), h('div', { class: 'ink-acts' },
          lost.map((d) => inkButton(`+ ${split(d).name || d}`, () => putBack([d]))),
          lost.length > 1 && lost.length <= room && inkButton(`All ${lost.length}`, () => putBack(lost))),
        room < 1 && h('p', null, `You have all ${max}. Delete one to put one back.`)]
        : inkButton('Put back one of Archive’s own', () => { puttingBack = true; drawFoot(); foot.querySelector('.ink-acts button')?.focus({ preventScroll: true }); }))] : []));
    if (at) [...foot.querySelectorAll('button')].find((x) => x.textContent === at)?.focus({ preventScroll: true });
  };

  function draw() {
    const active = document.activeElement;
    const nodes = list.map((r, i) => row(r, i));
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
      const before = texts();
      await post('rules', () => Promise.resolve(now));
      adopt();
      draw();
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
