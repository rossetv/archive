// What the AI notes on each document: the card beside the instructions, and each detail's own page, turned to
// from it or by its address.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { KINDS, kindWords, valueText } from '../attributes.js';
import { button, labelled, menu, part, textButton } from './parts.js';
import { read, saveNow } from './save.js';
import { offer } from './reprocess.js';
import { noteSaved, attributeRule, draftAdvice } from './advice.js';
import { detailPage } from './attribute.js';

const count = (n) => n.toLocaleString('en-GB');
const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;
const LIST = '#/settings/attributes';
const OWN = ['Title', 'Date', 'Collection'];
// The kinds in the words of this form, which are not the Library's.
const CHOICES = { text: 'A few words', id: 'A number that comes back' };
// A few words first: it is what a new one starts as.
const ORDER = ['text', ...KINDS.filter((k) => k !== 'text')];

// runs is what goes through the filed documents. It stands under the list and is never moved, so that a redraw takes
// nothing from a question asked in it.
export async function details(el, p, { key, changed, runs } = {}) {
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
  const load = async () => {
    const mine = ++asked;
    sample(mine);
    // Filing's panel waits for this, so it is the one quick read.
    const got = await read('attributes');
    if (mine !== asked || !p.open) return false;
    data = got;
    return true;
  };

  const anchor = h('span', { hidden: true });
  // The offer to fill in stands under the anchor, and stays over a redraw.
  const offers = h('div', { class: 'sb-offers' }, anchor);

  const offerFill = (a) => offer(p.ctx, {
    subject: { key: a.key, way: 'fill' }, documents: data.filed, text: `${a.name} is on for new documents`, label: 'Fill in older ones', name: a.name, at: anchor,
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
  const turnOn = (a, chip) => saveNow(p, `attribute/${a.key}`, (c) => { c.on = true; }, {
    at: chip,
    done: async (got) => {
      await reread();
      if (p.open) offerFill(got);
    },
  });

  const putBack = async (ready, chip) => {
    let a;
    try {
      a = await api.post('/api/attributes/put-back', { builtin: ready.builtin });
    } catch (e) {
      p.refuse(e.message, chip);
      return;
    }
    p.saved();
    p.changed('filing');
    await reread();
    if (a.on) offerFill(a);
    else p.ctx.toast(`${a.name} is back, turned off: ${data.most} details are on already.`, { kind: 'ok' });
  };

  const row = (a) => {
    const verdict = a.advice && !a.advice.kept && { improve: ['warn', 'its rule could be better'], broken: ['bad', 'its rule can’t work'] }[a.advice.verdict];
    const example = valueText(examples?.[a.key]);
    // Where they could not be read, a row does not say there is none.
    const none = examples === null ? '' : examples ? 'Nothing yet' : 'Not shown just now';
    const only = where(a);
    return h('div', null,
      h('dt', null, h('span', { class: 'cut' }, a.name), verdict && h('span', { class: ['dot', verdict[0]], role: 'img', 'aria-label': verdict[1], title: verdict[1] })),
      h('dd', { class: example ? 'cut' : 'sb-none' }, example || none,
        h('button', { type: 'button', class: 'sb-open', 'aria-label': `Open ${a.name}`, onclick: () => show(a.key) })),
      only && h('small', { class: 'cut' }, only),
      icon('chevron-right', 's'));
  };

  const noted = () => [
    h('div', { class: 'side-head' }, h('h3', { class: 'big' }, 'What it notes on each one'), h('span', { class: 'hint' }, `${data.on} of up to ${data.most}`)),
    h('dl', { class: 'index-card' }, data.attributes.filter((a) => a.on).map(row)),
  ];
  const could = () => {
    const off = data.attributes.filter((a) => !a.on);
    const full = data.on >= data.most;
    const kept = off.filter((a) => a.documents);
    return [
      h('h4', null, 'It could also note'),
      full && h('p', { class: 'hint' }, 'Twelve are on already. Turn one off to add another.'),
      h('div', { class: 'chips' },
        off.map((a) => h('button', {
          type: 'button', class: 'chip small', title: a.line, disabled: full, 'aria-label': `Note the ${a.name}`,
          onclick: (e) => busy(e.currentTarget, () => turnOn(a, e.currentTarget)),
        }, icon('plus', 's'), a.name)),
        h('button', { type: 'button', class: 'chip small outline', disabled: full, onclick: newDetail }, icon('edit', 's'), 'Something of your own')),
      kept.length > 0 && h('p', { class: 'hint sb-off' }, 'Turned off, they keep what they hold: ',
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
  const card = h('div', { class: 'card-of' }, list, offers, runs, rest);
  card.draw = () => { list.draw(); rest.draw(); };
  // Redrawn under a turned page, the row that opened it would no longer be there to give the keyboard back to.
  card.redraw = () => {
    if (el.hidden) stale = true;
    else card.draw();
  };
  new MutationObserver(() => {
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
    const page = await p.turn('All details', (side) => detailPage(side, p, name, { changed: reread }));
    if (!page) return;
    shown = { key: name, el: page };
    p.at(`${LIST}/${name}`);
  };

  // Something of the household's own is a page that needs its button, being new.
  const newDetail = async () => {
    const name = h('input', { class: 'field', maxlength: 40, autocomplete: 'off', placeholder: 'Warranty, say' });
    const rule = h('textarea', { class: 'field', rows: 3, maxlength: 1000, placeholder: 'How long the warranty lasts, when the document says' });
    const hint = h('p', { class: 'hint', id: 'kind-hint' });
    const sayKind = (k) => { hint.textContent = `${kindWords(k).hint} You can’t change this later.`; };
    let advised;
    const kind = menu('It is', ORDER.map((k) => [k, CHOICES[k] || kindWords(k).name]), 'text', (k) => { sayKind(k); advised.changed(); }, '', { form: true });
    kind.setAttribute('aria-describedby', 'kind-hint');
    sayKind('text');
    const wrong = h('p', { class: 'warn-line', role: 'alert' });
    let page;
    const here = () => p.open && page.isConnected;
    const check = h('div', { class: 'sb-make-check' });
    // Keeping the rule is the choice the add waited for, so it is made at once.
    advised = draftAdvice(check, () => ({ name: name.value, kind: kind.value, rule: rule.value }), (text) => { rule.value = text; }, () => { if (here()) add.click(); });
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
      labelled('It is', kind), hint,
      wrong,
      h('div', { class: 'sb-foot' }, add, button('Cancel', () => { p.clean(page); p.back(); }, 'ghost')),
    ]);
    if (page) name.focus();
  };

  el.append(card);
  if (!await load()) return { redraw: () => {}, show: async () => {} };
  card.draw();
  // Not waited for: its page fills itself, and may first ask about what is typed on another.
  if (key) show(key);
  return { redraw: reread, show };
}
