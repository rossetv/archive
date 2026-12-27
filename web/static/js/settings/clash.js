// Two rules that clash, or say the same: what is said under each of the two, and the proposal that settles it.
// A part of its own: it is given the rules and draws itself, and knows nothing of the page that shows it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { loadStyles } from '../shell.js';
import { toast } from '../toast.js';
import { say } from './ui.js';
import { tellCount } from './advice.js';

// Longer than the server gives the AI.
const ANSWER_LIMIT = 90_000;

const providers = () => h('a', { href: '#/settings/ai' }, 'Settings, AI providers');
// Why an answer brought no suggestion, after “You said …, but”.
const FAILED = {
  busy: () => ['Archive is busy. '],
  key: () => ['the AI key can’t be used. Replace it in ', providers(), '. '],
  billing: () => ['the AI account is out of credit. Add credit, then press Test in ', providers(), '. '],
  noai: () => ['no AI is set up. Set one up in ', providers(), '. '],
};
const unanswered = () => ['the AI didn’t answer. '];
// A run of unchanged words is cut only where that saves a line or more.
const LONG = 14;
const KEPT_WORDS = 7;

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

// Answers on their way, by the two rules' words: the page may be left and drawn anew before one lands.
// One that failed stays until a page has shown that.
const underWay = new Map();
// What was typed and not yet taken, kept the same way.
const drafts = new Map();
const nameOf = (p) => JSON.stringify([...p.texts].sort());

// rules() gives [{ key, text }] in the order that now stands; a key is anything that stays the rule's own.
// change([{ key, text }, { key, remove: true }]) changes them there and returns what puts them back.
// shown(key, { tone, open, quote, only }) says how the rule is to stand out: tone is 'clash' or '', open while its
// proposal is, and quote the words of it that clash. only: it is in a clash neither settled nor kept, so nothing
// else is said of it yet.
export function pairAdvice({ rules, change, shown = () => {}, noun = 'rule' }) {
  const working = `Working out new ${noun}s…`;
  const Noun = noun.charAt(0).toUpperCase() + noun.slice(1);
  const listed = (ns) => (ns.length > 1 ? `${noun}s ${ns.slice(0, -1).join(', ')} and ${ns.at(-1)}` : `${noun} ${ns[0]}`);
  loadStyles('settings/advice');
  const part = ++parts;
  let pairs = [];
  let open = null; // { pair, key }: the proposal in view, and the rule it is under
  const slots = new Map();
  // One on its way as this page is drawn may land before the server's pairs, read before that, reach it.
  const before = new Map(underWay);
  const onPage = () => [...slots.values()].some((s) => s.el.isConnected);

  const at =(key) => rules().findIndex((r) => r.key === key);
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
    scrollBy({ top: pressed().getBoundingClientRect().top - was, behavior: 'instant' });
    if (!open) return;
    inView(slots.get(key).el.querySelector('.adv-acts'));
    inView(pressed());
  };

  // Both rules change where they are shown; nothing is stored until the page saves them.
  const use = (p, key) => {
    const [first, second] = inOrder(p);
    const n = [number(first), number(second)];
    const merged = p.merged;
    const old = new Map([first, second].map((k) => [k, rules()[at(k)].text]));
    open = null;
    const edits = merged ? [{ key: first, text: merged }, { key: second, remove: true }]
      : p.keys.filter((k) => newText(p, k)).map((k) => ({ key: k, text: newText(p, k) }));
    const settled = { words: () => {
      if (merged) return `Two ${noun}s are now this one.`;
      return edits.length > 1 ? null : 'Changed.';
    }, texts: edits };
    p.settled = settled;
    const back = change(edits);
    settled.undo = (from) => {
      p.settled = null;
      // Only a rule that still reads as the suggestion goes back: words typed over one stay.
      if (merged) back();
      else change(edits.filter((e) => textOf(e.key) === e.text.trim()).map((e) => ({ key: e.key, text: old.get(e.key) })));
      paint();
      // Where the clash is not shown again, the place under the rule takes the keyboard.
      const el = slots.get(from)?.el;
      const to = el?.querySelector(`[data-k="${p.id}"]`) || el;
      to?.focus({ preventScroll: true });
      // change() showed the upper rule, which may have left this one off screen.
      inView(to);
      say(merged ? `Both ${noun}s are back` : 'Your wording is back');
    };
    paint();
    say(merged ? `${Noun}s ${n[0]} and ${n[1]} are now one ${noun}. Not saved yet.` : `${edits.length > 1 ? `${Noun}s ${n[0]} and ${n[1]}` : `${Noun} ${number(edits[0].key)}`} changed. Not saved yet.`);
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
      toast(`One of these ${noun}s has changed since, so the suggestion is gone.`);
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
    say(`You kept both ${noun}s`);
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

  const tag = (key) => h('span', { class: 'badge accent tiny' }, `${Noun} ${number(key)}`);
  const quoted = (text) => `“${text}”`;

  const question = (p) => {
    const field = h('input', { class: 'field', type: 'text', maxlength: 300, 'data-k': 'field', 'aria-label': 'Your answer', placeholder: 'In your own words', value: p.typed || '' });
    const send = h('button', { type: 'submit', class: 'btn small', disabled: !p.typed?.trim() }, 'Answer');
    field.oninput = () => { p.typed = field.value; drafts.set(nameOf(p), p.typed); send.disabled = !field.value.trim(); };
    return [
      h('div', { class: 'clash-ask' }, p.question),
      h('div', { class: 'clash-answers' }, p.answers.map((text, i) => h('button', { type: 'button', class: 'chip', 'data-k': `answer-${i}`, onclick: () => answer(p, text) }, text))),
      h('form', { class: 'clash-own', onsubmit: (e) => { e.preventDefault(); if (field.value.trim()) answer(p, field.value.trim()); } }, field, send),
      p.failed && h('div', { class: 'adv-line clash-failed', role: 'status' }, icon('info', 's'), h('span', null, `You said ${quoted(p.said)}, but `, (FAILED[p.failed] || unanswered)(),
        h('button', { type: 'button', class: 'adv-retry', 'data-k': 'retry', onclick: () => answer(p, p.said) }, 'Try again'))),
    ];
  };

  // What changes is always read in full. A long run of words that stay is cut, and one press shows it.
  const reworded = (p, key) => {
    const runs = diff(textOf(key), newText(p, key));
    const text = `text-${p.keys.indexOf(key)}`;
    // With most words changed, old and new mixed could not be read.
    const stay = runs.filter((r) => !r.tag).reduce((n, r) => n + words(r.text).length, 0);
    if (stay * 2 < words(textOf(key)).length) return h('div', { tabindex: '-1', 'data-k': text }, h('del', null, textOf(key)), h('br'), h('ins', null, newText(p, key)));
    const last = runs.at(-1);
    const count = words(last.text).length;
    const cut = !last.tag && count > LONG && !p.whole?.has(key);
    return h('div', { tabindex: '-1', 'data-k': `text-${p.keys.indexOf(key)}` }, runs.map(({ tag: t, text }) => {
      if (t) return [h(t, null, text.trimEnd()), ' '];
      if (!cut || text !== last.text) return text;
      return [`${words(text).slice(0, KEPT_WORDS).join('').trimEnd().replace(/[,.;:]$/, '')} … `,
        h('button', { type: 'button', class: 'adv-retry', 'data-k': `text-${p.keys.indexOf(key)}`, 'aria-label': `Show the rest of ${noun} ${number(key)}`, onclick: () => { (p.whole ||= new Set()).add(key); paint(); } }, 'Show the rest')];
    }));
  };

  const proposal = (p) => {
    const [first, second] = inOrder(p);
    const said = p.said && p.first && h('p', { class: 'clash-said' }, `You said ${quoted(p.said)}. `,
      h('button', { type: 'button', class: 'adv-retry', 'data-k': 'again', onclick: () => askAgain(p) }, 'Answer again'));
    if (p.merged) {
      return [said, h('div', { class: 'adv-k' }, `Suggested: one ${noun} in place of both`),
        h('div', { class: 'adv-fix' }, p.merged),
        h('p', { class: 'adv-more' }, `It becomes ${noun} ${number(first)}, and ${noun} ${number(second)} goes.`)];
    }
    return [said, h('div', { class: 'adv-k' }, 'Suggested changes'),
      [first, second].map((k) => h('div', { class: 'adv-fix clash-fix' }, tag(k), newText(p, k) ? reworded(p, k) : h('div', { class: 't2' }, 'Stays as it is.'))),
      p.note && h('p', { class: 'adv-more' }, p.note)];
  };

  const panel = (p, key, id) => {
    const [first] = inOrder(p);
    const changes = !p.merged && p.rewrite.filter(Boolean).length;
    const only = changes === 1 && p.keys.find((k) => newText(p, k));
    return h('div', { class: 'adv', id },
      h('dl', { class: 'clash-says' }, inOrder(p).map((k) => [h('dt', null, tag(k), h('span', { class: 'vh' }, ' says')), h('dd', null, quoted(quoteOf(p, k)))])),
      h('p', null, p.reason, ' ', h('span', { class: 't2' }, p.same ? 'If you do nothing, both stay and nothing goes wrong.'
        : `If you do nothing, ${noun} ${number(first)} wins, because it is nearer the top.`)),
      p.working ? [h('div', { class: 'clash-ask' }, p.question), h('p', { class: 'clash-said' }, `You said ${quoted(p.said)}.`), h('div', { class: 'adv-line' }, h('span', { class: 'spinner' }), working)]
        : p.question ? question(p) : proposal(p),
      h('div', { class: 'adv-acts' },
        !p.question && h('button', { type: 'button', class: 'btn primary small', 'data-k': 'use', onclick: () => use(p, key) },
          p.merged ? `Merge into one ${noun}` : only ? `Change ${noun} ${number(only)}` : `Change both ${noun}s`),
        !p.kept && h('button', { type: 'button', class: ['btn small', p.question && 'ghost'], 'data-k': 'keep', disabled: p.working, onclick: (e) => busy(e.currentTarget, () => keep(p, key)) }, 'Keep both as they are')));
  };

  const line = (p, key) => {
    const mine = open?.pair === p && open.key === key;
    const n = number(other(p, key));
    const wins = `${Noun} ${number(inOrder(p)[0])} wins`;
    const id = `clash-${part}-${p.id}-${p.keys.indexOf(key)}`;
    const quiet = p.kept && !mine;
    let more = p.same ? `One ${noun} would do` : `${wins}, unless changed`;
    if (p.working) more = working;
    else if (p.failed) more = 'No suggestion yet';
    return [h('button', { type: 'button', class: ['adv-line', !quiet && 'warn clash-line'], 'data-k': p.id, 'aria-expanded': String(mine), 'aria-controls': id, onclick: () => toggle(p, key) },
      quiet ? [icon('info', 's'), h('span', null, `You kept this and ${noun} ${n} as they are.${p.same ? '' : ` ${wins}.`}`)]
        : [icon('sparkle', 's'), h('b', null, p.same ? `Says the same as ${noun} ${n}` : `Clashes with ${noun} ${n}`), !mine && h('span', { class: 'cut' }, more)],
      icon(mine ? 'chevron-up' : 'chevron-down', 's')),
    mine ? panel(p, key, id) : h('div', { id, hidden: true })];
  };

  const settledLine = (p, key) => {
    const edit = p.settled?.texts.find((e) => e.key === key);
    // Words typed over it since are no longer the suggestion.
    if (!edit || edit.remove || edit.text.trim() !== textOf(key)) return null;
    const partner = p.settled.texts.find((e) => e.key !== key);
    // A partner deleted since has no number.
    const together = () => (at(partner.key) < 0 ? 'Changed.' : `Changed together with ${noun} ${number(partner.key)}.`);
    return h('div', { class: 'adv-line good' }, icon('check', 's'), h('span', null, p.settled.words() || together(), ' Not saved yet. ',
      h('button', { type: 'button', class: 'adv-retry', 'data-k': 'undo', onclick: () => p.settled.undo(key) }, 'Undo')));
  };

  const nodes = (key) => {
    const mine = pairs.filter((p) => p.keys.includes(key)).sort((a, b) => at(other(a, key)) - at(other(b, key)));
    const stale = mine.filter((p) => here(p) && !live(p) && !p.settled && !p.same && !p.kept).map((p) => number(other(p, key)));
    return [mine.map((p) => settledLine(p, key)), mine.filter(live).map((p) => line(p, key)),
      stale.length > 0 && h('div', { class: 'adv-line' }, icon('info', 's'), h('span', null, `The clash with ${listed(stale)} is checked again when you save.`))];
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
    const to = find(`[data-k="${had.dataset.k}"]`) || find('[data-k="use"]') || find('[data-k="retry"]') || (!find('.spinner') && (find('[data-k="answer-0"]') || find('[data-k]'))) || slot.el;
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
    // What to put under a rule. It draws itself again whenever something it says has changed.
    element(key) {
      const el = h('div', { class: 'clash-slot', tabindex: '-1' });
      slots.set(key, { el });
      return el;
    },
    // To be called once the elements are on the page, and whenever rules were edited, moved, added or removed there.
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
