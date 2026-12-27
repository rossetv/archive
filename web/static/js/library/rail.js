// The filters: the rail on wide screens, a sheet on phones.
import { h, clear } from '../dom.js';
import { ENTRY } from '../api.js';
import { icon } from '../icons.js';
import { fold, thisCentury } from '../common.js';
import { amountText, dateText } from '../attributes.js';
import { FACETS, CORE, fmtN, fmtDate, pageOf, put, S, T, M, filterCount, foundNothing, attr, ownFilters, isRange, setRange, readAmount, lower, plural, oneOf, takesArticle, findWords, backwards, isBackwards } from './state.js';
import { toggle, clearFacet, clearAll, changed } from './filters.js';
import { markMore } from './select.js';
import { clearSearch } from './search.js';
import { alone, facets } from './meaning.js';

const picked = (k, v) => Boolean(S.f[k]?.has(v));

// An account cut short loses the end of the provider's name, never of its ID.
export const nameParts = (v) => (v.of
  ? [h('span', { class: 'of' }, v.of), h('span', { class: 'id' }, ` · ${v.id}`)]
  : h('span', { class: 'id' }, v.name));

function facetItem(k, v, dot, account) {
  const on = picked(k, v.value);
  return h('button', { type: 'button', class: ['facet-item', on && 'on'], 'aria-pressed': String(on), 'data-key': k + ':' + v.value, title: account && v.name, onclick: () => toggle(k, v.value) },
    dot && h('span', { class: 'dot ' + dot }), h('span', { class: 'lbl' }, account ? nameParts(v) : v.name), h('span', { class: 'c' }, fmtN(v.count)));
}

export function list(k) {
  const f = facets();
  return f ? f[k] || [] : [];
}

// Ready is every other document, so only the two states that ask for attention are offered; needs a look first.
function pendingStatus(all) {
  return all.filter((v) => v.value !== 'ready' && (v.count || v.held || S.f.status.has(v.value)))
    .sort((a, b) => (a.value === 'needs' ? -1 : 0) - (b.value === 'needs' ? -1 : 0));
}

// A redraw replaces the buttons, so the one that had the focus is found again by its key.
function keepFocus(root, draw) {
  const at = document.activeElement;
  const key = root.contains(at) && at.dataset.key;
  const group = key && at.closest('[data-group]');
  draw();
  if (!key || at.isConnected) return;
  const next = root.querySelector(`[data-key="${CSS.escape(key)}"]`) || (group && !group.hidden && group.querySelector('button'))
    || root.querySelector('[data-key="show"], [data-group]:not([hidden]) button');
  if (next) next.focus({ preventScroll: true });
}

let pressing = false;
addEventListener('pointerdown', () => { pressing = true; }, true);
for (const type of ['pointerup', 'pointercancel']) addEventListener(type, () => { pressing = false; }, true);

// A From and a To box. The inputs live as long as the filters do: taking one out of the page would drop what is
// being typed. read and write take 'from' or 'to'; key names the attribute, and is left out for the document's date.
function fromTo({ read, write, names, amount, key, currency }) {
  const inputs = [['from', 'From'], ['to', 'To']].map(([end, label], i) => {
    // Every digit of a typed year is a whole date to the browser, so typing waits for Enter or leaving.
    let typing = false;
    // What was in force when a typed value was refused: what was typed stays until that changes.
    let held = null;
    const inForce = () => `${read(end)} ${T.cleared}`;
    const note = h('p', { class: 'hint', role: 'alert', hidden: true });
    const say = (text) => {
      note.textContent = text;
      note.hidden = !text;
      held = text ? inForce() : null;
      typing = false;
    };
    const commit = () => {
      if (!T.lib) return;
      let v;
      if (amount) {
        // What is in force is a figure already read: read again, "12.345" could turn into thousands.
        if (input.value === read(end)) return say('');
        v = input.value.trim() && readAmount(input.value, currency());
        if (v === null) return say('There is no such amount.');
        if (v !== input.value) input.value = v;
      } else {
        if (input.validity.badInput) return say('There is no such date.');
        v = thisCentury(input.value);
        if (v !== input.value) input.value = v;
        if (v && v < '1000') return say('Type the year in full.');
      }
      say('');
      if (v === read(end)) return;
      write(end, v);
      changed();
    };
    const input = h('input', {
      class: 'field', type: amount ? 'text' : 'date', max: !amount && '9999-12-31', inputmode: amount && 'decimal', autocomplete: amount && 'off',
      'aria-label': names[i], 'data-range': key,
      onpointerdown: () => { typing = false; },
      onkeydown: (e) => {
        if (e.key === 'Enter') { e.preventDefault(); commit(); } else if (e.key !== 'Tab') typing = !amount;
      },
      // Not typed text: a tap outside the sheet may still close it.
      oninput: (e) => e.stopPropagation(),
      onchange: () => { if (!typing) commit(); },
      onblur: () => {
        commit();
        typing = false;
        if (note.hidden && document.activeElement !== input) input.value = read(end);
      },
    });
    const sync = (sign) => {
      if (amount) input.placeholder = sign;
      if (!note.hidden && inForce() !== held) {
        say('');
        // Setting the value a date box already reports leaves what was typed in it: another goes in first.
        if (!amount) input.value = '2000-01-01';
      }
      if (note.hidden && document.activeElement !== input) input.value = read(end);
    };
    return { sync, el: h('label', { class: 'range-f' }, h('span', { class: 'fn t3' }, label), input, note) };
  });
  return {
    el: h('div', { class: 'range' }, inputs.map((i) => i.el)),
    sync: (sign) => inputs.forEach((i) => i.sync(sign)),
  };
}

// The document's own dates: two boxes few need, shut behind a button until asked for or while one says something.
function dateRange() {
  const boxes = fromTo({ read: (end) => S[end], write: (end, v) => { S[end] = v; }, names: ['From date', 'To date'] });
  const range = boxes.el;
  let opened = false;
  let had = false;
  const show = () => {
    const has = Boolean(S.from || S.to) || Boolean(range.querySelector('[role="alert"]:not([hidden])'));
    if (had && !has && !range.contains(document.activeElement)) opened = false;
    had = has;
    range.hidden = !(opened || has);
    between.hidden = opened || has;
  };
  const between = h('button', {
    type: 'button', class: 'more', 'data-key': 'dates',
    onclick: () => { opened = true; show(); range.querySelector('input').focus(); },
  }, 'Between dates…');
  // Opened and left empty, they close. A press that took the focus away is let finish first: closing moves what is below.
  const shut = () => {
    if (range.contains(document.activeElement) || [...range.querySelectorAll('input')].some((i) => i.value || i.validity.badInput)) return;
    opened = false;
    show();
  };
  range.addEventListener('focusout', (e) => {
    if (range.contains(e.relatedTarget)) return;
    if (pressing) addEventListener('pointerup', () => setTimeout(shut), { once: true });
    else setTimeout(shut);
  });
  return {
    el: h('div', null, between, range),
    range,
    sync: () => { boxes.sync(); show(); },
  };
}

const signOf = (currency) => (currency ? amountText({ figure: '0', currency }).replace('0.00', '').trim() : '');

// The filter groups of the rail, or of the sheet on phones. Returns the function that brings them up to date.
function facetGroups(root, inSheet) {
  // What the counts are drawn from.
  let facets;
  const values = (k) => facets?.[k] || [];
  const ownFacet = (k) => facets?.attributes?.find((f) => f.key === k);
  const clearButton = (k) => h('button', { type: 'button', class: inSheet && 'fn', 'data-key': k + ':clear', onclick: () => clearFacet(k) }, 'Clear');
  const group = (label, k, bodyClass, before, after) => {
    const head = h('div');
    const body = h('div', { class: inSheet ? 'row-flex' : bodyClass });
    const el = h(inSheet ? 'div' : 'section', { class: inSheet ? 'facet-group' : 'facet', 'data-group': k }, head, before, body, after);
    const fill = (items, visible = items.length > 0) => {
      el.hidden = !visible;
      const name = typeof label === 'function' ? label() : label;
      put(head, name && h(inSheet ? 'span' : 'h3', { class: inSheet && 'label sheet-label' }, name, S.f[k]?.size > 0 && clearButton(k)));
      put(body, items);
    };
    return { el, fill };
  };
  const item = (k, v, dot) => (inSheet ? chipFor(k, v) : facetItem(k, v, dot));
  const more = (flag, label, total, redraw) => h('button', {
    type: 'button', class: 'more', 'data-key': 'more:' + flag,
    onclick: () => { if (!S.more.delete(flag)) S.more.add(flag); keepFocus(root, redraw); },
  }, S.more.has(flag) ? 'Fewer' : `All ${total}${label ? ` ${label}` : ''}`);

  const findBox = (k, redraw) => h('input', {
    class: 'field', type: 'search', value: S.finds[k] || '',
    oninput: (e) => { S.finds[k] = e.target.value; redraw(); },
    onkeydown: (e) => { if (e.key === 'Enter') e.preventDefault(); },
  });
  const nameFind = (input, a) => {
    input.placeholder = findWords(a);
    input.setAttribute('aria-label', input.placeholder);
  };
  // The first few choices, or those a typed word finds, then the way to the rest.
  const choices = (k, all, a, many, make, redraw) => {
    const wanted = fold(S.finds[k] || '');
    const found = wanted ? all.filter((v) => [v.name, v.of, ...(v.ids || [])].some((x) => x && fold(x).includes(wanted))) : all;
    const cap = inSheet ? 16 : 7;
    const shown = wanted || S.more.has(k) ? found : found.slice(0, cap);
    return [
      ...shown.map(make),
      !found.length && h('p', { class: 'hint no-match' }, takesArticle(a) ? `No ${lower(a.name)} matches` : 'Nothing matches'),
      !wanted && found.length > cap && more(k, many, found.length, redraw),
    ].filter(Boolean);
  };

  const dates = dateRange();
  // In the sheet the foot is below its buttons, far from the two boxes at fault.
  const backwardsHint = (range) => {
    if (!inSheet) return () => {};
    const hint = h('p', { class: 'hint', role: 'alert', hidden: true });
    range.append(hint);
    return (wrong) => {
      const was = hint.hidden;
      hint.textContent = wrong;
      hint.hidden = !wrong;
      if (was && wrong) requestAnimationFrame(() => hint.scrollIntoView({ block: 'nearest' }));
    };
  };
  const datesBackwards = backwardsHint(dates.range);

  const added = group('', 'added');
  const status = group('Status', 'status');
  const year = group('Year', 'year', 'years', null, dates.el);
  const type = group(() => attr('type')?.name, 'type');
  const person = group(() => attr('person')?.name, 'person');
  const collection = group('Collection', 'collection');
  const senderFind = findBox('sender', () => drawSenders());
  const sender = group(() => attr('sender')?.name, 'sender', null, h('div', { class: 'find' }, senderFind));
  const tag = group(() => attr('tag')?.name, 'tag', 'facet-chips');

  // An added attribute takes one line until it is opened, picked from, or, for an account, narrowed by a sender.
  const folded = (a, body, isPicked) => {
    const k = a.key;
    const head = h('h3', { class: inSheet && 'sheet-label' });
    const el = h(inSheet ? 'div' : 'section', { class: [inSheet ? 'facet-group' : 'facet', 'own'], 'data-group': k }, h('div', null, head), h('div', { class: 'own-body' }, body));
    const fill = (visible) => {
      el.hidden = !visible;
      const on = isPicked();
      const open = on || (S.fold.get(k) ?? (a.kind === 'id' && S.f.sender.size > 0));
      put(head, h('button', {
        type: 'button', class: 'own-h', 'aria-expanded': String(open), 'data-key': 'fold:' + k,
        onclick: (e) => {
          if (isPicked()) return;
          const now = e.currentTarget.getAttribute('aria-expanded') !== 'true';
          e.currentTarget.setAttribute('aria-expanded', String(now));
          S.fold.set(k, now);
          if (inSheet) markMore(root);
        },
      }, a.name, !on && icon('chevron-down', 's')), on && clearButton(k));
    };
    return { el, fill };
  };

  const listGroup = (a) => {
    const k = a.key;
    const account = a.kind === 'id';
    const find = account && findBox(k, () => drawList());
    const findRow = find && h('div', { class: 'find' }, find);
    if (find) nameFind(find, a);
    const items = h('div', { class: inSheet && 'row-flex' });
    const { el, fill } = folded(a, [findRow, items], () => S.f[k]?.size > 0);
    const make = (v) => (inSheet ? chipFor(k, v) : facetItem(k, v, null, account));
    function drawList() {
      const all = ownFacet(k)?.values || [];
      if (findRow) findRow.hidden = !(all.length > 5 || S.finds[k]);
      put(items, choices(k, all, a, account && takesArticle(a) ? plural(lower(a.name)) : '', make, drawList));
      fill(all.length > 0 || S.f[k]?.size > 0);
    }
    return { el, draw: drawList, id: account };
  };

  const rangeGroup = (a) => {
    const k = a.key;
    const boxes = fromTo({
      read: (end) => S.r[k]?.[end] || '', write: (end, v) => setRange(k, end, v),
      names: [`${a.name} from`, `${a.name} to`], amount: a.kind === 'amount', key: k,
      currency: () => ownFacet(k)?.currency || currencies.get(k),
    });
    const wrong = backwardsHint(boxes.el);
    const { el, fill } = folded(a, boxes.el, () => Boolean(S.r[k]));
    const draw = () => {
      const facet = ownFacet(k);
      fill(Boolean(facet?.any || S.r[k]));
      boxes.sync(signOf(facet?.currency));
      wrong(backwards(S.r[k]?.from, S.r[k]?.to));
    };
    return { el, draw };
  };

  const own = ownFilters().map((a) => (isRange(a) ? rangeGroup(a) : listGroup(a)));
  const slot = (groups) => h('div', { class: 'own-slot' }, groups.map((g) => g.el));
  // Accounts go with the sender; the rest come after the tags, in the household's order.
  put(root, [added, status, year, type, person, collection, sender].map((g) => g.el), slot(own.filter((g) => g.id)), tag.el, slot(own.filter((g) => !g.id)));

  function drawSenders() {
    const a = attr('sender');
    if (!a) return sender.fill([], false);
    const all = values('sender');
    nameFind(senderFind, a);
    sender.fill(choices('sender', all, a, takesArticle(a) ? plural(lower(a.name)) : '', (v) => item('sender', v), drawSenders), all.length > 0);
  }

  return function draw(from = facets) {
    facets = from;
    const week = facets?.added_week;
    const on = S.f.added.has('7d');
    added.fill(week != null && (week > 0 || on || facets.held_week) ? [item('added', { value: '7d', name: 'Added this week', count: week })] : []);
    status.fill(pendingStatus(values('status')).map((v) => item('status', v, v.value === 'needs' ? 'warn' : 'busy')));

    const noDate = facets?.no_date || 0;
    const years = values('year').map((y) => {
      if (inSheet) return chipFor('year', y);
      const chosen = S.f.year.has(y.value);
      return h('button', { type: 'button', class: chosen && 'on', 'aria-pressed': String(chosen), 'data-key': 'year:' + y.value, title: pageOf(y.count, 'document', 'documents'), onclick: () => toggle('year', y.value) }, y.name);
    });
    if (noDate > 0 || S.noDate || facets?.held_no_date) {
      years.push(h('button', {
        type: 'button', class: [inSheet && 'chip small', S.noDate && 'on'], 'aria-pressed': String(S.noDate), 'data-key': 'date:none', title: pageOf(noDate, 'document', 'documents'),
        onclick: () => { S.noDate = !S.noDate; changed(); },
      }, 'No date'));
    }
    year.fill(years, true);
    dates.sync();
    datesBackwards(backwards(S.from, S.to));

    type.fill(attr('type') ? values('type').map((v) => item('type', v)) : []);
    person.fill(attr('person') ? values('person').map((v) => item('person', v)) : []);
    const collections = values('collection');
    collection.fill(collections.length > 1 ? collections.map((v) => item('collection', v)) : []);
    drawSenders();

    const tagAttr = attr('tag');
    const tags = tagAttr ? values('tag') : [];
    const cap = inSheet ? 24 : 12;
    tag.fill([
      ...(S.more.has('tag') ? tags : tags.slice(0, cap)).map((v) => chipFor('tag', v)),
      tags.length > cap && more('tag', plural(lower(tagAttr.name)), tags.length, draw),
    ].filter(Boolean));
    for (const g of own) g.draw();
  };
}

// The same choices with nothing behind any of them; the rows that had something stay.
const unheld = (values) => values.map((v) => ({ ...v, count: 0, held: v.count > 0 }));
const zeroed = (f) => ({
  ...f, no_date: 0, held_no_date: f.no_date > 0, added_week: 0, held_week: f.added_week > 0,
  ...Object.fromEntries(FACETS.map((k) => [k, unheld(f[k] || [])])),
  attributes: f.attributes?.map((a) => (a.values ? { ...a, values: unheld(a.values) } : a)),
});

// Whether the answer holds a choice that would widen or move the list: a ready status is offered nowhere.
const offers = (f) => FACETS.some((k) => f[k]?.some((v) => v.count && v.value !== 'ready' && !S.f[k].has(v.value)))
  || Boolean(f.attributes?.some((a) => a.values?.some((v) => v.count && !picked(a.key, v.value))));

// Over the choices of an earlier list, only what takes a filter off answers a press.
function idle(rail, nothing) {
  const filtered = filterCount() > 0;
  rail.inert = nothing && !filtered;
  const holds = (el) => (el.dataset.range ? Boolean(S.r[el.dataset.range]) : el.type === 'date' && Boolean(S.from || S.to));
  for (const el of rail.querySelectorAll('button, input')) {
    el.inert = nothing && filtered && !el.matches('.on, [data-key$=":clear"]') && !holds(el);
  }
}

let drawnRail = null; // {root, draw, kept}

export function drawRail() {
  const rail = T.rail;
  if (!T.facets) {
    drawnRail = null;
    return clear(rail);
  }
  keepFocus(rail, () => {
    if (drawnRail?.root !== rail) drawnRail = { root: rail, draw: facetGroups(rail, false) };
    // What offers no choice of its own shows the last list's, dimmed.
    const last = drawnRail.kept || T.all;
    const near = alone();
    const shown = facets();
    const nothing = Boolean(!near && foundNothing() && last && !offers(shown));
    if (T.matches || near && !near.waiting) drawnRail.kept = shown;
    const focused = rail.contains(document.activeElement);
    // While what is close in meaning is on its way, the whole library's choices stand by, out of use.
    drawnRail.draw(near?.waiting ? T.all || shown : nothing ? zeroed(last) : shown);
    idle(rail, nothing);
    if (near?.waiting) rail.inert = true;
    if (focused && (rail.inert || document.activeElement.inert)) T.input?.focus({ preventScroll: true });
  });
}

export function chipFor(k, v) {
  const on = picked(k, v.value);
  return h('button', { type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), 'data-key': k + ':' + v.value, onclick: () => toggle(k, v.value) },
    v.name, h('span', { class: 'count' }, fmtN(v.count)));
}

// Shown when the facet list doesn't carry the value, e.g. before it loads.
const VALUE_NAMES = { status: { processing: 'Processing', needs: 'Needs a look', ready: 'Ready' }, added: { '7d': 'Added this week' } };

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
  return names.get(k + ':' + value) || VALUE_NAMES[k]?.[value] || (k === 'collection' ? 'Collection' : attr(k)?.name) || value;
}

export function activeChips() {
  const chips = [];
  const chip = (text, remove) => chips.push(h('span', { class: 'chip on has-x' }, h('span', { class: 't', title: text }, text),
    h('button', { type: 'button', class: 'x', 'aria-label': 'Remove ' + text, onclick: remove }, icon('close', 's'))));
  const own = ownFilters();
  for (const k of [...FACETS, ...own.filter((a) => !isRange(a)).map((a) => a.key)]) {
    if (CORE.includes(k) && !attr(k)) continue;
    for (const v of S.f[k] || []) chip(nameOf(k, v), () => toggle(k, v));
  }
  if (S.from) chip('From ' + fmtDate(S.from), () => { S.from = ''; changed(); });
  if (S.to) chip('To ' + fmtDate(S.to), () => { S.to = ''; changed(); });
  if (S.noDate) chip('No date', () => { S.noDate = false; changed(); });
  // It names the attribute, since "From" alone is the document's date.
  for (const a of own.filter(isRange)) {
    for (const end of ['from', 'to']) {
      const v = S.r[a.key]?.[end];
      if (!v) continue;
      const said = a.kind === 'date' ? dateText(v) : amountText({ figure: v, currency: currencies.get(a.key) }).replace(/\.00$/, '');
      chip(`${a.name} ${end} ${said}`, () => { setRange(a.key, end, ''); changed(); });
    }
  }
  // A phone's search box is out of sight while the list is read.
  const searched = S.q && h('span', { class: 'chip on has-x phone-only' }, h('span', { class: 't', title: S.q }, `“${S.q}”`),
    h('button', { type: 'button', class: 'x', 'aria-label': 'Clear search', onclick: clearSearch }, icon('close', 's')));
  if (!chips.length) return searched && h('div', { class: 'active-chips phone-only' }, searched);
  // Where the search is a chip, Clear all takes it too.
  const all = () => {
    const chipped = searched && searched.offsetWidth;
    clearAll();
    if (chipped) clearSearch();
  };
  return h('div', { class: 'active-chips' }, searched, chips, h('button', { type: 'button', class: 'btn ghost small', onclick: all }, 'Clear all'));
}

// What the sheet's button shows: the pages with the words, or what is close in meaning where that stands alone.
function showLabel() {
  const near = alone();
  if (T.stale || near?.waiting) return 'Show documents';
  const n = near ? near.documents.length : T.matches;
  return `Show ${fmtN(n)} ${n === 1 ? 'document' : 'documents'}`;
}

// Phones get the filters in a sheet; each choice reloads the list behind it.
export function openFilters() {
  const body = h('div', { class: 'panel-body' });
  const foot = h('div', { class: 'panel-foot' });
  const content = h('div', { class: 'filters' }, h('div', { class: 'panel-head' }, h('h2', null, 'Filters')), body, foot);
  const draw = facetGroups(body, true);
  // Fewer choices must not pull the list, or the sheet, from under the finger: empty room takes their place.
  const room = h('div', { hidden: true });
  // Or it is squeezed to what fits, which is what it is there to prevent.
  room.style.flexShrink = '0';
  body.append(room);
  // The choice last pressed, by tap or key, stays where it is on screen although those above it may grow fewer.
  let pressed = '';
  body.addEventListener('click', (e) => { pressed = e.target.closest('[data-key]')?.dataset.key ?? ''; }, true);
  // How far down the choices it stands, scrolled or not.
  const stands = () => {
    const el = pressed && body.querySelector(`[data-key="${CSS.escape(pressed)}"]`);
    return el ? el.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop : null;
  };
  let at = 0;
  const redraw = () => keepFocus(content, () => {
    at = body.scrollTop;
    const seen = body.clientHeight;
    const stood = stands();
    draw(facets());
    const now = stands();
    // One out of sight is not followed: the sheet stays where it is.
    if (stood !== null && now !== null && stood >= at && stood < at + seen) {
      // With less above it than there is to scroll back over, it moves up: a blank at the top would be worse.
      at = Math.max(0, at + now - stood);
    }
    // Measured where the choices end: a box not yet full is as tall as it was, not as what is in it.
    room.style.height = '0';
    room.hidden = !at;
    if (at) {
      const end = room.getBoundingClientRect().top - body.getBoundingClientRect().top + body.scrollTop;
      room.style.height = `${Math.max(0, at + seen - end)}px`;
      body.scrollTop = at;
    }
    put(foot,
      // The page's own message is behind the sheet.
      T.error && !isBackwards(T.error) &&h('p', { class: 'fn', role: 'alert' }, T.error),
      filterCount() > 0 && h('button', { type: 'button', class: 'btn ghost', 'data-key': 'clear-all', onclick: clearAll }, 'Clear all'),
      h('button', { type: 'button', class: 'btn primary', 'data-key': 'show', onclick: () => s.close() }, showLabel()));
    // Once on the page, where it can be measured.
    requestAnimationFrame(() => markMore(body));
  });
  const fill = () => {
    redraw();
    // Giving a choice its focus back has the sheet bring it into sight, which is not to move the sheet.
    body.scrollTop = at;
  };
  // Filled first: the sheet focuses a date box, and one still empty then would be saved as no date on leaving it.
  fill();
  const s = M.ctx.sheet(content, {
    label: 'Filters', wide: true,
    onClose: () => {
      T.onFilters = null;
      // The list drawn behind the sheet replaced the chip that opened it, so the focus fell to the page.
      if (document.activeElement?.id === 'page') T.main?.querySelector('.filters-chip')?.focus({ preventScroll: true });
    },
  });
  T.onFilters = fill;
  // Or the sheet goes on to focus the first date field, which opens a phone's picker.
  foot.querySelector('.btn.primary').focus({ preventScroll: true });
  // The date box's focus has already scrolled the choices down to it.
  body.scrollTop = 0;
}
