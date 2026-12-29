// Going through the documents already filed: what it would cost, the question, how far it is and what it changed.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { loadStyles } from '../shell.js';
import { addCleanup, dialog, say } from './ui.js';
import * as motion from './motion.js';
import { released } from './save.js';
import { readUnpaid, unpaid } from './advice.js';

const STAYS = 'Values you set by hand stay as they are.';
// An instruction redoes details, and somebody may expect that to file a document elsewhere.
const PUT = 'No document moves to another collection; only a collection’s own rule decides that.';
const STAYS_ALL = 'What you set by hand stays, and nothing changes collection.';
const byInstruction = (subjects) => subjects.some((s) => s.rules);
const NOTHING = 'This instruction can’t change anything on documents already filed.';
const UNSEEN = 'any in collections you can’t see';
const NAMED = /^([^.!?:\n]{1,40}):\s+/;
const EVENT = 'archive:reprocess';
const CLOSED = 'archive-reprocess-closed';
const POLL = 3000;
// An estimate waits for the one of its kind before it, so none may wait for long.
const ESTIMATE_LIMIT = 60_000;
// An instruction's estimate asks the AI a paid question, which the server allows 5 minutes: given up
// sooner, asking again pays again.
const ASKING_LIMIT = 330_000;

const styles = () => loadStyles('settings/reprocess');
const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;
const providers = () => h('a', { href: '#/settings/ai' }, 'Settings, AI');
const filed = () => api.get('/api/attributes').then((r) => r.filed);
const amount = (cost) => (cost.startsWith('less') ? cost : `about ${cost}`);
const capital = (text) => text.charAt(0).toUpperCase() + text.slice(1);
const seenWords = (n) => (n ? `The ${count(n)} you can see, and ${UNSEEN}.` : `${capital(UNSEEN)}.`);
// Every collection is no sight of its documents without the right to view them.
const seesAll = (ctx) => ctx.me().all_collections && ctx.can('view');
const changed = (detail) => dispatchEvent(new CustomEvent(EVENT, { detail }));

// A refusal comes as a code, which the error words as a sentence.
const code = (e) => e.message.toLowerCase();
const REFUSED = {
  no_key: 'No AI key works, so nothing was started.',
  already_running: 'This is already being gone through.',
  not_stored: 'What this was for has been removed or turned off, so nothing was started.',
  nothing: NOTHING,
  running: 'This is still running. Stop it first.',
  undone: 'This has been undone already.',
};
const refusal = (e) => REFUSED[code(e)] || e.message;

// Rounded up to two figures, as the server rounds what it would still send.
function tokens(n) {
  let step = 1;
  while (step * 100 <= n) step *= 10;
  return count(Math.ceil(n / step) * step);
}

const DAY = { day: 'It can take up to two days', usually_day: 'It is usually done within a day' };

// What an estimate says of the money, in words: never a figure that is not known.
function costWords(est) {
  if (est.rate === 'free') return [h('b', null, 'Costs nothing. '), 'Archive can tell from the files themselves, so no AI is needed.'];
  if (est.no_key) return ['Needs a working AI key. Set one up in ', providers(), '.'];
  const day = DAY[est.within];
  if (!est.known) {
    return [h('b', null, `The cost isn’t known: about ${tokens(est.tokens)} tokens. `),
      `Archive has no price for the model you use, and would send them on your own AI key.${day ? ` ${day}.` : ''}`];
  }
  const rate = day ? `, at the provider’s half price. ${day}` : '';
  return [h('b', null, capital(amount(est.cost))),
    est.unseen ? ` in all, including ${UNSEEN}. This is an estimate${rate}.` : ` on your own AI key. This is an estimate${rate}.`];
}

// The same beside a question: a short line, and what is said beneath it. changed: it is not what was agreed to.
function priced(est, { full, fill, changed: since, total }) {
  const empty = full && !est.documents && !est.nothing;
  const said = (line) => ({ stuck: true, lines: [line], more: '' });
  if (est.nothing) return said(NOTHING);
  if (empty) return said(fill ? `No document is waiting for ${fill}.` : 'No document is filed yet.');
  if (est.no_key && est.rate !== 'free') return said(['Needs a working AI key. Set one up in ', providers(), '.']);
  const day = DAY[est.within];
  const many = `about ${tokens(est.tokens)} tokens`;
  let price;
  let more;
  if (est.rate === 'free') {
    price = since ? 'it costs nothing now' : 'Costs nothing';
    more = 'Archive can tell from the files themselves, so no AI is needed.';
  } else if (!est.known) {
    price = since ? `it isn’t known: ${many}` : `The cost isn’t known: ${many}`;
    more = `Archive has no price for the model you use, and would send them on your own AI key.${day ? ` ${day}.` : ''}`;
  } else {
    price = since ? amount(est.cost) : capital(amount(est.cost));
    const whose = est.unseen ? `In all, including ${UNSEEN}` : 'On your own AI key';
    more = `${whose}. This is an estimate${day ? `, at the provider’s half price. ${day}` : ''}.`;
  }
  return {
    stuck: false,
    lines: [!full && seenWords(est.documents), full && fill && est.documents !== total && `${docs(est.documents)} without it.`, since ? `The cost has changed: ${price}. Start?` : `${price}.`].filter(Boolean),
    more: `${more} ${fill ? 'Only empty ones are filled.' : 'What the AI filled in before may change or be emptied.'} ${STAYS_ALL}`,
  };
}

const pricedNodes = ({ lines, more }) => [...lines.map((text) => h('p', null, text)), more && h('p', { class: 'rp-more' }, more)].filter(Boolean);
// room, where given, is the estimate whose words will likely stand here: drawn unseen from the stylesheet, so that
// its height is kept and no price is in the page before there is one.
const working = (room) => {
  const note = h('p', null, h('span', { class: 'spinner' }), ' Working out the cost…');
  if (!room) return note;
  const { lines, more } = priced({ rate: 'half', cost: '$0.00', known: true, within: 'day', documents: 100 }, room);
  return h('div', { class: 'rp-wait' }, note,
    h('div', { class: 'rp-room', 'aria-hidden': 'true' }, ...lines.map((text) => h('p', { 'data-room': String(text) })), h('p', { class: 'rp-more', 'data-room': more })));
};
const unworked = (e, again) => [h('p', null, `The cost couldn’t be worked out. ${refusal(e)}`), h('button', { type: 'button', class: 'btn small', onclick: again }, 'Try again')];

// On a button, only where a price is known.
const figure = (est) => (est && est.rate !== 'free' && est.known && est.cost ? ` · ${amount(est.cost)}` : '');

// One line for the estimates that ask the AI, which may take minutes, and one for the rest.
const lines = { asking: Promise.resolve(), counting: Promise.resolve() };
// One request at a time in a line. One that current() says has been overtaken is not sent, and answers null.
export function estimate(subjects, current = () => true) {
  const asks = byInstruction(subjects);
  const line = asks ? 'asking' : 'counting';
  const mine = lines[line].then(() => (current() ? api.post('/api/reprocess/estimate', { subjects }, { timeout: asks ? ASKING_LIMIT : ESTIMATE_LIMIT }) : null));
  lines[line] = mine.catch(() => {});
  return mine;
}

/* ---------- which documents ---------- */

let groups = 0;

// The two rows of "Which documents?". touched says what may change; onchange() follows every change of
// what chosen(), ready() and label() answer. An instruction's estimate costs money to work out, so it is
// asked for only once the filed ones are chosen.
export function which(ctx, { subjects, touched, onchange, filed: known }) {
  styles();
  const id = `whens-${++groups}`;
  const full = seesAll(ctx);
  let subs = [subjects].flat();
  let total = known;
  let est = null;
  let error = null;
  let asking = false;
  let picked = null;
  let turn = 0;

  const radio = (value, extra) => {
    const title = h('b', { id: `${id}-${value}-t` });
    const words = h('small', { id: `${id}-${value}-s` });
    const input = h('input', { type: 'radio', name: id, value, 'aria-labelledby': title.id, 'aria-describedby': words.id, checked: value === 'new' });
    const choose = () => { picked = value; if (value === 'old' && !est && !asking) look(); paint(); };
    input.addEventListener('change', choose);
    // Pressing the one that already stands checked changes nothing, but is a choice all the same.
    input.addEventListener('click', choose);
    return { input, title, words, el: h('label', { class: 'when' }, input, h('span', null, title, words, extra)) };
  };
  const fresh = radio('new');
  const again = h('button', { type: 'button', class: 'btn small when-again', hidden: true, onclick: () => { old.input.focus(); again.hidden = true; look(); paint(); } }, 'Try again');
  const old = radio('old');
  fresh.title.textContent = 'New ones';
  fresh.words.textContent = 'Used from the next document on.';
  const el = h('fieldset', { class: 'rp whens' }, h('legend', { class: 'label' }, 'Which documents?'), fresh.el, old.el, again);

  const unaskable = () => byInstruction(subs);
  const free = () => est?.rate === 'free';
  const blocked = () => Boolean(est && (est.nothing || (est.no_key && !free())));
  const none = () => full && (est ? !est.nothing && !est.documents : total === 0);
  const chosen = () => !none() && !blocked() && (picked === 'old' || (picked === null && free()));
  // What Archive tells from the files alone costs nothing, which makes the filed ones the choice once that is
  // known: a press before then would leave them out.
  const undecided = () => picked === null && asking && !none() && subs.every((s) => s.key === 'origin');

  function paint() {
    el.hidden = none();
    const n = est && !est.nothing ? est.documents : total;
    const unseen = !full;
    old.title.textContent = unseen ? 'Also those filed' : `Also the ${n === undefined ? 'documents' : count(n)} filed`;
    const lead = unseen && n !== undefined ? `${seenWords(n)} ` : '';
    old.words.replaceChildren(...[lead,
      est?.nothing ? NOTHING
        : est ? [costWords(est), est.no_key && !free() ? '' : ` ${free() || !touched ? '' : `${touched} `}${STAYS_ALL}`]
          : asking ? [h('span', { class: 'spinner' }), ' Working out the cost…']
            : error ? error
              : `Choose this to see what it would cost. ${STAYS_ALL}`].flat(Infinity).filter(Boolean));
    old.input.disabled = blocked();
    old.el.classList.toggle('off', blocked());
    old.input.checked = chosen();
    fresh.input.checked = !chosen();
    again.hidden = !error;
    onchange?.();
    if (picked === 'old') bring();
  }

  // What is agreed to has to be read: the words of the choice are brought clear of buttons that stick over
  // them. Not for somebody who types elsewhere, or has scrolled away.
  function bring() {
    const at = document.activeElement;
    if (!el.contains(at) && at.matches('input, textarea, select')) return;
    const box = old.el.getBoundingClientRect();
    if (box.top < innerHeight && box.bottom > 0) old.el.scrollIntoView({ block: 'nearest' });
  }

  async function look() {
    const mine = ++turn;
    est = null;
    error = null;
    asking = true;
    try {
      const got = await estimate(subs, () => mine === turn);
      if (mine !== turn || !got) return;
      est = got;
    } catch (e) {
      if (mine !== turn) return;
      error = `The cost couldn’t be worked out. ${refusal(e)}`;
    }
    asking = false;
    paint();
    if (picked === 'old') say(old.words.textContent);
  }

  const asked = () => !unaskable() || picked === 'old';
  if (asked()) look();
  if (total === undefined) filed().then((n) => { total = n; paint(); }, () => {});
  paint();

  return {
    el,
    chosen,
    // Whether a press may go ahead: with the filed ones chosen, only once their cost is on the screen.
    ready: () => (chosen() ? Boolean(est) : !undecided()),
    agreed: () => (chosen() && est ? est.agreed : ''),
    label: (verb) => (chosen() ? `${verb} and start${figure(est)}` : verb),
    // What is shown no longer holds, while the words are still being typed.
    hold() { turn += 1; est = null; error = null; asking = true; paint(); },
    refresh(next) {
      subs = [next ?? subs].flat();
      turn += 1;
      est = null;
      error = null;
      asking = false;
      if (asked()) look();
      paint();
    },
  };
}

/* ---------- the question ---------- */

// Shows what it would take and resolves with what was agreed, or '' where nothing is to start. With at, or
// for a cost that changed, it says the price in a line; at is the element it stands under.
function question(ctx, subjects, { title, desc, verb = 'Start', keep = 'Only new ones', fill, at, changed: since }) {
  styles();
  return new Promise((resolve) => {
    let agreed = '';
    let turn = 0;
    let est = null;
    const full = seesAll(ctx);
    const brief = Boolean(at || since);
    const place = at && h('span', { hidden: true });
    at?.after(place);
    const said = brief ? undefined : byInstruction(subjects) ? `${desc} ${PUT}` : desc;
    // The question opens over what was pressed, which stays in sight.
    const hold = motion.holder();
    const shown = dialog(ctx, { title, desc: said, at: place, onClose: () => { turn += 1; place?.remove(); resolve(agreed); } }, (close) => {
      const impact = h('div', { class: ['impact', 'rp', 'run-impact', brief && 'rp-brief'], role: 'status' });
      const go = h('button', { type: 'button', class: 'btn primary', disabled: true, onclick: () => { agreed = est.agreed; close(); } }, verb);
      const back = h('button', { type: 'button', class: 'btn', onclick: close }, keep);
      const look = async () => {
        const mine = ++turn;
        go.disabled = true;
        impact.replaceChildren(working(brief && { full, fill, changed: since }));
        let got;
        try {
          got = await estimate(subjects, () => mine === turn);
        } catch (e) {
          if (mine !== turn) return;
          impact.replaceChildren(...unworked(e, () => { back.focus(); look(); }));
          return;
        }
        if (!got || mine !== turn) return;
        est = got;
        const what = priced(est, { full, fill, changed: since });
        const lines = brief || what.stuck ? pricedNodes(what)
          : [!full && seenWords(est.documents), full && fill && `${docs(est.documents)} without it.`, costWords(est)].filter(Boolean).map((text) => h('p', null, text));
        impact.replaceChildren(...lines);
        go.hidden = what.stuck;
        go.disabled = what.stuck;
        go.textContent = brief ? verb : `${verb}${figure(est)}`;
      };
      look();
      return { body: [impact], foot: [back, go] };
    });
    shown.panel.classList.add('rp-q');
    hold();
  });
}

// "Check the 218 documents already filed?", or with a fill, the same asked of the attribute called name.
export async function ask(ctx, subject, { name, at } = {}) {
  const subjects = [subject].flat();
  const fill = subjects.every((s) => s.way === 'fill') && name;
  const full = seesAll(ctx);
  const n = full ? await filed().catch(() => undefined) : undefined;
  const who = subjects.every((s) => s.key === 'origin') ? 'Archive' : 'The AI';
  const agreed = await question(ctx, subjects, fill ? {
    title: `Fill in ${name} on older documents?`,
    desc: `${who} goes through the documents already filed that don’t have it, in the background. Nothing else on them changes. ${STAYS}`,
    verb: 'Fill in', keep: 'Cancel', fill: name, at,
  } : {
    title: n === undefined ? 'Check the documents already filed?' : `Check the ${docs(n)} already filed?`,
    desc: `The AI looks at each one for this change only, in the background, and changes only what it affects. ${STAYS}`,
    at, keep: at ? 'Cancel' : undefined,
  });
  return agreed ? start(ctx, subjects, agreed, { at }) : null;
}

// Starts what was agreed, and answers the runs, or null where nothing started. An estimate that no
// longer holds is worked out again, shown and asked about, under at where that is given.
export async function start(ctx, subjects, agreed, { at } = {}) {
  let token = agreed;
  while (token) {
    try {
      const { runs } = await api.post('/api/reprocess', { subjects, agreed: token });
      for (const s of subjects) dismiss(s.key || 'rules');
      changed({ show: runs.map((r) => r.id) });
      return runs;
    } catch (e) {
      if (code(e) !== 'estimate_changed') {
        ctx.toast(refusal(e), { kind: 'bad' });
        changed();
        return null;
      }
      token = await question(ctx, subjects, { title: 'Nothing was started', keep: 'Don’t start', changed: true, at });
    }
  }
  return null;
}

/* ---------- the offer after a change ---------- */

// The offers still standing, by what they are about, on whichever page made them.
const offers = new Map();
export function dismiss(key) {
  offers.get(key)?.close();
  offers.delete(key);
}

// The offer in the page, under at. An attribute's cost is counted at once. An instruction's asks the AI a paid
// question, so it is worked out only on the press.
function offerAt(ctx, subjects, { key, at, text, n, name }) {
  const full = seesAll(ctx);
  const fill = subjects.every((s) => s.way === 'fill') && name;
  const asks = byInstruction(subjects);
  const many = full && n !== undefined ? `${count(n)} ` : '';
  const check = `Check ${many ? 'the ' : ''}${many}filed ${n === 1 && many ? 'one' : 'ones'} too`;
  const wording = fill ? `Fill in the ${many}filed ${n === 1 && many ? 'one' : 'ones'} too?` : `${check}?`;
  // An instruction's offer has no cost to keep room for.
  const cost = h('div', { class: asks ? 'rp-cost rp-none' : 'rp-cost', role: 'status' });
  const box = h('div', { class: 'rp offer rp-offer', role: 'group', 'aria-label': text },
    h('p', null, h('b', null, `${text}.`), ' ', wording), cost);
  // Never twice for one press: the first answer takes the box away.
  const leave = (moving) => {
    const held = box.contains(document.activeElement) || document.activeElement === document.body;
    if (moving) motion.close(box, () => box.remove());
    else box.remove();
    if (held && at.isConnected) at.focus({ preventScroll: true });
  };
  let est;
  const go = h('button', {
    type: 'button', class: 'btn small primary', disabled: !asks,
    onclick: async () => {
      if (go.disabled) return;
      go.disabled = true;
      box.hidden = true;
      if (asks) await ask(ctx, subjects, { name, at: box });
      else await start(ctx, subjects, est.agreed, { at: box });
      box.hidden = false;
      leave();
    },
  }, asks ? check : fill ? 'Fill in' : 'Check them');
  const no = h('button', { type: 'button', class: 'btn small ghost', onclick: () => leave(true) }, 'No need');
  box.append(h('div', { class: 'acts' }, go, no));
  const put = () => { dismiss(key); at.after(box); };
  let opened;
  if (offers.get(key)?.stands?.()) {
    // In the place of one that stands there is nothing to open, and what was pressed stays where it is.
    const hold = motion.holder();
    put();
    hold();
    opened = Promise.resolve();
  } else opened = motion.open(box, put);

  const look = async () => {
    cost.replaceChildren(working({ full, fill, total: 100 }));
    go.disabled = true;
    let got;
    try {
      got = await estimate(subjects, () => box.isConnected);
    } catch (e) {
      cost.replaceChildren(...unworked(e, look));
      return;
    }
    if (!got) return;
    est = got;
    // The question already names how many are filed.
    const what = priced(est, { full, fill, total: n });
    cost.replaceChildren(...pricedNodes(what));
    go.hidden = what.stuck;
    go.disabled = what.stuck;
  };
  if (!asks) look();
  opened.then(() => box.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' }));
  return { close: leave, stands: () => box.getClientRects().length > 0 };
}

// A word in passing after a save, which costs one press to take up and none to leave. With at, it stands
// under that element instead of as a message.
export async function offer(ctx, { subject, documents, text = 'Saved for new documents', label, name, at }) {
  styles();
  const subjects = [subject].flat();
  const full = seesAll(ctx);
  const n = documents ?? await filed().catch(() => undefined);
  // With nothing filed there is nothing to offer, and a panel has said "Saved" itself.
  if (full && n === 0) { if (!at) ctx.toast(text, { kind: 'ok' }); return; }
  const key = subjects[0].key || 'rules';
  if (at) await released();
  if (at) { offers.set(key, offerAt(ctx, subjects, { key, at, text, n, name })); return; }
  dismiss(key);
  const check = !full || n === undefined ? 'Check filed ones too' : `Check the ${count(n)} filed ${n === 1 ? 'one' : 'ones'} too`;
  offers.set(key, ctx.toast(text, { kind: 'ok', sticky: true, dismiss: () => {}, action: { label: label || check, fn: () => { ask(ctx, subjects, { name }); } } }));
  // Its button's words are long, so a phone puts it under the message; the message box is the newest there is.
  [...document.querySelectorAll('.toasts > .toast.running:not(.tray, .leaving)')].at(-1)?.classList.add('rp', 'to-check');
}

/* ---------- the runs ---------- */

// Kept for each person, so that one closing a row does not hide its Carry on from the next.
function closed(who) {
  try { return new Set(JSON.parse(localStorage.getItem(`${CLOSED}-${who}`)) || []); } catch { return new Set(); }
}
function keep(who, ids) {
  try { localStorage.setItem(`${CLOSED}-${who}`, JSON.stringify([...ids].slice(-200))); } catch { /* shown again after a reload */ }
}

// An instruction is called by its heading, or else by its first words.
function nameOf(run) {
  if (run.key) return run.name;
  const [, head] = NAMED.exec(run.name) || [];
  if (head) return head;
  return run.name.length > 40 ? `${run.name.slice(0, 40).trimEnd()}…` : run.name.replace(/[.!?]+$/, '');
}

const join = (...parts) => parts.filter(Boolean).join(' ');
// What Carry on or Try those again would send, where it can't be said in money.
const restTokens = (run, verb) => (!run.known && run.rest ? `${verb} would send about ${run.rest} more.` : '');
export const restPress = (label, run) => (run.known && run.rest ? `${label} · ${amount(run.rest)}` : label);
const takeable = (run) => !run.undone && (run.can.includes('carry_on') || run.can.includes('retry'));

// Stop, carry on or try again: path is the run's own, and a refusal is said.
export async function takeUp(ctx, id, path, body) {
  try {
    await api.post(`/api/reprocess/${id}/${path}`, body);
    return true;
  } catch (e) {
    ctx.toast(e.status === 409 && !REFUSED[code(e)] ? 'This has changed since. Look at it again.' : refusal(e), { kind: 'bad' });
    return false;
  }
}

// The words of one row: its title, its line, what stands under its bar, and whether it came to its end.
function words(run, extra) {
  const name = nameOf(run);
  const paid = run.rate !== 'free';
  const unseen = run.unseen;
  const of = unseen ? `the ${docs(run.documents)} you can see` : count(run.documents);
  const through = `${count(run.done)} of ${of}`;
  const cost = paid && run.known && run.cost;
  const soFar = cost ? `It cost ${amount(run.cost)} so far.` : '';
  const charged = paid ? 'Work already sent may still be charged.' : '';
  // With none in sight, a count of none would read as nothing to do.
  const none = unseen && !run.documents;
  const goneThrough = `${none ? `${capital(UNSEEN)}.` : `${through} gone through, ${count(run.changed)} changed.`} What was done stays.`;
  const stays = join(goneThrough, soFar, charged);
  const stopped = `Stopped: ${name}`;
  const rest = restTokens(run, 'Carrying on');
  const several = run.rules.length > 1 && !run.key;
  const subject = run.key ? null : `${several ? 'These instructions were' : 'This instruction was'}`;

  if (run.undone) {
    // The run does not say what was left because it had changed since, so a count is given only where this page saw the undo.
    const back = extra.undone;
    const before = !back ? 'What had not changed since is as before.'
      : `${unseen ? `${docs(back)} you can see are` : `${docs(back)} ${back === 1 ? 'is' : 'are'}`} as before.`;
    return { title: `Undone: ${name}`, line: `${before} New documents still follow it.` };
  }
  if (run.state === 'running') {
    const so = cost ? ` · ${amount(run.cost)} so far` : '';
    const sofar = !unseen ? through : none ? capital(UNSEEN) : `${through}, and ${UNSEEN}`;
    const time = !paid ? 'This takes a few minutes, and you can leave this page.'
      : run.within === 'day' ? 'It can take up to two days, and you can leave this page.'
        : run.within === 'usually_day' ? 'This is usually done within a day, and you can leave this page.' : 'You can leave this page.';
    const resting = {
      key: 'Waiting: the AI key doesn’t work.',
      billing: `Waiting: the AI account ${unpaid().is}. ${unpaid().fix}, and it goes on by itself.`,
      down: 'Waiting: your provider can’t be reached. It goes on by itself.',
      other: 'Waiting for another reprocessing to finish. It goes on by itself.',
    }[run.resting];
    return {
      title: run.way === 'redo' ? `Checking filed documents: ${name}` : `Filling in ${name}`,
      line: join(`${sofar}${so}.`, resting),
      hint: time,
      ai: run.resting === 'key' || run.resting === 'billing',
    };
  }
  switch (run.why) {
    case 'rule_changed': {
      const what = run.key ? `The rule of ${name} was changed` : `${subject} changed`;
      return { title: stopped, line: join(`${what} while it ran, so it stopped.`, stays), check: true };
    }
    case 'rule_deleted':
    case 'rule_off': {
      const how = run.why === 'rule_off' ? 'turned off' : 'deleted';
      const what = run.key ? `${name} was ${how}` : `${subject} ${how}`;
      return { title: stopped, line: join(`${what} while it ran, so it stopped.`, stays) };
    }
    case 'no_half_price':
      return { title: stopped, line: 'Your provider doesn’t offer the half price for this model. Nothing more was sent.', check: true };
    case 'model_gone':
      return { title: stopped, line: 'The AI model it ran on is no longer available.', check: true };
    case 'over_estimate': {
      const more = run.known && run.rest ? `, and the rest would cost ${amount(run.rest)}.` : '.';
      return {
        title: stopped,
        line: join('It costs more than estimated.', none ? `${capital(UNSEEN)}.` : `${through} gone through.`, cost ? `It cost ${amount(run.cost)} so far${more}` : '', !run.known && run.rest ? `The rest would send about ${run.rest}.` : ''),
      };
    }
    default:
      if (run.state !== 'ended' || run.why) return { title: stopped, line: join(stays, rest) };
  }

  // Done.
  const spent = cost ? `It cost ${amount(run.cost)}.` : '';
  // A retry with none unanswered in sight is for documents out of it.
  const hidden = unseen && run.can.includes('retry') ? 'Some in collections you can’t see got no answer.' : '';
  const noAnswer = run.unanswered ? `${count(run.unanswered)} got no answer.` : hidden;
  const again = join(noAnswer, spent, restTokens(run, 'Trying those again'));
  if (run.unanswered && run.unanswered === run.documents && !run.changed) {
    const why = { key: 'The AI key doesn’t work.', billing: `The AI account ${unpaid().is}. ${unpaid().fix}.`, down: 'Your provider couldn’t be reached.' }[run.resting];
    return { title: 'No document got an answer.', line: join(why, restTokens(run, 'Trying those again')) };
  }
  if (none) return { done: true, title: `Finished: ${name}`, line: join(`${capital(UNSEEN)}.`, again) };
  if (run.way !== 'redo') {
    const filled = run.together.length ? Math.max(0, run.done - run.empty - run.unanswered) : run.changed;
    if (!filled && run.empty && run.empty === run.done - run.unanswered) {
      const looked = run.empty === 1 ? 'document' : docs(run.empty);
      return { done: true, title: `Nothing for ${name} was found in the ${looked}${unseen ? ' you can see' : ''}`, line: again };
    }
    const on = docs(filled);
    return {
      done: true,
      title: unseen ? `${name} is filled in on ${on} you can see, and ${UNSEEN}` : `${name} is filled in on ${on}`,
      line: join(run.empty ? `On the other ${count(run.empty)} it found none, so they stay empty.` : '', again),
    };
  }
  const stayed = run.documents - run.changed - run.unanswered;
  return {
    done: true,
    title: `Checked filed documents: ${name}`,
    line: join(`${count(run.changed)} of ${of} changed.`, stayed > 0 ? `The other ${count(stayed)} stayed as they were.` : '', again),
  };
}

// The live rows, newest first, for one attribute or for all. onEdit(run) names what to check after an
// instruction was changed under a run; onChange(runs) follows every look.
export function strips(ctx, { key, except, onEdit, onChange } = {}) {
  styles();
  const el = h('div', { class: 'rp rp-jobs', hidden: true });
  let runs = [];
  let timer;
  let asked = 0;
  let gone = false;
  let drawn = '';
  let states = null;
  // Runs just started, whose first row is to be brought into sight.
  let wanted = [];
  // Rows whose instructions the screen has not read yet.
  let unread = [];
  let again;
  // How many an undo put back, which the run's own count does not tell.
  const undone = new Map();

  const act = async (run, path, body) => {
    await takeUp(ctx, run.id, path, body);
    await load();
  };

  const subjectOf = (run) => {
    if (run.why === 'rule_changed') return run.key ? { key: run.key, way: 'redo' } : onEdit?.(run);
    return run.key ? { key: run.key, way: run.way === 'redo' ? 'redo' : 'fill' } : { rules: run.rules };
  };

  const row = (run, newest) => {
    const w = words(run, { undone: undone.get(run.id) });
    const button = (k, label, fn, cls = '') => h('button', { type: 'button', class: ['btn', 'small', cls], 'data-k': `${run.id}-${k}`, onclick: (e) => busy(e.currentTarget, fn) }, label);
    const running = run.state === 'running' && !run.undone;
    const acts = [];
    let close;
    if (running) {
      if (run.can.includes('stop')) acts.push(button('stop', 'Stop', () => act(run, 'stop'), 'ghost'));
      if (w.ai) acts.push(h('a', { class: 'btn small', href: '#/settings/ai', 'data-k': `${run.id}-ai` }, 'Look at the AI'));
    } else {
      if (!run.undone && run.can.includes('carry_on')) acts.push(button('on', restPress('Carry on', run), () => act(run, 'carry-on', { rest: run.rest })));
      if (!run.undone && run.can.includes('retry')) acts.push(button('again', restPress('Try those again', run), () => act(run, 'retry', { rest: run.rest }), 'ghost'));
      // What it changed may all be out of sight, where the list still has its Undo.
      if ((run.changed > 0 || run.can.includes('undo')) && !run.undone) acts.push(button('see', 'See what changed', () => changes(ctx, run.id)));
      // On the attribute's page only the newest run speaks for how things stand now.
      const subject = w.check && !run.undone && (!key || newest) ? subjectOf(run) : null;
      // The screen may not have read its instructions yet, and says so with undefined.
      if (subject === undefined && onEdit) unread.push(run);
      // The question stands under the rows as a whole, which a later look draws anew.
      // Read again at the press: the instruction may have been changed since the row was drawn.
      const press = () => {
        const now = subjectOf(run);
        if (now) ask(ctx, now, { name: run.name, at: el });
        else ctx.toast('That instruction has been changed or taken off since.');
      };
      if (subject) acts.push(button('check', seesAll(ctx) ? `Check the ${count(run.documents)} filed ones too` : 'Check filed ones too', press));
      // The attribute's page goes on offering what can still be taken up, so its row has nothing to close.
      const who = ctx.me().user.id;
      if (!key || !takeable(run)) close = h('button', { type: 'button', class: 'round rp-close', 'data-k': `${run.id}-close`, 'aria-label': `Close: ${w.title}`, title: 'Close', onclick: () => { keep(who, closed(who).add(run.id)); draw(); onChange?.(runs); } }, icon('close', 's'));
    }
    return {
      title: w.title,
      el: h('div', { class: ['offer', 'job', 'rp-job', running ? 'running' : w.done ? 'done' : 'stopped'], 'data-run': run.id },
        h('div', { class: 'rp-head' }, h('p', null, h('b', null, w.title), ' ', h('span', null, w.line)), close),
        running && h('div', { class: 'bar-line', role: 'progressbar', 'aria-label': w.title, 'aria-valuemin': '0', 'aria-valuemax': run.documents, 'aria-valuenow': run.done },
          h('i', { style: { width: `${run.documents ? (100 * run.done) / run.documents : 0}%` } })),
        running && h('p', { class: 'rp-more' }, w.hint),
        acts.length > 0 && h('div', { class: 'acts' }, acts)),
    };
  };

  function draw() {
    const who = ctx.me().user.id;
    const hidden = closed(who);
    // One that goes again, carried on from elsewhere, is news again.
    if (runs.filter((r) => r.state === 'running').map((r) => hidden.delete(r.id)).includes(true)) keep(who, hidden);
    const live = runs.filter((r) => r.why !== 'replaced');
    const going = (r) => r.state === 'running' || (!r.undone && r.can.includes('carry_on'));
    // With all attributes' runs together, of the ended ones only the press that ended last: the rest are in Activity.
    const newest = !key && live.filter((r) => !going(r)).sort((a, b) => b.ended_at.localeCompare(a.ended_at))[0];
    const listed = key ? live : live.filter((r) => going(r) || r.id === newest.id || newest.together.includes(r.id));
    const shown = listed.filter((r) => !(r.key && r.key === except?.())).filter((r) => !hidden.has(r.id) || (key && takeable(r)));
    const next = JSON.stringify([shown, [...undone]]);
    if (next === drawn) return;
    drawn = next;
    const at = el.contains(document.activeElement) ? document.activeElement.dataset.k : null;
    unread = [];
    const rows = shown.map((r, i) => [r, row(r, i === 0)]);
    clearTimeout(again);
    if (unread.length && !gone) again = setTimeout(lookAgain, 100);
    el.hidden = !rows.length;
    el.replaceChildren(...rows.map(([, x]) => x.el));
    // A change of state is told; the counts moving under it are not.
    const now = new Map(rows.map(([r, x]) => [r.id, `${r.state} ${r.why} ${r.resting} ${r.undone} ${x.title}`]));
    if (states) {
      const moved = rows.find(([r]) => states.get(r.id) !== now.get(r.id));
      if (moved) say(moved[1].title);
    }
    states = now;
    if (at) (el.querySelector(`[data-k="${at}"]`) || el.querySelector(`[data-run="${at.split('-')[0]}"] button`) || el.querySelector('button'))?.focus({ preventScroll: true });
  }

  // Drawn again only once there is something to add: a row replaced meanwhile takes no press.
  function lookAgain() {
    if (unread.every((run) => subjectOf(run) === undefined)) { again = setTimeout(lookAgain, 100); return; }
    drawn = '';
    draw();
  }

  // The row and not the list: the middle of a long one is older rows, and the middle of the screen is clear of the bars.
  function reveal() {
    const found = wanted.map((id) => el.querySelector(`[data-run="${id}"]`)).find(Boolean);
    if (!found) return;
    wanted = [];
    found.scrollIntoView({ block: 'center', behavior: 'instant' });
  }

  const wait = () => {
    clearTimeout(timer);
    if (!gone && !document.hidden && runs.some((r) => r.state === 'running')) timer = setTimeout(load, POLL);
  };
  async function load() {
    const mine = ++asked;
    try {
      const got = (await api.get('/api/reprocess')).runs;
      if (got.some((r) => r.resting === 'billing')) await readUnpaid();
      if (mine !== asked || gone) return;
      runs = key ? got.filter((r) => r.key === key) : got;
      draw();
      reveal();
      onChange?.(runs);
    } catch (e) {
      // Whoever is refused now will be refused again.
      if (e.status === 403) return;
      // What was read stays, and the next look tries again.
    }
    wait();
  }

  const heard = async (e) => {
    if (e.detail?.undone) e.detail.undone.ids.forEach((id) => undone.set(id, e.detail.undone.count));
    if (e.detail?.show) wanted = e.detail.show;
    await load();
  };
  const seen = () => { if (document.hidden) clearTimeout(timer); else load(); };
  addEventListener(EVENT, heard);
  document.addEventListener('visibilitychange', seen);
  addCleanup(() => {
    gone = true;
    clearTimeout(timer);
    clearTimeout(again);
    removeEventListener(EVENT, heard);
    document.removeEventListener('visibilitychange', seen);
  });
  load();
  // Drawn anew once a detail's own page, which shows its runs itself, is turned to or away from.
  el.look = () => { drawn = ''; draw(); };
  return el;
}

/* ---------- what changed ---------- */

// As Activity says what came back. A document with one detail changed since is both put back and left.
function said(out) {
  const skipped = out.skipped.filter((s) => s.why !== 'already restored');
  const since = skipped.filter((s) => s.why === 'a later change replaced this one').length;
  const other = skipped.length - since;
  return [
    out.count ? `Put back ${docs(out.count)}${out.unseen ? `, and ${UNSEEN}` : ''}` : `Nothing ${out.unseen ? 'you can see ' : ''}was put back`,
    since && (since === 1 ? '1 has a later change, which stays' : `${since} have later changes, which stay`),
    other && `${other} could not be put back in full`,
  ].filter(Boolean).join('. ');
}

const value = (text) => (text ? text : h('span', { class: 't3' }, 'empty'));
// What a run was about, as the list in a panel heads it.
const about = (run) => (run.key ? `${run.way === 'redo' ? 'Checked' : 'Filling in'} ${nameOf(run)}` : `Checked for “${nameOf(run)}”`);
const changedDocument = (doc) => h('li', null, h('b', null, h('a', { href: `#/doc/${doc.id}` }, doc.title || 'Untitled')), doc.changes.map((c) => h('div', null,
  h('span', { class: 't3 rp-detail' }, `${c.detail}: `), h('span', { class: 'vh' }, 'was '), c.before ? h('s', null, c.before) : value(''),
  h('span', { 'aria-hidden': 'true' }, ' → '), h('span', { class: 'vh' }, ', now '), h('span', { class: 'rp-after' }, value(c.after)))));

// "What changed" by a run and those of the same press, with the one Undo for all of them. all lists
// every document, as Activity does; else the first few.
export async function changes(ctx, id, { all = false, onUndone } = {}) {
  await styles();
  const page = (after) => api.get(`/api/reprocess/${id}/changes?limit=${all ? 50 : 5}${after ? `&after=${encodeURIComponent(after)}` : ''}`);
  let runs;
  let first;
  try {
    [{ runs }, first] = await Promise.all([api.get('/api/reprocess'), page()]);
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
    return;
  }
  const run = runs.find((r) => r.id === id);
  const batch = run ? [run, ...runs.filter((r) => run.together.includes(r.id))] : [];
  const total = Math.max(0, ...batch.map((r) => (r.state === 'ended' ? r.documents : r.done)));
  const none = first.unseen && !first.changed;
  const counted = total ? `${count(first.changed)} of ${count(total)} changed` : `${docs(first.changed)} changed`;
  // The Undo's question goes with the list it stands in.
  let asked;
  const shownIn = dialog(ctx, { title: none ? 'What changed' : counted, desc: batch.map(nameOf).join(' · '), wide: true, onClose: () => asked?.close() }, (close) => {
    // Where all of it is about one detail, a panel need not name it on every line.
    const list = h('ul', { class: ['rp', 'changes', batch.length === 1 && run.key && 'rp-one'] }, first.documents.map(changedDocument));
    let { next } = first;
    let shown = first.documents.length;
    const more = all && h('button', {
      type: 'button', class: 'btn small', hidden: !next,
      onclick: (e) => busy(e.currentTarget, async () => {
        try {
          const got = await page(next);
          next = got.next;
          shown += got.documents.length;
          const rows = got.documents.map(changedDocument);
          list.append(...rows);
          more.hidden = !next;
          if (rows.length) { rows[0].tabIndex = -1; rows[0].focus(); }
        } catch (err) {
          ctx.toast(err.message, { kind: 'bad' });
        }
      }),
    }, 'Show more');
    const rest = first.changed - shown;
    // In a panel the Undo asks first, where it stands. It asks the panel, so that Esc and a phone's Back answer it
    // and not the list: in the panel's second place, as a question in the first would take the list away.
    const askFirst = () => {
      let el;
      const restore = () => {
        el.remove();
        undo.hidden = false;
        undo.focus();
      };
      const answer = () => { asked.close(); restore(); };
      const keepIt = h('button', { type: 'button', class: 'btn small', onclick: answer }, 'Cancel');
      const yes = h('button', { type: 'button', class: 'btn small danger', onclick: () => { answer(); busy(undo, takeBack); } }, 'Undo all');
      asked = ctx.sheet([h('p', null, 'Every one of these goes back. What you changed yourself since stays.'), h('div', { class: 'acts' }, yes, keepIt)],
        { label: 'Undo all', foot: true, onClose: () => { if (el) restore(); } });
      el = asked.panel;
      // The place it was given stays empty: the question stands where its button did.
      el.parentElement.hidden = true;
      el.classList.add('rp-sure');
      undo.hidden = true;
      undo.before(el);
      keepIt.focus();
    };
    const takeBack = async () => {
      try {
        const out = await api.post(`/api/reprocess/${id}/undo`);
        close();
        ctx.toast(said(out), { kind: 'ok' });
        const whole = out.skipped.every((s) => s.why === 'already restored');
        changed({ undone: { ids: batch.map((r) => r.id), count: whole ? out.count : undefined } });
        onUndone?.(out);
      } catch (e) {
        if (e.status === 403) { undo.replaceWith(h('span', { class: 'undo-all t2' }, 'Some documents are not yours to change')); return; }
        ctx.toast(refusal(e), { kind: 'bad' });
        changed();
      }
    };
    const undo = run?.can.includes('undo') && h('button', {
      type: 'button', class: 'btn undo-all',
      onclick: () => (undo.closest('.asked') ? askFirst() : busy(undo, takeBack)),
    }, icon('undo', 's'), 'Undo all');
    return {
      body: [first.documents.length ? list : h('p', { class: 'hint' }, none ? 'Nothing you can see changed.' : 'Nothing changed.'), more,
        !all && rest > 0 && h('p', { class: 'hint' }, `And ${count(rest)} more. All of them are in Activity, where you can undo this for 30 days.`),
        first.unseen && h('p', { class: 'hint' }, 'There may be more in collections you can’t see.')],
      foot: [undo, !all && h('a', { class: 'btn', href: '#/activity', onclick: () => close() }, 'Open in Activity'),
        h('button', { type: 'button', class: 'btn primary run-done', onclick: close }, 'Done')].filter(Boolean),
    };
  });
  const foot = shownIn.panel.querySelector('.panel-foot');
  foot.classList.add('rp-foot');
  if (!shownIn.panel.matches('.asked')) return;
  // In a panel it is a page of the side it stands in, with a way back.
  const sheet = shownIn.panel;
  sheet.classList.add('rp-page');
  sheet.setAttribute('aria-label', 'What changed');
  sheet.querySelector('.panel-head h2').textContent = 'What changed';
  sheet.querySelector('.desc').textContent = [batch.map(about).join(' · '), !none && counted].filter(Boolean).join(' · ');
  const turned = sheet.parentElement.previousElementSibling?.querySelector('.go-back');
  const way = h('button', { type: 'button', class: 'go-back', onclick: () => shownIn.close() }, icon('chevron-left', 's'), turned ? 'Back' : 'All details');
  sheet.querySelector('.panel-head').prepend(way);
  way.focus({ preventScroll: true });
}
