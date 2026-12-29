// The AI's advice on plain-language rules: the line under a rule, what it opens and the row's colour.
// Advice belongs to a rule's words, never to its place, so an answer can only land on the rule it was asked of.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { toast } from '../toast.js';
import { loadStyles } from '../shell.js';
import { say } from './ui.js';
import { released } from './save.js';
import { diff } from './diff.js';
import { raised } from '../review/clearer.js';
import * as motion from './motion.js';

const LABEL = { broken: 'Can’t work', improve: 'Could be better' };
// A rule's advice stands alone under its field, where the sheet's lines carry the label above.
const heading = (noun, { verdict, from }) => (from === 'review' ? `${FROM_REVIEW}:` : noun === 'rule' && verdict === 'improve' ? 'This could be clearer:' : `${LABEL[verdict]}.`);
// A suggestion worked out from what was answered in Activity, not from the words alone.
const FROM_REVIEW = 'From your answers';
const TONE = { broken: 'bad', improve: 'warn' };
const UNCHECKED = 'Not checked yet';
const PROVIDERS = 'Settings, AI';
// A provider refuses to be paid for one of two reasons. Its answer to a request names neither, so the words come
// from what Health last heard of the AI.
export const UNPAID = /out of credit|reached a spend limit/;
const NO_CREDIT = { short: 'Out of credit', is: 'is out of credit', fix: 'Add credit at your provider' };
const CAPPED = { short: 'Spend limit reached', is: 'has reached a spend limit', fix: 'Get the limit raised at your provider or wait until it starts anew' };
let heard = '';
export const unpaid = (summary = heard) => (/spend limit/.test(summary) ? CAPPED : NO_CREDIT);
export const readUnpaid = () => api.get('/api/health').then((r) => { heard = r.parts.find((x) => x.key === 'ai')?.summary; }, () => {});
// Why a rule was not checked: the words, or those on either side of the link to where it is put right.
const NO_AI = ['Saved, but not checked: no AI is set up. Set one up in ', '.'];
const UNANSWERED = ['Saved, but not checked: the AI didn’t answer.'];
const FAILURES = {
  busy: ['Saved, but not checked: Archive is busy.'],
  key: ['Saved, but not checked: the AI key can’t be used. Replace it in ', '.'],
  get billing() { return [`Saved, but not checked: the AI account ${unpaid().is}. ${unpaid().fix}, then press Test in `, '.']; },
};
// Failures the next check would meet too.
const FAULTS = ['key', 'billing', 'unreachable'];
const AT_ONCE = 3;
const BUSY_TRIES = 3;
const BUSY_WAIT = 2000;
// Longer than the server gives a check.
const CHECK_LIMIT = 90_000;

// A suggestion that keeps most of a line has what is new in it marked, so that the whole need not be compared.
function newIn(was, now) {
  const runs = diff(was, now);
  const kept = runs.reduce((n, r) => n + (r.tag ? 0 : r.text.length), 0);
  return kept * 2 < now.length ? now : runs.filter((r) => r.tag !== 'del').map((r) => (r.tag ? h('mark', null, r.text) : r.text));
}

const providers = () => h('a', { href: '#/settings/ai' }, PROVIDERS);
const linked = ([words, end]) => [words, end && [providers(), end]];
const capital = (word) => word.charAt(0).toUpperCase() + word.slice(1);
const spoken = ([words, end]) => (end ? `${words}${PROVIDERS}${end}` : words);

// Both outlive a visit: a save draws the page anew, and a check may still be running then.
const flights = new Map();
const justSaved = new Map();
let ids = 0;

// Told where what waits for a person may have changed, so that Activity's count follows.
export const tellCount = () => dispatchEvent(new Event('archive:rules'));

// The clearer words that wait for the rules about one detail ('title', 'date' or an attribute's key), or nothing.
export const offerFor = (field) => api.get(`/api/rule-offers?field=${encodeURIComponent(field)}`).then((r) => r.offer, () => null);

const listSource = (list) => ({
  key: list,
  load: () => api.get(`/api/rule-advice?list=${list}`),
  check: (text) => api.post('/api/rule-advice/check', { list, text }, { timeout: CHECK_LIMIT }),
  keep: (text) => api.post('/api/rule-advice/keep', { list, text }),
});

// An attribute's rule is judged with its name and kind, stored or not, so words() is read at each request.
const attributeChecks = (words) => ({
  check: (text) => api.post('/api/attributes/check', { ...words(), rule: text }, { timeout: CHECK_LIMIT }),
  keep: (text) => api.post('/api/attributes/keep', { ...words(), rule: text }),
});

// The one rule of a stored attribute, as GET /api/attributes gives it, to hand to advice().
export function attributeRule({ key, name, kind, rule, advice: held }) {
  return {
    key: `attribute:${key}`,
    ...attributeChecks(() => ({ name, kind })),
    // With no verdict held, only a rule just saved is checked unasked.
    load: async () => ({ ready: true, advice: [{ verdict: '', ...held, text: rule }] }),
  };
}

// The verdict on a rule that is not stored yet, drawn into el. words() gives {name, kind, rule} as they
// stand, use(rewrite) puts the suggestion where the rule is typed, and kept() follows a rule kept as it is.
export function draftAdvice(el, words, use, kept) {
  const typed = () => {
    const { name, kind, rule } = words();
    return { name: name.trim(), kind, rule: rule.trim() };
  };
  const about = () => JSON.stringify(typed());
  const advised = advice({ key: 'attribute draft', ...attributeChecks(typed), kept });
  let judged = '';
  const line = advised.attach(el, '', (rewrite) => {
    use(rewrite);
    line.words(rewrite);
    judged = about();
    advised.accept(rewrite.trim(), judged);
  });
  return {
    // Resolves to whether the attribute may be saved now.
    check() {
      const { rule } = typed();
      line.words(rule);
      judged = about();
      return advised.judge(rule, judged);
    },
    // Called at each input: a verdict goes once the words it was given on have changed.
    changed() {
      if (judged && about() !== judged) {
        judged = '';
        advised.forget();
      }
    },
  };
}

// Told as a save succeeds, so that the page drawn next checks the rules whose words are new. list is as advice() takes it.
export function noteSaved(of, before, after) {
  const list = of.key || of;
  const old = new Set(before.map((t) => t.trim()));
  const now = new Set(after.map((t) => t.trim()).filter(Boolean));
  const fresh = [...now].filter((t) => !old.has(t));
  // One still waiting for its verdict was just saved all the same.
  const waiting = [...justSaved.get(list) || []].filter(([t]) => now.has(t));
  justSaved.set(list, new Map([...waiting, ...fresh.map((t) => [t, { solo: fresh.length === 1 }])]));
}

async function post(source, text) {
  for (let tries = 0; ; tries += 1) {
    try {
      return { a: await source.check(text) };
    } catch (e) {
      if (e.status !== 429 || tries === BUSY_TRIES) return { status: e.status };
      await new Promise((done) => { setTimeout(done, BUSY_WAIT); });
    }
  }
}

// A verdict may rest on the other rules, so a check running for the list as it was is not shared.
function ask(key, source, text) {
  if (!flights.has(key)) flights.set(key, post(source, text).finally(() => flights.delete(key)));
  return flights.get(key);
}

// One for each visit of a page. of is "filing", "collection" or an attributeRule(). The page calls attach
// for every plain-language rule it draws, load once, and stop as it is left. found(pairs) is given the clashes
// of the filing list, at the load and after each check.
// flat: what is said of a rule stands open beneath it, with nothing to press to see it.
// silent: a rule that is good or was kept says nothing.
export function advice(of, found = () => {}, noun = 'rule', { flat = false, silent = flat } = {}) {
  const checkingWords = `Checking this ${noun}…`;
  const goodWords = `This ${noun} looks good`;
  const keptWords = `You kept this ${noun} as it is`;
  loadStyles('settings/advice');
  const source = typeof of === 'string' ? listSource(of) : of;
  const list = source.key;
  const entries = new Map();
  const slots = new Set();
  const queue = [];
  // Rules whose turn waits, while a save that takes them away is not answered.
  let waits = new Set();
  let ready = true;
  // The list as it was read.
  let stamp = '';
  const keyOf = (text) => JSON.stringify([list, stamp, text]);
  // An AI is set up, and was last heard to refuse or has a key that cannot be used.
  let down = false;
  // What it was heard to refuse with, for a rule whose own check did not say.
  let fault;
  let open = null;
  // Clearer words for a rule that keeps causing questions, by the words they would replace, and what follows one.
  let offers = new Map();
  let followed;
  let halted = false;
  let stopped = false;

  const view = (text) => {
    const e = entries.get(text);
    // A rule that can't work is said so first; the offer comes before an ordinary "could be better".
    const offered = offers.get(text);
    if (offered && !(e?.a.verdict === 'broken' && !e.a.kept)) return { kind: 'offer', offered };
    if (!e) return { kind: '' };
    const { a } = e;
    if (TONE[a.verdict]) {
      // A warning still due is redone unasked, unless the AI refuses. A press keeps its button while it runs.
      const retry = (ready || down) && (a.failed || (a.due && (down || halted) && (e.wanted || !e.checking)));
      return { kind: a.kept && open !== text ? 'kept' : 'verdict', open: open === text, a, retry, none: !ready && !down && (a.failed || a.due) };
    }
    if (e.checking) return { kind: 'checking' };
    if (e.good) return { kind: 'good' };
    // Its old verdict asks nothing of anybody, even when redoing it failed.
    // Unless a check is still due, such as against the other rules, and no AI is set up to make it.
    if (a.verdict === 'works') return { kind: a.due && !ready && !down ? 'unchecked' : '' };
    // Nothing is checked unasked then, so every rule still to be judged offers it.
    if (down) return { kind: a.failed || (!a.verdict && (a.due || e.wanted)) ? 'failed' : '', a };
    if (!ready) return { kind: e.wanted ? 'noai' : 'unchecked' };
    if (a.failed) return { kind: 'failed', a };
    if (e.wanted && queue.includes(text)) return { kind: 'checking' };
    return { kind: a.verdict ? '' : 'unchecked' };
  };

  const paintAll = () => slots.forEach((slot) => { if (slot.el.isConnected) paint(slot); else slots.delete(slot); });

  const toggle = (text) => {
    open = open === text ? null : text;
    paintAll();
    // It may open below what is in sight.
    if (open) [...slots].find((s) => s.text === text && s.el.isConnected)?.el.scrollIntoView({ block: 'nearest' });
  };

  // The button pressed has gone: the keyboard goes to the rule it stood under, unless it is elsewhere by now.
  const toRule = (slot) => {
    if (document.activeElement !== document.body && !slot.el.contains(document.activeElement)) return;
    const rule = slot.row.closest('.sb-line, li') || slot.row.parentElement;
    (rule.querySelector('textarea') || rule.querySelector('button.ink, button.route, input'))?.focus({ preventScroll: true });
  };

  const settleOffer = async (o, how, slot) => {
    try {
      await api.post(`/api/rule-offers/${o.id}/${how}`);
    } catch (e) {
      if (e.status !== 409) { toast(e.message, { kind: 'bad' }); return; }
      offers.delete(o.was);
      toast('Not saved: the rule has changed since.', { kind: 'bad' });
      await followed(o, 'stale');
      paintAll();
      return;
    }
    offers.delete(o.was);
    if (how === 'keep') {
      say(keptWords);
      motion.close(slot.el, paintAll);
    } else paintAll();
    toRule(slot);
    await followed(o, how);
  };

  const keep = async (text, slot) => {
    try {
      const a = await source.keep(text);
      Object.assign(entries.get(text), { a });
      open = null;
      say(keptWords);
      motion.close(slot.el, paintAll);
      toRule(slot);
      tellCount();
      source.kept?.();
      return;
    } catch (err) {
      if (err.status !== 404) toast(err.message, { kind: 'bad' });
      else entries.delete(text);
    }
    paintAll();
  };

  const retry = (text) => {
    entries.get(text).wanted = true;
    // One pressed while it waits its turn is checked now, and not again when the turn comes.
    const turn = queue.indexOf(text);
    if (turn >= 0) queue.splice(turn, 1);
    return run(text);
  };

  const failure = (a) => FAILURES[a.fault || fault] || UNANSWERED;

  const nodes = (slot, { kind, a, open: isOpen, retry: again, none, offered }) => {
    const { id, text } = slot;
    // It stands open, with today's words right above it.
    if (kind === 'offer') {
      const press = (words, how, cls) => h('button', { type: 'button', class: cls, 'data-k': how, onclick: (ev) => busy(ev.currentTarget, () => settleOffer(offered, how, slot)) }, words);
      return [h('div', { class: ['adv', silent && 'warn'], id },
        h('p', null, h('b', null, heading(noun, { verdict: 'improve' })), ' ', offered.reason),
        h('div', { class: 'adv-fix' }, `“${offered.words}”`),
        h('p', { class: 'adv-more' }, raised(offered.papers)),
        h('div', { class: 'adv-acts' }, press('Use this', 'use', flat ? 'btn primary small' : 'btn small'), press('Keep mine', 'keep', 'btn small')))];
    }
    if (kind === 'checking') return [h('div', { class: 'adv-line' }, h('span', { class: 'spinner' }), checkingWords)];
    if (kind === 'good') return silent ? [] : [h('div', { class: 'adv-line good' }, icon('check', 's'), goodWords)];
    if (kind === 'unchecked') return [h('div', { class: 'adv-line' }, icon('info', 's'), h('span', null, UNCHECKED))];
    if (kind === 'noai') return [h('div', { class: 'adv-line' }, icon('info', 's'), h('span', null, linked(NO_AI)))];
    if (kind === 'failed') {
      return [h('div', { class: 'adv-line' }, icon('info', 's'), h('span', null, linked(failure(a)), ' ',
        h('button', { type: 'button', class: 'adv-retry', 'data-k': 'retry', onclick: () => retry(text) }, 'Try again')))];
    }
    if (!kind || (silent && kind === 'kept')) return [];
    const line = (cls, ...inner) => h('button', {
      type: 'button', class: ['adv-line', cls], 'data-k': 'line', 'aria-expanded': String(Boolean(isOpen)), 'aria-controls': id, onclick: () => toggle(text),
    }, inner, icon(isOpen ? 'chevron-up' : 'chevron-down', 's'));
    if (kind === 'kept') return [line('', icon('info', 's'), h('span', null, keptWords)), h('div', { id, hidden: true })];
    return [
      !flat && line(TONE[a.verdict], icon(a.verdict === 'broken' ? 'warning' : 'sparkle', 's'), h('b', null, a.from === 'review' ? FROM_REVIEW : LABEL[a.verdict]), !isOpen && h('span', { class: 'cut' }, a.reason)),
      h('div', { class: ['adv', silent && TONE[a.verdict]], id, hidden: !flat && !isOpen },
        h('p', null, flat && [h('b', null, heading(noun, a)), ' '], a.reason),
        a.rewrite && [!flat && h('div', { class: 'adv-k' }, `Suggested ${noun}`), h('div', { class: 'adv-fix' }, flat ? `“${a.rewrite}”` : silent ? newIn(text, a.rewrite) : a.rewrite), a.note && h('p', { class: 'adv-more' }, a.note)],
        none && h('p', { class: 'adv-more' }, 'Not checked again: no AI is set up. Set one up in ', providers(), '.'),
        h('div', { class: 'adv-acts' },
          a.rewrite && h('button', { type: 'button', class: 'btn primary small', 'data-k': 'use', onclick: () => { open = null; slot.use(a.rewrite); } }, silent ? 'Use this' : `Use this ${noun}`),
          !a.kept && h('button', { type: 'button', class: 'btn small', 'data-k': 'keep', onclick: (ev) => busy(ev.currentTarget, () => keep(text, slot)) }, 'Keep mine'),
          // The verdict in view is an old one.
          again && h('button', { type: 'button', class: 'adv-retry', 'data-k': 'retry', onclick: (ev) => busy(ev.currentTarget, () => retry(text)) }, 'Try again'))),
    ].filter(Boolean);
  };

  function paint(slot) {
    slot.el.hidden = Boolean(slot.quiet);
    const v = slot.quiet ? { kind: '' } : view(slot.text);
    const tone = v.a && !v.a.kept && TONE[v.a.verdict];
    slot.row.classList.toggle('has-bad', tone === 'bad');
    slot.row.classList.toggle('has-warn', tone === 'warn');
    const now = JSON.stringify([slot.text, v]);
    if (now === slot.drawn) return;
    slot.drawn = now;
    const at = slot.el.contains(document.activeElement) && document.activeElement;
    const fill = () => slot.el.replaceChildren(...nodes(slot, v));
    // What the AI says comes late, under what may since have been pressed.
    if ((slot.was === 'checking' && v.kind === 'verdict') || (slot.was !== undefined && slot.was !== 'offer' && v.kind === 'offer')) motion.open(slot.el, fill);
    else fill();
    slot.was = v.kind;
    // The control pressed has been drawn anew, or has gone.
    if (at) (slot.el.querySelector(`[data-k="${at.dataset.k}"]`) || slot.el.querySelector('[data-k]') || slot.el).focus({ preventScroll: true });
  }

  // Something else has to be settled first about a rule with these words.
  const quiet = (text) => [...slots].some((s) => s.quiet && s.text === text && s.el.isConnected);
  // A rule saved on its own opens its first verdict by itself, unless other advice is open.
  const unfold = (text, e) => {
    if (!e.solo || !TONE[e.a.verdict]) return;
    e.solo = false;
    if (quiet(text)) return;
    if (!e.a.kept && open === null) open = text;
  };
  // A rule stops being just saved once a page still in view has said what became of it.
  const settle = (text) => { if (!stopped) justSaved.get(list)?.delete(text); };

  // Starts no more checks. A rule just saved says that it was not checked; the others stay quiet.
  const halt = () => {
    halted = true;
    for (const text of queue.splice(0)) {
      const e = entries.get(text);
      if (e?.wanted) {
        e.a = { ...e.a, failed: true };
        settle(text);
      }
    }
  };

  // The one name a rule has on both pages is its number. One edited away meanwhile has none.
  const numberOf = (text) => [...slots].find((s) => s.text === text && s.el.isConnected)?.row.closest('.sb-line, .rule')?.querySelector('.num')?.textContent;
  // Only what was saved or tried again is announced, not what a page checks as it opens.
  const tell = (text, words) => {
    if (!entries.get(text)?.wanted || quiet(text)) return;
    const n = numberOf(text);
    say(`${n ? `${capital(noun)} ${n}` : `Your ${noun}`}: ${words}`);
  };

  async function run(text) {
    const e = entries.get(text);
    if (!e || e.checking) return;
    e.checking = true;
    // A check costs money: coming back to this one must not send it by itself again.
    const saved = justSaved.get(list)?.get(text);
    if (saved) saved.sent = true;
    paintAll();
    if (e.wanted && !quiet(text)) say(`Checking ${numberOf(text) ? `${noun} ${numberOf(text)}` : `your ${noun}`}…`);
    const { a, status } = await ask(keyOf(text), source, text);
    if (a?.fault === 'billing') await readUnpaid();
    // What is said of a rule moves all that is under it.
    await released();
    e.checking = false;
    if (a) {
      e.a = a;
      e.good = e.wanted && a.verdict === 'works' && !a.failed;
      if (FAULTS.includes(a.fault)) {
        ({ fault } = a);
        halt();
      } else if (!a.failed) {
        fault = undefined;
        if (down) resume();
      }
    } else if (status === 409) {
      ready = false;
      down = false;
      halt();
    } else if (status === 404 || status === 403) {
      entries.delete(text);
    } else if (status !== 429) {
      e.a = { ...e.a, failed: true };
      halt();
    } else if (e.wanted) {
      // Other rules may still get through.
      e.a = { ...e.a, failed: true, fault: 'busy' };
    }
    // Any answer may raise or lower the number, also once its page is left: a rule that works again, a clash gone.
    if (a) tellCount();
    if (stopped) return;
    // Before the verdict is opened or announced: a rule in a clash says nothing of its own.
    if (a?.pairs) found(a.pairs);
    settle(text);
    const v = e.a.verdict;
    unfold(text, e);
    paintAll();
    if (entries.get(text) !== e) return;
    if (e.a.failed) { if (v !== 'works' && !e.draft) tell(text, spoken(ready || down ? failure(e.a) : NO_AI)); }
    else if (TONE[v] && !e.a.kept) tell(text, `${LABEL[v]}. ${e.a.reason}`);
    else if (e.good) tell(text, goodWords);
  }

  // The AI answers again: the rules still due are checked as on opening the page.
  const resume = () => {
    down = false;
    ready = true;
    halted = false;
    for (const [text, e] of entries) if (e.a.due && !e.checking) queue.push(text);
    pump();
  };

  const pump = () => {
    while (!stopped && !halted) {
      const next = queue.findIndex((text) => !waits.has(text));
      if (next < 0) return;
      if (flights.size >= AT_ONCE && !flights.has(keyOf(queue[next]))) {
        Promise.race(flights.values()).then(pump);
        return;
      }
      run(queue.splice(next, 1)[0]).then(pump);
    }
  };

  const forget = () => {
    entries.clear();
    open = null;
    stamp = '';
    paintAll();
  };

  return {
    forget,
    // The offers there are, shown under the rules they reword. follow(offer, 'use' | 'keep' | 'stale') follows a press.
    offer(found, follow) {
      offers = new Map(found.filter(Boolean).map((o) => [o.was, o]));
      followed = follow;
      paintAll();
    },
    // Opens what is said of a rule that can't work, and says whether it did.
    show(text) {
      const a = entries.get(text)?.a;
      if (a?.verdict !== 'broken' || a.kept) return false;
      open = text;
      paintAll();
      return true;
    },
    // Judges words that are not stored yet. about tells them apart from any judged before. Resolves to
    // whether they may be saved: not while a verdict waits for the person's choice, nor once forgotten.
    async judge(text, about) {
      const had = entries.get(text);
      if (stamp === about && (had?.good || had?.a.kept)) return true;
      forget();
      stamp = about;
      ready = true;
      const e = { a: { verdict: '' }, wanted: true, solo: true, draft: true };
      entries.set(text, e);
      await run(text);
      if (stamp !== about) return false;
      if (TONE[e.a.verdict] && !e.a.kept) return false;
      if (!e.good && !e.a.kept) {
        entries.delete(text);
        paintAll();
      }
      return true;
    },
    // Says that the words now standing are the suggestion that was taken, which is not checked again.
    accept(text, about) {
      stamp = about;
      entries.set(text, { a: { verdict: 'works' }, good: true });
      paintAll();
    },
    // row is a .rule with a .body, or any element to add the advice to; text is the rule's words as they
    // stand, and use(rewrite) takes the suggestion. words() follows an edit: advice shows only while the
    // words are those it was given on.
    attach(row, text, use) {
      const slot = { row, use, text: text.trim(), id: `advice-${ids += 1}`, el: h('div', { tabindex: '-1' }) };
      slots.add(slot);
      paint(slot);
      (row.querySelector('.body') || row).append(slot.el);
      return {
        words(now) { slot.text = now.trim(); paint(slot); },
        // Says nothing of the rule, and gives its row no colour, while something else has to be settled first.
        quiet(on) {
          if (Boolean(slot.quiet) === on) return;
          slot.quiet = on;
          if (on && open === slot.text) open = null;
          paint(slot);
        },
      };
    },
    async load() {
      const fresh = justSaved.get(list) || new Map();
      let body;
      // Without advice the rules work as they did: a refusal or a failure says nothing, and whoever must say it
      // is told false.
      try { body = await source.load(); } catch { return false; }
      if (body.fault === 'billing') await readUnpaid();
      if (stopped) return;
      ready = body.ready;
      down = body.not_working;
      ({ fault } = body);
      if (body.pairs) found(body.pairs);
      stamp = JSON.stringify(body.advice.map((a) => a.text));
      const due = [];
      for (const a of body.advice) {
        const text = a.text.trim();
        if (entries.has(text)) continue;
        const saved = fresh.get(text);
        const wanted = Boolean(saved);
        // One still under way from before is joined, at no further cost.
        const check = ready && (a.due || flights.has(keyOf(text)) || (wanted && !saved.sent && (a.failed || !a.verdict)));
        const e = { a, wanted, solo: saved?.solo, good: wanted && !check && a.verdict === 'works' && !a.due };
        entries.set(text, e);
        if (!check) {
          unfold(text, e);
          settle(text);
        } else if (wanted) queue.push(text);
        else due.push(text);
      }
      queue.push(...due);
      paintAll();
      pump();
    },
    // Holds the turn of these rules, and of no others.
    hold(texts) {
      waits = new Set(texts.map((text) => text.trim()));
      // Later, so that only() has first dropped what the answered save took away.
      queueMicrotask(pump);
    },
    // Words no longer in the list are asked about no more: a check of them would be refused.
    only(texts) {
      const there = new Set(texts.map((text) => text.trim()));
      for (const text of entries.keys()) if (!there.has(text)) entries.delete(text);
      queue.splice(0, queue.length, ...queue.filter((text) => entries.has(text)));
    },
    stop() { stopped = true; },
  };
}
