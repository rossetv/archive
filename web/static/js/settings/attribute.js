// One detail's page, turned to on the side of Filing's card (#/settings/attributes/:key). Everything on it saves as it
// is pressed, or as a field is left.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { button, choice, folderPicker, labelled, menu, nameField, part, quiet, textButton, toggle } from './parts.js';
import { held, read, saveNow } from './save.js';
import { ask, dismiss, offer, strips } from './reprocess.js';
import { advice, attributeRule, noteSaved, offerFor } from './advice.js';
import { deleteAttribute, seesTrash, senderWord, unnamed } from './attribute-delete.js';
import { values } from './values.js';
import { lineAbout, unheaded } from './subject.js';
import { dialog, submitter, notice } from './ui.js';

const LISTED = ['one', 'several', 'id'];
// These five have their own places on a row already.
const NO_ROWS = ['sender', 'type', 'person', 'tag', 'note'];

const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;

export async function detailPage(side, p, key, { changed, openLine }) {
  const resource = `attribute/${key}`;
  // The offer comes with the page, so that nothing under the rule moves when it arrives.
  const [all, waiting, cols] = await Promise.all([read('attributes'), offerFor(key), read('collections')
    // As on the board: the usual one first, then those with most documents.
    .then((r) => [...r.collections].sort((a, b) => (b.id === r.default_id) - (a.id === r.default_id) || b.documents - a.documents)).catch(() => [])]);
  let a = all.attributes.find((x) => x.key === key);
  if (!a || !side.isConnected) {
    if (side.isConnected) side.append(h('p', { class: 'hint' }, 'There is no such detail. It may have been deleted.'));
    return;
  }
  const ctx = p.ctx;
  // Deleting or merging could reach files somebody who sees only some collections does not know of.
  const full = ctx.me().all_collections;
  // Without the right to view, the count of filed documents is none whatever is filed.
  const counted = full && ctx.can('view');
  const others = () => a.other_collections || 0;
  const here = () => side.isConnected;
  const foot = h('div', { class: 'sb-foot' });
  const anchor = h('span', { hidden: true });
  const offers = h('div', { class: 'sb-offers' }, anchor);

  // What was chosen and is still on its way, by field: an earlier answer is not put over it.
  const going = new Map();
  const take = (got) => {
    const chosen = Object.fromEntries([...going.keys()].map((k) => [k, a[k]]));
    a = { ...got, ...chosen };
  };
  // Shows next at once and saves it. Once nothing more is on its way for a field, it shows what the server holds.
  // show() draws the control after either outcome; done(answer) follows a save, also one that Try again got through.
  const choose = async (next, change, { at, undo, show, done }) => {
    a = { ...a, ...next };
    for (const k of Object.keys(next)) going.set(k, (going.get(k) || 0) + 1);
    let waiting = true;
    const answered = () => {
      if (waiting) {
        waiting = false;
        for (const k of Object.keys(next)) {
          if (going.get(k) > 1) going.set(k, going.get(k) - 1);
          else going.delete(k);
        }
      }
      const stands = held(resource);
      if (stands) take(stands);
      if (here()) show();
    };
    await saveNow(p, resource, change, {
      at, undo,
      done: async (got) => {
        answered();
        if (here()) await done(got);
        // Left before the answer came: the list behind still shows what was.
        else await changed();
      },
    });
    if (waiting) answered();
  };

  /* ---------- the name, and on or off ---------- */

  const name = nameField('Name of the detail', a.name, { maxlength: 40 });
  const sub = h('p', { class: 'hint' });
  const off = h('p', { class: 'hint' }, 'Its values are kept, and come back when you turn it on.');
  const used = toggle(`Note the ${a.name}`, a.on, (on) => turn(on));
  const paintHead = () => {
    const where = a.documents ? `on ${docs(a.documents)}` : a.on ? 'for new documents' : 'off';
    sub.textContent = [a.line, where].filter(Boolean).join(' · ');
    used.setAttribute('aria-label', `Note the ${a.name}`);
    used.set(a.on);
    // Twelve on already, one more is refused.
    used.disabled = !a.on && all.on >= all.most;
    off.hidden = a.on;
  };
  const turn = (on) => {
    const show = () => used.set(a.on);
    return choose({ on }, (copy) => { copy.on = on; }, {
      at: used, undo: show, show,
      done: async () => {
        if (on) a.rule_edited = false;
        all.on += on ? 1 : -1;
        dismiss(key);
        paintHead();
        paintFoot();
        await changed();
        if (on && a.on) offer(ctx, { subject: { key, way: 'fill' }, documents: all.filed, text: `${a.name} is on for new documents`, label: 'Fill in older ones', name: a.name, at: anchor });
      },
    });
  };

  /* ---------- the rule, with what the AI thinks of it ---------- */

  const rule = h('textarea', { class: 'field sb-rule', rows: 3, maxlength: 1000, 'aria-label': 'What to write here' }, a.rule);
  const advised = h('div', { class: 'sb-advised' });
  // The rule the field was filled with: another's newer one, read since, must not be written over.
  let seen = a.rule;
  let advisor = null;
  let line;
  p.onClose(() => advisor?.stop());
  // Clearer words for this rule, where answers in Activity kept asking about the detail.
  let clearer = waiting;
  const readOffer = () => offerFor(key).then((found) => {
    clearer = found;
    if (here()) advisor?.offer([clearer], followOffer);
  });
  const followOffer = async (offered, how) => {
    if (how === 'keep') { clearer = null; await changed(); return; }
    const got = await read('attributes').catch(() => null);
    const now = got?.attributes.find((x) => x.key === key);
    if (how === 'use') {
      p.saved();
      p.changed('filing');
    }
    if (!now || !here()) { await changed(); return; }
    follow(now, changedName(), changedRule());
    if (how === 'use') {
      taken = { was: offered.was, now: offered.words };
      noteSaved(attributeRule(a), [], [a.rule]);
    }
    paintTyped();
    draw();
    ctx.refreshMe().then(changed, () => {});
    if (how === 'use') {
      if (running) dismiss(key);
      else if (a.on) offer(ctx, { subject: { key, way: 'redo' }, documents: all.filed, name: a.name, at: anchor });
    }
    readOffer();
  };
  const draw = () => {
    advisor?.stop();
    advised.replaceChildren();
    advisor = advice(attributeRule(a), undefined, 'rule', { flat: true });
    // Both before the line is attached: the page is not in the document yet when it is first drawn, and a line that
    // is not is dropped from those painted again.
    advisor.offer([clearer], followOffer);
    const held = a.advice;
    if (held?.verdict === 'works' && !held.due && !held.failed) advisor.accept(a.rule.trim());
    line = advisor.attach(advised, rule.value, (rewrite) => {
      taken = { was: seen, now: oneLine(rewrite) };
      rule.value = rewrite;
      paintTyped();
      // The suggestion is for the rule: a name being typed waits for Save.
      keepTyped({ ruleOnly: true });
    });
    advisor.load();
  };

  // What is typed, the name and the rule, holds only once Save is pressed. What is pressed is saved at once.
  const oneLine = (text) => text.replace(/\s*\n\s*/g, ' ').trim();
  // The rule as it was before the suggestion now saved, and a press to have it back.
  let taken = null;
  const took = h('p', { class: ['hint', 'sb-took'], hidden: true }, 'Changed. ', textButton('Put the wording back', () => {
    rule.value = taken.was;
    rule.focus({ preventScroll: true });
    paintTyped();
    keepTyped({ ruleOnly: true });
  }));
  // As seen is for the rule, the name the typing started from.
  let seenName = a.name;
  const changedName = () => name.value.trim() !== seenName;
  const changedRule = () => !a.by_archive && oneLine(rule.value) !== oneLine(seen);
  // What somebody else has saved and the note shows: the detail as it stands, null once deleted, else undefined.
  let told;
  const note = h('p', { class: 'sb-theirs', role: 'alert' });
  const tellTheirs = (now) => {
    told = now;
    note.replaceChildren(...(now === undefined ? [] : now === null
      ? [h('b', null, 'Someone else deleted this detail while you were writing.'), ' Save adds yours again, with nothing filled in. Cancel leaves it deleted.']
      : [h('b', null, 'Someone else changed this while you were writing.'),
        changedName() && now.name !== seenName && ` The name is now “${now.name}”.`,
        changedRule() && now.rule !== seen && ` The rule is now “${now.rule}”`,
        ' Save puts yours in its place. Cancel keeps theirs.'].filter(Boolean)));
  };
  // Shows what stands now in the fields, but for those told to hold what was typed.
  const follow = (now, keepName, keepRule) => {
    take(now);
    if (!keepName) { name.value = name.title = seenName = now.name; p.clean(name); }
    if (!keepRule) {
      seen = now.rule;
      if (!a.by_archive) { rule.value = now.rule; p.clean(rule); }
    }
    paintHead();
  };
  const keepIt = button('Save', () => keepTyped(), 'primary small');
  const dropIt = button('Cancel', async () => {
    // What is on its way cannot be called back.
    if (keepIt.hasAttribute('aria-busy')) return;
    if (told === null) { p.clean(side); await p.back(); await changed(); return; }
    const was = seen;
    follow(told || held(resource) || a);
    tellTheirs();
    paintTyped();
    if (seen !== was && !a.by_archive) draw();
    else line?.words(rule.value);
    (a.by_archive ? name : rule).focus({ preventScroll: true });
  }, 'ghost small');
  const pending = h('p', { class: 'hint', role: 'status' });
  const typedBar = h('div', { class: 'sb-typed', hidden: true }, note, pending, h('div', { class: 'acts' }, keepIt, dropIt));
  const paintTyped = () => {
    const [n, r] = [changedName(), changedRule()];
    const empty = !name.value.trim() ? 'It needs a name.' : r && !rule.value.trim() ? 'It needs a rule, so that the AI knows what to look for.' : '';
    const held = typedBar.contains(document.activeElement);
    typedBar.hidden = !n && !r;
    if (typedBar.hidden) tellTheirs();
    // The button pressed has gone, and the keyboard would fall to the page behind the panel.
    if (typedBar.hidden && held) (a.by_archive ? name : rule).focus({ preventScroll: true });
    keepIt.disabled = Boolean(empty);
    pending.textContent = typedBar.hidden ? '' : empty || `Not saved yet: the old ${n && r ? 'name and rule hold' : n ? 'name holds' : 'rule holds'} until you press Save.`;
    pending.hidden = told !== undefined && !empty;
    took.hidden = !taken || oneLine(seen) !== taken.now || r || told !== undefined;
    paintFoot();
  };
  // A deleted detail is added again as typed and as it was set, one that came with Archive by putting it back.
  let added;
  const addAgain = async () => {
    const typed = { name: name.value.trim(), ...(!a.by_archive && { rule: oneLine(rule.value) }) };
    const settings = {
      ...(!a.by_archive && { unsure: a.unsure }),
      ...(!NO_ROWS.includes(a.builtin) && { on_rows: a.on_rows }),
      ...(a.everywhere || !a.collections.length ? { everywhere: true } : { everywhere: false, collections: a.collections }),
    };
    try {
      // Added by a press that then failed, it is not added twice.
      added ??= (a.builtin ? await api.post('/api/attributes/put-back', { builtin: a.builtin }) : await api.post('/api/attributes', { ...typed, kind: a.kind })).key;
      await api.patch(`/api/attributes/${added}`, { ...typed, ...settings });
    } catch (e) {
      p.refuse(e.message, typedBar);
      return;
    }
    // Typed on since the press, it is asked about on the way back.
    if (name.value.trim() === typed.name && (a.by_archive || oneLine(rule.value) === typed.rule)) p.clean(side);
    p.saved();
    p.changed('filing');
    await p.back();
    await changed();
  };
  // Sends what stood in the fields at the press, whatever is typed while it is on its way. Resolves to whether it is saved.
  let lost = false;
  const save = async ({ tries = 0, ruleOnly = false, typed = [name.value, rule.value] } = {}) => {
    // Pressed under their words, it is those this replaces.
    if (told) {
      seenName = told.name;
      seen = told.rule;
      tellTheirs();
    }
    const [newName, newRule] = [typed[0].trim(), oneLine(typed[1])];
    const n = !ruleOnly && newName !== seenName;
    const r = !a.by_archive && newRule !== oneLine(seen);
    // Without a name or a rule nothing is sent, and the bar says why.
    if ((!n && !r) || (n && !newName) || (r && !newRule)) return false;
    // What others have saved since is read first, so that nothing is written over unseen.
    const got = await read('attributes').catch(() => null);
    const now = got && got.attributes.find((x) => x.key === key);
    if (got && here()) {
      const clash = !now || (n && now.name !== seenName && now.name !== newName) || (r && now.rule !== seen && now.rule !== newRule);
      if (clash) {
        tellTheirs(now || null);
        paintTyped();
        note.scrollIntoView({ block: 'nearest' });
        return false;
      }
      follow(now, n || changedName(), r || changedRule());
    }
    const was = seen;
    let asked = false;
    let again = false;
    lost = false;
    // What was said of an earlier try is not said of this one.
    p.refuse('', typedBar);
    const answer = await saveNow(p, resource, (copy) => {
      if ((n && copy.name !== seenName && copy.name !== newName) || (r && copy.rule !== seen && copy.rule !== newRule)) {
        throw Object.assign(new Error('The detail changed.'), { stale: true });
      }
      if (n) copy.name = newName;
      if (r) copy.rule = newRule;
    }, {
      at: typedBar,
      // Saved by somebody else between the read and this. "Try again" is answered after the rest of this has run.
      ask: (e) => {
        lost = e.unanswered;
        if (!e.stale || tries > 2) return false;
        if (asked) keepTyped({ tries: tries + 1, ruleOnly, typed });
        else again = true;
        return true;
      },
      done: async (answer) => {
        if (!here()) { await changed(); return; }
        // What was typed on while this was on its way stays, and is not saved yet.
        const nameAsSent = n ? name.value === typed[0] : !changedName();
        const ruleAsSent = r ? rule.value === typed[1] : !changedRule();
        take(answer);
        name.title = answer.name;
        if (n || nameAsSent) seenName = answer.name;
        if (r || ruleAsSent) seen = answer.rule;
        if (nameAsSent) { name.value = answer.name; p.clean(name); }
        if (ruleAsSent && !a.by_archive) { rule.value = answer.rule; p.clean(rule); }
        paintHead();
        paintTyped();
        if (n) { list?.renamed(); paintAbove(); }
        // Its name is part of what the AI checks, so either is checked again, once.
        if (!a.by_archive) { noteSaved(attributeRule(a), [], [a.rule]); draw(); readOffer(); }
        ctx.refreshMe().then(changed, () => {});
        if (answer.rule === was) return;
        // A run over this attribute stops with the save, and its row makes the offer.
        if (running) dismiss(key);
        else if (a.on) offer(ctx, { subject: { key, way: 'redo' }, documents: all.filed, name: a.name, at: anchor });
      },
    });
    asked = true;
    if (again) return save({ tries: tries + 1, ruleOnly, typed });
    if (here()) paintTyped();
    return Boolean(answer);
  };
  // Pressed again while a save is on its way, what was typed by then is saved once that has ended.
  let pressed;
  const keepTyped = async (options) => {
    if (keepIt.hasAttribute('aria-busy')) {
      // A press for the rule alone takes no name with it, unless Save was pressed too.
      pressed = { ruleOnly: Boolean(options?.ruleOnly) && pressed?.ruleOnly !== false, typed: [name.value, rule.value] };
      return;
    }
    await sendTyped(options);
    const next = pressed;
    pressed = undefined;
    // Not over somebody else's words, which have only now been shown.
    if (!next || !here() || told !== undefined) return;
    const [newName, newRule] = next.typed;
    if ((!next.ruleOnly && newName.trim() !== seenName) || (!a.by_archive && oneLine(newRule) !== oneLine(seen))) await keepTyped(next);
  };
  const sendTyped = (options) => busy(keepIt, async () => {
    dropIt.setAttribute('aria-disabled', 'true');
    try {
      if (told === null) { await addAgain(); return; }
      lost = false;
      const sending = save(options);
      // Told of, closing meanwhile does not call the words unsaved and then save them.
      p.sending(typedBar, sending.then((saved) => { if (!saved) throw Object.assign(new Error('Not saved.'), { unanswered: lost }); }));
      await sending;
    } finally {
      dropIt.removeAttribute('aria-disabled');
    }
  });
  for (const f of [name, rule]) {
    f.addEventListener('input', paintTyped);
    f.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter' || e.isComposing || (f === rule && e.shiftKey)) return;
      e.preventDefault();
      if (!e.repeat) keepTyped();
    });
  }
  rule.addEventListener('input', () => line.words(rule.value));

  // An instruction about the same thing stands with the rule it wins over, or nobody would know why the rule is not followed.
  const above = h('div', { class: 'sb-above' });
  const paintAbove = () => {
    const sheet = held('rules')?.rules || [];
    const at = a.by_archive ? -1 : lineAbout(sheet, a.name);
    above.hidden = at < 0;
    above.replaceChildren(...(at < 0 ? [] : [
      h('p', null, h('b', null, `Line ${at + 1} on your sheet is about ${a.name} too.`), ' Where it says otherwise, it wins over this rule.'),
      h('blockquote', null, unheaded(sheet[at].text)),
      button(`Open line ${at + 1}`, async () => { if (!matchMedia('(width < 900px)').matches || await p.back()) openLine(sheet[at].id); }, 'small ghost')]));
  };
  side.sheetChanged = paintAbove;
  paintAbove();

  /* ---------- the settings under it ---------- */

  const whenUnsure = [['guess', 'Use its best guess'], ['ask', 'Ask me'], ['leave', 'Leave it empty']];
  const unsure = !a.by_archive && choice('When it isn’t sure', whenUnsure, a.unsure, (v) => {
    const show = () => unsure.set(a.unsure);
    choose({ unsure: v }, (copy) => { copy.unsure = v; }, { at: unsure, undo: show, show, done: changed });
  });

  // Sends what is chosen, as a change to the newest list. Those the reader cannot see are the server's to keep.
  const place = (next, change, at) => {
    choose(next, change, { at, show: () => where.draw(), done: changed });
    where.draw();
  };
  // Choosing only some starts with what was chosen before, else with the first, as none at all is refused.
  const starting = (chosen) => (chosen.length || others() ? chosen : cols.slice(0, 1).map((x) => x.id));
  const some = (v) => (v === 'some'
    ? place({ everywhere: false, collections: starting(a.collections) }, (copy) => { copy.everywhere = false; copy.collections = starting(copy.collections || []); }, whereMenu)
    : place({ everywhere: true }, (copy) => { copy.everywhere = true; }, whereMenu));
  const whereMenu = menu('On documents in', [['all', 'Every collection'], ['some', 'Only some']], a.everywhere ? 'all' : 'some', some, 'auto compact');
  const picker = folderPicker(cols, (id) => a.collections.includes(id), (id) => {
    const on = !a.collections.includes(id);
    const put = (chosen) => [...chosen.filter((x) => x !== id), ...(on ? [id] : [])];
    place({ everywhere: false, collections: put(a.collections) }, (copy) => { copy.everywhere = false; copy.collections = put(copy.collections || []); }, picker);
  });
  const where = {
    el: h('div', { class: 'sb-where' }, h('div', { class: 'sb-pair' }, h('span', null, 'On documents in'), whereMenu)),
    unseen: quiet(''),
    draw() {
      whereMenu.set(a.everywhere ? 'all' : 'some');
      picker.hidden = a.everywhere;
      picker.draw();
      const n = others();
      this.unseen.textContent = n === 1 ? 'Also in 1 collection you can’t see. It stays.' : `Also in ${n} collections you can’t see. They stay.`;
      this.unseen.hidden = a.everywhere || !n;
    },
  };
  where.el.append(picker, where.unseen);
  const showWhere = cols.length > 1 || !a.everywhere || !full;
  if (showWhere) where.draw();

  const rows = !NO_ROWS.includes(a.builtin) && toggle('Show it in the Library list', a.on_rows, (on) => {
    const show = () => rows.set(a.on_rows);
    choose({ on_rows: on }, (copy) => { copy.on_rows = on; }, { at: rows, undo: show, show, done: changed });
  });

  /* ---------- going through the filed documents again ---------- */

  let running = false;
  let ran = null;
  const jobs = strips(ctx, {
    key,
    onChange: async (runs) => {
      running = runs.some((r) => r.state === 'running');
      paintFoot();
      const now = JSON.stringify(runs.map((r) => [r.id, r.state, r.undone]));
      const moved = ran !== null && ran !== now;
      ran = now;
      // The values it brought or took back, and on how many documents each is.
      if (!moved || running || !here()) return;
      await list?.reread();
      recount();
    },
  });

  // A change to the values may change on how many documents the detail is.
  const recount = async () => {
    try {
      const found = (await read('attributes')).attributes.find((x) => x.key === key);
      if (!found || !here()) return;
      a.documents = found.documents;
      paintHead();
      paintFoot();
      changed();
    } catch {
      // The count stays as it was read; the change itself has been told of.
    }
  };

  /* ---------- at the foot ---------- */

  const targets = () => all.attributes.filter((x) => x.key !== key && x.on && !x.by_archive && (x.kind === a.kind || (a.kind === 'one' && x.kind === 'several')))
    // The household's own first.
    .sort((x, y) => Boolean(x.builtin) - Boolean(y.builtin));

  const fill = button('Fill in older documents', () => ask(ctx, { key, way: a.rule_edited ? 'redo' : 'fill' }, { name: a.name, at: fill }), 'small');
  // Once the rule is edited the button beside it goes through everything, at a higher cost: this one fills only the empty.
  const older = button('Fill in older ones', () => ask(ctx, { key, way: 'fill' }, { name: a.name, at: older }), 'small ghost');
  const merge = button('Merge into another…', () => chooseTarget(), 'small ghost');
  const remove = button('Delete', () => deleteAttribute(ctx, { key, builtin: a.builtin, name: a.name, kind: a.kind, on: a.on }, gone, { p, at: foot }), 'small ghost');
  const paintFoot = () => {
    fill.textContent = !a.rule_edited ? 'Fill in older documents'
      : !counted ? 'Check filed ones too' : `Check the ${count(all.filed)} filed ${all.filed === 1 ? 'one' : 'ones'} too`;
    // A stopped run's row may offer the same, and one such button is enough.
    fill.hidden = !a.on || running || (counted && !all.filed) || changedRule() || Boolean(jobs.querySelector('[data-k$="-check"]'));
    older.hidden = !a.rule_edited || !a.on || running || (counted && !all.filed);
    merge.hidden = !(full && !a.by_archive && targets().length);
    remove.hidden = !full;
    foot.hidden = fill.hidden && older.hidden && merge.hidden && remove.hidden;
  };

  const gone = async (what) => {
    if (what === 'off') {
      a.on = false;
      all.on -= 1;
      dismiss(key);
      paintHead();
      paintFoot();
      changed();
      return;
    }
    dismiss(key);
    p.changed('filing');
    // What is typed is dropped with it, so that leaving asks nothing and saves nothing.
    p.clean(side);
    await p.back();
    await changed();
  };

  function chooseTarget() {
    dialog(ctx, { title: `Merge “${a.name}” into another detail`, desc: 'What it holds moves to the detail you keep, and this one goes. You can undo it for 30 days.', at: foot }, (close) => ({
      body: [h('div', { class: 'chips' }, targets().map((x) => h('button', { type: 'button', class: 'chip small', onclick: () => askMerge(x) }, x.name)))],
      foot: [button('Cancel', close, 'small ghost')],
    }));
  }

  // Where x applies in fewer collections than this one, in words; '' where it covers them.
  const narrower = (x) => {
    if (x.everywhere) return '';
    if (!a.everywhere && !others() && a.collections.every((id) => x.collections.includes(id))) return '';
    const names = cols.filter((col) => x.collections.includes(col.id)).map((col) => col.name);
    if (x.other_collections) names.push('another collection');
    return `The AI fills in ${x.name} ${names.length ? `only in ${names.join(' and ')}` : 'in no collection'}. Values on documents elsewhere stay and still show.`;
  };

  const merging = (x, i) => {
    const has = (n) => (n === 1 ? 'has' : 'have');
    // Whoever may not see the Trash cannot be told that it holds none.
    const sees = seesTrash(ctx);
    const lines = [i.documents
      ? `${docs(i.documents)} ${has(i.documents)} ${a.name} filled in${sees ? '' : ', and there may be more in the Trash'}.`
      : `No document has ${a.name} filled in${sees ? '' : ', though some in the Trash may'}.`];
    if (i.both) lines.push(`${count(i.both)} of them also ${has(i.both)} ${x.name}: ${x.kind === 'several' ? 'they keep both.' : `there, ${x.name} stays as it is.`}`);
    else if (i.documents) lines.push(`None of them has ${x.name} yet.`);
    lines.push(narrower(x), i.names_accounts && unnamed(senderWord(all.attributes)));
    return lines.filter(Boolean).map((t) => h('p', null, t));
  };

  function askMerge(x) {
    dialog(ctx, { title: `Merge ${a.name} into ${x.name}?`, at: foot }, (close) => {
      const impact = h('div', { class: 'sb-loss', role: 'status' }, h('span', { class: 'spinner' }));
      const { note, btn } = submitter(`Merge into ${x.name}`, async () => {
        await api.post(`/api/attributes/${key}/merge`, { into: x.key });
        close();
        ctx.toast(`Merged into ${x.name}. You can undo this in Activity.`, { kind: 'ok' });
        await ctx.refreshMe().catch(() => {});
        p.changed('filing');
        await gone('merged');
        return true;
      }, { danger: true });
      // Its label holds a name of any length.
      btn.classList.add('sb-long');
      btn.disabled = true;
      api.get(`/api/attributes/${key}/merge-impact?into=${encodeURIComponent(x.key)}`).then((i) => {
        impact.replaceChildren(...merging(x, i));
        btn.disabled = false;
        impact.closest('.asked')?.scrollIntoView({ block: 'nearest' });
      }).catch((e) => impact.replaceChildren(notice(e.message)));
      const copy = button('Copy', async () => {
        try {
          await navigator.clipboard.writeText(a.rule);
        } catch {
          ctx.toast('Couldn’t copy. Select the text and copy it yourself.', { kind: 'bad' });
          return;
        }
        copy.replaceChildren(icon('check', 's'), 'Copied');
      }, 'small ghost', 'copy');
      return {
        body: [impact,
          a.rule && h('p', { class: 'sb-lost' }, `${a.name}’s rule is not kept: “${a.rule}” `, copy),
          h('p', null, 'You can undo this in Activity for 30 days.'), note],
        foot: [button('Keep both', close, ''), btn],
      };
    });
  }

  /* ---------- the page ---------- */

  const own = () => {
    const [digital, scanned] = a.values.map((v) => v.name);
    return h('p', { class: 'hint' }, `Archive does this itself, so no AI is used: ${digital} when the file was made on a computer, ${scanned} when its pages are pictures of paper. A scanner’s PDF that carries its own text counts as ${digital}.`);
  };

  const list = LISTED.includes(a.kind) ? await values(p, () => a, { changed: () => recount() }) : null;
  if (!here()) return;

  foot.append(fill, older, merge, remove);
  paintHead();
  paintFoot();
  if (!a.by_archive) draw();
  side.append(
    h('div', { class: 'side-head' }, h('div', null, name, sub), used),
    off,
    jobs,
    a.by_archive ? h('div', { class: 'sb-rule-box' }, typedBar, own()) : h('div', { class: 'sb-rule-box' }, labelled('What to write here', rule), typedBar, took, advised, above),
    offers,
    h('div', { class: 'sb-pairs' },
      !a.by_archive && h('div', { class: 'sb-pair' }, h('span', null, 'When it isn’t sure'), unsure),
      showWhere && where.el,
      rows && h('div', { class: 'sb-pair' }, h('span', null, 'Show it in the Library list'), rows)),
    ...(list ? [list] : []),
    foot,
  );
}
