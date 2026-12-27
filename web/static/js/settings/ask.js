// The box that takes a request in plain words, and what the AI suggests for it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy, session, PERSON, SAVE_LIMIT } from '../api.js';
import { loadStyles } from '../shell.js';
import { KINDS, kindWords } from '../attributes.js';
import { say, addCleanup } from './ui.js';
import { diff } from './clash.js';
import { which, start, offer } from './reprocess.js';

const IDEAS = [
  ['British English', 'Always write in British English'],
  ['Country of issue', 'I want all documents to have an attribute with their country of issue'],
  ['Digital or scanned', 'I want all documents to be classified whether they’re a digital born document, or scanned document'],
];
const MOST_INSTRUCTIONS = 40;
// Longer than the server gives the AI.
const ANSWER_LIMIT = 90_000;
// An add is given as long as any save: the box is dead while one is on its way.
const LIMIT = { timeout: SAVE_LIMIT };
// What was typed outlives the page, for the person who typed it.
const KEPT = 'archive-ask';
const WORKING = 'Working out what to add…';
const ALL_FULL = 'You have all 40 instructions. Delete one to add this.';
const SAVE_FIRST = 'Your saved list still has all 40 instructions. Press Save first, then add this.';
const STALE = 'Your instructions have changed since this page was opened, so this press added nothing. Reload the page to see them.';
const UNANSWERED = 'No answer came back, so it may or may not have been added. Reload the page and look at the list before you try again.';
const ORIGIN = 'Digital-born when the file was made on a computer, Scanned when its pages are pictures of paper. Archive sees this in the file itself. A scanner’s PDF that carries its own text counts as Digital-born.';
const VERB = { add: 'Add', turn_on: 'Turn on', put_back: 'Put back', change: 'Change' };
const providers = () => h('a', { href: '#/settings/ai' }, 'Settings, AI providers');
// Why the AI gave no answer, as the pages that check a rule word it.
const FAILED = {
  busy: () => ['Archive is busy.'],
  key: () => ['The AI key can’t be used. Replace it in ', providers(), '.'],
  billing: () => ['The AI account is out of credit. Add credit, then press Test in ', providers(), '.'],
};
const unanswered = () => ['The AI didn’t answer.'];

const oneLine = (text) => text.trim().replace(/\s*\n\s*/g, ' ');
// WebKit leaves the placeholder out of scrollHeight, so an empty field is measured with those words in it.
const fit = (el) => {
  const empty = !el.value && el.placeholder;
  if (empty) el.value = el.placeholder;
  el.style.height = 'auto';
  el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`;
  if (empty) el.value = '';
};
const quoted = (text) => `“${text}”`;

function kept() {
  try {
    const { who, text } = JSON.parse(session.get(KEPT));
    return who === session.get(PERSON) ? text : '';
  } catch {
    return '';
  }
}
function keep(text) {
  if (text) session.set(KEPT, JSON.stringify({ who: session.get(PERSON), text }));
  else session.drop(KEPT);
}

// What of the old rule a new one replaces or adds, a line for each place.
function changes(was, now) {
  const lines = [];
  let old = '';
  let added = '';
  const flush = () => {
    if (old.trim()) lines.push(added.trim() ? `Replaces ${quoted(old.trim())} with ${quoted(added.trim())}.` : `Leaves out ${quoted(old.trim())}.`);
    else if (added.trim()) lines.push(`New in it: ${quoted(added.trim())}`);
    old = '';
    added = '';
  };
  for (const run of diff(was, now)) {
    if (run.tag === 'del') old += run.text;
    else if (run.tag === 'ins') added += run.text;
    else flush();
  }
  flush();
  return lines;
}

export function ask(el, ctx, { instructions, added, attributesChanged }) {
  const styled = loadStyles('settings/ask');
  loadStyles('settings/advice');
  let turn = 0;
  // What stands under the field: '', 'working', 'question', 'card', 'cant', 'failed' or 'refused'.
  let state = '';
  let noAI = false;
  let asked = [];
  let timer;
  let writing = false;
  // Puts the open card right when the lists on the page change.
  let recheck = null;
  // The words last asked with, and whether anything was typed into the card or question standing for them.
  let requested = '';
  let touchedCard = false;

  const field = h('textarea', {
    class: 'field', id: 'ask', rows: '1', maxlength: 1000, 'aria-describedby': 'ask-help',
    placeholder: 'Say it in your own words, such as “Always write in British English”',
    oninput: () => { keep(field.value); fit(field); moved(); },
    onkeydown: (e) => {
      if (e.isComposing || e.key !== 'Enter') return;
      e.preventDefault();
      // What stands may have been typed into, which asking again would replace.
      if (!field.value.trim() || state === 'card' || touchedCard) return;
      if (noAI) asWritten(); else request();
    },
  }, kept());
  const help = h('div', { class: 'ask-help', id: 'ask-help' });
  const out = h('div', { class: 'ask-out' });

  // Takes away what is under the field; a request on its way is forgotten.
  function drop() {
    turn += 1;
    clearTimeout(timer);
    state = '';
    asked = [];
    recheck = null;
    touchedCard = false;
    out.replaceChildren();
  }
  // Other words in the box. A suggestion or an answer somebody typed stays, or their changes would go with one key.
  function moved() {
    if (state && !touchedCard) drop();
    paint();
  }
  const clear = () => { keep(''); field.value = ''; drop(); fit(field); paint(); };
  const back = () => { drop(); paint(); field.focus(); };
  const show = (now, ...nodes) => {
    const at = el.contains(document.activeElement);
    state = now;
    out.replaceChildren(...nodes);
    paint();
    // What was pressed may have gone, and the keyboard with it.
    if (at && !el.contains(document.activeElement)) (out.querySelector('button') || field).focus({ preventScroll: true });
  };

  function paint() {
    const text = field.value.trim();
    if (!text) {
      help.replaceChildren(...(noAI ? [h('span', null, 'No AI is working, so what you write is added as an instruction, word for word. Set one up in ', providers(), '.')]
        : [h('span', null, 'Try'), ...IDEAS.map(([label, words]) => h('button', {
          type: 'button', class: 'chip small',
          onclick: () => { field.value = words; keep(words); fit(field); moved(); field.focus(); },
        }, label))]));
      return;
    }
    if (state && state !== 'failed' && state !== 'refused') {
      const stays = state === 'question' ? 'press “Never mind” on the question. Your answer to it is dropped.' : 'press “Not now” on the suggestion. Your changes to it are dropped.';
      help.replaceChildren(...(touchedCard && text !== requested ? [h('span', null, `To ask about these words, ${stays}`)] : []));
      return;
    }
    help.replaceChildren(
      h('span', null, noAI ? ['No AI is working. Set one up in ', providers(), '.'] : 'You see what it suggests before anything is added.'),
      h('div', { class: 'ask-acts' },
        h('button', { type: 'button', class: ['btn small', noAI ? 'primary' : 'ghost'], onclick: (e) => busy(e.currentTarget, asWritten) }, 'Add as written'),
        !noAI && !state && h('button', { type: 'button', class: 'btn primary small', onclick: () => request() }, 'Suggest')));
  }

  // Whether an answer may take the keyboard: not from somebody who has gone on to something else, whose next
  // space would press a button. Nothing focused is what a pressed button that has gone leaves.
  const waitedFor = () => document.activeElement === document.body || el.firstElementChild.contains(document.activeElement);

  // Nothing here can be pressed or typed while what was pressed is stored. Returns what lifts that again.
  function hold() {
    const section = el.firstElementChild;
    const at = document.activeElement;
    section.inert = true;
    return (ours = true) => {
      section.inert = false;
      if (ours && at?.isConnected && document.activeElement === document.body) at.focus({ preventScroll: true });
    };
  }

  // Why one more instruction cannot be added. The server counts what is stored, so a deletion not saved yet
  // makes no room.
  const noRoom = () => {
    const { texts, stored } = instructions();
    if (stored >= MOST_INSTRUCTIONS && texts.length < MOST_INSTRUCTIONS) return SAVE_FIRST;
    return Math.max(stored, texts.length) >= MOST_INSTRUCTIONS ? ALL_FULL : '';
  };

  // Adds the typed words as an instruction, and offers the filed documents as a save does.
  async function asWritten() {
    const text = oneLine(field.value);
    if (!text || writing) { field.focus(); return; }
    if (noRoom()) { refused(noRoom()); return; }
    writing = true;
    const release = hold();
    let ours;
    try {
      const now = await api.post('/api/rules/add', { text, version: instructions().version }, LIMIT);
      // Asked before the list is drawn anew, which drops the keyboard of somebody typing in it.
      ours = waitedFor();
      added(now);
    } catch (e) {
      release();
      refused(wording(e));
      return;
    } finally {
      writing = false;
    }
    release(ours);
    clear();
    if (ours) field.focus({ preventScroll: true });
    offer(ctx, { subject: { rules: [text] }, text: 'Added for new documents' });
  }

  const wording = (e) => {
    if (e.unanswered) return UNANSWERED;
    if (e.stale) return STALE;
    return e.message.toLowerCase() === 'full' ? ALL_FULL : e.message;
  };
  const refused = (text) => { drop(); show('refused', h('p', { class: 'alert', role: 'alert' }, text)); };

  const waiting = () => h('div', { class: 'card ask-wait' }, h('span', { class: 'spinner' }), WORKING,
    h('button', { type: 'button', class: 'btn ghost small', onclick: back }, 'Cancel'));

  async function request() {
    // An answer goes with the words its question was about, whatever the box says by now.
    const text = asked.length ? requested : field.value.trim();
    if (!text) return;
    requested = text;
    touchedCard = false;
    clearTimeout(timer);
    const mine = turn += 1;
    show('working', waiting());
    say(WORKING);
    let got;
    let attributes;
    try {
      got = await api.post('/api/rule-request', { text, asked }, { timeout: ANSWER_LIMIT });
      if (mine !== turn) return;
      if (got.attribute) attributes = await api.get('/api/attributes');
    } catch (e) {
      if (mine !== turn) return;
      if (e.status === 409) {
        noAI = true;
        back();
        return;
      }
      failed(e.status === 429 ? 'busy' : '');
      return;
    }
    if (mine !== turn) return;
    if (got.failed) failed(got.fault);
    else if (got.question) question(got);
    else if (got.attribute || got.instruction) proposal(got, attributes);
    else cant(got.cannot);
  }

  function failed(fault) {
    const words = (FAILED[fault] || unanswered)();
    show('failed', h('div', { class: 'adv-line bad ask-failed', role: 'alert' }, icon('warning', 's'), h('span', null, words, ' ',
      h('button', { type: 'button', class: 'adv-retry', onclick: () => request() }, 'Try again'))));
  }

  const cantLine = (text) => h('div', { class: 'card ask-wait cant', role: 'status' }, icon('info', 's'), h('span', null, text));
  function cant(text) {
    show('cant', cantLine(text));
    say(text);
  }

  const lead = (title) => h('div', { class: 'adv-line warn' }, icon('sparkle', 's'), title);

  function question({ question: words, answers }) {
    const own = h('input', { class: 'field', 'aria-label': 'Your own answer', placeholder: 'In your own words', maxlength: 1000 });
    const reply = (answer) => {
      asked = [...asked, { question: words, answer }];
      request();
    };
    const send = h('button', { type: 'button', class: 'btn', disabled: true, onclick: () => reply(own.value.trim()) }, 'Answer');
    own.addEventListener('input', () => { send.disabled = !own.value.trim(); touchedCard = !send.disabled; paint(); });
    own.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || e.isComposing) return;
      e.preventDefault();
      if (own.value.trim()) reply(own.value.trim());
    });
    const head = h('h2', { class: 'ask-q-ttl', tabindex: '-1' }, words);
    const take = waitedFor();
    show('question', h('section', { class: 'card ask-card', 'aria-label': 'A question' }, lead(h('b', null, 'One question first')), head,
      h('div', { class: 'ask-options' }, answers.map((a) => h('button', { type: 'button', class: 'chip', onclick: () => reply(a) }, a))),
      h('div', { class: 'ask-own' }, own, send),
      h('div', { class: 'suggest-foot' }, h('button', { type: 'button', class: 'btn ghost small', onclick: back }, 'Never mind'))));
    if (take) head.focus({ preventScroll: true });
    say(words);
  }

  function proposal({ cannot, attribute, instruction }, list) {
    let stored = attribute && list.attributes.find((a) => a.key === attribute.key);
    // The parts still in the card, as they are typed.
    const parts = {};
    if (attribute) parts.attribute = { ...attribute, names: (stored?.values || []).map((v) => v.name), values: stored?.values || [] };
    if (instruction) parts.instruction = { text: instruction };
    const existing = attribute && attribute.do !== 'add';
    let choice;
    let adding = false;

    const ruleChanged = (a) => a.do !== 'add' && !a.by_archive && oneLine(a.rule) !== oneLine(a.was);
    const way = (a) => (a.do === 'change' || ruleChanged(a) ? 'redo' : 'fill');
    const draftOf = (a) => ({ name: a.name.trim(), kind: a.kind, rule: oneLine(a.rule) });
    const subjects = () => {
      const all = [];
      const a = parts.attribute;
      if (a) {
        if (a.do === 'add') all.push({ draft: draftOf(a) });
        else if (way(a) === 'redo') all.push({ draft: draftOf(a), way: 'redo' });
        else all.push({ key: a.key, way: 'fill' });
      }
      if (parts.instruction) all.push({ rules: [oneLine(parts.instruction.text)] });
      return all;
    };
    const complete = () => {
      const a = parts.attribute;
      return !(a && !a.by_archive && (!a.name.trim() || !a.rule.trim())) && !(parts.instruction && !parts.instruction.text.trim());
    };
    // Read each time the cost is drawn, so that it names what is in the card now.
    const touched = {
      toString: () => {
        const a = parts.attribute;
        if (!a) return 'Only what this instruction affects can change.';
        const verb = way(a) === 'redo' ? 'looked at again' : 'filled in';
        return parts.instruction ? `Only ${a.name.trim()} and what the instruction affects are ${verb}.` : `Only ${a.name.trim()} is ${verb}.`;
      },
    };
    const title = () => {
      const a = parts.attribute;
      let subject = '';
      if (a) subject = a.do === 'add' ? 'an attribute' : { turn_on: `turn on ${attribute.name}`, put_back: `put back ${attribute.name}`, change: `change the rule of ${attribute.name}` }[a.do];
      return `Suggested: ${[subject, parts.instruction && 'an instruction'].filter(Boolean).join(' and ')}`;
    };
    const verb = () => (parts.attribute ? VERB[parts.attribute.do] : 'Add');
    const blocked = () => {
      const a = parts.attribute;
      if (a?.do === 'change' && !ruleChanged(a)) return `The rule is as it was, so there is nothing to change.${parts.instruction ? ' Leave it out to add the instruction.' : ''}`;
      if (a && a.do !== 'change' && !stored?.on && list.on >= list.most) return `Twelve attributes are on already. Turn one off to ${a.do === 'add' ? 'add this' : 'turn this on'}.`;
      return parts.instruction ? noRoom() : '';
    };

    const note = h('p', { class: 'alert', role: 'alert', hidden: true });
    // What the note was last told of the lists, so that a failure it shows since is not wiped.
    let fullSaid = '';
    const tellFull = () => {
      const full = blocked();
      if (full === fullSaid) return;
      fullSaid = full;
      note.textContent = full;
      note.hidden = !full;
    };
    const btn = h('button', { type: 'button', class: 'btn primary' });
    const relabel = () => {
      if (!choice || adding) return;
      btn.textContent = choice.label(verb());
      btn.disabled = Boolean(blocked()) || !choice.ready();
      // How far the choice has to stay from the foot of a phone's screen, under which the buttons stick.
      foot.parentElement?.style.setProperty('--foot', `${foot.offsetHeight}px`);
    };

    // The cost holds for the words it was worked out from: it is asked for again a second after the last key.
    const edited = () => {
      clearTimeout(timer);
      tellFull();
      // An instruction's cost is only asked for once the filed ones are chosen, so until then nothing waits.
      if (!parts.attribute && !choice.chosen()) { choice.refresh(subjects()); return; }
      choice.hold();
      timer = setTimeout(() => { if (complete()) choice.refresh(subjects()); }, 1000);
    };

    const labelled = (text, control, hint) => h('label', null, h('span', { class: 'label' }, text), control, hint && h('span', { class: 'hint' }, hint));
    const grow = (value, attrs) => h('textarea', { class: 'field grow', rows: '1', maxlength: 1000, ...attrs }, value);
    const pieces = {};
    const piece = (key, badge, body) => {
      pieces[key] = h('div', { class: 'piece' },
        attribute && instruction && h('div', { class: 'piece-h' }, h('span', { class: 'badge accent' }, badge),
          h('button', { type: 'button', class: 'btn ghost small', 'aria-label': `Leave out: ${badge}`, onclick: () => leaveOut(key) }, 'Leave out')),
        body);
      return pieces[key];
    };
    const takeOut = (key) => {
      delete parts[key];
      pieces[key].remove();
      card.querySelector('.piece-h')?.remove();
      card.querySelector('.adv-line b').textContent = title();
      tellFull();
    };
    const leaveOut = (key) => {
      takeOut(key);
      touchedCard = true;
      choice.refresh(subjects());
      (btn.disabled ? card.querySelector('.suggest-foot .btn:not(.primary)') : btn).focus({ preventScroll: true });
      say(title());
    };

    // Under a rule that changes what was stored.
    const diffed = h('div', { class: 'ask-diff' });
    const drawDiff = () => {
      const a = parts.attribute;
      diffed.replaceChildren(...(ruleChanged(a) && a.rule.trim() ? changes(oneLine(a.was), oneLine(a.rule)).map((line) => h('p', { class: 'hint' }, line)) : []));
    };
    const stale = h('div', { class: 'alert', role: 'alert', hidden: true });

    const attributePiece = () => {
      const a = parts.attribute;
      const name = () => h('input', { class: 'field', value: a.name, maxlength: 40, 'data-f': 'name', oninput: (e) => { a.name = e.target.value; if (a.by_archive) return; edited(); } });
      const rule = () => grow(a.rule, { 'data-f': 'rule', maxlength: 1000, oninput: (e) => { a.rule = e.target.value; fit(e.target); drawDiff(); edited(); } });
      if (!existing) {
        const kind = h('select', { class: 'field', onchange: (e) => { a.kind = e.target.value; edited(); } }, KINDS.map((k) => h('option', { value: k, selected: k === a.kind }, kindWords(k).name)));
        return piece('attribute', 'New attribute', [
          h('div', { class: 'two' }, labelled('Name', name()), labelled('What goes in it', kind, 'You can’t change this later.')),
          labelled('Rule', rule())]);
      }
      const on = a.do === 'change';
      const gone = a.do === 'put_back';
      const body = [
        h('p', { class: 'known' }, h('b', null, a.name), stored?.builtin && h('span', null, stored.line), h('span', { class: 'badge tiny' }, on ? 'On' : gone ? 'Deleted' : 'Off')),
        h('p', { class: 'hint' }, on ? 'You have this attribute already, so its rule changes and no second one is added.'
          : gone ? 'You had this attribute and deleted it. It comes back, so no second one is added.'
            : 'You have this attribute already. It is only turned off, so no second one is added.')];
      if (a.by_archive) {
        const value = (i) => h('input', { class: 'field', value: a.names[i] ?? '', maxlength: 60, 'data-f': `value${i}`, oninput: (e) => { a.names[i] = e.target.value; } });
        body.push(labelled('Name', name()), a.values.length === 2 && h('div', { class: 'two' }, labelled('Is either', value(0)), labelled('Or', value(1))), h('p', { class: 'hint' }, ORIGIN));
      } else {
        drawDiff();
        body.push(labelled('Rule', rule()), diffed, stale);
      }
      return piece('attribute', { turn_on: 'Turn on', put_back: 'Put back', change: 'Change the rule' }[a.do], body);
    };

    const nodes = [];
    if (attribute) nodes.push(attributePiece());
    if (instruction) {
      nodes.push(piece('instruction', 'New instruction', [
        grow(instruction, { 'aria-label': 'Instruction', 'data-f': 'instruction', oninput: (e) => { parts.instruction.text = e.target.value; fit(e.target); edited(); } }),
        h('p', { class: 'hint' }, 'Goes to the top of your list, so it wins where two disagree.')]));
    }

    const foot = h('div', { class: 'suggest-foot' });
    choice = which(ctx, { subjects: subjects(), touched, onchange: relabel });
    foot.append(note, btn, h('button', { type: 'button', class: 'btn', onclick: back }, 'Not now'));
    const card = h('section', { class: 'card ask-card', 'aria-label': 'What the AI suggests' }, lead(h('b', null, title())), nodes, choice.el, foot);

    const empty = () => {
      const a = parts.attribute;
      const wanted = [];
      if (a) wanted.push(['name', a.name], ...(a.by_archive ? a.names.map((n, i) => [`value${i}`, n]) : [['rule', a.rule]]));
      if (parts.instruction) wanted.push(['instruction', parts.instruction.text]);
      return wanted.find(([, text]) => !text.trim());
    };

    // Stores what is in the card, the attribute first. Each part stored leaves the card, so that a press after a
    // failure adds only what is still missing.
    async function store(made) {
      const a = parts.attribute;
      if (a) {
        const verbed = a.do;
        if (a.do === 'add') {
          made.attribute = { ...a, key: (await api.post('/api/attributes', draftOf(a), LIMIT)).key };
        } else {
          if (a.do === 'put_back') {
            await api.post('/api/attributes/put-back', { key: a.key }, LIMIT);
            // Put back for good: should the rest fail, the next press must not put it back again.
            a.do = 'turn_on';
          }
          const patch = {};
          if (a.do !== 'change') patch.on = true;
          if (a.by_archive && a.name.trim() !== attribute.name) patch.name = a.name.trim();
          if (ruleChanged(a)) Object.assign(patch, { rule: oneLine(a.rule), rule_was: a.was });
          if (Object.keys(patch).length) await api.patch(`/api/attributes/${a.key}`, patch, LIMIT);
          made.attribute = { ...a };
          for (const [i, v] of a.values.entries()) {
            const typed = a.names[i].trim();
            if (typed === v.name) continue;
            try { await api.post(`/api/taxonomy/${a.key}/${v.id}/rename`, { name: typed }, LIMIT); } catch (e) { ctx.toast(`${a.name} is on, but ${quoted(v.name)} was not renamed. ${e.message}`, { kind: 'bad' }); }
          }
        }
        made.way = way(a);
        made.attribute.do = verbed;
        takeOut('attribute');
        attributesChanged();
        // The documents offer what /api/me last said. Not waited for: the box is held meanwhile.
        ctx.refreshMe().catch(() => {});
      }
      if (parts.instruction) {
        const text = oneLine(parts.instruction.text);
        const now = await api.post('/api/rules/add', { text, version: instructions().version }, LIMIT);
        made.ours = waitedFor();
        added(now);
        made.instruction = text;
      }
    }

    // What became of an attribute that is stored, where the rest was not.
    const stands = (a) => `${a.name.trim()}${{ add: ' is added', turn_on: ' is on', put_back: ' is back', change: '’s rule is changed' }[a.do]}`;

    async function problem(e, made) {
      const a = parts.attribute;
      if (a && e.stale) {
        const now = (await api.get('/api/attributes', LIMIT).catch(() => null))?.attributes.find((x) => x.key === a.key);
        if (now) a.was = now.rule;
        stale.hidden = false;
        stale.replaceChildren('This rule has changed since. Look at it again.', now ? h('p', null, `It now says: ${quoted(now.rule)}`) : '');
        drawDiff();
        tellFull();
        choice.refresh(subjects());
        // A phone's buttons stick over the foot of the card, where this would be hidden.
        if (waitedFor()) stale.scrollIntoView({ block: 'center' });
        return;
      }
      note.hidden = false;
      const rest = made.attribute?.do === 'add' ? 'the instruction isn’t.' : 'the instruction isn’t added.';
      note.textContent = made.attribute ? `${stands(made.attribute)}, but ${rest} ${wording(e)}` : wording(e);
    }

    async function press() {
      const gap = empty();
      if (gap) { card.querySelector(`[data-f="${gap[0]}"]`).focus(); return; }
      // What was on the button as it was pressed is what is agreed.
      const filed = choice.chosen();
      const agreed = choice.agreed();
      const onButton = document.activeElement === btn;
      const made = {};
      adding = true;
      stale.hidden = true;
      note.hidden = true;
      fullSaid = '';
      clearTimeout(timer);
      card.querySelectorAll('input, textarea, select').forEach((x) => { x.disabled = true; });
      const release = hold();
      try {
        await store(made);
      } catch (e) {
        adding = false;
        card.querySelectorAll('input, textarea, select').forEach((x) => { x.disabled = false; });
        choice.refresh(subjects());
        relabel();
        await problem(e, made);
        release();
        // The button waits for its cost again, which would drop the keyboard to the page.
        if (onButton && btn.disabled && [btn, document.body].includes(document.activeElement)) card.querySelector('.suggest-foot .btn:not(.primary)').focus({ preventScroll: true });
        // The attribute is stored, and a next press would add the instruction only: its filling is offered.
        if (filed && made.attribute) {
          const a = made.attribute;
          offer(ctx, { subject: { key: a.key, way: made.way }, text: `${stands(a)}, but nothing was started on the filed documents`, name: a.name.trim() });
        }
        return;
      }
      const ours = made.ours ?? waitedFor();
      release(ours);
      // Words typed since this was asked are not part of what was added.
      if (field.value.trim() === requested) clear();
      else { drop(); paint(); }
      if (ours) field.focus({ preventScroll: true });
      const a = made.attribute;
      let what = 'Instruction added';
      if (a) {
        what = { add: `${a.name.trim()} added`, turn_on: `${a.name.trim()} is on`, put_back: `${a.name.trim()} is back`, change: `${a.name.trim()}’s rule changed` }[a.do];
        if (made.instruction) what += `, and an instruction,`;
      }
      if (!filed) { ctx.toast(`${what} for new documents`, { kind: 'ok' }); return; }
      const run = [];
      if (a) run.push({ key: a.key, way: made.way });
      if (made.instruction) run.push({ rules: [made.instruction] });
      if (!await start(ctx, run, agreed)) offer(ctx, { subject: run, text: `${what}, but nothing was started on the filed documents`, name: a?.name.trim() });
    }
    btn.addEventListener('click', () => busy(btn, press));

    const take = waitedFor();
    // Which documents is a choice, not a change to what was suggested.
    card.addEventListener('input', (e) => { if (e.target.type !== 'radio') touchedCard = true; });
    show('card', ...(cannot ? [cantLine(cannot)] : []), card);
    tellFull();
    relabel();
    recheck = (now) => {
      if (adding) return;
      if (now) {
        list = now;
        stored = attribute && list.attributes.find((x) => x.key === attribute.key);
      }
      tellFull();
      relabel();
    };
    card.querySelectorAll('textarea').forEach(fit);
    // A plain instruction is two presses of Enter: the choice that stands costs nothing.
    if (take) {
      (btn.disabled ? card.querySelector('.suggest-foot .btn:not(.primary)') : btn).focus({ preventScroll: true });
      card.scrollIntoView({ block: 'nearest' });
    }
    say(`${cannot ? `${cannot} ` : ''}${title()}${parts.attribute?.do === 'add' ? `: ${parts.attribute.name}` : ''}. Change it, or press ${verb()}.`);
  }

  const resized = () => el.querySelectorAll('textarea').forEach(fit);
  addEventListener('resize', resized);
  addCleanup(() => { turn += 1; clearTimeout(timer); removeEventListener('resize', resized); });

  paint();
  el.replaceChildren(h('section', { class: 'ask' }, h('label', { class: 'ttl', for: 'ask' }, 'What should the AI do with your documents?'), field, help, out));
  // Measured again once its own padding holds.
  requestAnimationFrame(() => fit(field));
  styled.then(() => requestAnimationFrame(() => fit(field)));
  api.get('/api/rule-advice?list=filing').then((r) => { noAI = !r.ready; paint(); }, () => {});

  // Called when the instructions change, and with the new list when the attributes do.
  return { listsChanged: (attributes) => recheck?.(attributes) };
}
