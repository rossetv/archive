// The inside of an open panel, and what each area gets as `p` in panel.fill(p, arg).
//
// Nothing drawn on the body shows before fill() has resolved, so it resolves once all is there that opens with the panel:
// what is known to be slow is not awaited, and comes later into a place of its final size.
//
//   body, extra        where the area draws; the place beside the title. Two sides: .two with .thing and .side
//   ctx                the app's, but its sheet() asks inside the panel: use it for dialog(), confirmDialog()
//                      and askLeave(). `at` in their options is the element whose place the question takes; without
//                      it, it takes the place of the side. One asked inside data-stays
//                      stands over both sides, and no page turned to or back from closes it
//   data               what the tile was last drawn from, if it has come: for a first look while fill() reads
//   open, name         whether the panel is still there, to ask after waiting; the title
//   turn(label, build) turns the side marked .side to a page: build(page) returns what stands on it, or draws on page.
//                      label is what its way back says. Resolves to the page, or null if the person stays to finish
//   back()             turns back, asking first where something typed on the page is not saved. Resolves to whether it did
//   at(hash)           rewrites the address, never a new step in history. Turning back undoes it for a page
//   go(area, arg)      puts another panel in this one's place; arg is the rest of its address, such as '5' or 'in-3'
//   close()            closes it, asking first where something typed is not saved
//   closing            it is on its way out: what is drawn now goes with it, unread
//   words(field, resource, change, after)   saves what is typed in field when it is left or on Enter:
//                      change(copy, text), and after(answer) once it is saved, for what else shows the same words
//   clean(where)       what was typed is dealt with, in one element or everywhere
//   dirty(fn)          fn() says whether something else would be lost, for as long as the page it is said on stands
//   saved()            shows and says "Saved". saveNow() and the like do it themselves
//   changed(...areas)  has those tiles, the Log's and the line at the top read anew
//   refuse(text, at)   a reason in red beside the element at; '' takes it away
//   onClose(fn)        runs once, when the panel closes or is filled anew. addCleanup() of ui.js does the same
//   settle(field), saving(), sending(), unsaved(), pressed, focus(el)   are for save.js
//
// Unsaved work is counted here and not in the areas: what is typed or chosen in a field, and in a switch, tick or
// row of choices, counts until it is put back or gone, but for searches, files, and what carries data-now because it
// saves by itself. Buttons that only choose what is shown do not count.
import { h } from '../dom.js';
import { ApiError } from '../api.js';
import { icon } from '../icons.js';
import { replace } from '../router.js';
import { cover, uncovered } from '../steps.js';
import { closed, initialFocus, join, onEnter } from '../sheet.js';
import { addCleanup, destroy as cleanUp, holdHere, say, sentence } from './ui.js';
import { fit, phone } from './grow.js';
import { drawnAnew, leaveQuestion, words as keepWords } from './save.js';

const SLOW_MS = 333; // a save quicker than this is not told of
const SAVED_MS = 1600;
export const GRANT_MS = 1000; // for the step back that follows a yes
const WAIT_MS = 3000; // for a save on its way, before leaving asks

const FIELDS = 'input, select, textarea';
const PRESSED = '[role="switch"], [role="checkbox"], .seg';
const FOCUSABLE = 'button, input, select, textarea, summary, a[href], [tabindex="0"]';

const after = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });

function valueOf(el) {
  if (el.matches('.seg')) return String([...el.children].findIndex((b) => b.getAttribute('aria-pressed') === 'true'));
  if (el.matches('button')) return el.getAttribute('aria-checked');
  if (el.matches('[type="checkbox"], [type="radio"]')) return String(el.checked);
  return el.value;
}
const TYPED = 'textarea, input:not([type="checkbox"], [type="radio"], [type="range"])';
const startOf = (el) => {
  if (el.matches('[type="checkbox"], [type="radio"]')) return String(el.defaultChecked);
  if (el.matches('select')) return String([...el.options].find((o) => o.defaultSelected)?.value ?? el.options[0]?.value);
  return el.matches('input, textarea') ? el.defaultValue : valueOf(el);
};
const counted = (target) => {
  const el = target.closest?.(FIELDS) || target.closest?.(PRESSED);
  return el && !el.closest('[data-now]') && !el.matches('[type="search"], [type="file"]') ? el : null;
};

// The panel on show, whose questions a phone's Back answers.
let top = null;
join({ open: () => Boolean(top?.asking()), back: () => top?.stay() });

// Whether a menu or a dialog lies over the panel: it has the keyboard then.
const covered = () => Boolean(document.querySelector('.menu, .overlay, dialog[open]'));
let owed = null; // what in the panel gets the keyboard once nothing does: { el, how }
function giveFocus(el, how = { preventScroll: true }) {
  // One not shown yet cannot take it: what its filling chose waits for arrive().
  if (top?.shell.classList.contains('unseen') && top.shell.contains(el)) { top.chosen = el; return; }
  if (!covered()) { el.focus(how); return; }
  const waiting = owed;
  owed = { el, how };
  if (waiting) return;
  new MutationObserver((changes, observer) => {
    if (covered()) return;
    observer.disconnect();
    const to = owed;
    owed = null;
    if (top) (top.shell.contains(to.el) ? to.el : top.title).focus(to.how);
  }).observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['class', 'open'] });
}

// host: { area, name, ctx, spec() the area's `panel`, ready() resolves once its module and styles are there, data(),
// close(), go(area, arg), follow(href, p), changed(areas), plain() the area's own address, folding() a step of history
// on its way, arg(hash) what of the area an address names }.
export function makePanel(host) {
  const { ctx } = host;
  let gone = false;
  let closing = false; // on its way out, though open until the step back through history has landed
  const spec =(key) => { const v = host.spec()[key]; return typeof v === 'function' ? v() : v; };

  /* ---------- the frame ---------- */

  const title = h('h2', { id: 'panel-title', tabindex: '-1' });
  const sub = h('p');
  let extra = h('div', { class: 'head-extra' });
  // Its words stand there unseen from the start, so that nothing beside it moves when they show.
  const mark = h('span', { class: 'saved-mark', 'aria-hidden': 'true' }, icon('check', 's'), 'Saved');
  const newBody = () => h('div', { class: 'body spage' });
  let body = newBody();
  const head = h('header', { class: 'panel-top' }, h('div', { class: 'heading' }, title, sub), extra, mark,
    h('button', { type: 'button', class: 'round close', 'aria-label': 'Close', title: 'Close', onclick: () => p.close() }, icon('close', 's')));
  const face = h('div', { class: 'content' }, head, body);
  const shell = h('section', { class: `spanel p-${host.area}`, role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'panel-title' }, face);
  const scrim = h('div', { class: 'sb-scrim', onclick: () => p.close() });
  const name = () => {
    title.textContent = spec('title') || host.name;
    sub.textContent = spec('sub') || '';
    sub.hidden = !sub.textContent;
  };

  /* ---------- what is typed and not saved ---------- */

  const starts = new Map(); // a field's value before it was touched
  const touched = new Set();
  const kept = new Set(); // the fields of p.words()
  const others = new Set(); // the functions of p.dirty()
  const onWay = new Map(); // a form's save on its way, by the form

  const note = (e) => {
    const el = counted(e.target);
    if (el && !starts.has(el)) starts.set(el, valueOf(el));
  };
  const touch = (e) => {
    const el = counted(e.target);
    if (!el) return;
    if (!starts.has(el)) starts.set(el, startOf(el));
    touched.add(el);
  };
  // A button says what it chose only once its own handler has run, so its value before is noted on the way down.
  let last = null;
  shell.addEventListener('click', (e) => {
    note(e);
    const el = e.target.closest?.('button, a[href]');
    if (el) last = el;
    if (e.target.closest?.(PRESSED)) touch(e);
  }, true);
  for (const type of ['focusin', 'pointerdown', 'keydown']) shell.addEventListener(type, note, true);

  // Safari leaves a pressed button unfocused, so what to return to is the button itself, until something else is done.
  let press = null;
  shell.addEventListener('click', (e) => { press = e.target.closest?.('button'); }, true);
  const unpress = () => { press = null; };
  const inputs = ['pointerdown', 'keydown'];
  inputs.forEach((type) => addEventListener(type, unpress, true));
  const returnTo = () => (press?.isConnected && !document.activeElement?.matches(FIELDS) ? press : document.activeElement);
  shell.addEventListener('change', (e) => { last = e.target; }, true);
  for (const type of ['input', 'change']) shell.addEventListener(type, touch, true);

  const mine = (el, where) => where.contains(el) && (el === shell || shell.contains(el));
  const typedIn = (where) => [...touched].some((el) => mine(el, where) && ![...kept].some((w) => w.field === el) && valueOf(el) !== starts.get(el));
  const wordsIn = (where) => [...kept].filter((w) => mine(w.field, where));
  const unsavedIn = (where) => typedIn(where) || wordsIn(where).some((w) => w.left()) || [...others].some((x) => mine(x.where, where) && x.fn());

  // Whether words stand in a field and are not saved. What is pressed or picked is not typed.
  const wordsTyped = () => wordsIn(shell).some((w) => w.left())
    || [...touched].some((el) => el.matches(TYPED) && shell.contains(el) && ![...kept].some((w) => w.field === el) && valueOf(el) !== starts.get(el));

  // A reload, an update of the app and a session that has ended ask this.
  const warn = (e) => { if (saving > 0 || onWay.size || wordsIn(shell).some((w) => w.going) || unsavedIn(shell)) e.preventDefault(); };
  const guards = ['beforeunload', 'archive:unsaved'];
  guards.forEach((type) => addEventListener(type, warn));

  /* ---------- questions, in the panel ---------- */

  let question = null; // what an area asks
  let leaving = null; // "Leave without saving?", which may stand beside it: what is typed there is asked about too

  const shownSide = () => [...body.querySelectorAll('.side')].filter((el) => !el.hidden && !el.closest('[hidden]')).pop();

  // Puts el where it belongs and returns what puts the old back.
  function put(el, { at, foot }) {
    let hide = [];
    let box = el;
    if (foot) {
      const page = shownSide() || body.querySelector('.sb-one') || body;
      const bar = page.querySelector(':scope > .finish-area');
      if (bar) hide = [bar];
      box = h('div', { class: 'finish-area' }, el);
      page.append(box);
    } else if (at?.isConnected && shell.contains(at)) {
      hide = [at];
      at.before(el);
    } else {
      const side = shownSide();
      if (side) {
        hide = [side];
        box = h('div', { class: side.className }, el);
        side.after(box);
      } else {
        hide = [...body.children];
        box = h('div', { class: 'sb-one' }, el);
        body.append(box);
      }
    }
    hide = hide.filter((x) => !x.hidden);
    for (const x of hide) x.hidden = true;
    return () => {
      box.remove();
      el.remove();
      for (const x of hide) x.hidden = false;
    };
  }

  function sheet(content, { label = '', onClose, at, foot = false } = {}) {
    if (foot && leaving) return leaving.askedBy(content, onClose);
    if (!foot) question?.close();
    const el = h('div', { class: 'asked offer question', role: 'group', 'aria-label': label || null, tabindex: '-1' }, content);
    let opener = returnTo();
    // The act stands first and the safe answer second.
    const order = () => {
      const acts = el.querySelector('.panel-foot');
      acts?.prepend(...acts.querySelectorAll(':scope > .btn:is(.primary, .danger)'));
    };
    order();
    const unput = put(el, { at, foot });
    const safe = () => {
      const start = initialFocus(el);
      if (start.matches(FIELDS)) return start;
      return el.querySelector('.panel-foot .btn:not(.danger, .primary)') || el.querySelector('.panel-foot .btn') || el;
    };
    const box = {
      el,
      // Asked over both sides, it stays whatever is turned under it.
      stays: Boolean(at?.closest('[data-stays]')),
      close() {
        if (box !== question && box !== leaving) return;
        if (box === leaving) leaving = null;
        else question = null;
        el.classList.add('leaving');
        const held = el.contains(document.activeElement) || document.activeElement === document.body;
        unput();
        if (held && !gone) giveFocus(opener?.isConnected && opener.getClientRects().length ? opener : title);
        asker.onClose?.();
        closed();
        // An address asked for meanwhile, now that a phone's step for the question goes.
        setTimeout(() => { if (wanted && !gone) p.at(wanted); });
      },
      // Asked again while it stands, it stays and answers whoever asked last; the one before is told no.
      askedBy(next, then) {
        const before = asker;
        if (!el.contains(document.activeElement)) opener = returnTo();
        el.replaceChildren(next);
        order();
        const mine = handle(then);
        before.onClose?.();
        start();
        return mine;
      },
    };
    let asker;
    const handle = (then) => {
      const mine = asker = { onClose: then };
      return { close: () => { if (asker === mine) box.close(); }, panel: el };
    };
    const first = handle(onClose);
    if (foot) leaving = box;
    else question = box;
    el.addEventListener('keydown', (e) => onEnter(e, el));
    const start = () => { giveFocus(safe()); el.scrollIntoView({ block: el.offsetHeight > body.clientHeight ? 'start' : 'nearest' }); };
    start();
    // Callers may fill the foot after the question is up.
    queueMicrotask(() => { if (document.activeElement === el) start(); });
    cover();
    return first;
  }

  /* ---------- leaving ---------- */

  let deciding = null;
  let granted = false;
  let moot = null; // answers the question with a yes, once what it asked about is saved
  const ask = (where, landing) => {
    const q = leaveQuestion(p, landing);
    moot = { where, leave: q.leave };
    return q.answer;
  };

  // Whether what is in `where` may be left. Words are saved on the way out; anything else typed is asked about, once.
  function mayLeave(where = shell) {
    if (granted) return true;
    deciding ??= decide(where).finally(() => { deciding = null; });
    return deciding;
  }

  async function decide(where) {
    const at = document.activeElement;
    if ([...kept].some((w) => w.field === at)) at.blur();
    const going = wordsIn(where).filter((w) => w.going || (w.left() && w.refused !== w.field.value.trim()));
    if (going.length) {
      const all = Promise.all(going.map((w) => w.keep()));
      const how = await Promise.race([all, after(WAIT_MS)]);
      if (gone) return true;
      if (!how) return ask(where, all.then((oks) => (oks.every(Boolean) && !unsavedIn(where)) || (going.some((w) => w.doubt) && 'doubt')));
      const first = going[how.indexOf(false)];
      if (first) { giveFocus(first.field, {}); return false; }
    }
    const sent = [...onWay].find(([form]) => where.contains(form));
    if (sent) return ask(where, sent[1].then(() => true, (e) => (e.unanswered ? 'doubt' : false)));
    return unsavedIn(where) ? ask(where) : true;
  }

  /* ---------- pages ---------- */

  const pages = [];
  let filling = false;

  async function turn(label, build) {
    const side = shownSide();
    if (!side) throw new Error('No side to turn.');
    // Read before a question about the page in between is answered with a press of its own.
    const opener = returnTo();
    if (pages.length && !await mayLeave(side)) return null;
    if (gone || !side.isConnected) return null;
    if (!question?.stays) question?.close();
    const way = h('button', { type: 'button', class: 'go-back', onclick: () => p.back() }, icon('chevron-left', 's'), label);
    const el = h('div', { class: [...side.classList].filter((c) => c !== 'turned').join(' ') }, way);
    el.classList.add('turned');
    // Turned to by its own address, the way back leads to the area's.
    pages.push({ el, side, opener, hash: filling ? host.plain() : location.hash, scroll: [body.scrollTop, side.scrollTop] });
    side.hidden = true;
    side.after(el);
    body.classList.add('turned-away');
    body.scrollTop = 0;
    const lay = (made) => { if (made) el.append(...h('div', null, made).childNodes); };
    const made = build(el);
    if (!(made instanceof Promise)) lay(made);
    if (!el.contains(document.activeElement)) giveFocus(way);
    // One that cannot be drawn says why in its place, and can be tried again.
    const come = async (making) => {
      try { lay(await making); } catch (e) {
        if (gone || !el.isConnected) return;
        if (!(e instanceof ApiError)) console.error(e);
        el.replaceChildren(way, failed(e, () => {
          el.replaceChildren(way);
          way.focus({ preventScroll: true });
          come(Promise.resolve().then(() => build(el)));
        }));
      }
    };
    if (made instanceof Promise) await come(made);
    return el;
  }

  async function back() {
    const page = pages[pages.length - 1];
    if (!page || !await mayLeave(page.el)) return false;
    // Turned back meanwhile, or the panel is gone.
    if (page !== pages[pages.length - 1] || gone) return false;
    if (!question?.stays) question?.close();
    pages.pop();
    page.el.remove();
    page.side.hidden = false;
    page.side.classList.remove('turned');
    if (!pages.length) body.classList.remove('turned-away');
    void page.side.offsetWidth;
    page.side.classList.add('turned');
    // Back where one was, on a phone far down the list.
    [body.scrollTop, page.side.scrollTop] = page.scroll;
    p.at(page.hash);
    giveFocus(page.opener?.isConnected && page.opener.getClientRects().length ? page.opener : title);
    return true;
  }

  /* ---------- what the head says ---------- */

  let wanted = null;
  const place = (hash) => { if (location.hash !== hash) replace(hash); };
  let saving = 0;
  let slow;
  let unsay;
  const tell = (text, done) => {
    clearTimeout(unsay);
    mark.replaceChildren(...(done ? [icon('check', 's')] : []), text);
    mark.classList.toggle('busy', !done);
    mark.classList.add('on');
  };
  const hush = () => mark.classList.remove('on');

  let line = null;
  // A save that is out of date or got no answer stands under the head, over what was typed, if anything, which stays.
  function unsaved({ stale, again, undo, resource }) {
    hush();
    line?.remove();
    const drop = () => { line?.remove(); line = null; };
    const act = (label, fn, kind = 'small') => h('button', { type: 'button', class: ['btn', kind], onclick: () => { drop(); fn(); } }, label);
    const [lead, text, ...acts] = stale
      ? ['Not saved.', 'Someone else changed this while you were here. Reloading shows theirs and drops yours.',
        act('Reload', () => refill()), act('Not yet', () => { undo?.(); title.focus({ preventScroll: true }); }, 'small ghost')]
      : ['No answer came back.', `It may or may not have been saved.${wordsTyped() ? ' What you typed is still here.' : ''}`,
        act('Try again', () => { title.focus({ preventScroll: true }); again(); }), act('Show what Archive holds', () => refill(), 'small ghost')];
    line = h('div', { class: 'notice', role: 'alert' }, icon('warning'), h('p', null, h('b', null, lead), ' ', text), h('div', { class: 'acts' }, acts));
    head.after(line);
    line.of = resource;
  }

  const reasons = new Map();
  function refuse(text, at) {
    const el = at?.isConnected && shell.contains(at) ? at.closest('.ask-row, .labelled, .item, .chips, .keys, .add-line') || at : null;
    reasons.get(el)?.remove();
    reasons.delete(el);
    if (!text) return;
    hush();
    const why = h('p', { class: 'warn-line', role: 'alert' }, typeof text === 'string' ? sentence(text) : text);
    reasons.set(el, why);
    if (el) el.after(why);
    else (shownSide() || body.querySelector('.sb-one') || body).prepend(why);
    why.scrollIntoView({ block: 'nearest' });
  }

  /* ---------- p ---------- */

  const p = {
    get body() { return body; },
    get extra() { return extra; },
    ctx: { ...ctx, sheet },
    get data() { return host.data(); },
    get open() { return !gone; },
    get closing() { return closing; },
    get name() { return title.textContent || host.name; },
    get pressed() { return last; },
    focus(el, how) { if (!gone) giveFocus(el, how); },
    turn,
    back,
    at(hash) {
      wanted = null;
      if (gone) return;
      // Written over a question's own step it would be lost with it.
      if (question || leaving) wanted = hash;
      else if (host.folding()) host.folding().then(() => p.at(hash));
      else if (history.state?.overlay) uncovered().then(() => { if (!gone) place(hash); });
      else place(hash);
    },
    async go(area, arg) { if (await mayLeave() && !gone) host.go(area, arg); },
    async close() { if (await mayLeave() && !gone) { closing = true; host.close(); } },
    words(field, resource, change, saved) {
      const it = keepWords(p, field, resource, change, saved);
      kept.add(it);
      return field;
    },
    clean(where = shell) {
      for (const el of touched) if (where.contains(el)) p.settle(el);
      // Saved while it was asked about: there is nothing left to answer.
      if (leaving && moot && !unsavedIn(moot.where)) moot.leave();
    },
    dirty(fn, where = pages[pages.length - 1]?.el || shell) { others.add({ fn, where }); },
    settle(el) { touched.delete(el); starts.set(el, valueOf(el)); },
    saving() {
      saving += 1;
      clearTimeout(slow);
      slow = setTimeout(() => { if (saving) { tell('Saving…'); say('Saving'); } }, SLOW_MS);
      let done = false;
      return () => {
        if (done) return;
        done = true;
        saving -= 1;
        if (saving) return;
        clearTimeout(slow);
        if (mark.textContent === 'Saving…') hush();
      };
    },
    sending(form, sent) {
      onWay.set(form, sent);
      const over = () => onWay.delete(form);
      sent.then(over, over);
    },
    // Of what: a line about an earlier save of the same is out of date with it.
    saved(resource) {
      if (gone) return;
      if (resource && line?.of === resource) { line.remove(); line = null; }
      clearTimeout(slow);
      tell('Saved', true);
      say('Saved');
      unsay = setTimeout(hush, SAVED_MS);
    },
    changed: (...areas) => host.changed(areas),
    unsaved,
    refuse,
    onClose: (fn) => addCleanup(fn),
  };

  /* ---------- filling it ---------- */

  let turnOf = 0;
  const forget = () => {
    question?.close();
    leaving?.close();
    cleanUp();
    pages.length = 0;
    for (const all of [starts, touched, kept, others, reasons]) all.clear();
    line?.remove();
    line = null;
  };

  const failed = (e, again) => h('div', { class: 'empty', role: 'alert' }, h('h2', null, 'This didn’t load'), h('p', null, sentence(e.message || 'Something went wrong.')),
    h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: () => (e.reload ? location.reload() : again()) }, 'Try again')));

  let ready = null; // the body on show, once one has been filled
  const wait = h('div', { class: 'filling', role: 'status' }, h('span', { class: 'spinner big' }), h('span', { class: 'vh' }, 'Loading'));

  // The `p` of one filling. Filled anew meanwhile, what it still draws goes on what was thrown away with it, and it
  // turns no page and rewrites no address of the next.
  function ownOf(turnNow, into, beside) {
    const old = () => turnNow !== turnOf;
    return Object.create(p, Object.getOwnPropertyDescriptors({
      body: into,
      extra: beside,
      turn: async (label, build) => (old() ? null : turn(label, build)),
      at: (hash) => { if (!old()) p.at(hash); },
      dirty: (fn, where) => { if (!old()) p.dirty(fn, where); },
    }));
  }

  // Resolves once what the area reads is there, or is told to have failed.
  async function fill(arg) {
    const mineNow = ++turnOf;
    if (ready) holdHere();
    forget();
    drawnAnew();
    // What stood there stays until all of the next is there, which lies over it.
    if (body !== ready) body.remove();
    const into = body = newBody();
    const beside = h('div', { class: 'head-extra' });
    into.classList.add('coming');
    if (ready) {
      into.style.top = `${ready.offsetTop}px`;
      ready.classList.remove('spage');
      ready.inert = true;
      ready.after(into);
    } else face.append(into, wait);
    const came = () => {
      if (mineNow !== turnOf) return;
      ready?.remove();
      ready = into;
      extra.replaceWith(beside);
      extra = beside;
      into.classList.remove('coming');
      into.style.top = '';
      wait.remove();
    };
    filling = true;
    try {
      name();
      await host.ready();
      if (mineNow !== turnOf || gone) return;
      name();
      fit(view);
      await host.spec().fill(ownOf(mineNow, into, beside), arg);
    } catch (e) {
      if (mineNow !== turnOf || gone) return;
      // What the server said is told in the panel.
      if (!(e instanceof ApiError)) console.error(e);
      forget();
      beside.replaceChildren();
      into.replaceChildren(h('div', { class: 'sb-one' }, failed(e, refill)));
    } finally {
      if (mineNow === turnOf) filling = false;
      // A title or a height may go by what was read, and is there with it.
      if (mineNow === turnOf && !gone) {
        name();
        fit(view);
      }
      came();
    }
  }
  // The address says what is shown, also where the area has led it since.
  const refill = () => fill(host.arg(wanted || location.hash));

  /* ---------- keys, links ---------- */

  const onKey = (e) => {
    if ((e.key !== 'Escape' && e.key !== 'Tab') || e.isComposing || covered()) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopImmediatePropagation();
      if (leaving) leaving.close();
      else if (question) question.close();
      else if (!e.repeat) p.close();
      return;
    }
    const all = [...shell.querySelectorAll(FOCUSABLE)].filter((x) => !x.disabled && x.tabIndex >= 0 && x.checkVisibility({ visibilityProperty: true }) && !x.closest('[inert]'));
    if (!all.length) return;
    const now = document.activeElement;
    const first = all[0];
    const end = all[all.length - 1];
    const out = !shell.contains(now);
    if (e.shiftKey ? out || now === first || now === title : out || now === end) {
      e.preventDefault();
      (e.shiftKey ? end : first).focus();
    }
  };
  addEventListener('keydown', onKey, true);

  // A dialog that closes gives the page the keyboard where what had it has gone, and the page is behind the panel.
  const onStray = (e) => { if (e.target.id === 'page' && !covered()) title.focus({ preventScroll: true }); };
  addEventListener('focusin', onStray);

  shell.addEventListener('click', (e) => {
    if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const href = e.target.closest('a[href^="#/settings"]:not([target])')?.getAttribute('href');
    if (!href) return;
    e.preventDefault();
    host.follow(href, p);
  });

  const resized = () => fit(view);
  addEventListener('resize', resized);
  // WebKit tells of the resize before the query has changed.
  phone.addEventListener('change', resized);

  const view = {
    p, area: host.area, scrim, shell, face, title,
    size: () => ({ width: spec('width') || 900, height: spec('height') || 640 }),
    fill,
    mayLeave,
    // The step that follows a yes does not ask again; should none follow, the next one does.
    grant() { granted = true; setTimeout(() => { granted = false; }, GRANT_MS); },
    asking: () => leaving || question,
    // Opened, it has the keyboard, on what its filling has chosen or else on its title.
    arrive() { if (!shell.contains(document.activeElement) && !shell.contains(owed?.el)) giveFocus(shell.contains(view.chosen) ? view.chosen : title); },
    stay: () => (leaving || question)?.close(),
    // Out of the way of whatever comes next; the element is grow.js's to take away.
    shut() {
      if (gone) return;
      gone = true;
      // The next panel's title takes the name.
      title.removeAttribute('id');
      if (top === view) top = null;
      forget();
      removeEventListener('keydown', onKey, true);
      removeEventListener('focusin', onStray);
      removeEventListener('resize', resized);
      phone.removeEventListener('change', resized);
      guards.forEach((type) => removeEventListener(type, warn));
      inputs.forEach((type) => removeEventListener(type, unpress, true));
      clearTimeout(slow);
      clearTimeout(unsay);
    },
  };
  top = view;
  name();
  return view;
}
