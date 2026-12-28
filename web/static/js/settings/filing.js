// Filing's tile and panel. The panel is four modules in one frame: the line on top, the sheet of instructions, and
// beside it the card of details, with what goes through filed documents on it.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, SAVE_LIMIT } from '../api.js';
import { blankNote, note, pile } from '../art.js';
import * as ask from './ask.js';
import * as attributes from './attributes.js';
import * as reprocess from './reprocess.js';
import * as rules from './rules.js';
import * as reads from './reads.js';
import { post } from './save.js';
import { noteSaved, tellCount } from './advice.js';
import { dot, textButton, tileHead } from './parts.js';

// rules/<id> is an instruction or a clash, attributes/<key> a detail; without the second part, the whole of it.
function named(arg) {
  const [list, ...rest] = (arg || '').split('/');
  const name = rest.join('/') || undefined;
  return { rule: list === 'rules' ? name : undefined, key: list === 'attributes' ? name : undefined };
}

const UNDO_MS = 7000;
const NO_AI = ['ai_down', 'no_credit', 'key_refused', 'no_key'];
// The heading of an instruction is what stands before its colon.
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const quietly = (load) => load.catch(() => null);

// Both outlive the tile being drawn anew: the instruction that can still be taken back, and words not added yet.
let added = null;
let draft = '';

async function add(ctx, changed, redraw) {
  const text = draft.trim();
  if (!text) return;
  let before;
  let version;
  const send = () => post('rules', async (copy) => {
    if (copy.rules.length >= copy.max) throw new Error(`You have all ${copy.max} instructions. Delete one to add this.`);
    before = copy.rules.map((x) => x.text);
    const answer = await api.post('/api/rules/add', { text, version: copy.version }, { timeout: SAVE_LIMIT });
    version = answer.version;
    return answer;
  });
  let now;
  try {
    // Somebody else has changed the list: it goes on top of theirs as well.
    now = await send().catch(async (e) => {
      if (!e.stale) throw e;
      await reads.rules();
      return send();
    });
  } catch (e) {
    ctx.toast(e.unanswered ? 'No answer came back, so it may or may not have been added.' : e.message, { kind: 'bad' });
    if (e.unanswered) changed('filing');
    return;
  }
  draft = '';
  clearTimeout(added?.timer);
  added = { id: now.added, version, timer: setTimeout(() => { added = null; redraw(); }, UNDO_MS) };
  noteSaved('filing', before, now.rules.map((x) => x.text));
  tellCount();
  changed('filing');
}

// Puts the list back as it was, and only while nobody has changed it since.
async function undo(ctx, changed, redraw) {
  const { id, version, timer } = added;
  clearTimeout(timer);
  added = null;
  redraw();
  try {
    await post('rules', (copy) => {
      if (copy.version !== version) throw Object.assign(new Error('stale'), { stale: true });
      return api.put('/api/rules', { version, rules: copy.rules.filter((x) => x.id !== id) });
    });
    tellCount();
  } catch (e) {
    ctx.toast(e.stale ? 'Not undone: the instructions have changed since. Take it off the sheet instead.' : e.message, { kind: 'bad' });
  }
  changed('filing');
}

// The first of these that applies.
function line(ctx, { rules: held, attributes, pairs, waiting, runs }, changed, redraw) {
  const quiet = (cls, ...text) => h('p', { class: ['sb-quiet', cls] }, ...text);
  if (added) return quiet('undo', 'On top of the pile.', textButton('Undo', () => undo(ctx, changed, redraw)));
  const stuck = NO_AI.reduce((n, cause) => n + (waiting?.[cause] || 0), 0);
  if (stuck) return quiet('', `${count(stuck, 'document waits', 'documents wait')} for the AI`);
  const texts = held.rules.map((x) => x.text.trim());
  const clash = (pairs || []).find((x) => !x.kept && x.texts.every((t) => texts.includes(t.trim())));
  if (clash) return quiet('warnish', dot('warn'), clash.same ? 'Two instructions say the same' : 'Two instructions clash');
  if ((runs || []).some((x) => x.state === 'running' && !x.undone)) return quiet('', dot('busy'), ' Going through filed documents');
  return quiet('', `${count(held.rules.length, 'instruction', 'instructions')}, ${count(attributes.attributes.filter((x) => x.on).length, 'detail', 'details')} noted`);
}

export const tile = {
  open: 'Open Filing',
  load: async (ctx) => {
    const [held, attributes, advised, arrivals, runs] = await Promise.all([reads.rules(), reads.attributes(),
      quietly(api.get('/api/rule-advice?list=filing')), ctx.can('view') ? quietly(api.get('/api/arrivals')) : null, quietly(reads.runs())]);
    return { rules: held, attributes, pairs: advised?.pairs, waiting: arrivals?.needs_look_causes, runs };
  },
  draw(data, { ctx, changed, redraw }) {
    const [top] = data.rules.rules;
    const [, name, rest] = NAMED.exec(top?.text) || [];
    const field = h('input', { class: 'field', value: draft, placeholder: 'Tell it how to file…', 'aria-label': 'Tell Archive how to file', maxlength: data.rules.max_length, autocomplete: 'off', oninput: (e) => { draft = e.target.value; } });
    let sending = false;
    return [
      tileHead('Filing'),
      pile(top ? note({ name: name || 'Note', text: rest || top.text }) : blankNote('No instructions. The AI uses its own judgement.'), data.rules.rules.length),
      line(ctx, data, changed, () => redraw()),
      h('form', {
        class: 'tell',
        onsubmit: async (e) => {
          e.preventDefault();
          if (sending || !draft.trim()) { field.focus(); return; }
          sending = true;
          await add(ctx, changed, () => redraw());
          sending = false;
        },
      }, field, h('button', { type: 'submit', class: 'round amber', 'aria-label': 'Add this instruction' }, icon('plus', 's'))),
    ];
  },
};

export const panel = {
  title: 'Filing', width: 1160, height: 790, styles: ['ask', 'rules', 'advice', 'reprocess', 'attributes', 'attribute', 'taxonomy'],
  async fill(p, arg) {
    const { rule, key } = named(arg);
    const askBox = h('div', { class: 'tell-box' });
    const runs = h('div', { class: 'runs' });
    const sheet = h('div', { class: 'sheet-box' });
    const details = h('div', { class: 'side details' });
    p.body.append(askBox, h('div', { class: 'two filing' }, h('div', { class: 'thing' }, sheet), details));

    // The parts call each other, and one may answer before the next is there.
    let line;
    let list;
    let card;
    const changed = (now) => { line?.listsChanged?.(now); p.changed('filing'); };
    const drawn = Promise.all([
      Promise.resolve(rules.sheet?.(sheet, p, { arg: rule, changed, askBox })).then((it) => { list = it; }),
      Promise.resolve(attributes.details?.(details, p, { key, changed, runs })).then((it) => { card = it; }),
    ]);
    line = ask.askLine?.(askBox, p, {
      instructions: () => list?.held(),
      added: (now) => list?.added(now),
      attributesChanged: () => card?.redraw(),
    });
    const strips = reprocess.strips?.(p.ctx, { onEdit: (run) => list?.reworded(run), onChange: (now) => list?.watched(now) });
    if (strips) runs.append(strips);
    await drawn;
  },
};
