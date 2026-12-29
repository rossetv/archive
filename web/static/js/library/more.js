// More ways to choose: the panel over the search that holds every filter with no place of its own, and the chips of
// what is chosen. The panel keeps a choice of its own, which reaches the Library only when the person asks to see it.
import { h } from '../dom.js';
import { ENTRY } from '../api.js';
import { icon } from '../icons.js';
import { face, folder } from '../art.js';
import { fold, thisCentury } from '../common.js';
import { amountText, dateText } from '../attributes.js';
import { FACETS, CORE, S, T, M, fmtN, fmtDate, put, attr, ownFilters, isRange, setRange, readAmount, filterCount, anyBackwards, backwards, valuesOf, ordered, layer, takeOff, clearPicks, findWords, takesArticle, lower, plural, filterParams } from './state.js';
import { toggle, changed } from './filters.js';
import { facets as shown } from './meaning.js';
import { pileName } from './piles.js';
import { redrawOpen } from './open.js';

/* ---------- the names, and what the other parts ask ---------- */

export function list(k) {
  const f = shown();
  return f ? f[k] || [] : [];
}

// An account cut short loses the end of the provider's name, never of its ID.
export const nameParts = (v) => (v.of
  ? [h('span', { class: 'of' }, v.of), h('span', { class: 'id' }, ` · ${v.id}`)]
  : h('span', { class: 'id' }, v.name));

export function chipFor(k, v) {
  const on = Boolean(S.f[k]?.has(v.value));
  return h('button', { type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), 'data-key': k + ':' + v.value, onclick: () => toggle(k, v.value) },
    v.name, h('span', { class: 'count' }, fmtN(v.count)));
}

// Shown when the facet list doesn't carry the value, e.g. before it loads.
const VALUE_NAMES = { status: { processing: 'Being read', needs: 'Needs a look', ready: 'Ready' }, added: { '7d': 'Added this week' } };

// Names and currencies once seen: the counts of a search or filter leave out what has none.
const names = new Map();
const currencies = new Map();
addEventListener('hashchange', () => { if (ENTRY.test(location.hash)) { names.clear(); currencies.clear(); } });

export function learnNames(facets) {
  for (const k of FACETS) for (const v of facets[k] || []) names.set(k + ':' + v.value, v.name);
  for (const a of facets.attributes || []) {
    for (const v of a.values || []) names.set(a.key + ':' + v.value, v.name);
    if (a.currency) currencies.set(a.key, a.currency);
  }
}

function nameOf(k, value) {
  if (k === 'status') return VALUE_NAMES.status[value] || value;
  return names.get(k + ':' + value) || VALUE_NAMES[k]?.[value]
    || (k === 'collection' ? M.ctx.me().collections?.find((c) => String(c.id) === value)?.name || 'Collection' : attr(k)?.name) || value;
}

/* ---------- what is chosen ---------- */

const signOf = (currency) => (currency ? amountText({ figure: '0', currency }).replace('0.00', '').trim() : '');
const money = (figure, currency) => amountText({ figure, currency }).replace(/\.00$/, '');

function rangeText(a, end, value) {
  const amount = a.kind === 'amount' ? money(value, currencies.get(a.key)) : dateText(value);
  if (a.builtin === 'amount') return `${amount} ${end === 'from' ? 'or more' : 'or less'}`;
  return `${a.name} ${end === 'from' ? 'from' : 'until'} ${amount}`;
}

// The words and art of one chosen [key, value] of the address, or null where it has no chip.
function said([k, v]) {
  // A year or No date has its cross on its tab; the tabs are not there where the first list never came.
  const tabbed = T.query || !T.error;
  if (k === 'q' || tabbed && (k === 'year' || k === 'date') && !S.made.some(([mk, mv]) => mk === k && mv === v)) return null;
  if (k === 'from') return { text: `From ${fmtDate(v)}` };
  if (k === 'to') return { text: `Until ${fmtDate(v)}` };
  if (k === 'date') return { text: 'No date' };
  if (k === 'loose') return { text: 'One-offs' };
  if (k === 'pile') return { text: pileName(v, redrawOpen) };
  const range = /^(.*)\.(from|to)$/.exec(k);
  if (range) {
    const a = ownFilters().find((x) => x.key === range[1]);
    return a && { text: rangeText(a, range[2], v) };
  }
  if (CORE.includes(k) && !attr(k)) return null;
  const text = nameOf(k, v);
  if (k === 'collection') return { text, art: folder({ id: Number(v), documents: 1 }, 'small', { fly: false }) };
  if (k === 'person') return { text, art: face({ id: Number(v), name: text }, 's', { fly: false }) };
  return { text };
}

// A redraw replaces the chips, so the one that had the focus gives it to the one now in its place.
function focusNext(at) {
  if (document.activeElement !== document.body) return;
  const left = T.openEl?.querySelectorAll('.l-more-chip .x') || [];
  (left[Math.min(at, left.length - 1)] || T.input)?.focus({ preventScroll: true });
}

// Each choice with its cross, and "Clear all" from two on. A folder, face or week on its own is what the heading says.
export function chips() {
  const pairs = ordered();
  const alone = !S.q && pairs.length === 1 && ['collection', 'person', 'added'].includes(pairs[0][0]);
  if (alone) return [];
  const out = [];
  for (const pair of pairs) {
    const what = said(pair);
    if (!what) continue;
    const [k, v] = pair;
    const i = out.length;
    out.push(h('span', { class: 'chip small on has-x l-more-chip' }, what.art, h('span', { class: 't', title: what.text }, what.text),
      h('button', {
        type: 'button', class: 'x', 'aria-label': `Take off ${what.text}`, 'data-key': `off:${k}:${v}`,
        onclick: () => takeOff(k, v).then(() => focusNext(i)),
      }, icon('close', 's'))));
  }
  if (out.length > 1) {
    out.push(h('button', {
      type: 'button', class: 'btn ghost small',
      onclick: () => { T.cleared = (T.cleared || 0) + 1; clearPicks(); changed().then(() => focusNext(0)); },
    }, 'Clear all'));
  }
  return out;
}

/* ---------- the panel ---------- */

// How many choices a list shows before "All N".
const CAP = 16;
const SENDERS = 7;

const copyOf = () => ({
  f: Object.fromEntries(Object.entries(S.f).map(([k, set]) => [k, new Set(set)])),
  r: Object.fromEntries(Object.entries(S.r).map(([k, r]) => [k, { ...r }])),
  from: S.from, to: S.to, noDate: S.noDate, pile: new Set(S.pile), loose: S.loose,
});

// Writes into the text already there: an answer that lands between a finger going down and coming up would otherwise
// take away what it went down on, and the press with it.
const retext = (el, text) => {
  if (!el.firstChild) el.append(text);
  else if (el.firstChild.data !== text) el.firstChild.data = text;
};

// Draws a row of choices, keeping the button that already stands for one.
function draw(box, ...items) {
  const old = new Map([...box.children].filter((el) => el.dataset.key).map((el) => [el.dataset.key, el]));
  const next = items.flat().filter(Boolean).map((el) => {
    const was = old.get(el.dataset.key);
    if (!was) return el;
    for (const name of ['class', 'aria-pressed']) {
      if (el.hasAttribute(name)) was.setAttribute(name, el.getAttribute(name));
    }
    was.disabled = el.disabled;
    // A chip changes only in its count; "All 43" only in its words.
    retext(was.querySelector('.count') || was, (el.querySelector('.count') || el).textContent);
    return was;
  });
  if (next.length !== box.children.length || next.some((el, i) => el !== box.children[i])) put(box, next);
}

export function openMore(anchor) {
  if (!T.lib || document.querySelector('.l-more-layer:not(.leaving)')) return;
  const draft = copyOf();
  // The rules of state.js, on the choice of the panel for the length of one call.
  const withDraft = (fn) => {
    const own = { f: S.f, r: S.r, from: S.from, to: S.to, noDate: S.noDate, pile: S.pile, loose: S.loose };
    Object.assign(S, draft);
    try {
      return fn();
    } finally {
      // setRange and valuesOf change the sets and ranges in place, which are the draft's.
      draft.from = S.from; draft.to = S.to; draft.noDate = S.noDate; draft.loose = S.loose;
      draft.r = S.r;
      Object.assign(S, own);
    }
  };
  const query = () => withDraft(() => filterParams().toString());
  const chosen = () => withDraft(filterCount);

  // Every answer of this visit, by its query, and the last one that came, which stays up while the next is awaited.
  const answers = new Map();
  if (T.facets && !T.busy && !T.error) answers.set(filterParams().toString(), shown());
  let latest = null;
  let all = null;
  let failed = '';
  let asked = 0;
  let open = true;
  // Parts that draw themselves from the draft and the latest answer.
  const painters = [];
  // The boxes whose words are refused, which keep the button off.
  const refused = new Set();

  const showButton = h('button', { type: 'button', class: 'btn primary', 'data-key': 'show', onclick: () => show() });
  const message = h('p', { class: 'l-more-failed', role: 'alert', hidden: true });
  const body = h('div', { class: 'l-more-body panel-body' });
  // The choices fade out at the foot while more of them follow.
  const fade = () => body.classList.toggle('more-below', body.scrollHeight - body.clientHeight - body.scrollTop > 2);
  body.addEventListener('scroll', fade, { passive: true });
  const sized = new ResizeObserver(fade);
  sized.observe(body);
  const takeAll = h('button', { type: 'button', class: 'btn ghost', 'data-key': 'none', onclick: () => takeEverything() }, 'Take everything off');
  const closeButton = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'));
  const content = h('div', { class: 'l-more-content' },
    h('div', { class: 'l-more-head panel-head' }, h('h2', null, 'Choose papers'), closeButton),
    body,
    message,
    h('div', { class: 'l-more-foot panel-foot' }, takeAll, showButton));

  const sheet = M.ctx.sheet(content, {
    label: 'Choose papers',
    onClose: () => {
      open = false;
      sized.disconnect();
      // The control that opened it may be gone, and then the focus fell to the page.
      if (document.activeElement?.id === 'page' && anchor?.isConnected) anchor.focus?.({ preventScroll: true });
    },
  });
  sheet.panel.classList.add('l-more');
  sheet.panel.parentElement.classList.add('l-more-layer');
  closeButton.focus({ preventScroll: true });

  function paint() {
    const at = document.activeElement;
    const key = body.contains(at) && at.dataset.key;
    const group = key && at.closest('[data-group]');
    const got = answers.get(query());
    if (got) latest = got;
    if (all) for (const draw of painters) draw();
    paintFoot(got);
    if (key && !at.isConnected) {
      const next = body.querySelector(`[data-key="${CSS.escape(key)}"]`) || group?.querySelector('button:not(:disabled)') || showButton;
      next.focus({ preventScroll: true });
    }
  }

  function paintFoot(got) {
    const wrong = withDraft(anyBackwards);
    const n = got && !wrong ? got.total : null;
    // Words that no page holds may still find something close in meaning.
    const nothing = n === 0 && !S.q;
    retext(showButton, nothing ? 'No papers match' : n === null || n === 0 ? 'Show papers' : `Show ${fmtN(n)} ${n === 1 ? 'paper' : 'papers'}`);
    showButton.disabled = Boolean(wrong || refused.size || nothing);
    message.textContent = failed;
    message.hidden = !failed;
  }

  // The counts and the number on the button are the server's, asked for what the panel holds.
  function ask() {
    const q = query();
    failed = '';
    paint();
    if (answers.has(q) || withDraft(anyBackwards)) return;
    const mine = ++asked;
    M.ctx.api.get('/api/facets?' + q).then((facets) => {
      learnNames(facets);
      answers.set(q, facets);
      if (open && mine === asked) paint();
    }, (e) => {
      if (!open || mine !== asked) return;
      failed = e.status === 500 ? 'Something went wrong.' : e.message;
      paint();
    });
  }

  function takeEverything() {
    for (const set of Object.values(draft.f)) set.clear();
    draft.pile.clear();
    Object.assign(draft, { r: {}, from: '', to: '', noDate: false, loose: false });
    refused.clear();
    S.finds = {};
    for (const input of body.querySelectorAll('input')) input.value = '';
    for (const note of body.querySelectorAll('.l-more-refused')) { note.textContent = ''; note.hidden = true; }
    ask();
  }

  function show() {
    const onDesk = layer() === 'desk';
    sheet.close();
    Object.assign(S, draft);
    // A search's filters that were taken off are its no longer.
    S.made = S.made.filter(([k, v]) => S.f[k]?.has(v));
    if (onDesk) {
      S.view = S.view === 'lines' ? 'lines' : '';
      T.from = T.searchEl?.getBoundingClientRect() ?? null;
    }
    // With nothing chosen, what shows is all the papers.
    if (!ordered().length) S.all = true;
    changed();
  }

  /* ---------- the parts ---------- */

  const section = (key, title, ...children) => h('section', { class: 'l-more-part', 'data-group': key, role: 'group', 'aria-label': title },
    h('h3', null, title), children);

  // One chip that takes a value on or off. A value that would give nothing is switched off unless it is on.
  function chip(key, value, on, count, label, press, extra) {
    return h('button', {
      type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), disabled: !on && !count, title: extra?.title,
      'data-key': `${key}:${value}`, onclick: press,
    }, extra?.art, label, h('span', { class: 'count' }, fmtN(count)));
  }

  const flip = (set, value) => () => { if (set.has(value)) set.delete(value); else set.add(value); ask(); };
  const counts = (values) => new Map((values || []).map((v) => [v.value, v.count]));

  // The values every choice this person has offers, and any picked that are not among them.
  function choicesOf(k, offered) {
    const picked = draft.f[k] || new Set();
    const known = new Set((offered || []).map((v) => v.value));
    return (offered || []).concat([...picked].filter((v) => !known.has(v)).map((v) => ({ value: v, name: nameOf(k, v) })));
  }

  // A group of chips of one key: kind, sender, tag, folder, person, status, an attribute's values.
  function group(key, title, offered, { values = () => latest?.[key], art, cap = CAP, find, many = '', account } = {}) {
    const box = h('div', { class: 'l-more-wrap' });
    const set = () => withDraft(() => valuesOf(key));
    let findBox;
    if (find) {
      findBox = h('input', {
        class: 'field compact l-more-find', type: 'search', placeholder: find, 'aria-label': find, value: S.finds[key] || '',
        oninput: () => { S.finds[key] = findBox.value; paint(); },
        onkeydown: (e) => {
          if (e.key !== 'Enter') return;
          e.preventDefault();
          // The one choice left is taken, and never taken off.
          const left = box.querySelectorAll('.chip');
          if (findBox.value.trim() && left.length === 1 && left[0].getAttribute('aria-pressed') === 'false') left[0].click();
        },
      });
    }
    painters.push(() => {
      const has = counts(values());
      const picked = set();
      const wanted = fold(S.finds[key] || '');
      const every = choicesOf(key, offered);
      const found = wanted ? every.filter((v) => [v.name, v.of, ...(v.ids || [])].some((x) => x && fold(x).includes(wanted))) : every;
      const open = wanted || S.more.has(key);
      const list = open ? found : found.filter((v, i) => i < cap || picked.has(v.value));
      draw(box, list.map((v) => chip(key, v.value, picked.has(v.value), has.get(v.value) || 0, account ? nameParts(v) : v.name, flip(picked, v.value), { art: art?.(v), title: account && v.name })),
        !found.length && h('p', { class: 'l-more-none' }, many || 'Nothing matches'),
        !wanted && found.length > cap && h('button', {
          type: 'button', class: 'l-more-all', 'data-key': 'more:' + key,
          onclick: () => { if (!S.more.delete(key)) S.more.add(key); paint(); },
        }, S.more.has(key) ? 'Fewer' : `All ${found.length}`));
    });
    return section(key, title, findBox, box);
  }

  // A pair of From and Until boxes, for the dates of the paper or one attribute. The note under them is theirs alone.
  function pair({ name, amount, currency, read, write, words }) {
    const note = h('p', { class: 'l-more-refused', role: 'alert', hidden: true });
    const wrong = h('p', { class: 'l-more-wrong', role: 'alert', hidden: true });
    const inputs = ['from', 'to'].map((end, i) => {
      // Every digit of a typed year is a whole date to the browser, so typing waits for Enter or leaving.
      let typing = false;
      const say = (text) => {
        note.textContent = text;
        note.hidden = !text;
        if (text) refused.add(name); else refused.delete(name);
      };
      const commit = () => {
        let v;
        if (amount) {
          // What is in force is a figure already read: read again, "12.345" could turn into thousands.
          if (input.value === read(end)) return say('');
          v = input.value.trim() && readAmount(input.value, currency());
          if (v === null) { say('There is no such amount.'); return paint(); }
          if (v !== input.value) input.value = v;
        } else {
          if (input.validity.badInput) { say('There is no such date.'); return paint(); }
          v = thisCentury(input.value);
          if (v !== input.value) input.value = v;
          if (v && v < '1000') { say('Type the year in full.'); return paint(); }
        }
        say('');
        if (v === read(end)) return paint();
        write(end, v);
        ask();
      };
      const input = h('input', {
        class: 'field compact', type: amount ? 'text' : 'date', max: !amount && '9999-12-31', inputmode: amount && 'decimal', autocomplete: amount && 'off',
        'aria-label': `${name} ${words[i].toLowerCase()}`, value: read(end),
        onpointerdown: () => { typing = false; },
        onkeydown: (e) => {
          if (e.key === 'Enter') { e.preventDefault(); commit(); } else if (e.key !== 'Tab') typing = !amount;
          if (!note.hidden && e.key !== 'Enter' && e.key !== 'Tab') { say(''); paint(); }
        },
        onchange: () => { if (!typing) commit(); },
        onblur: () => { if (open) commit(); typing = false; },
      });
      return { input, el: h('label', null, words[i], input) };
    });
    painters.push(() => {
      for (const { input } of inputs) if (amount) input.placeholder = signOf(currency());
      const reversed = backwards(read('from'), read('to'));
      const text = reversed && (amount ? 'From is more than up to' : 'From is after until');
      wrong.textContent = text;
      wrong.hidden = !text;
    });
    return [h('div', { class: 'l-more-pair' }, inputs.map((x) => x.el)), note, wrong];
  }

  const rangePair = (a) => pair({
    name: a.name, amount: a.kind === 'amount', words: ['From', a.kind === 'amount' ? 'Up to' : 'Until'],
    currency: () => latest?.attributes?.find((f) => f.key === a.key)?.currency || currencies.get(a.key),
    read: (end) => draft.r[a.key]?.[end] || '',
    write: (end, v) => withDraft(() => setRange(a.key, end, v)),
  });

  function yearGroup() {
    const box = h('div', { class: 'l-more-wrap' });
    painters.push(() => {
      const has = counts(latest?.year);
      const picked = withDraft(() => valuesOf('year'));
      const noDate = (latest?.no_date || 0);
      draw(box, choicesOf('year', all.year).map((v) => chip('year', v.value, picked.has(v.value), has.get(v.value) || 0, v.name, flip(picked, v.value))),
        (all.no_date > 0 || draft.noDate) && chip('date', 'none', draft.noDate, noDate, 'No date', () => { draft.noDate = !draft.noDate; ask(); }));
    });
    return box;
  }

  const fromToDate = pair({
    name: 'Date', words: ['From', 'Until'],
    read: (end) => draft[end], write: (end, v) => { draft[end] = v; },
  });

  // A line for an attribute the household added, closed until pressed, or open where something is chosen in it.
  function ownLine(a, inner) {
    const picked = () => (isRange(a) ? Boolean(draft.r[a.key]) : Boolean(draft.f[a.key]?.size));
    const unfolded = S.fold.get(a.key) ?? (picked() || (a.kind === 'id' && Boolean(draft.f.sender?.size)));
    const el = h('details', { class: 'l-more-own', 'data-group': a.key, open: unfolded, ontoggle: () => { if (open) S.fold.set(a.key, el.open); } },
      h('summary', { 'data-key': 'fold:' + a.key }, a.name, icon('chevron-right', 's')), inner);
    // A picked sender narrows the accounts, which then are worth showing.
    if (a.kind === 'id') painters.push(() => { if (draft.f.sender?.size && !S.fold.has(a.key)) el.open = true; });
    return el;
  }

  function listFold(a) {
    const account = a.kind === 'id';
    const offered = all.attributes?.find((f) => f.key === a.key)?.values || [];
    if (!offered.length && !draft.f[a.key]?.size) return null;
    const part = group(a.key, a.name, offered, {
      values: () => latest?.attributes?.find((f) => f.key === a.key)?.values,
      account, find: offered.length > 5 || S.finds[a.key] ? findWords(a) : '',
      many: takesArticle(a) ? `No ${lower(a.name)} matches` : 'Nothing matches',
    });
    // The fold is the heading.
    part.querySelector('h3').remove();
    return ownLine(a, part);
  }

  function rangeFold(a) {
    const facet = all.attributes?.find((f) => f.key === a.key);
    return facet?.any || draft.r[a.key] ? ownLine(a, rangePair(a)) : null;
  }

  function build() {
    const has = (k) => attr(k);
    const titled = (a, drawn) => (takesArticle(a) ? drawn : a.name);
    const collections = choicesOf('collection', all.collection);
    const people = choicesOf('person', all.person);
    const sender = has('sender');
    const tag = has('tag');
    const type = has('type');
    const person = has('person');
    const amount = ownFilters().find((a) => a.builtin === 'amount');
    const amountShown = amount && (all.attributes?.find((f) => f.key === amount.key)?.any || draft.r[amount.key]);
    // Ready is every other paper, so only the two states that ask for attention are offered; needs a look first.
    const status = choicesOf('status', all.status).filter((v) => v.value !== 'ready')
      .map((v) => ({ value: v.value, name: VALUE_NAMES.status[v.value] }))
      .sort((a, b) => (a.value === 'needs' ? -1 : 0) - (b.value === 'needs' ? -1 : 0));

    const left = [
      collections.length > 1 && group('collection', 'Folder', all.collection, { art: (v) => folder({ id: Number(v.value), documents: 1 }, 'small', { fly: false }) }),
      person && people.length > 1 && group('person', titled(person, 'For'), all.person, { art: (v) => face({ id: Number(v.value), name: v.name }, 's', { fly: false }) }),
      type && group('type', titled(type, 'Kind of paper'), all.type),
      sender && group('sender', titled(sender, 'Who sent it'), all.sender, { cap: SENDERS, find: findWords(sender), many: takesArticle(sender) ? `No ${lower(sender.name)} matches` : 'Nothing matches' }),
    ];
    const rights = [
      section('date', 'Date on the paper', fromToDate, yearGroup()),
      amountShown && section(amount.key, amount.name, rangePair(amount)),
      tag && group('tag', takesArticle(tag) ? 'Tags, all of them' : `${plural(tag.name)}, all of them`, all.tag),
      ownFilters().filter((a) => a !== amount).map((a) => (isRange(a) ? rangeFold(a) : listFold(a))),
      status.length > 0 && group('status', 'State', status),
    ];
    put(body, h('div', { class: 'l-more-two' }, h('div', null, left), h('div', null, rights)));
    sized.observe(body.firstElementChild);
  }

  const ready = (facets) => {
    if (!open) return;
    all = facets;
    build();
    ask();
  };
  if (T.all) ready(T.all);
  else {
    paintFoot(null);
    M.ctx.api.get('/api/facets').then((facets) => { learnNames(facets); ready(facets); }, (e) => {
      if (!open) return;
      failed = e.status === 500 ? 'Something went wrong.' : e.message;
      paintFoot(null);
    });
  }
}
