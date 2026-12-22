// The filters: the rail on wide screens, a sheet on phones.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { FACETS, fmtN, fmtDate, pageOf, put, S, T, M, filterCount } from './state.js';
import { toggle, clearFacet, clearAll, changed } from './filters.js';

function facetItem(k, v, dot) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['facet-item', on && 'on'], 'aria-pressed': String(on), onclick: () => toggle(k, v.value) },
    dot && h('span', { class: 'dot ' + dot }), h('span', { class: 'lbl' }, v.name), h('span', { class: 'c' }, fmtN(v.count)));
}

function facetHead(label, k) {
  return h('h3', null, label, S.f[k].size > 0 && h('button', { type: 'button', onclick: () => clearFacet(k) }, 'Clear'));
}

export function list(k) {
  const f = T.facets;
  return f ? f[k] || [] : [];
}

// Ready is every other document, so only the two states that ask for attention are offered; needs a look first.
function pendingStatus() {
  return list('status').filter((v) => v.value !== 'ready' && (v.count || S.f.status.has(v.value)))
    .sort((a, b) => (a.value === 'needs' ? -1 : 0) - (b.value === 'needs' ? -1 : 0));
}

function simpleFacet(label, k, values) {
  if (!values.length) return null;
  return h('section', { class: 'facet' }, facetHead(label, k), values.map((v) => facetItem(k, v)));
}

function drawSenders() {
  if (!T.sendersBox) return;
  const all = list('sender');
  const find = S.senderFind.toLowerCase();
  let shown = find ? all.filter((v) => v.name.toLowerCase().includes(find)) : all;
  const total = shown.length;
  if (!S.moreSenders && !find) shown = shown.slice(0, 7);
  put(T.sendersBox, 
    shown.map((v) => facetItem('sender', v)),
    !find && total > 7 && h('button', { type: 'button', class: 'more', onclick: () => { S.moreSenders = !S.moreSenders; drawSenders(); } },
      S.moreSenders ? 'Fewer' : `All ${total} senders`));
}

function dateRange() {
  const input = (key, label) => h('label', { class: 'range-f' }, h('span', { class: 'fn t3' }, label),
    h('input', { class: 'field', type: 'date', value: S[key], 'aria-label': label + ' date', onchange: (e) => { S[key] = e.target.value; changed(); } }));
  return h('div', { class: 'range' }, input('from', 'From'), input('to', 'To'));
}

export function drawRail() {
  const rail = T.rail;
  if (!T.facets) return clear(rail);
  const years = list('year');
  const status = pendingStatus();
  const tags = list('tag');
  const tagShown = S.moreTags ? tags : tags.slice(0, 12);
  const collections = list('collection');
  T.sendersBox = h('div');
  const find = h('div', { class: 'find' }, h('input', {
    class: 'field', type: 'search', placeholder: 'Find a sender', value: S.senderFind, 'aria-label': 'Find a sender',
    oninput: (e) => { S.senderFind = e.target.value; drawSenders(); },
  }));
  put(rail, 
    status.length > 0 && h('section', { class: 'facet' }, facetHead('Status', 'status'),
      status.map((v) => facetItem('status', v, v.value === 'needs' ? 'warn' : 'busy'))),
    h('section', { class: 'facet' }, facetHead('Year', 'year'),
      h('div', { class: 'years' }, years.map((y) => {
        const on = S.f.year.has(y.value);
        return h('button', { type: 'button', class: on && 'on', 'aria-pressed': String(on), title: pageOf(y.count, 'document', 'documents'), onclick: () => toggle('year', y.value) }, y.name);
      }), (T.facets.no_date > 0 || S.noDate) && h('button', {
        type: 'button', class: S.noDate && 'on', 'aria-pressed': String(S.noDate), title: pageOf(T.facets.no_date, 'document', 'documents'),
        onclick: () => { S.noDate = !S.noDate; changed(); },
      }, 'No date')),
      dateRange()),
    simpleFacet('Type', 'type', list('type')),
    simpleFacet('Person', 'person', list('person')),
    collections.length > 1 && simpleFacet('Collection', 'collection', collections),
    list('sender').length > 0 && h('section', { class: 'facet' }, facetHead('Sender', 'sender'), find, T.sendersBox),
    tags.length > 0 && h('section', { class: 'facet' }, facetHead('Tags', 'tag'),
      h('div', { class: 'facet-chips' }, tagShown.map((v) => chipFor('tag', v))),
      tags.length > 12 && h('button', { type: 'button', class: 'more', onclick: () => { S.moreTags = !S.moreTags; drawRail(); } }, S.moreTags ? 'Fewer' : `All ${tags.length} tags`)));
  drawSenders();
}

export function chipFor(k, v) {
  const on = S.f[k].has(v.value);
  return h('button', { type: 'button', class: ['chip small', on && 'on'], 'aria-pressed': String(on), onclick: () => toggle(k, v.value) },
    v.name, h('span', { class: 'count' }, fmtN(v.count)));
}

// Shown when the facet list doesn't carry the status, e.g. before it loads.
const STATUS_NAMES = { processing: 'Processing', needs: 'Needs a look', ready: 'Ready' };

function nameOf(k, value) {
  const v = list(k).find((x) => x.value === value);
  return v ? v.name : (k === 'status' && STATUS_NAMES[value]) || value;
}

export function activeChips() {
  const chips = [];
  const chip = (text, remove) => chips.push(h('span', { class: 'chip on has-x' }, text,
    h('button', { type: 'button', class: 'x', 'aria-label': 'Remove ' + text, onclick: remove }, icon('close', 's'))));
  for (const k of FACETS) for (const v of S.f[k]) chip(nameOf(k, v), () => toggle(k, v));
  if (S.from) chip('From ' + fmtDate(S.from), () => { S.from = ''; changed(); });
  if (S.to) chip('To ' + fmtDate(S.to), () => { S.to = ''; changed(); });
  if (S.noDate) chip('No date', () => { S.noDate = false; changed(); });
  if (!chips.length) return null;
  return h('div', { class: 'active-chips' }, chips, h('button', { type: 'button', class: 'btn ghost small', onclick: clearAll }, 'Clear all'));
}

// Phones get the filters in a sheet; each choice reloads the list behind it.
export function openFilters() {
  const body = h('div', { class: 'panel-body' });
  const foot = h('div', { class: 'panel-foot' });
  const group = (label, k, values, nameFn) => values.length > 0 && h('div', null,
    h('span', { class: 'label sheet-label' }, label, S.f[k].size > 0 && h('button', { type: 'button', class: 'fn', onclick: () => clearFacet(k) }, 'Clear')),
    h('div', { class: 'row-flex' }, values.map((v) => chipFor(k, nameFn ? { ...v, name: nameFn(v) } : v))));
  const fill = () => {
    const status = pendingStatus();
    put(body, 
      group('Status', 'status', status),
      group('Year', 'year', list('year')),
      group('Type', 'type', list('type')),
      group('Person', 'person', list('person')),
      list('collection').length > 1 && group('Collection', 'collection', list('collection')),
      group('Sender', 'sender', list('sender').slice(0, 16)),
      group('Tags', 'tag', list('tag').slice(0, 24)));
    put(foot, 
      filterCount() > 0 && h('button', { type: 'button', class: 'btn ghost', onclick: clearAll }, 'Clear all'),
      h('button', { type: 'button', class: 'btn primary', onclick: () => s.close() }, `Show ${fmtN(T.matches)} documents`));
  };
  const s = M.ctx.sheet(h('div', null, h('div', { class: 'panel-head' }, h('h2', null, 'Filters')), body, foot), { label: 'Filters', wide: true, onClose: () => { T.onFilters = null; } });
  T.onFilters = fill;
  fill();
}
