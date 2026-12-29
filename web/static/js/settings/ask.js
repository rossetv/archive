// The line that takes a request in plain words, and what the AI suggests for it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy, session, PERSON, SAVE_LIMIT } from '../api.js';
import { KINDS, kindWords } from '../attributes.js';
import { say } from './ui.js';
import { diff } from './diff.js';
import * as motion from './motion.js';
import { held, post, read } from './save.js';
import { which, start, offer } from './reprocess.js';
import { readUnpaid, unpaid } from './advice.js';

// The chip, what it asks with, and what tells that an instruction says it already.
const IDEAS = [
  ['British English', 'Always write in British English', /british english/i],
  ['Country of issue', 'I want all documents to have an attribute with their country of issue', /country of issue/i],
];
const MOST_INSTRUCTIONS = 40;
// Longer than the server gives the AI.
const ANSWER_LIMIT = 90_000;
// An add is given as long as any save: the line is dead while one is on its way.
const LIMIT = { timeout: SAVE_LIMIT };
// What was typed outlives the page, for the person who typed it.
const KEPT = 'archive-ask';
const WORDS = 'Tell Archive how to file, in your own words';
// An example says more than the name of the field does.
const EXAMPLE = 'Tell Archive how to file, such as “School letters start with the school year”';
const WORKING = 'Working out what to add…';
const ALL_FULL = 'You have all 40 instructions. Delete one to add this.';
const CHANGED = 'Your instructions changed while you were here, so this press added nothing. Press again to add it.';
const UNANSWERED = 'No answer came back, so it may or may not have been added. Look at the sheet before you try again.';
const ORIGIN = 'Digital-born when the file was made on a computer, Scanned when its pages are pictures of paper. Archive sees this in the file itself. A scanner’s PDF that carries its own text counts as Digital-born.';
const VERB = { add: 'Add', turn_on: 'Turn on', put_back: 'Put back', change: 'Change' };
const providers = () => h('a', { href: '#/settings/ai' }, 'Settings, AI');
// Why the AI gave no answer, as the pages that check a rule word it.
const FAILED = {
  busy: () => ['Archive is busy.'],
  key: () => ['The AI key can’t be used. Replace it in ', providers(), '.'],
  billing: () => [`The AI account ${unpaid().is}. ${unpaid().fix}, then press Test in `, providers(), '.'],
};
const unanswered = () => ['The AI didn’t answer.'];

const oneLine = (text) => text.trim().replace(/\s*\n\s*/g, ' ');
const fit = (el) => {
  el.style.height = 'auto';
  el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`;
};
const quoted = (text) => `“${text}”`;

export function kept(key = KEPT) {
  try {
    const { who, text } = JSON.parse(session.get(key));
    return who === session.get(PERSON) ? text : '';
  } catch {
    return '';
  }
}
export function keep(text, key = KEPT) {
  if (text) session.set(key, JSON.stringify({ who: session.get(PERSON), text }));
  else session.drop(key);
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

const looks = new WeakMap();
// Whether an AI works, read once for the line in el: the sheet waits for it too, so that the two are drawn at once.
export function firstLook(el) {
  if (!looks.has(el)) looks.set(el, api.get('/api/rule-advice?list=filing').catch(() => null));
  return looks.get(el);
}

export function askLine(el, p, { instructions, added, attributesChanged, ideasChanged }) {
  const ctx = p.ctx;
  let turn = 0;
  // What stands under the line: '', 'working', 'question', 'card', 'cant', 'failed' or 'refused'.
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
  // Words put in the line by an idea are not typed, so leaving what they brought loses nothing.
  let fromIdea = false;

  const field = h('input', {
    class: 'field', type: 'text', maxlength: 1000, autocomplete: 'off', 'aria-label': WORDS, placeholder: matchMedia('(width < 700px)').matches ? 'Tell Archive how to file' : EXAMPLE,
    oninput: () => { fromIdea = false; keep(field.value); moved(); },
    onkeydown: (e) => { if (e.key === 'Enter' && e.isComposing) e.preventDefault(); },
  });
  field.value = kept();
  const go = h('button', { type: 'submit', class: 'round amber' });
  const side = h('div', { class: 'ideas' });
  const hint = h('p', { class: 'hint wide' });
  const out = h('div', { class: 'proposal-host' });
  const form = h('form', { class: 'tell', onsubmit: (e) => { e.preventDefault(); submit(); } }, field, go);
  const root = h('section', { class: 'tell-line' }, form, side, hint, out);

  function submit() {
    if (!field.value.trim()) { field.focus(); return; }
    // What stands may have been typed into, which asking again would replace.
    if (state === 'card' || state === 'working' || touchedCard) return;
    if (noAI) asWritten(); else request();
  }

  // Takes away what is under the line; a request on its way is forgotten.
  function drop(moving) {
    turn += 1;
    clearTimeout(timer);
    state = '';
    asked = [];
    recheck = null;
    touchedCard = false;
    // Only what the person sends away closes in sight: a gap still closing would move what is brought into it next.
    if (moving) motion.close(out, () => out.replaceChildren());
    else out.replaceChildren();
  }
  // Other words in the line. A suggestion or an answer somebody typed stays, or their changes would go with one key.
  function moved() {
    if (state && !touchedCard) drop();
    paint();
  }
  const clear = () => { keep(''); field.value = ''; drop(); paint(); p.clean(el); };
  const back = () => { if (fromIdea && !touchedCard) { keep(''); field.value = ''; } drop(true); paint(); field.focus(); };
  const show = (now, ...nodes) => {
    const at = el.contains(document.activeElement);
    state = now;
    motion.open(out, () => out.replaceChildren(...nodes));
    paint();
    // What was pressed may have gone, and the keyboard with it.
    if (at && !el.contains(document.activeElement)) (out.querySelector('button') || field).focus({ preventScroll: true });
  };

  const button = (label, press, kind = 'small ghost') => h('button', { type: 'button', class: `btn ${kind}`, onclick: press }, label);
  const writtenButton = (label = 'Add it as written', kind) => button(label, (e) => busy(e.currentTarget, asWritten), kind);
  const idea = (label) => {
    // While a suggestion is being stored the line is inert, and asking anew would lose its answer.
    if (root.inert) return;
    const [, words] = IDEAS.find(([name]) => name === label);
    // Asked already, or answered: asking again would be paid for twice.
    if (['working', 'question', 'card', 'cant'].includes(state) && requested === words) { field.focus({ preventScroll: true }); return; }
    field.value = words;
    fromIdea = true;
    keep(words);
    field.focus({ preventScroll: true });
    // A card that was typed into stays, and says how to be rid of it.
    if (touchedCard) { paint(); return; }
    drop();
    request();
  };

  // The ideas the sheet has not got, as it is now.
  const spare = () => {
    const texts = instructions()?.texts ?? held('rules')?.rules.map((r) => r.text) ?? [];
    return IDEAS.filter(([, , said]) => !texts.some((t) => said.test(t)));
  };
  let offered = '';
  // An idea takes the field, so none is given out while words somebody typed are in it.
  const free = () => (noAI || (field.value.trim() && !fromIdea) ? [] : spare().map(([label]) => label));

  function paint() {
    const text = field.value.trim();
    const was = offered;
    offered = String([noAI, ...free()]);
    if (was !== offered) ideasChanged?.();
    go.setAttribute('aria-label', noAI ? 'Add this instruction' : 'Suggest');
    go.replaceChildren(icon(noAI ? 'plus' : 'sparkle', 's'));
    // Where nothing under the line offers it already.
    const idle = !state || state === 'refused';
    let beside = [];
    if (!noAI) beside = text && idle ? [writtenButton('Add as written', 'small')] : [];
    side.replaceChildren(...beside);
    side.hidden = !beside.length;
    let said = [];
    if (noAI) said = ['No AI is working, so what you write is added word for word. ', h('button', { type: 'button', class: 'sb-words', onclick: () => p.go('ai') }, 'Set one up')];
    else if (touchedCard && text && text !== requested) said = [`To ask about these words, press “${state === 'question' ? 'Never mind” on the question. Your answer to it is dropped.' : 'Not now” on the suggestion. Your changes to it are dropped.'}`];
    hint.replaceChildren(...said);
    hint.hidden = !said.length;
  }

  // Whether an answer may take the keyboard: not from somebody who has gone on to something else, whose next
  // space would press a button. Nothing focused is what a pressed button that has gone leaves.
  const waitedFor = () => document.activeElement === document.body || root.contains(document.activeElement);

  // Nothing here can be pressed or typed while what was pressed is stored. Returns what lifts that again.
  function hold() {
    const at = document.activeElement;
    root.inert = true;
    return (ours = true) => {
      root.inert = false;
      if (ours && at?.isConnected && document.activeElement === document.body) at.focus({ preventScroll: true });
    };
  }

  const noRoom = () => {
    const held = instructions();
    return Math.max(held?.stored ?? 0, held?.texts.length ?? 0) >= MOST_INSTRUCTIONS ? ALL_FULL : '';
  };

  // One instruction at the top, in its turn with every other save of the list.
  const addInstruction = (text) => post('rules', (held) => api.post('/api/rules/add', { text, version: held.version }, LIMIT))
    // The list this page holds is out of date: the next press goes with the new one.
    .catch(async (e) => { if (e.stale) await read('rules').catch(() => {}); throw e; });

  const wording = (e) => {
    if (e.unanswered) return UNANSWERED;
    if (e.stale) return CHANGED;
    return e.message.toLowerCase() === 'full' ? ALL_FULL : e.message;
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
      const now = await addInstruction(text);
      // Asked before the list is drawn anew, which drops the keyboard of somebody typing in it.
      ours = waitedFor();
      added?.(now);
    } catch (e) {
      release();
      if (!p.open) ctx.toast(`Not added: ${text}`, { kind: 'bad' });
      else if (e.stale) p.unsaved({ stale: true });
      else if (e.unanswered) p.unsaved({ again: asWritten });
      else refused(wording(e));
      return;
    } finally {
      writing = false;
    }
    release(ours);
    clear();
    p.saved();
    p.changed('filing');
    if (ours) field.focus({ preventScroll: true });
    offer(ctx, { subject: { rules: [text] }, text: 'Added for new documents', at: root });
  }

  const refused = (text) => { drop(); show('refused', h('p', { class: 'result bad', role: 'alert' }, h('span', { class: 'dot bad' }), text)); };

  const waiting = () => h('p', { class: 'result', role: 'status' }, h('span', { class: 'dot busy' }), WORKING, writtenButton(), button('Never mind', back));

  async function request() {
    // An answer goes with the words its question was about, whatever the line says by now.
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
    if (got.fault === 'billing') await readUnpaid();
    if (mine !== turn) return;
    if (got.failed) failed(got.fault);
    else if (got.question) question(got);
    else if (got.attribute || got.instruction) proposal(got, attributes);
    else cant(got.cannot);
  }

  function failed(fault) {
    show('failed', h('p', { class: 'result bad', role: 'alert' }, h('span', { class: 'dot bad' }), h('span', null, (FAILED[fault] || unanswered)()),
      button('Try again', () => request(), 'small'), writtenButton()));
  }

  const cantLine = (text) => h('p', { class: 'result', role: 'status' }, icon('info', 's'), h('span', null, text));
  function cant(text) {
    const line = cantLine(text);
    line.append(writtenButton(), button('Never mind', back));
    show('cant', line);
    say(text);
  }

  function question({ question: words, answers }) {
    const own = h('input', { class: 'field', 'aria-label': 'Your own answer', placeholder: 'In your own words', maxlength: 1000 });
    const reply = (answer) => {
      asked = [...asked, { question: words, answer }];
      request();
    };
    const send = h('button', { type: 'submit', class: 'btn small', disabled: true }, 'Answer');
    own.addEventListener('input', () => { send.disabled = !own.value.trim(); touchedCard = !send.disabled; paint(); });
    const head = h('p', { class: 'ask-q', tabindex: '-1' }, h('b', null, 'One question first. '), words);
    const take = waitedFor();
    show('question', h('section', { class: 'offer ask-card', 'aria-label': 'A question' }, head,
      h('div', { class: 'chips' }, answers.map((a) => h('button', { type: 'button', class: 'chip small', onclick: () => reply(a) }, a)),
        h('form', { class: 'add-line own', onsubmit: (e) => { e.preventDefault(); if (own.value.trim()) reply(own.value.trim()); } }, own, send),
        writtenButton(), button('Never mind', back))));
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
      if (a) subject = a.do === 'add' ? 'a detail' : { turn_on: `turn on ${attribute.name}`, put_back: `put back ${attribute.name}`, change: `change the rule of ${attribute.name}` }[a.do];
      return `Suggested: ${[subject, parts.instruction && 'an instruction'].filter(Boolean).join(' and ')}`;
    };
    const verb = () => (parts.attribute ? VERB[parts.attribute.do] : 'Add');
    const blocked = () => {
      const a = parts.attribute;
      if (a?.do === 'change' && !ruleChanged(a)) return `The rule is as it was, so there is nothing to change.${parts.instruction ? ' Leave it out to add the instruction.' : ''}`;
      if (a && a.do !== 'change' && !stored?.on && list.on >= list.most) return `Twelve details are on already. Turn one off to ${a.do === 'add' ? 'add this' : 'turn this on'}.`;
      return parts.instruction ? noRoom() : '';
    };

    const note = h('p', { class: 'result bad', role: 'alert', hidden: true });
    // What the note was last told of the lists, so that a failure it shows since is not wiped.
    let fullSaid = '';
    const tellFull = () => {
      const full = blocked();
      if (full === fullSaid) return;
      fullSaid = full;
      note.textContent = full;
      note.hidden = !full;
    };
    const btn = h('button', { type: 'button', class: 'btn primary small' });
    const relabel = () => {
      if (!choice || adding) return;
      btn.textContent = choice.label(verb());
      const waited = btn.disabled;
      btn.disabled = Boolean(blocked()) || !choice.ready();
      // The keyboard that rested on the card while the button waited.
      if (waited && !btn.disabled && document.activeElement === card) btn.focus({ preventScroll: true });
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

    const labelled = (text, control, small) => h('label', { class: 'labelled' }, h('span', null, text), control, small && h('small', null, small));
    const grow = (value, attrs) => h('textarea', { class: 'field grow', rows: '1', maxlength: 1000, ...attrs }, value);
    const pieces = {};
    const piece = (key, badge, body) => {
      pieces[key] = h('div', { class: 'piece' },
        attribute && instruction && h('div', { class: 'piece-h' }, h('h4', null, badge),
          h('button', { type: 'button', class: 'btn ghost small', 'aria-label': `Leave out: ${badge}`, onclick: () => leaveOut(key) }, 'Leave out')),
        body);
      return pieces[key];
    };
    const takeOut = (key) => {
      delete parts[key];
      pieces[key].remove();
      card.querySelector('.piece-h')?.remove();
      tellFull();
    };
    // While the button waits the keyboard rests on the card, where Enter drops nothing.
    const hand = () => (btn.disabled ? card : btn).focus({ preventScroll: true });
    const leaveOut = (key) => {
      takeOut(key);
      touchedCard = true;
      choice.refresh(subjects());
      hand();
      say(title());
    };

    // Under a rule that changes what was stored.
    const diffed = h('div', { class: 'ask-diff' });
    const drawDiff = () => {
      const a = parts.attribute;
      diffed.replaceChildren(...(ruleChanged(a) && a.rule.trim() ? changes(oneLine(a.was), oneLine(a.rule)).map((line) => h('p', { class: 'hint' }, line)) : []));
    };
    const stale = h('div', { class: 'result bad', role: 'alert', hidden: true });

    const attributePiece = () => {
      const a = parts.attribute;
      const name = () => h('input', { class: 'field compact', value: a.name, maxlength: 40, 'data-f': 'name', oninput: (e) => { a.name = e.target.value; if (a.by_archive) return; edited(); } });
      const rule = () => grow(a.rule, { 'data-f': 'rule', oninput: (e) => { a.rule = e.target.value; fit(e.target); drawDiff(); edited(); } });
      if (!existing) {
        const kind = h('select', { class: 'field compact', onchange: (e) => { a.kind = e.target.value; edited(); } }, KINDS.map((k) => h('option', { value: k, selected: k === a.kind }, kindWords(k).name)));
        return piece('attribute', 'A new detail', [
          !instruction && h('h4', null, 'A new detail'),
          h('div', { class: 'form' }, labelled('Name', name()), labelled('What goes in it', kind, 'You can’t change this later.')),
          labelled('Rule', rule())]);
      }
      const on = a.do === 'change';
      const gone = a.do === 'put_back';
      const body = [
        h('p', { class: 'known' }, h('b', null, a.name), stored?.builtin && h('span', null, stored.line), h('span', { class: 'badge tiny' }, on ? 'On' : gone ? 'Deleted' : 'Off')),
        h('p', { class: 'hint' }, on ? 'You have this detail already, so its rule changes and no second one is added.'
          : gone ? 'You had this detail and deleted it. It comes back, so no second one is added.'
            : 'You have this detail already. It is only turned off, so no second one is added.')];
      if (a.by_archive) {
        const value = (i) => h('input', { class: 'field compact', value: a.names[i] ?? '', maxlength: 60, 'data-f': `value${i}`, oninput: (e) => { a.names[i] = e.target.value; } });
        body.push(labelled('Name', name()), a.values.length === 2 && h('div', { class: 'form' }, labelled('Is either', value(0)), labelled('Or', value(1))), h('p', { class: 'hint' }, ORIGIN));
      } else {
        drawDiff();
        body.push(labelled('Rule', rule()), diffed, stale);
      }
      return piece('attribute', { turn_on: 'Turn on', put_back: 'Put back', change: 'Change the rule' }[a.do], body);
    };

    const nodes = [];
    if (attribute) nodes.push(attributePiece());
    if (instruction) {
      nodes.push(piece('instruction', 'A new instruction', [
        h('div', { class: 'ask-note' }, grow(instruction, { class: 'note-edit', 'aria-label': 'Instruction', 'data-f': 'instruction', oninput: (e) => { parts.instruction.text = e.target.value; fit(e.target); edited(); } })),
        h('p', { class: 'hint' }, 'Goes to the top of your list, so it wins where two disagree.')]));
    }

    choice = which(ctx, { subjects: subjects(), touched, onchange: relabel });
    const card = h('section', { class: 'proposal ask-card', tabindex: '-1', 'aria-label': 'What the AI suggests' },
      h('div', { class: 'proposal-what' }, nodes),
      h('div', { class: 'proposal-side' }, choice.el, note, h('div', { class: 'acts' }, btn, writtenButton('Use my own words'), button('Not now', back))));

    const empty = () => {
      const a = parts.attribute;
      const wanted = [];
      if (a) wanted.push(['name', a.name], ...(a.by_archive ? a.names.map((n, i) => [`value${i}`, n]) : [['rule', a.rule]]));
      if (parts.instruction) wanted.push(['instruction', parts.instruction.text]);
      return wanted.find(([, text]) => !text.trim());
    };

    // Stores what is in the card, the detail first. Each part stored leaves the card, so that a press after a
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
        attributesChanged?.();
        p.changed('filing');
        // The documents offer what /api/me last said. Not waited for: the line is held meanwhile.
        ctx.refreshMe().catch(() => {});
      }
      if (parts.instruction) {
        const text = oneLine(parts.instruction.text);
        const now = await addInstruction(text);
        made.ours = waitedFor();
        added?.(now);
        p.changed('filing');
        made.instruction = text;
      }
    }

    // What became of a detail that is stored, where the rest was not.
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
        if (onButton && btn.disabled && [btn, document.body].includes(document.activeElement)) hand();
        // The detail is stored, and a next press would add the instruction only: its filling is offered.
        if (filed && made.attribute) {
          const a = made.attribute;
          offer(ctx, { subject: { key: a.key, way: made.way }, text: `${stands(a)}, but nothing was started on the filed documents`, name: a.name.trim(), at: root });
        }
        return;
      }
      const ours = made.ours ?? waitedFor();
      release(ours);
      // Words typed since this was asked are not part of what was added.
      if (field.value.trim() === requested) clear();
      else { drop(); paint(); }
      p.saved();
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
      if (!await start(ctx, run, agreed)) offer(ctx, { subject: run, text: `${what}, but nothing was started on the filed documents`, name: a?.name.trim(), at: root });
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
      hand();
      card.scrollIntoView({ block: 'nearest' });
    }
    say(`${cannot ? `${cannot} ` : ''}${title()}${parts.attribute?.do === 'add' ? `: ${parts.attribute.name}` : ''}. Change it, or press ${verb()}.`);
  }

  const resized = () => el.querySelectorAll('textarea').forEach(fit);
  addEventListener('resize', resized);
  p.onClose(() => { turn += 1; clearTimeout(timer); removeEventListener('resize', resized); });
  // A question or a suggestion has no field of its own to count, and would go unasked.
  p.dirty(() => (state === 'question' || state === 'card') && (!fromIdea || touchedCard || asked.length > 0));

  // Nothing is drawn until it is known whether an AI works and what the sheet holds, so that no button changes under
  // the finger.
  Promise.all([firstLook(el), held('rules') || read('rules').catch(() => {})]).then(([r]) => {
    noAI = r ? !r.ready : false;
    paint();
    el.replaceChildren(root);
  });

  // Called when the instructions change, and with the new list when the details do.
  return {
    // Ideas stand where what they add will stand: a detail's among the details, an instruction's under the sheet.
    ideas: free,
    idea,
    listsChanged: (attributes) => {
      recheck?.(attributes);
      // Drawn anew only for another choice of ideas, or one the keyboard rests on would drop it.
      if (String([noAI, ...free()]) !== offered) paint();
    },
  };
}
