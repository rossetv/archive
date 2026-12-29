// Two lines that clash, or say the same: the mark under each of the two, and the proposal that settles it.
// A part of its own: it is given the lines and draws itself, and knows nothing of the sheet that shows it.
import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { loadStyles } from '../shell.js';
import { toast } from '../toast.js';
import { say } from './ui.js';
import { tellCount } from './advice.js';
import { zoomOf } from '../library/fly.js';

// Longer than the server gives the AI.
const ANSWER_LIMIT = 90_000;

const providers = () => h('a', { href: '#/settings/ai' }, 'Settings, AI');
// Why an answer brought no suggestion, after “You said …, but”.
const FAILED = {
  busy: () => ['Archive is busy. '],
  key: () => ['the AI key can’t be used. Replace it in ', providers(), '. '],
  billing: () => ['the AI account is out of credit. Add credit, then press Test in ', providers(), '. '],
  noai: () => ['no AI is set up. Set one up in ', providers(), '. '],
};
const unanswered = () => ['the AI didn’t answer. '];
const words = (s) => s.match(/\S+\s*/g) || [];
// What a new wording changes, word by word: runs of words that stay (''), go ('del') or come ('ins').
export function diff(from, to) {
  const a = words(from);
  const b = words(to);
  const same = (i, j) => a[i].trim() === b[j].trim();
  const len = Array.from({ length: a.length + 1 }, () => new Array(b.length + 1).fill(0));
  for (let i = a.length - 1; i >= 0; i--) for (let j = b.length - 1; j >= 0; j--) len[i][j] = same(i, j) ? len[i + 1][j + 1] + 1 : Math.max(len[i + 1][j], len[i][j + 1]);
  const runs = [];
  const put = (tag, w) => { if (runs.at(-1)?.tag === tag) runs.at(-1).text += w; else runs.push({ tag, text: w }); };
  let i = 0;
  let j = 0;
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && same(i, j)) { put('', b[j]); i++; j++; } else if (j >= b.length || (i < a.length && len[i + 1][j] >= len[i][j + 1])) put('del', a[i++]);
    else put('ins', b[j++]);
  }
  return runs;
}

let parts = 0;

// An answer as cleantext.Line on the server stores it, for the two to be compared.
const stored = (s) => s.replace(/[^\P{Cc}\t\n\v\f\r\u0085]|[\p{Cf}\p{Cs}\p{Variation_Selector}\uFFFD]/gu, '').replace(/[\s\u0085]+/g, ' ').trim();
// Where the two cannot both be on screen, the line wins over what follows it.
const inView = (el) => el?.scrollIntoView({ block: 'nearest', behavior: 'instant' });
// What scrolls a line: the sheet, the panel on a phone, or the page.
const scroller = (el) => {
  for (let at = el.parentElement; at; at = at.parentElement) if (at.scrollHeight > at.clientHeight && /auto|scroll/.test(getComputedStyle(at).overflowY)) return at;
  return document.scrollingElement;
};

// Answers on their way, by the two rules' words: the page may be left and drawn anew before one lands.
// One that failed stays until a page has shown that.
const underWay = new Map();
// What was typed and not yet taken, kept the same way.
const drafts = new Map();
const nameOf = (p) => JSON.stringify([...p.texts].sort());

// rules() gives [{ key, text }] in the order that now stands; a key is anything that stays the line's own.
// change([{ key, text }, { key, remove: true }]) changes and saves them there, and returns what puts them back.
// shown(key, { tone, open, quote, only }) says how the rule is to stand out: tone is 'clash' or '', open while its
// proposal is, and quote the words of it that clash. only: it is in a clash neither settled nor kept, so nothing
// else is said of it yet.
export function pairAdvice({ rules, change, shown = () => {} }) {
  const working = 'Working out new lines…';
  const listed = (ns) => (ns.length > 1 ? `lines ${ns.slice(0, -1).join(', ')} and ${ns.at(-1)}` : `line ${ns[0]}`);
  loadStyles('settings/advice');
  const part = ++parts;
  let pairs = [];
  let open = null; // { pair, key }: the proposal in view, and the rule it is under
  const slots = new Map();
  // Where "Put the wording back" stands once the sheet has asked for it: under the sheet, not under the line.
  let below = null;
  // One on its way as this page is drawn may land before the server's pairs, read before that, reach it.
  const before = new Map(underWay);
  const onPage = () => [...slots.values()].some((s) => s.el.isConnected);

  const at = (key) => rules().findIndex((r) => r.key === key);
  const number = (key) => at(key) + 1;
  const textOf = (key) => rules()[at(key)]?.text.trim();
  const other = (p, key) => p.keys.find((k) => k !== key);
  // The two in the order they stand in, so the first is the one that wins.
  const inOrder = (p) => [...p.keys].sort((a, b) => at(a) - at(b));
  const here = (p) => p.keys.every((k) => at(k) >= 0);
  // Only while both rules still say what the AI read.
  const live = (p) => here(p) && p.keys.every((k, i) => textOf(k) === p.texts[i]);
  const quoteOf = (p, key) => p.quotes[p.keys.indexOf(key)];
  const newText = (p, key) => p.rewrite[p.keys.indexOf(key)];
  const focus = (key, name) => slots.get(key)?.el.querySelector(`[data-k="${name}"]`)?.focus({ preventScroll: true });

  // Which rules a pair is about, by their words. One being edited is found once its words are back.
  const resolve = (p) => p.texts.forEach((text, i) => {
    p.keys[i] ??= rules().find((r) => r.text.trim() === text && r.key !== p.keys[1 - i])?.key;
  });
  // What the server now holds of a pair; what the page holds of it stays.
  const apply = (p, now) => {
    if (now.texts[0] !== p.texts[0]) p.keys.reverse();
    Object.assign(p, { first: undefined }, now);
  };

  const toggle = (p, key) => {
    open = open?.pair === p && open.key === key ? null : { pair: p, key };
    // The line pressed stays where it is, though a proposal closing above it would move it.
    const pressed = () => slots.get(key).el.querySelector(`[data-k="${p.id}"]`);
    const was = pressed().getBoundingClientRect().top;
    paint();
    // Measured on screen, scrolled in the panel's own units.
    scroller(pressed()).scrollBy({ top: (pressed().getBoundingClientRect().top - was) / zoomOf(pressed()), behavior: 'instant' });
    if (!open) return;
    inView(slots.get(key).el.querySelector('.clash-acts'));
    inView(pressed());
  };

  // Both lines change and are saved there; the way back stands until a word of them is typed over.
  const use = (p, key) => {
    const [first, second] = inOrder(p);
    const n = [number(first), number(second)];
    const merged = p.merged;
    const old = new Map([first, second].map((k) => [k, rules()[at(k)].text]));
    open = null;
    const edits = merged ? [{ key: first, text: merged }, { key: second, remove: true }]
      : p.keys.filter((k) => newText(p, k)).map((k) => ({ key: k, text: newText(p, k) }));
    const settled = { texts: edits };
    p.settled = settled;
    const back = change(edits);
    settled.undo = (from) => {
      p.settled = null;
      // Only a rule that still reads as the suggestion goes back: words typed over one stay.
      if (merged) back();
      else change(edits.filter((e) => textOf(e.key) === e.text.trim()).map((e) => ({ key: e.key, text: old.get(e.key) })));
      paint();
      // Where the clash is not shown again, the place under the rule takes the keyboard.
      const el = slots.get(from)?.el || below;
      const to = el?.querySelector(`[data-k="${p.id}"]`) || el;
      to?.focus({ preventScroll: true });
      // The upper line was shown, which may have left this one off screen.
      inView(to);
      say(merged ? 'Both lines are back' : 'Your wording is back');
    };
    paint();
    say(merged ? `Lines ${n[0]} and ${n[1]} are now one line.` : `${edits.length > 1 ? `Lines ${n[0]} and ${n[1]}` : `Line ${number(edits[0].key)}`} changed.`);
    focus(edits.some((e) => e.key === key && !e.remove) ? key : edits[0].key, 'undo');
  };

  // Another person, or another window, changed one of the two: what was said of them no longer holds.
  // A 404 alone does not say the clash is over: what the server holds does.
  const gone = async (p, e) => {
    if (e.status !== 404) return false;
    let now;
    try {
      now = (await api.get('/api/rule-advice?list=filing')).pairs.find((x) => nameOf(x) === nameOf(p));
    } catch {
      return false;
    }
    if (!onPage()) return true;
    p.working = false;
    if (now) {
      apply(p, now);
      p.failed = null;
      p.again = false;
      paint();
      toast('That was not taken. The clash is shown as it now stands.');
    } else {
      pairs = pairs.filter((x) => x !== p);
      open = null;
      paint();
      toast('One of these lines has changed since, so the suggestion is gone.');
    }
    return true;
  };

  const keep = async (p, key) => {
    try {
      apply(p, await api.post('/api/rule-advice/keep-both', { texts: p.texts }));
    } catch (e) {
      if (onPage() && !await gone(p, e) && onPage()) toast(e.message, { kind: 'bad' });
      return;
    }
    p.kept = true;
    open = null;
    tellCount();
    if (!onPage()) return;
    paint();
    say('You kept both lines');
    focus(key, p.id);
  };

  // Shows how an answer ended, unless the page was left: then the next one drawn takes it from here.
  const follow = async (p, job) => {
    const { pair, taken, e } = await job.done;
    if (!onPage()) return;
    if (pair) {
      p.working = false;
      apply(p, pair);
      p.again = false;
      if (taken) {
        p.typed = '';
        say(p.question ? 'One more question' : 'A suggestion is ready');
      } else toast('This was answered elsewhere meanwhile.');
    } else {
      underWay.delete(nameOf(p));
      if (await gone(p, e) || !onPage()) return;
      p.working = false;
      p.failed = e.fault || { 409: 'noai', 429: 'busy' }[e.status] || 'unanswered';
      say('No suggestion yet');
    }
    paint();
  };

  const answer = (p, text) => {
    p.said = text;
    p.failed = null;
    p.working = true;
    paint();
    say(working);
    const name = nameOf(p);
    const { said, typed, again, question, answers, first } = p;
    const job = { held: { said, typed, again, question, answers, first } };
    underWay.set(name, job);
    job.done = (async () => {
      try {
        // Kept with the pair even if a rule was edited meanwhile: it holds again once the words are put back.
        const got = await api.post('/api/rule-advice/answer', { texts: p.texts, question, answer: text, again: Boolean(again) }, { timeout: ANSWER_LIMIT });
        if (got.failed) throw Object.assign(new Error('unanswered'), { fault: got.fault });
        // The server holds it now, so a page drawn from here on reads it there.
        underWay.delete(name);
        // A question that no longer waited was answered with the pair as it stands, under what was said then.
        const taken = stored(got.pair.said) === stored(text);
        if (taken) drafts.delete(name);
        return { pair: got.pair, taken };
      } catch (e) {
        job.failed = true;
        if (e.status === 404) underWay.delete(name);
        return { e };
      }
    })();
    follow(p, job);
  };

  // The first question stands again; the answer to it goes to the server as a new start.
  const askAgain = (p) => {
    Object.assign(p, p.first, { said: '', again: true });
    paint();
  };

  const quoted = (text) => `“${text}”`;
  const ink = (label, k, press, attrs) => h('button', { type: 'button', 'data-k': k, onclick: press, ...attrs }, label);
  const keepBoth = (p, key) => !p.kept && ink('Keep both as they are', 'keep', (e) => busy(e.currentTarget, () => keep(p, key)), { disabled: p.working });

  const question = (p, key) => {
    const field = h('input', { type: 'text', maxlength: 300, 'data-k': 'field', 'aria-label': 'Your answer', placeholder: 'Or answer in your own words', value: p.typed || '' });
    const send = h('button', { type: 'submit', disabled: !p.typed?.trim() }, 'Answer');
    field.oninput = () => { p.typed = field.value; drafts.set(nameOf(p), p.typed); send.disabled = !field.value.trim(); };
    return [
      h('p', { class: 'clash-ask' }, p.question),
      h('div', { class: 'clash-acts' }, p.answers.map((text, i) => ink(text, `answer-${i}`, () => answer(p, text))), keepBoth(p, key)),
      h('form', { class: 'clash-own', onsubmit: (e) => { e.preventDefault(); if (field.value.trim()) answer(p, field.value.trim()); } }, field, send),
      p.failed && h('p', { class: 'clash-failed', role: 'status' }, `You said ${quoted(p.said)}, but `, (FAILED[p.failed] || unanswered)(), ink('Try again', 'retry', () => answer(p, p.said))),
    ];
  };

  const proposal = (p, key) => {
    const [first, second] = inOrder(p);
    const n = (k) => `Line ${number(k)}`;
    const would = p.merged
      ? [h('p', { class: 'clash-instead' }, h('span', null, 'One line would do: '), quoted(p.merged)),
        h('p', { class: 'clash-note' }, `It becomes line ${number(first)}, and line ${number(second)} goes.`)]
      : [[first, second].filter((k) => newText(p, k)).map((k) => h('p', { class: 'clash-instead', tabindex: '-1', 'data-k': `text-${p.keys.indexOf(k)}` },
        h('span', null, `${n(k)} would say: `), quoted(newText(p, k)))),
      p.note && h('p', { class: 'clash-note' }, p.note)];
    return [p.said && h('p', { class: 'clash-note' }, `You said ${quoted(p.said)}.`), would,
      h('div', { class: 'clash-acts' },
        ink(p.merged ? 'Merge into one' : 'Use this', 'use', () => use(p, key)),
        p.said && p.first && ink('Answer again', 'again', () => askAgain(p)),
        keepBoth(p, key))];
  };

  const panel = (p, key, id) => {
    const [first] = inOrder(p);
    return h('div', { class: 'clash-advice', id },
      inOrder(p).map((k) => h('p', { class: 'clash-quote' }, h('span', null, `Line ${number(k)}`), '“', h('mark', null, quoteOf(p, k)), '”')),
      h('p', null, p.reason, ' ', p.same ? 'If you do nothing, both stay and nothing goes wrong.'
        : `If you do nothing, line ${number(first)} wins, because it is nearer the top.`),
      p.working ? [h('p', { class: 'clash-ask' }, p.question), h('p', { class: 'clash-note' }, `You said ${quoted(p.said)}.`), h('p', { class: 'clash-busy' }, h('span', { class: 'dot busy' }), working), h('div', { class: 'clash-acts' }, keepBoth(p, key))]
        : p.question ? question(p, key) : proposal(p, key));
  };

  const line = (p, key) => {
    const mine = open?.pair === p && open.key === key;
    const n = number(other(p, key));
    const id = `clash-${part}-${p.id}-${p.keys.indexOf(key)}`;
    const quiet = p.kept && !mine;
    let label = p.same ? `Says the same as line ${n}` : `Clashes with line ${n}`;
    if (quiet) label = `You kept this and line ${n} as they are.${p.same ? '' : ` Line ${number(inOrder(p)[0])} wins.`}`;
    return [h('button', { type: 'button', class: ['clash-mark', quiet && 'kept'], 'data-k': p.id, 'aria-expanded': String(mine), 'aria-controls': id, onclick: () => toggle(p, key) }, label),
      mine ? panel(p, key, id) : h('div', { id, hidden: true })];
  };

  // Once used, while what it put there still stands.
  const holds = (p) => p.settled?.texts.some((e) => !e.remove && textOf(e.key) === e.text.trim());
  const putBack = (p, key) => h('p', { class: 'clash-done' }, 'Changed. ', ink('Put the wording back', 'undo', () => p.settled.undo(key)));

  const settledLine = (p, key) => {
    const edit = p.settled?.texts.find((e) => e.key === key);
    if (below || !edit || edit.remove || edit.text.trim() !== textOf(key)) return null;
    return putBack(p, key);
  };

  const nodes = (key) => {
    const mine = pairs.filter((p) => p.keys.includes(key)).sort((a, b) => at(other(a, key)) - at(other(b, key)));
    const stale = mine.filter((p) => here(p) && !live(p) && !p.settled && !p.same && !p.kept).map((p) => number(other(p, key)));
    return [mine.map((p) => settledLine(p, key)), mine.filter(live).map((p) => line(p, key)),
      stale.length > 0 && h('p', { class: 'clash-note' }, `The clash with ${listed(stale)} is checked again once this is saved.`)];
  };

  const drawBelow = () => {
    if (!below) return;
    const done = pairs.filter(holds);
    const had = below.contains(document.activeElement);
    below.replaceChildren(...done.map((p) => putBack(p, p.settled.texts.find((e) => !e.remove).key)));
    if (had) below.querySelector('[data-k="undo"]')?.focus({ preventScroll: true });
  };

  const draw = (key, slot) => {
    const next = nodes(key).flat(3).filter(Boolean);
    const now = slot.el.childNodes;
    // Nothing is replaced that would read the same, so that nothing is announced anew.
    if (next.length === now.length && next.every((n, i) => n.isEqualNode(now[i]))) return;
    const had = slot.el.contains(document.activeElement) ? document.activeElement : null;
    const caret = had?.matches('input') ? had.selectionStart : null;
    slot.el.replaceChildren(...next);
    if (!had) return;
    // The control pressed has been drawn anew, or has gone.
    // While an answer is worked out the element itself holds the keyboard, so that the answer's button can take it.
    const find = (sel) => slot.el.querySelector(sel);
    const to = find(`[data-k="${had.dataset.k}"]`) || find('[data-k="use"]') || find('[data-k="retry"]') || (!find('.dot.busy') && (find('[data-k="answer-0"]') || find('[data-k]'))) || slot.el;
    to.focus({ preventScroll: true });
    if (caret !== null && to.matches('input')) to.setSelectionRange(caret, caret);
  };

  function paint() {
    pairs.forEach(resolve);
    // Words typed back as the AI read them are the clash again, not an accepted suggestion.
    pairs.forEach((p) => { if (p.settled && live(p)) p.settled = null; });
    if (open && !(pairs.includes(open.pair) && live(open.pair))) open = null;
    for (const [key, slot] of slots) {
      if (slot.drawn && !slot.el.isConnected) { slots.delete(key); continue; }
      draw(key, slot);
      const lit = pairs.some((p) => p.keys.includes(key) && live(p) && !p.kept);
      const inOpen = Boolean(open?.pair.keys.includes(key));
      const only = pairs.some((p) => p.keys.includes(key) && here(p) && !p.same && !p.kept && !p.settled);
      shown(key, { only, tone: lit || inOpen ? 'clash' : '', open: inOpen, quote: inOpen ? quoteOf(open.pair, key) : '' });
    }
    drawBelow();
  }

  return {
    // All the clashes found, as the server gives them; each is tied to the two rules whose words it was read from.
    set(found) {
      const next = found.map((f) => {
        const had = pairs.find((p) => p.id === f.id && f.texts.every((t) => p.texts.includes(t)));
        if (!had) {
          const p = { ...f, keys: [undefined, undefined] };
          const name = nameOf(p);
          p.typed = drafts.get(name);
          const job = underWay.get(name) || before.get(name);
          before.delete(name);
          if (job) {
            Object.assign(p, job.held, { working: true });
            follow(p, job);
          }
          return p;
        }
        // An answer on its way, or one to be given again, is the page's own.
        if (!had.working && !had.failed && !had.again) apply(had, f);
        return had;
      });
      // A failure of two rules that no longer clash has no page left to show it.
      const names = new Set(found.map(nameOf));
      underWay.forEach((job, name) => { if (job.failed && !names.has(name)) underWay.delete(name); });
      // An accepted suggestion can still be undone, and an answer still lands.
      pairs = [...next, ...pairs.filter((p) => (p.settled || p.working) && !next.includes(p))];
      paint();
    },
    // What to put under the sheet: the way back from a wording that was taken. Without it, that stands under the line.
    foot() {
      below = h('div', { class: 'clash-foot', tabindex: '-1' });
      return below;
    },
    // What to put under a line. It draws itself again whenever something it says has changed.
    element(key) {
      const el = h('div', { class: 'clash-slot', tabindex: '-1' });
      slots.set(key, { el });
      return el;
    },
    // To be called once the elements are on the page, and whenever lines were edited, moved, added or removed there.
    refresh() {
      paint();
      slots.forEach((slot) => { slot.drawn = true; });
    },
    // Opens a proposal and returns the key of the rule it is under: the pair id's, under the rule nearer the top,
    // or with no id a clash of the rule key, under that rule, where no other proposal is open.
    show(id, key) {
      if (!id && open) return null;
      const p = pairs.find((x) => (id ? x.id === id : x.keys.includes(key) && !x.same && !x.kept) && live(x));
      if (!p) return null;
      open = { pair: p, key: key ?? inOrder(p)[0] };
      paint();
      return open.key;
    },
  };
}
