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
import { post, released } from './save.js';
import { noteSaved, tellCount } from './advice.js';
import { dot, textButton, tileHead } from './parts.js';

// rules/<id> is an instruction or a clash, attributes/<key> a detail; without the second part, the whole of it.
function named(arg) {
  const [list, ...rest] = (arg || '').split('/');
  const name = rest.join('/') || undefined;
  return { rule: list === 'rules' ? name : undefined, key: list === 'attributes' ? name : undefined };
}

// Long enough to read the line and choose between its two presses.
const UNDO_MS = 12_000;
const NO_AI = ['ai_down', 'no_credit', 'key_refused', 'no_key'];
// The heading of an instruction is what stands before its colon.
const NAMED = /^([^.!?:\n]{1,40}):\s+(.+)$/s;
const count = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const quietly = (load) => load.catch(() => null);

// Outlives the tile being drawn anew, as the words not added yet do, which a reload keeps too.
let added = null;
const DRAFT = 'archive-tell';
// From the tile to the panel it opens: the instruction whose filed documents are to be asked about.
let wanted = '';

async function add(ctx, changed, redraw) {
  const text = ask.kept(DRAFT).trim();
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
  ask.keep('', DRAFT);
  clearTimeout(added?.timer);
  const mine = { id: now.added, version, text: now.rules.find((x) => x.id === now.added).text };
  mine.timer = setTimeout(async () => {
    // A press held across this moment is let through first.
    await released();
    if (added !== mine) return;
    added = null;
    redraw();
  }, UNDO_MS);
  added = mine;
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

// The press beside Undo, only where the panel would offer the same after adding: something is filed and an AI works.
function alsoFiled(ctx, { attributes, ready }, open) {
  const { text } = added;
  // Only somebody who sees every document is told how many there are.
  const full = ctx.me().all_collections && ctx.can('view');
  if (ready === false || (full && !attributes.filed)) return null;
  const which = !full ? 'those' : attributes.filed === 1 ? 'the one' : `the ${attributes.filed.toLocaleString('en-GB')}`;
  return textButton(`Also ${which} filed?`, () => { wanted = text; open('rules'); }, 'also');
}

// The question the panel's own offer leads to, at the top of the sheet.
function askFiled(p, sheet, slot, held, text) {
  const at = held.texts.indexOf(text);
  if (at < 0) { p.ctx.toast('That instruction has been changed or taken off since.'); return; }
  sheet.querySelectorAll('.sb-line')[at]?.classList.add('fresh');
  // A panel closed meanwhile is asked nothing, so that no estimate is paid for.
  const asking = (content, options) => {
    if (p.open) return p.ctx.sheet(content, options);
    options.onClose();
    return { close() {}, panel: h('div') };
  };
  reprocess.ask({ ...p.ctx, sheet: asking }, { rules: [text] }, { at: slot });
}

// The first of these that applies.
function line(ctx, data, { changed, redraw, open }) {
  const { rules: held, attributes, pairs, waiting, runs } = data;
  const quiet = (cls, ...text) => h('p', { class: ['sb-quiet', cls] }, ...text);
  if (added) return quiet('undo', h('span', null, 'On top of the pile.'), h('span', { class: 'presses' }, textButton('Undo', () => undo(ctx, changed, redraw)), alsoFiled(ctx, data, open)));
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
    return { rules: held, attributes, ready: advised?.ready, pairs: advised?.pairs, waiting: arrivals?.needs_look_causes, runs };
  },
  draw(data, { ctx, changed, redraw, open }) {
    const [top] = data.rules.rules;
    const [, name, rest] = NAMED.exec(top?.text) || [];
    const field = h('input', { class: 'field', value: ask.kept(DRAFT), placeholder: 'Tell it how to file…', 'aria-label': 'Tell Archive how to file', maxlength: data.rules.max_length, autocomplete: 'off', oninput: (e) => ask.keep(e.target.value, DRAFT) });
    let sending = false;
    return [
      tileHead('Filing'),
      pile(top ? note({ name: name || 'Note', text: rest || top.text }) : blankNote('No instructions. The AI uses its own judgement.'), data.rules.rules.length),
      line(ctx, data, { changed, redraw: () => redraw(), open }),
      h('form', {
        class: 'tell',
        onsubmit: async (e) => {
          e.preventDefault();
          if (sending || !field.value.trim()) { field.focus(); return; }
          sending = true;
          await add(ctx, changed, () => redraw());
          sending = false;
        },
      }, field, h('button', { type: 'submit', class: 'round amber', 'aria-label': 'Add this instruction' }, icon('plus', 's'))),
    ];
  },
};

export const panel = {
  title: 'Filing', sub: 'How new documents are filed and described.', width: 1160, height: 790, styles: ['ask', 'rules', 'advice', 'reprocess', 'attributes', 'attribute', 'taxonomy'],
  async fill(p, arg) {
    const { rule, key } = named(arg);
    const about = wanted;
    wanted = '';
    const askBox = h('div', { class: 'tell-box' });
    // Everything about the documents already filed stands in one place, over both columns: the offer, the question
    // with its cost, the progress and the result. In sight whatever is open under it.
    const runs = h('div', { class: 'runs' });
    const slot = h('div', { class: 'offer-slot' });
    const filed = h('div', { class: 'filed-box', 'data-stays': true }, slot, runs);
    const sheet = h('div', { class: 'sheet-box' });
    const details = h('div', { class: 'side details' });
    p.body.append(askBox, filed, h('div', { class: 'two filing' }, h('div', { class: 'thing' }, sheet), details));

    // The parts call each other, and one may answer before the next is there.
    let line;
    let list;
    let card;
    let noted = [];
    const read = (got) => { noted = got; list?.detailsChanged(); };
    const changed = (now) => { line?.listsChanged?.(now); if (!now) card?.again(); p.changed('filing'); };
    const ideas = () => line?.ideas?.() || [];
    const idea = (label) => { p.body.scrollTo?.({ top: 0 }); line.idea(label); };
    const drawn = Promise.all([
      Promise.resolve(rules.sheet?.(sheet, p, { arg: rule, changed, askBox, slot, ideas, idea, details: () => noted, openDetail: (key) => card?.show(key) })).then((it) => { list = it; }),
      Promise.resolve(attributes.details?.(details, p, { key, changed, slot, ideas, idea, read, openLine: (id) => list?.open(id), turned: () => strips?.look() })).then((it) => { card = it; }),
    ]);
    line = ask.askLine?.(askBox, p, {
      instructions: () => list?.held(),
      added: (now) => list?.added(now),
      attributesChanged: () => card?.redraw(),
      ideasChanged: () => { card?.again(); list?.foot(); },
    });
    let ran;
    const watched = (runs) => {
      list?.watched(runs);
      const now = JSON.stringify(runs.map((r) => [r.id, r.state, r.undone]));
      if (ran !== undefined && ran !== now) card?.ran();
      ran = now;
    };
    // Until the card is there, a detail asked for is about to have its page turned to, which shows its own runs.
    const strips = reprocess.strips?.(p.ctx, { except: () => (card ? card.turnedTo() : key), onEdit: (run) => list?.reworded(run), onChange: watched });
    if (strips) runs.append(strips);
    await drawn;
    if (about && list && p.open) askFiled(p, sheet, slot, list.held(), about);
  },
};
