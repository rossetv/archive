// The sheet of filing instructions, saved as a whole list with its version: what is pressed at once, what is
// typed when Save is.
import { h, svg } from '../dom.js';
import { sheet as overlaySheet } from '../sheet.js';
import { say } from './ui.js';
import * as reads from './reads.js';
import { held, read, saveNow } from './save.js';
import { advice, noteSaved, offerFor, tellCount } from './advice.js';
import { changedNote, pairAdvice } from './clash.js';
import { firstLook } from './ask.js';
import { called, detailsIn } from './subject.js';
import { reorder } from './reorder.js';
import { ask as askFiled, offer } from './reprocess.js';

// A short name and a colon at the start, such as "Money: When a title …".
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
const WARNED_FROM = 30;
// Up to here a line shows two rows of its words, and beyond it one, so that the whole sheet is in sight.
const ROOMY = 5;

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

export async function sheet(el, p, { arg, changed, askBox, slot, ideas, idea, details, openDetail } = {}) {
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
  // The words a line had before the suggestion it took, by line.
  const taken = new Map();
  // Lines that were open as they were deleted, until that is made or they are open again: { node, change }, the row
  // with what is typed in it and the deletion.
  const deleting = new Map();
  // Refused or unanswered, a deletion leaves typed words that may be out of sight.
  p.dirty(() => [...deleting.values()].some(({ node, change }) => node.dirty() && !waiting.some((x) => x.change === change && x.sending)), el);
  // What the open line holds typed and not saved, as it would be stored.
  let typedIn = () => '';

  const ol = h('ol');
  const headCount = h('p');
  const foot = h('div');
  let full = false;
  const toLook = h('button', { type: 'button', class: 'to-look', hidden: true, onclick: () => lookAt() });
  const more = h('button', { type: 'button', 'aria-pressed': 'false', onclick: () => { full = !full; draw(); } }, 'Show all words');
  const paper = h('div', { class: 'sheet-of' }, h('div', { class: 'sheet-top' }, h('h3', null, 'How to file'), h('div', { class: 'sheet-acts' }, toLook, more), headCount), ol, foot);
  el.replaceChildren(paper);
  // The lines and the details the AI has something to say of, also below what is in sight.
  const flagged = () => [...ol.children].filter((li) => li.matches('.has-clash, :has(.has-bad, .has-warn)'));
  const wanting = () => (details?.() || []).filter((a) => a.on && a.advice && !a.advice.kept && ['broken', 'improve'].includes(a.advice.verdict));
  // Pressed again it goes on to the next.
  let looked = null;
  const lookAt = () => {
    const all = [...flagged(), ...wanting().map((a) => a.key)];
    looked = all[all.indexOf(looked) + 1] || all[0];
    if (typeof looked === 'string') { openDetail(looked); return; }
    const mark = looked?.querySelector('.clash-mark, .adv-line');
    if (mark?.getAttribute('aria-expanded') === 'false') mark.click();
    looked?.scrollIntoView({ block: 'nearest' });
    // Opened, the mark is another button than the one pressed.
    looked?.querySelector('.clash-mark, .adv-line')?.focus({ preventScroll: true });
  };
  const paintToLook = () => {
    const counts = [[flagged().length, 'line', 'lines'], [wanting().length, 'detail', 'details']].filter(([n]) => n);
    toLook.hidden = !counts.length;
    toLook.textContent = `${counts.map(([n, one, many]) => `${n} ${n === 1 ? one : many}`).join(' and ')} to look at`;
  };
  const watch = new MutationObserver(paintToLook);
  watch.observe(ol, { subtree: true, childList: true, attributes: true, attributeFilter: ['class'] });
  p.onClose(() => watch.disconnect());

  // "Show all words" is offered only while, closed, some line is cut off at the width there now is.
  const offerAll = () => {
    // Out of sight nothing measures, and the press would be gone on the way back.
    if (!ol.getClientRects().length) return;
    ol.classList.remove('full');
    more.hidden = ![...ol.querySelectorAll('.ink > span:last-child, .ink b.whole')].some((el) => el.scrollHeight > el.clientHeight + 1);
    ol.classList.toggle('full', full);
  };
  const widths = new ResizeObserver(offerAll);
  widths.observe(ol);
  p.onClose(() => widths.disconnect());
  document.fonts.ready.then(offerAll);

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
  // A change to a line's words is made only on words the person has seen, or it would take somebody else's away.
  const asSeen = (now, ...seen) => { if (!seen.includes(now)) throw Object.assign(new Error('The line changed.'), { stale: true }); };
  let drawn = []; // each line on screen with its words
  // Opens a line as it was when it was deleted.
  const reopen = (rule) => {
    const { node } = deleting.get(rule);
    deleting.delete(rule);
    [open, openNode] = [rule, node];
    // Its closed row has had the advice meanwhile.
    node.querySelector('.under-line').replaceChildren();
    node.line = attachAdvice(node, rule);
    node.line.words(node.typed() || rule.text);
  };
  // A deletion that was not made leaves the line open as it was, with what had been typed in it: at once, or as the
  // line opened meanwhile closes.
  const bringBack = () => {
    if (waiting.length) return;
    for (const [rule, { node }] of deleting) {
      if (!list.includes(rule) || (open && !node.dirty())) deleting.delete(rule);
      else if (!open) {
        reopen(rule);
        drawn = [];
      }
    }
  };
  // Once a save is answered. An earlier one that got no answer is shown from here on only if the server has it.
  const landed = () => {
    waiting = waiting.filter((x) => x.sending);
    adopt();
    holdGone();
    if (open && !list.includes(open) && !openNode?.dirty()) open = openNode = null;
    bringBack();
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
    readOffers();
    return made;
  };
  // And offered for the documents already filed; a move or a delete is neither.
  const written = (before) => {
    tellCount();
    const made = check(before);
    if (made.length) offer(asking, { subject: { rules: made }, text: made.length === 1 ? `“${called(made[0])}” is saved for new documents` : undefined, at: p.open ? slot : undefined });
    return made;
  };

  // What others have saved since is read, and shown. A read that fails leaves the sheet, and the save then says so.
  const catchUp = async () => {
    await read('rules').catch(() => {});
    landed();
  };
  let refusedAt = null;

  const save = async (change) => {
    p.refuse('', refusedAt);
    const mine = { change, sending: true };
    waiting.push(mine);
    show(change);
    holdGone();
    draw();
    let before;
    let version;
    let answered;
    // Resolves to whether it was made; with no answer, not until Try again has one.
    const made = new Promise((resolve) => { answered = resolve; });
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
    }, {
      done: () => { over(); written(before); answered(true); },
      undo: () => { over(); answered(false); },
      // Somebody else saved first. The press is not made, as on their words it might take something of theirs away.
      ask: (e) => {
        if (!e.stale) return false;
        mine.sending = false;
        catchUp().then(() => {
          refusedAt = openNode?.querySelector('.ink-acts:not([hidden])') || headCount;
          p.refuse('Someone else changed the sheet, so that was not done. Press again if you still want it.', refusedAt);
          answered(false);
        });
        return true;
      },
    });
    mine.sending = false;
    return made;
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

  // Closes the open line before the sheet is written under it, unless that would drop what is typed in it.
  const shut = () => { if (!openNode?.dirty()) open = openNode = null; };

  const remove = (rule, text) => {
    const at = list.indexOf(rule);
    // Taken off by somebody else already.
    if (at < 0) { closeLine(); return; }
    const gone = { line: rule, text, ...around(rule) };
    deleted = [...deleted.filter((g) => g.line !== rule), gone];
    const change = (rules) => {
      const i = indexOf(rules, rule);
      if (i < 0) return false;
      asSeen(rules[i].text, text);
      rules.splice(i, 1);
      return true;
    };
    if (open === rule) deleting.set(rule, { node: openNode, change });
    open = openNode = null;
    p.at('#/settings/rules');
    save(change).then((made) => { if (made) deleting.delete(rule); });
    say(`Line ${at + 1} deleted`);
    // Its way back stands where the line stood.
    const undo = rowOf.get(gone)?.querySelector('button');
    undo?.focus({ preventScroll: true });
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
    shut();
    const made = save((rules) => {
      for (const [n, { key, text, remove: goes }] of edits.entries()) {
        const i = indexOf(rules, key);
        // Tried again after a lost answer, the line to remove is gone and the merged words stand.
        if (i < 0 && goes && edits.some((x) => !x.remove && rules.some((r) => r.text === x.text))) continue;
        if (i < 0) throw new Error('One of these lines is gone. Someone else may have deleted it.');
        asSeen(rules[i].text, earlier[n].text, ...(goes ? [] : [text]));
        if (goes) rules.splice(i, 1);
        else rules[i].text = text;
      }
      return true;
    });
    const back = () => {
      const on = earlier.map(({ line }) => line.text);
      return save((rules) => {
        for (const [n, was] of earlier.entries()) {
          const i = indexOf(rules, was.line);
          if (i >= 0) {
            asSeen(rules[i].text, on[n], was.text);
            rules[i].text = was.text;
          }
          else if (edits[n].remove) put(rules, was, placeOf(rules, was));
          else throw new Error('One of these lines is gone. Someone else may have deleted it.');
        }
        return true;
      });
    };
    // Whether these were saved, and what puts them back, which says the same of itself.
    return Object.assign(back, { made });
  };

  /* ---------- the advice ---------- */

  const pairs = pairAdvice({
    // Of the open line it is what is typed that counts, or a suggestion would be saved and then written over.
    rules: () => list.map((r) => ({ key: r, text: (r === open && openNode?.typed()) || r.text })),
    change: changeWords,
    shown(rule, { tone, open: inPair, quote, only }) {
      const row = rowOf.get(rule);
      if (!row) return;
      row.line?.quiet(only);
      row.el.classList.toggle('has-clash', tone === 'clash');
      row.el.classList.toggle('in-pair', inPair);
      if (!row.words) return;
      const { name, rest } = split(rule.text);
      const [first, second] = row.words;
      first.replaceChildren(...marked(rule.text, quote, { text: name || rest, start: 0 }));
      second?.replaceChildren(...marked(rule.text, quote, { text: rest, start: rule.text.length - rest.length }));
    },
  });
  const back = pairs.foot?.();
  if (back) settled.append(back);
  const advised = advice('filing', (found) => {
    pairs.set(found);
    // A line saved on its own has its clash opened under it.
    const rule = lone && list.find((x) => x.text.trim() === lone);
    if (rule && pairs.show(null, rule)) lone = null;
  }, 'line', { silent: true });
  p.onClose(() => advised.stop());

  // Clearer words for a line, where answers in Activity kept asking about the title or the date.
  const readOffers = () => Promise.all(['title', 'date'].map(offerFor)).then((found) => { if (p.open) advised.offer(found, followOffer); });
  const followOffer = async (offered, how) => {
    if (how === 'keep') return;
    const before = stored();
    const rule = list.find((x) => x.text.trim() === offered.was);
    if (how === 'use' && rule) taken.set(rule, { was: rule.text, now: offered.words });
    await catchUp();
    if (how === 'use') {
      p.saved();
      p.changed('filing');
      written(before);
    } else readOffers();
  };

  /* ---------- the lines ---------- */

  const canCheck = (rule) => Boolean(rule.id) && !going.has(rule.text);
  const inkButton = (label, onclick, cls) => h('button', { type: 'button', class: cls, onclick }, label);

  // The words of one line, saved on words that have been seen.
  const reword = (rule, was, text) => {
    shut();
    const made = save((rules) => {
      const i = indexOf(rules, rule);
      if (i < 0) throw new Error('This line is gone. Someone else may have deleted it.');
      asSeen(rules[i].text, was, text);
      rules[i].text = text;
      return true;
    });
    rowOf.get(rule)?.el.querySelector('.ink')?.focus({ preventScroll: true });
    return made;
  };

  const attachAdvice = (li, rule) => {
    const under = li.querySelector('.under-line');
    const line = advised.attach(under, rule.text, (rewrite) => {
      const text = oneLine(rewrite);
      taken.set(rule, { was: rule.text, now: text });
      reword(rule, rule.text, text);
    });
    under.prepend(pairs.element(rule));
    const took = taken.get(rule);
    // Kept until it is made, so that a refusal leaves the way back where it was.
    if (took?.now === rule.text) under.append(changedNote(() => reword(rule, took.now, took.was).then((made) => { if (made) taken.delete(rule); })));
    return line;
  };

  const openLine = async (rule, focus = true) => {
    const pressed = document.activeElement;
    const closing = open;
    // Leaving the line may wait for a save, and the person have gone to something else by its end.
    const away = () => {
      const at = document.activeElement;
      return at !== pressed && at !== document.body && !rowOf.get(closing)?.el.contains(at) && !rowOf.get(rule)?.el.contains(at);
    };
    if (open && !(await leaveOpen(away))) return;
    const gone = away();
    // Brought back as the other closed, it waits for this one in turn.
    if (open && open !== closing && openNode?.dirty()) deleting.set(open, { node: openNode });
    if (deleting.has(rule)) reopen(rule);
    else [open, openNode] = [rule, null];
    p.at(rule.id ? `#/settings/rules/${rule.id}` : '#/settings/rules');
    draw();
    if (!focus || gone) return;
    const field = openNode.querySelector('textarea');
    field.focus({ preventScroll: true });
    field.setSelectionRange(field.value.length, field.value.length);
    openNode.scrollIntoView({ block: 'nearest' });
  };

  // What is typed counts only once Save is pressed. Another line pressed meanwhile asks first, on this one.
  const leaveOpen = async (away) => {
    // A save on its way is waited for: there is nothing to ask about it.
    while (openNode?.pending) await openNode.pending;
    const node = openNode;
    if (!node?.dirty()) return true;
    const answer = await node.question(away());
    if (answer === 'save' && await node.save()) return true;
    if (answer === 'drop') { p.clean(node); open = openNode = null; return true; }
    if (!away()) node.querySelector('textarea').focus({ preventScroll: true });
    return false;
  };
  // from is what had the keyboard as the closing began: it goes to the line only from inside it, or from the page.
  const closeLine = (from = document.activeElement) => {
    const rule = open;
    if (!rule) return;
    const back = from === document.body || openNode.contains(from);
    p.clean(openNode);
    open = openNode = null;
    bringBack();
    p.at('#/settings/rules');
    draw();
    if (!back) return;
    rowOf.get(rule)?.el.querySelector('.ink')?.focus({ preventScroll: true });
    openNode?.scrollIntoView({ block: 'nearest' });
  };

  const fit = (area) => { area.style.height = 'auto'; area.style.height = `${area.scrollHeight}px`; };

  // The heading and the words under it, saved together by one press.
  const openRow = (rule) => {
    const { name, rest } = split(rule.text);
    const heading = h('input', { class: 'ink-name', value: name, maxlength: 40, placeholder: 'Short name, if you like', 'aria-label': 'Heading', autocomplete: 'off' });
    const words = h('textarea', { class: 'ink-text', rows: '2', 'aria-label': 'Instruction' }, rest);
    const wrap = h('div', { class: 'ink' }, heading, words);
    const joined = () => {
      const text = oneLine(words.value);
      const head = oneLine(heading.value).replace(/[:.!?]+$/, '').trim();
      return !text ? '' : head ? `${head}: ${text}` : text;
    };
    // A heading written otherwise than "Name: words" is joined back differently from how it is stored.
    let began = joined();
    // The words the typing started from, or those of somebody else's that the person has seen and saves over.
    let base = rule.text;
    // What the line now holds, which is nothing once somebody else has taken it off.
    const theirs = () => (list.includes(rule) ? rule.text : null);
    const dirty = () => joined() !== rule.text && joined() !== began;
    const room = () => { words.maxLength = Math.max(1, most - (heading.value ? heading.value.length + 2 : 0)); };

    const up = inkButton('Up', () => move(rule, list.indexOf(rule) - 1));
    const down = inkButton('Down', () => move(rule, list.indexOf(rule) + 1));
    const check = inkButton('Check filed ones too', () => askFiled(asking, { rules: [rule.text] }, { at: slot }), 'check-filed');
    // What is on its way cannot be called back, so the line stays until it is answered.
    const shutLine = () => { if (!saving) closeLine(); };
    const close = inkButton('Close', shutLine);
    const keep = inkButton('Save', () => save_(), 'ink-main');
    const cancel = inkButton('Cancel', shutLine);
    const pending = h('p', { class: 'ink-hint', role: 'status' });
    // Pressed while the words are on their way, it would find them other than it had seen them.
    const drop = inkButton('Delete', () => { if (!saving) remove(rule, rule.text); }, 'out');
    const acts = h('div', { class: 'ink-acts' }, keep, cancel, close, up, down, check, drop);
    const about = h('div', { class: 'ink-about' });
    const num = h('span', { class: 'num' });
    const note = h('p', { class: 'ink-theirs', role: 'alert' });
    const li = h('li', { class: ['sb-line', 'open'] }, num, h('div', { class: 'ink-box' }, wrap, h('div', { class: 'under-line' }), about, pending, note, acts));

    let saving = false;
    // What the note shows of somebody else's, or undefined while it says nothing.
    let told;
    const paintTheirs = () => {
      const other = dirty() && theirs() !== base && theirs() !== joined() ? theirs() : undefined;
      if (other === told) return;
      told = other;
      note.replaceChildren(...(other === undefined ? [] : other === null
        ? [h('b', null, 'This line was taken off the sheet while you were writing.'), ' Save puts yours back. Cancel lets it go.']
        : [h('b', null, 'This line changed while you were writing.'),` It now says: “${other}” Save puts yours in its place. Cancel keeps theirs.`]));
    };
    const paint = () => {
      const now = dirty();
      const at = document.activeElement;
      keep.hidden = cancel.hidden = !now;
      close.hidden = now;
      check.hidden = now || !canCheck(rule);
      // Disabled under the keyboard they would drop the focus.
      keep.setAttribute('aria-disabled', String(saving || !joined()));
      for (const b of [cancel, close, drop]) b.setAttribute('aria-disabled', String(saving));
      for (const took of li.querySelectorAll('.took')) took.hidden = now;
      pending.textContent = !now ? '' : !joined() ? 'An instruction needs words. To be rid of it, press Delete.' : 'Not saved yet: the old words hold until you press Save.';
      li.classList.toggle('typed', now);
      paintTheirs();
      pending.hidden = told !== undefined;
      if (at?.hidden && li.contains(at)) (now ? keep : close).focus({ preventScroll: true });
    };
    const drawAbout = () => {
      const [detail] = detailsIn(rule.text, details?.() || []);
      about.replaceChildren(...(detail ? [h('p', null, `The detail ${detail.name} has a rule of its own. Where the two disagree, this line wins. `, inkButton(`Open ${detail.name}`, () => openDetail(detail.key)))] : []));
    };
    // Resolves to whether the words are saved. Refused or unanswered, the line stays open with them.
    const send = async (text, tries) => {
      saving = true;
      // What was said of an earlier try is not said of this one.
      for (const at of [acts, refusedAt]) p.refuse('', at);
      paint();
      await catchUp();
      // Changed by somebody else, and not yet seen: the note asks, and nothing is sent.
      if (theirs() !== base && theirs() !== text) {
        saving = false;
        paint();
        note.scrollIntoView({ block: 'nearest' });
        return false;
      }
      let before;
      let sent = false;
      let again = false;
      const answer = await saveNow(p, 'rules', (copy) => {
        adopt();
        before = copy.rules.map((x) => x.text);
        const i = indexOf(copy.rules, rule);
        const stored = i < 0 ? null : copy.rules[i].text;
        if (stored !== base && stored !== text) throw Object.assign(new Error('The line changed.'), { stale: true });
        if (i >= 0) copy.rules[i].text = text;
        else {
          // Added already, by a try whose answer was lost.
          if (before.includes(text)) return false;
          if (copy.rules.length >= max) throw new Error(`You have all ${max} instructions. Delete one to save this.`);
          rule.id = undefined;
          unnumbered.set(rule, text);
          copy.rules.splice(Math.max(0, drawn.findIndex(([line]) => line === rule)), 0, { text });
        }
        return true;
      }, {
        at: acts,
        // Saved by somebody else between the read and this. "Try again" is answered after the rest of this has run.
        ask: (e) => {
          lost = e.unanswered;
          if (!e.stale || tries > 2) return false;
          if (sent) start(text);
          else again = true;
          return true;
        },
        done: () => {
          // Read before the sheet is drawn anew, which may take what the person has gone to.
          const from = document.activeElement;
          base = began = text;
          landed();
          // Typed on while this was on its way, the line stays open with that.
          if (open === rule && joined() === text) closeLine(from);
          rowOf.get(rule)?.el.classList.add('fresh');
          written(before);
        },
      });
      sent = true;
      saving = false;
      if (again) return send(text, tries + 1);
      if (open === rule) paint();
      return Boolean(answer) && open !== rule;
    };
    let lost = false;
    // The save on its way, for whatever would leave the line to wait for. The panel is told of it, so that
    // closing meanwhile does not call the words unsaved and then save them.
    const start = (text) => {
      lost = false;
      li.pending = send(text, 0).finally(() => { li.pending = null; });
      p.sending(li, li.pending.then((saved) => { if (!saved) throw Object.assign(new Error('Not saved.'), { unanswered: lost }); }));
      return li.pending;
    };
    const save_ = async () => {
      if (saving) return li.pending;
      if (!dirty()) { closeLine(); return true; }
      const text = joined();
      if (!text) return false;
      // Pressed under their words, it is those this replaces.
      if (told !== undefined) base = told;
      return start(text);
    };
    li.save = save_;
    li.dirty = dirty;
    li.typed = () => (dirty() ? joined() : '');
    // Asked where the buttons stand, by whatever would close the line with words in it that are not saved.
    li.question = (quiet) => new Promise((resolve) => {
      li.querySelector('.ink-ask')?.answer('');
      const box = h('div', { class: 'ink-acts ink-ask', role: 'group', 'aria-label': 'Save this line first?' }, h('b', null, 'Save this line first?'),
        inkButton('Save', () => box.answer('save'), 'ink-main'), inkButton('Don’t save', () => box.answer('drop')), inkButton('Keep writing', () => box.answer('')));
      box.answer = (how) => { box.remove(); acts.hidden = false; resolve(how); };
      acts.hidden = true;
      acts.before(box);
      li.scrollIntoView({ block: 'nearest' });
      if (!quiet) box.querySelector('button').focus({ preventScroll: true });
    });
    li.place = (i) => {
      // Nothing typed, the fields follow what somebody else saved.
      if (joined() === began && theirs() !== null && theirs() !== base) {
        const now = split(rule.text);
        heading.value = now.name;
        words.value = now.rest;
        began = joined();
        base = rule.text;
        p.clean(wrap);
        room();
      }
      num.textContent = i < 0 ? '' : i + 1;
      // Disabled under the keyboard it would drop the focus.
      for (const [b, off] of [[up, i === 0], [down, i === list.length - 1]]) b.setAttribute('aria-disabled', String(off));
      paint();
      drawAbout();
    };
    li.line = attachAdvice(li, rule);
    wrap.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || e.isComposing) return;
      e.preventDefault();
      if (!e.repeat) save_();
    });
    wrap.addEventListener('input', () => { room(); fit(words); paint(); li.line.words(joined() || rule.text); pairs.refresh(); });
    room();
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
    // Without a heading its own words are what is written large.
    const b = h('b', { class: !name && 'whole' }, name || rest);
    const span = name && h('span', null, rest);
    const li = h('li', { class: 'sb-line' }, h('span', { class: 'num' }, i + 1), h('div', { class: 'ink-box' },
      h('button', { type: 'button', class: 'ink', onclick: () => openLine(rule) }, h('span', { class: 'vh' }, `Change line ${i + 1}: `), b, span),
      h('div', { class: 'under-line' })),
      h('span', { class: 'grip', 'aria-hidden': 'true', title: 'Drag to move' }, gripDots()));
    rowOf.set(rule, { el: li, words: [b, span].filter(Boolean), line: attachAdvice(li, rule) });
    return li;
  };

  const missing = () => defaults.filter((d) => !list.some((x) => x.text.trim() === d.trim()));

  const drawFoot = () => {
    const room = max - list.length;
    const lost = missing();
    const suggested = ideas?.().includes('British English');
    const at = foot.contains(document.activeElement) && document.activeElement.textContent;
    foot.replaceChildren(
      ...(!list.length ? [h('p', { class: 'struck' }, 'None yet. The AI files documents by its own judgement.')] : []),
      ...(suggested && room ? [h('p', { class: 'struck' }, 'An idea: always write in British English. ', inkButton('Add this', () => idea('British English')))] : []),
      ...(lost.length ? [h('div', { class: 'struck' }, puttingBack
        ? [h('p', null, room < 1 ? `You have all ${max}. Delete one to put one back.` : 'Archive’s own wording. One you put back goes to the bottom, so your lines win over it.'),
          h('ul', { class: 'own' }, lost.map((d) => h('li', null, h('div', null, h('b', null, split(d).name || called(d)), h('p', { title: split(d).rest }, split(d).rest)),
            room > 0 && h('button', { type: 'button', 'aria-label': `Put back ${split(d).name || d}`, onclick: () => putBack([{ line: {}, text: d }]) }, 'Put back')))),
          h('div', { class: 'ink-acts' }, lost.length > 1 && lost.length <= room && inkButton(`Put back all ${lost.length}`, () => putBack(lost.map((d) => ({ line: {}, text: d })))), inkButton('Hide these', () => { puttingBack = false; drawFoot(); }))]
        : [`You have changed or removed ${lost.length === 1 ? 'one' : lost.length} of the instructions Archive came with. `,
          inkButton(lost.length === 1 ? 'Show it' : 'Show them', () => { puttingBack = true; drawFoot(); foot.querySelector('.own button')?.focus({ preventScroll: true }); })])] : []));
    if (at) [...foot.querySelectorAll('button')].find((x) => x.textContent === at)?.focus({ preventScroll: true });
  };

  function draw() {
    const active = document.activeElement;
    const [near] = active?.matches('button.ink') ? [...rowOf].find(([, x]) => x.el?.contains(active)) || [] : [];
    // What is pressed under a line is drawn anew with its row.
    const [under] = active?.closest('.under-line') ? [...rowOf].find(([, x]) => x.el?.contains(active)) || [] : [];
    // A line somebody else has taken off keeps its row while it holds typed words.
    const orphan = open && !list.includes(open) ? drawn.findIndex(([line]) => line === open) : -1;
    const nodes = list.map((r, i) => row(r, i));
    // Each line taken off leaves its way back in its place.
    const gone = deleted.filter((g) => !list.includes(g.line)).map((g) => [placeOf(list, g), h('li', { class: 'sb-gone' }, h('span', null, `“${called(g.text)}” is off the sheet. `, inkButton('Put it back', () => putBack([g]), 'put-it-back'))), g]);
    for (const [, node, g] of gone) rowOf.set(g, node);
    // Where two stand in one place, the one that had the other under it comes first.
    [...gone].sort(([at, , a], [to, , b]) => at - to || (a.under.includes(b.line) ? -1 : b.under.includes(a.line) ? 1 : 0))
      .forEach(([at, node], n) => nodes.splice(at + n, 0, node));
    drawn = list.map((r) => [r, r.text]);
    if (orphan >= 0) {
      nodes.splice(orphan, 0, openNode);
      drawn.splice(orphan, 0, [open, open.text]);
      openNode.place(-1);
    }
    for (const [key] of rowOf) if (key !== open && !list.includes(key) && !gone.some(([, , g]) => g === key)) rowOf.delete(key);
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
    headCount.textContent = `Where two disagree, the higher line wins.${list.length > WARNED_FROM ? ` ${list.length} of ${max} used.` : ''}`;
    ol.classList.toggle('tight', list.length > ROOMY);
    ol.classList.toggle('full', full);
    more.setAttribute('aria-pressed', String(full));
    more.textContent = full ? 'Show less' : 'Show all words';
    openNode?.querySelectorAll('textarea').forEach(fit);
    pairs.refresh();
    if (under && !active.isConnected) rowOf.get(under)?.el.querySelector(`[data-k="${active.dataset.k}"]`)?.focus({ preventScroll: true });
    offerAll();
    paintToLook();
    drawFoot();
    // A row taken off by somebody else is one of those dragged over, and none of the list's.
    reorder(ol, { onMove: (from, to) => {
      const extra = open && !list.includes(open) ? [...ol.querySelectorAll(':scope > .sb-line')].indexOf(openNode) : -1;
      const at = (i, after) => (extra >= 0 && (i > extra || (i === extra && after)) ? i - 1 : i);
      move(list[at(from)], at(to, from < extra));
    } });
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
  readOffers();
  const wanted = arg && !arg.includes('-') && list.find((x) => String(x.id) === arg);
  if (wanted) openLine(wanted, false).then(() => queueMicrotask(() => { sized(); openNode?.scrollIntoView({ block: 'center' }); }));

  return {
    open: (id) => { const rule = list.find((x) => x.id === id); if (rule && rule !== open) openLine(rule); },
    // The details have been read, or read anew: the open line may be about one.
    detailsChanged: () => { openNode?.place(list.indexOf(open)); paintToLook(); },
    foot: () => drawFoot(),
    held: () => ({ version: held('rules').version, stored: held('rules').rules.length, texts: texts(), unsaved: false }),
    // An instruction the line on top has stored: the server's own list, which it put at the top.
    added: () => {
      // The keeper holds the new line already, the sheet does not.
      const before = drawn.map(([, text]) => text);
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
