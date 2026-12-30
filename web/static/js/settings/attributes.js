// What the AI notes on each document: the card beside the instructions, and each detail's own page, turned to
// from it or by its address.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { KINDS, kindWords, valueText } from '../attributes.js';
import { button, labelled, menu, part, textButton } from './parts.js';
import { held, read, saveNow } from './save.js';
import { holder } from './motion.js';
import { lineAbout } from './subject.js';
import { offer } from './reprocess.js';
import { noteSaved, attributeRule, draftAdvice, offerFor } from './advice.js';
import { detailPage } from './attribute.js';

const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;
const LIST = '#/settings/attributes';
const OWN = ['Title', 'Date', 'Collection'];
// What the line on top can be asked to add as a detail, and what it is for.
const IDEAS = { 'Country of issue': 'Where it was issued, such as Ireland' };
// The kinds in the words of this form, which are not the Library's.
const CHOICES = { text: 'A few words', id: 'A number that comes back' };
// A few words first: it is what a new one starts as.
const ORDER = ['text', ...KINDS.filter((k) => k !== 'text')];

export async function details(el, p, { key, changed, slot, ideas, idea, openLine, turned, read: told } = {}) {
  let data;
  // Not read yet: nothing is said of an example until it is.
  let examples = null;
  let asked = 0;
  // The detail whose page is turned to, and that page.
  let shown = null;
  let stale = false;

  // An example takes a look through the documents, so the list does not wait for it: each comes into its row.
  const sample = (mine) => api.get('/api/attributes/examples').then((r) => r.examples, () => undefined).then((got) => {
    if (mine !== asked || !p.open) return;
    examples = got;
    card.redraw();
  });
  // The details with clearer words waiting for their rule, which have the list's dot.
  let offered = [];
  const lookForOffers = (mine) => Promise.all(data.attributes.filter((a) => a.on && !a.by_archive).map((a) => offerFor(a.key).then((found) => found && a.key)))
    .then((found) => {
      const next = found.filter(Boolean);
      if (mine !== asked || !p.open || next.join() === offered.join()) return;
      offered = next;
      card.redraw();
    });
  const load = async () => {
    const mine = ++asked;
    sample(mine);
    // Filing's panel waits for this, so it is the one quick read.
    const got = await read('attributes');
    if (mine !== asked || !p.open) return false;
    data = got;
    lookForOffers(mine);
    told?.(got.attributes);
    return true;
  };

  const offerFill = (a) => offer(p.ctx, {
    subject: { key: a.key, way: 'fill' }, documents: data.filed, text: `${a.name} is on for new documents`, label: 'Fill in older ones', name: a.name, at: slot,
  });

  // Reads all anew after a change, and tells whoever else shows it.
  const reread = async () => {
    await p.ctx.refreshMe().catch(() => {});
    if (!await load().catch(() => false)) return;
    card.redraw();
    changed?.(data);
  };

  const where = (a) => {
    if (a.everywhere) return '';
    const seen = (p.ctx.me().collections || []).filter((c) => a.collections.includes(c.id)).map((c) => c.name);
    const all = seen.length + (a.other_collections || 0);
    if (!all) return 'In no collection';
    return all > 1 ? `${all} collections` : seen[0] || 'another collection';
  };

  // done also runs where it is Try again that gets the save through.
  const turnOn = (a, chip) => {
    // The row it gains stands above the tile pressed, which stays where it is.
    const hold = holder();
    return saveNow(p, `attribute/${a.key}`, (c) => { c.on = true; }, {
      at: chip,
      done: async (got) => {
        await reread();
        hold();
        if (p.open) offerFill(got);
      },
    });
  };

  const putBack = async (ready, chip) => {
    let a;
    const hold = holder();
    try {
      a = await api.post('/api/attributes/put-back', { builtin: ready.builtin });
    } catch (e) {
      p.refuse(e.message, chip);
      return;
    }
    p.saved();
    p.changed('filing');
    await reread();
    hold();
    if (a.on) offerFill(a);
    else p.ctx.toast(`${a.name} is back, turned off: ${data.most} details are on already.`, { kind: 'ok' });
  };

  const row = (a) => {
    const judged = a.advice && !a.advice.kept && { improve: ['warn', 'Could be clearer'], broken: ['bad', 'Can’t work'] }[a.advice.verdict];
    const verdict = offered.includes(a.key) && judged?.[0] !== 'bad' ? ['warn', 'Could be clearer'] : judged;
    const example = valueText(examples?.[a.key]);
    // Where they could not be read, a row does not say there is none.
    const none = examples === null ? '' : examples ? 'None yet' : 'Not shown just now';
    const only = where(a);
    const line = lineAbout(rules(), a.name);
    return h('div', null,
      h('dt', { class: 'cut' }, a.name),
      h('dd', { class: ['cut', !example && 'sb-none'] }, example || none),
      (only || line >= 0) && h('small', { class: 'cut' }, [only, line >= 0 && `also line ${line + 1}`].filter(Boolean).join(' · ')),
      verdict && h('small', { class: ['sb-verdict', verdict[0]] }, h('span', { class: ['dot', verdict[0]] }), verdict[1]),
      h('button', { type: 'button', class: 'sb-open', 'aria-label': `Open ${a.name}`, onclick: () => show(a.key) }),
      icon('chevron-right', 's'));
  };
  const rules = () => held('rules')?.rules || [];
  const reach = () => { rest.scrollIntoView({ block: 'nearest', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' }); rest.querySelector('button:not(:disabled)')?.focus({ preventScroll: true }); };

  const noted = () => [
    h('div', { class: 'side-head' }, h('h3', { class: 'big' }, 'Details it fills in'), textButton('Add a detail', reach)),
    h('p', { class: 'hint' }, 'Each has a rule of its own. Where your sheet says otherwise, the sheet wins.'),
    h('div', { class: 'index' },
      h('p', { class: 'index-cap', 'aria-hidden': 'true' }, h('span', null, 'Detail'), h('span', null, 'Latest one, as an example')),
      h('dl', { class: 'index-card' }, data.attributes.filter((a) => a.on).map(row))),
  ];
  const option = (glyph, name, line, press, attrs) => h('button', { type: 'button', class: 'sb-option', title: line, onclick: press, ...attrs }, icon(glyph, 's'), h('span', null, h('b', null, name), h('small', null, line)));
  const could = () => {
    const off = data.attributes.filter((a) => !a.on);
    const room = data.most - data.on;
    const full = room <= 0;
    const kept = off.filter((a) => a.documents);
    const named = (x) => data.attributes.some((a) => a.name.toLowerCase() === x.toLowerCase());
    return [
      h('div', { class: 'side-head' }, h('h3', { class: 'big' }, 'It could also fill in')),
      h('p', { class: 'hint' }, full ? `${data.most} are on, which is the most. Turn one off to add another.`
        : `Room for ${room} more. Each one the AI fills in adds a little to the cost of every document.`),
      h('div', { class: 'sb-options' },
        off.map((a) => option('plus', a.name, a.documents ? `Turned off. ${docs(a.documents)} still ${a.documents === 1 ? 'has' : 'have'} it.` : a.line, (e) => busy(e.currentTarget, () => turnOn(a, e.currentTarget)), { disabled: full, 'aria-label': `Fill in the ${a.name}` })),
        (ideas?.() || []).filter((x) => IDEAS[x] && !named(x)).map((x) => option('plus', x, IDEAS[x], () => idea(x), { disabled: full })),
        option('edit', 'Something of your own', 'Anything else your documents say', newDetail, { disabled: full })),
      kept.length > 0 && h('p', { class: 'hint sb-off' }, 'See what is kept: ',
        kept.map((a) => textButton(`${a.name} · ${docs(a.documents)}`, () => show(a.key)))),
      data.put_back.length > 0 && [
        h('h4', null, 'You deleted these. They come back empty.'),
        h('div', { class: 'chips' }, data.put_back.map((ready) => h('button', {
          type: 'button', class: 'chip small', 'aria-label': `Put back ${ready.name}`, onclick: (e) => busy(e.currentTarget, () => putBack(ready, e.currentTarget)),
        }, icon('undo', 's'), ready.name))),
      ],
    ];
  };

  const list = part('sb-noted', () => (data ? noted() : []));
  const rest = part('sb-could', () => (data ? could() : []));
  const card = h('div', { class: 'card-of' }, list, rest);
  card.draw = () => { list.draw(); rest.draw(); };
  // Redrawn under a turned page, the row that opened it would no longer be there to give the keyboard back to.
  card.redraw = () => {
    if (el.hidden) stale = true;
    else card.draw();
  };
  // The sheet has changed, which the rows and a detail's page both speak of.
  const sheetChanged = () => {
    card.redraw();
    if (shown?.el.isConnected) shown.el.sheetChanged?.();
  };
  new MutationObserver(() => {
    if (!el.hidden) turned?.();
    if (el.hidden || !stale) return;
    stale = false;
    card.draw();
  }).observe(el, { attributeFilter: ['hidden'] });

  const show = async (name) => {
    let a = data.attributes.find((x) => x.key === name);
    if (!a && await load().catch(() => false)) a = data.attributes.find((x) => x.key === name);
    if (!a) {
      p.at(LIST);
      return;
    }
    if (shown?.key === name && shown.el.isConnected) return;
    if (shown?.el.isConnected && !await p.back()) return;
    const page = await p.turn('All details', (side) => detailPage(side, p, name, { changed: reread, openLine }));
    if (!page) return;
    shown = { key: name, el: page };
    turned?.();
    p.at(`${LIST}/${name}`);
  };

  // Something of the household's own is a page that needs its button, being new.
  const newDetail = async () => {
    const name = h('input', { class: 'field', maxlength: 40, autocomplete: 'off', placeholder: 'Warranty, say' });
    const rule = h('textarea', { class: 'field', rows: 3, maxlength: 1000, placeholder: 'How long the warranty lasts, when the document says' });
    const hint = h('p', { class: 'hint', id: 'kind-hint' });
    const sayKind = (k) => { hint.textContent = `${kindWords(k).hint} You can’t change this later.`; };
    let advised;
    const kind = menu('What goes in it', ORDER.map((k) => [k, CHOICES[k] || kindWords(k).name]), 'text', (k) => { sayKind(k); advised.changed(); }, '', { form: true });
    kind.setAttribute('aria-describedby', 'kind-hint');
    sayKind('text');
    const wrong = h('p', { class: 'warn-line', role: 'alert' });
    let page;
    const here = () => p.open && page.isConnected;
    const check = h('div', { class: 'sb-make-check' });
    // Keeping the rule is the choice the add waited for, so it is made at once.
    // The way back from a suggestion to the words it replaced, until they are typed over.
    let was;
    const took = h('p', { class: 'hint', hidden: true }, 'Changed. ', textButton('Put the wording back', () => {
      rule.value = was;
      took.hidden = true;
      advised.changed();
      rule.focus({ preventScroll: true });
    }));
    const use = (text) => { was = rule.value; rule.value = text; took.hidden = false; };
    rule.addEventListener('input', () => { took.hidden = true; });
    advised = draftAdvice(check, () => ({ name: name.value, kind: kind.value, rule: rule.value }), use, () => { if (here()) add.click(); });
    check.append(took);
    // A provider may take minutes to answer, and the detail does not wait for it.
    let skip;
    const skipper = button('Add without checking', () => skip(true), 'small ghost');
    skipper.hidden = true;
    check.append(skipper);
    // Resolves to whether to add it: the verdict allows it, or the person will not wait for one.
    const checked = () => {
      const skipped = new Promise((done) => { skip = done; });
      const judged = advised.check();
      skipper.hidden = false;
      return Promise.race([judged, skipped]).finally(() => { skipper.hidden = true; });
    };
    const fail = (field, text) => {
      wrong.textContent = text;
      field.setAttribute('aria-invalid', 'true');
      field.focus();
    };
    // What stands in the fields, or nothing once it is told what is wrong with it.
    const filled = () => {
      const made = { name: name.value.trim(), kind: kind.value, rule: rule.value.trim() };
      const same = (n) => n.toLowerCase() === made.name.toLowerCase();
      const own = OWN.find(same);
      if (!made.name) return fail(name, 'Give it a name.');
      if (own) return fail(name, `“${own}” is one of Archive’s own. Choose another name.`);
      if (data.attributes.some((a) => same(a.name))) return fail(name, 'There is a detail with that name already.');
      if (!made.rule) return fail(rule, 'Say what it is, so that the AI knows what to look for.');
      return made;
    };
    const add = button('Add it', () => {
      if (!filled()) return undefined;
      return busy(add, async () => {
        const allowed = await checked();
        // Nothing is added once the page is left, nor while it is asked whether to leave it.
        if (!here() || document.querySelector('.asked[aria-label="Leave without saving?"]:not(.leaving)')) return;
        if (!allowed) {
          check.scrollIntoView({ block: 'nearest' });
          return;
        }
        // Read anew: they may have been corrected during the check.
        const wanted = filled();
        if (!wanted) return;
        const sent = api.post('/api/attributes', wanted);
        p.sending(page, sent);
        let made;
        try {
          made = await sent;
        } catch (e) {
          wrong.textContent = e.unanswered ? 'No answer came back. It may or may not have been added. Look at the list before you try again.' : e.message;
          return;
        }
        noteSaved(attributeRule(made), [], [made.rule]);
        p.clean(page);
        p.saved();
        p.changed('filing');
        await p.back();
        await reread();
        offerFill(made);
      });
    }, 'primary');
    for (const f of [name, rule]) f.addEventListener('input', () => { f.removeAttribute('aria-invalid'); wrong.textContent = ''; advised.changed(); });
    page = await p.turn('All details', () => [
      h('h3', { class: 'big' }, 'Something of your own'),
      labelled('What is it called?', name),
      labelled('What should Archive look for?', rule),
      check,
      labelled('What goes in it', kind), hint,
      wrong,
      h('div', { class: 'sb-foot' }, add, button('Cancel', () => { p.clean(page); p.back(); }, 'ghost')),
    ]);
    if (page) name.focus();
  };

  el.append(card);
  if (!await load()) return { redraw: () => {}, show: async () => {}, again: () => {}, ran: () => {}, turnedTo: () => undefined };
  card.draw();
  // Not waited for: its page fills itself, and may first ask about what is typed on another.
  // Its page counts as turned to from now, so that its run is not drawn above it meanwhile.
  let opening = key;
  if (key) show(key).finally(() => { opening = undefined; turned?.(); });
  // A run that ends may have filled in what had no example.
  return { redraw: reread, show, again: sheetChanged, ran: () => sample(asked), turnedTo: () => opening ?? (shown?.el.isConnected ? shown.key : undefined) };
}
