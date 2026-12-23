// The filters: the rail on wide screens, a sheet on phones.
import { h, clear } from '../dom.js';
import { ENTRY } from '../api.js';
import { icon } from '../icons.js';
import { fold, thisCentury } from '../common.js';
import { FACETS, fmtN, fmtDate, pageOf, put, S, T, M, filterCount, foundNothing } from './state.js';
import { toggle, clearFacet, clearAll, changed } from './filters.js';
import { markMore } from './select.js';
import { BACKWARDS } from './data.js';
import { clearSearch } from './search.js';

function facetItem(k, v, dot) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['facet-item', on && 'on'], 'aria-pressed': String(on), 'data-key': k + ':' + v.value, onclick: () => toggle(k, v.value) },
    dot && h('span', { class: 'dot ' + dot }), h('span', { class: 'lbl' }, v.name), h('span', { class: 'c' }, fmtN(v.count)));
}

export function list(k) {
  const f = T.facets;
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

// The inputs live as long as the filters do: taking one out of the page would drop what is being typed.
function dateRange() {
  const inputs = [['from', 'From'], ['to', 'To']].map(([key, label]) => {
    // Every digit of a typed year is a whole date to the browser, so typing waits for Enter or leaving.
    let typing = false;
    // What was in force when a typed date was refused: what was typed stays until that changes.
    let held = null;
    const inForce = () => `${S[key]} ${T.cleared}`;
    const note = h('p', { class: 'hint', role: 'alert', hidden: true });
    const say = (text) => {
      note.textContent = text;
      note.hidden = !text;
      held = text ? inForce() : null;
      typing = false;
    };
    const commit = () => {
      if (!T.lib) return;
      if (input.validity.badInput) return say('There is no such date.');
      const v = thisCentury(input.value);
      if (v !== input.value) input.value = v;
      if (v && v < '1000') return say('Type the year in full.');
      say('');
      if (v === S[key]) return;
      S[key] = v;
      changed();
    };
    const input = h('input', {
      class: 'field', type: 'date', max: '9999-12-31', 'aria-label': label + ' date',
      onpointerdown: () => { typing = false; },
      onkeydown: (e) => {
        if (e.key === 'Enter') { e.preventDefault(); commit(); } else if (e.key !== 'Tab') typing = true;
      },
      // Not typed text: a tap outside the sheet may still close it.
      oninput: (e) => e.stopPropagation(),
      onchange: () => { if (!typing) commit(); },
      onblur: () => {
        commit();
        typing = false;
        if (note.hidden && document.activeElement !== input) input.value = S[key];
      },
    });
    const sync = () => {
      if (!note.hidden && inForce() !== held) {
        say('');
        // Setting the value a box already reports leaves what was typed in it: another goes in first.
        input.value = '2000-01-01';
      }
      if (note.hidden && document.activeElement !== input) input.value = S[key];
    };
    return { sync, el: h('label', { class: 'range-f' }, h('span', { class: 'fn t3' }, label), input, note) };
  });
  const range = h('div', { class: 'range' }, inputs.map((i) => i.el));
  let opened = false;
  let had = false;
  // Two boxes few need stay shut behind a button until asked for, or while one says something.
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
    sync: () => { inputs.forEach((i) => i.sync()); show(); },
  };
}

// The filter groups of the rail, or of the sheet on phones. Returns the function that brings them up to date.
function facetGroups(root, inSheet) {
  // What the counts are drawn from.
  let facets;
  const values = (k) => facets?.[k] || [];
  const group = (label, k, bodyClass, before, after) => {
    const head = h('div');
    const body = h('div', { class: inSheet ? 'row-flex' : bodyClass });
    const el = h(inSheet ? 'div' : 'section', { class: inSheet ? 'facet-group' : 'facet', 'data-group': k }, head, before, body, after);
    const fill = (items, visible = items.length > 0) => {
      el.hidden = !visible;
      const clearBtn = label && S.f[k].size > 0 && h('button', { type: 'button', class: inSheet && 'fn', 'data-key': k + ':clear', onclick: () => clearFacet(k) }, 'Clear');
      put(head, label && h(inSheet ? 'span' : 'h3', { class: inSheet && 'label sheet-label' }, label, clearBtn));
      put(body, items);
    };
    return { el, fill };
  };
  const item = (k, v, dot) => (inSheet ? chipFor(k, v) : facetItem(k, v, dot));
  const more = (flag, label, total, redraw) => h('button', {
    type: 'button', class: 'more', 'data-key': 'more:' + flag, onclick: () => { S[flag] = !S[flag]; keepFocus(root, redraw); },
  }, S[flag] ? 'Fewer' : `All ${total} ${label}`);

  const dates = dateRange();
  // In the sheet the foot is below its buttons, far from the two boxes at fault.
  const backwards = inSheet && h('p', { class: 'hint', role: 'alert', hidden: true }, BACKWARDS);
  if (backwards) dates.range.append(backwards);
  const find = h('input', {
    class: 'field', type: 'search', placeholder: 'Find a sender', value: S.senderFind, 'aria-label': 'Find a sender',
    oninput: (e) => { S.senderFind = e.target.value; drawSenders(); },
    onkeydown: (e) => { if (e.key === 'Enter') e.preventDefault(); },
  });
  const added = group('', 'added');
  const status = group('Status', 'status');
  const year = group('Year', 'year', 'years', null, dates.el);
  const type = group('Type', 'type');
  const person = group('Person', 'person');
  const collection = group('Collection', 'collection');
  const sender = group('Sender', 'sender', null, h('div', { class: 'find' }, find));
  const tag = group('Tags', 'tag', 'facet-chips');
  put(root, [added, status, year, type, person, collection, sender, tag].map((g) => g.el));

  function drawSenders() {
    const all = values('sender');
    const wanted = fold(S.senderFind);
    const found = wanted ? all.filter((v) => fold(v.name).includes(wanted)) : all;
    const cap = inSheet ? 16 : 7;
    const shown = wanted || S.moreSenders ? found : found.slice(0, cap);
    sender.fill([
      ...shown.map((v) => item('sender', v)),
      !found.length && h('p', { class: 'hint no-match' }, 'No sender matches'),
      !wanted && found.length > cap && more('moreSenders', 'senders', found.length, drawSenders),
    ].filter(Boolean), all.length > 0);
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
      const picked = S.f.year.has(y.value);
      return h('button', { type: 'button', class: picked && 'on', 'aria-pressed': String(picked), 'data-key': 'year:' + y.value, title: pageOf(y.count, 'document', 'documents'), onclick: () => toggle('year', y.value) }, y.name);
    });
    if (noDate > 0 || S.noDate || facets?.held_no_date) {
      years.push(h('button', {
        type: 'button', class: [inSheet && 'chip small', S.noDate && 'on'], 'aria-pressed': String(S.noDate), 'data-key': 'date:none', title: pageOf(noDate, 'document', 'documents'),
        onclick: () => { S.noDate = !S.noDate; changed(); },
      }, 'No date'));
    }
    year.fill(years, true);
    dates.sync();
    if (backwards) {
      const was = backwards.hidden;
      backwards.hidden = !(S.from && S.to && S.from > S.to);
      if (was && !backwards.hidden) requestAnimationFrame(() => backwards.scrollIntoView({ block: 'nearest' }));
    }

    type.fill(values('type').map((v) => item('type', v)));
    person.fill(values('person').map((v) => item('person', v)));
    const collections = values('collection');
    collection.fill(collections.length > 1 ? collections.map((v) => item('collection', v)) : []);
    drawSenders();

    const tags = values('tag');
    const cap = inSheet ? 24 : 12;
    tag.fill([
      ...(S.moreTags ? tags : tags.slice(0, cap)).map((v) => chipFor('tag', v)),
      tags.length > cap && more('moreTags', 'tags', tags.length, draw),
    ].filter(Boolean));
  };
}

// The same choices with nothing behind any of them; the rows that had something stay.
const zeroed = (f) => ({
  ...f, no_date: 0, held_no_date: f.no_date > 0, added_week: 0, held_week: f.added_week > 0,
  ...Object.fromEntries(FACETS.map((k) => [k, (f[k] || []).map((v) => ({ ...v, count: 0, held: v.count > 0 }))])),
});

// Whether the answer holds a choice that would widen or move the list: a ready status is offered nowhere.
const offers = (f) => FACETS.some((k) => f[k]?.some((v) => v.count && v.value !== 'ready' && !S.f[k].has(v.value)));

// Over the choices of an earlier list, only what takes a filter off answers a press.
function idle(rail, nothing) {
  const filtered = filterCount() > 0;
  rail.inert = nothing && !filtered;
  for (const el of rail.querySelectorAll('button, input')) {
    el.inert = nothing && filtered && !el.matches('.on, [data-key$=":clear"]') && !(el.type === 'date' && (S.from || S.to));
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
    const nothing = Boolean(foundNothing() && last && !offers(T.facets));
    if (T.matches) drawnRail.kept = T.facets;
    const focused = rail.contains(document.activeElement);
    drawnRail.draw(nothing ? zeroed(last) : T.facets);
    idle(rail, nothing);
    if (focused && (rail.inert || document.activeElement.inert)) T.input?.focus({ preventScroll: true });
  });
}

export function chipFor(k, v) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), 'data-key': k + ':' + v.value, onclick: () => toggle(k, v.value) },
    v.name, h('span', { class: 'count' }, fmtN(v.count)));
}

// Shown when the facet list doesn't carry the value, e.g. before it loads.
const VALUE_NAMES = { status: { processing: 'Processing', needs: 'Needs a look', ready: 'Ready' }, added: { '7d': 'Added this week' } };

// Names once seen: the counts of a search or filter leave out what has none.
const names = new Map();
addEventListener('hashchange', () => { if (ENTRY.test(location.hash)) names.clear(); });
export function learnNames(facets) {
  for (const k of FACETS) for (const v of facets[k] || []) names.set(k + ':' + v.value, v.name);
}

const KINDS = { type: 'Type', person: 'Person', collection: 'Collection', sender: 'Sender', tag: 'Tag' };

function nameOf(k, value) {
  return names.get(k + ':' + value) || VALUE_NAMES[k]?.[value] || KINDS[k] || value;
}

export function activeChips() {
  const chips = [];
  const chip = (text, remove) => chips.push(h('span', { class: 'chip on has-x' }, h('span', { class: 't', title: text }, text),
    h('button', { type: 'button', class: 'x', 'aria-label': 'Remove ' + text, onclick: remove }, icon('close', 's'))));
  for (const k of FACETS) for (const v of S.f[k]) chip(nameOf(k, v), () => toggle(k, v));
  if (S.from) chip('From ' + fmtDate(S.from), () => { S.from = ''; changed(); });
  if (S.to) chip('To ' + fmtDate(S.to), () => { S.to = ''; changed(); });
  if (S.noDate) chip('No date', () => { S.noDate = false; changed(); });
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
    draw(T.facets);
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
      T.error && T.error !== BACKWARDS && h('p', { class: 'fn', role: 'alert' }, T.error),
      filterCount() > 0 && h('button', { type: 'button', class: 'btn ghost', 'data-key': 'clear-all', onclick: clearAll }, 'Clear all'),
      h('button', { type: 'button', class: 'btn primary', 'data-key': 'show', onclick: () => s.close() }, T.stale ? 'Show documents' : `Show ${fmtN(T.matches)} ${T.matches === 1 ? 'document' : 'documents'}`));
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
