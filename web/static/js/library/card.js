// One paper as it lies on the desk or in what is open.
import { h, svg, mark } from '../dom.js';
import { fold, reasonText, showFirstPage, viaText } from '../common.js';
import { amountText, attributes, valueText } from '../attributes.js';
import { S, T, M, title, stepLabel, layer, piled, opened } from './state.js';
import { openPaper } from './view.js';
import { zoomOf } from './fly.js';
import { closeDocs } from './meaning.js';

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
// How near the window a picture is asked for.
const NEAR = '700px';

// Opening a search result carries the search words, so the document opens with the match marked. One close in meaning
// has none to mark.
export function docQuery(d) {
  const p = new URLSearchParams();
  if (d.match && d.match.page > 1) p.set('page', String(d.match.page));
  if (S.q && !d.near) p.set('q', S.q);
  const text = p.toString();
  return text ? '?' + text : '';
}

const shortDate = (iso) => {
  const [y, m, d] = iso.split('-').map(Number);
  return `${d} ${MONTHS[m - 1]}${y === new Date().getFullYear() ? '' : ` ${y}`}`;
};

/* ---------- the picture of the first page ---------- */

// The width had of each picture, which is put in at once: a card drawn anew does not flash blank.
const had = new Map();
let near;

// What covers the box: the small picture up to 120 px, and the large page where 480 px would be stretched.
function wanted(width) {
  if (width <= 120) return 240;
  return width > 240 && width * devicePixelRatio > 560 ? 800 : 480;
}

function load(box, width) {
  const d = box.doc;
  had.set(`${d.id}/${box.dataset.kind}`, width);
  if (width <= 480) return showFirstPage(box, d, width);
  const img = h('img', { alt: '', decoding: 'async', src: `/api/documents/${d.id}/pages/1?w=${width}` });
  img.onload = () => box.classList.add('has-image');
  img.onerror = () => { img.remove(); showFirstPage(box, d, 480); };
  return box.append(img);
}

function ask(box) {
  const width = had.get(`${box.doc.id}/${box.dataset.kind}`);
  if (width) return load(box, width);
  near ??= new IntersectionObserver((entries) => {
    // The width it is laid out at: a paper still flying in is drawn smaller than it will be. All are read before
    // any picture goes in, so that the page is laid out once.
    const coming = entries.filter((e) => e.isIntersecting);
    const zoom = zoomOf(coming[0]?.target);
    const seen = coming.map((e) => [e.target, e.target.offsetWidth * zoom]);
    for (const [target, width] of seen) {
      near.unobserve(target);
      load(target, wanted(width));
    }
  }, { rootMargin: NEAR });
  near.observe(box);
}

// A card that leaves the page is no longer waited on.
export function forget(el) {
  for (const box of el.querySelectorAll('.l-card-page')) near?.unobserve(box);
}

addEventListener('online', () => {
  for (const box of document.querySelectorAll('.l-card-page[data-lost]')) showFirstPage(box, box.doc);
});

const LOCK = 'M7 11V8a5 5 0 0 1 10 0v3M6 11h12v9H6zM12 14.5v2';

// The first page, or the blank sheet where there is no picture to be had.
function sheet(d, lead, lines) {
  const busy = d.status === 'processing';
  const locked = d.cause === 'locked';
  const page = h('span', { class: ['l-card-page', (busy || locked) && 'l-card-blank', busy && 'l-card-reading'], 'aria-hidden': 'true' });
  if (locked) page.append(svg('svg', { class: 'l-card-lock', viewBox: '0 0 24 24' }, svg('path', { d: LOCK })));
  else if (busy) page.append(...Array.from({ length: 6 }, () => h('i')));
  else {
    page.doc = d;
    page.dataset.kind = lines ? 'line' : lead ? 'lead' : 'card';
    ask(page);
  }
  return page;
}

/* ---------- what is written under it ---------- */

const WORD = /[\p{L}\p{N}]/u;

// Words in quotes, which the server looks for side by side, by the same rule.
const PHRASE = /(?<![\p{L}\p{N}])["“„«]([^"“”„«»]*[\p{L}\p{N}][^"“”„«»]*)["“”»](?![\p{L}\p{N}])/gu;

// What was typed in quotes of the page's own: the typist's, where there are any. One still open at the start goes.
export const inQuotes = (q) => (q.search(PHRASE) < 0 ? `“${q.replace(/^["“„«](?=[^"“”„«»]+$)/u, '')}”` : q.replace(PHRASE, '“$1”'));

const wordsOf = (text) => text.split(/[^\p{L}\p{N}']+/u).filter(Boolean);

// The words searched for, a phrase as one.
const searched = () => [
  ...[...S.q.matchAll(PHRASE)].map((m) => wordsOf(fold(m[1])).join(' ')),
  ...wordsOf(fold(S.q.replace(PHRASE, ' '))),
];

// Whether the title says every word searched for, so that no line of the page need show them.
const says = (text) => {
  const has = ` ${wordsOf(fold(text)).join(' ')} `;
  return searched().every((word) => has.includes(word.includes(' ') ? ` ${word} ` : ` ${word}`));
};

// The title with the words searched for marked, where a word of it starts with one.
function marked(text) {
  // One letter may fold to two (ß) or none (a combining accent): each folded one remembers its own place.
  const folded = [];
  const at = [];
  const runes = Array.from(text);
  runes.forEach((c, i) => { for (const f of fold(c)) { folded.push(f); at.push(i); } });
  const ranges = [];
  for (const word of searched()) {
    const need = Array.from(word);
    folded.forEach((_, i) => {
      if ((i && WORD.test(folded[i - 1])) || !need.every((c, j) => folded[i + j] === c)) return;
      let end = at[i + need.length - 1] + 1;
      while (end < runes.length && !fold(runes[end])) end++;
      ranges.push([at[i], end]);
    });
  }
  return mark(text, ranges);
}

// Two short lines are kept of the words found: they start a few words before the first match, or at it where the page
// is said first, so that the marked word stays on the first line.
function fromMatch(m, before = 2) {
  if (!m.ranges?.length) return m;
  const runes = Array.from(m.text);
  const first = Math.min(...m.ranges.map(([start]) => start));
  const lead = runes.slice(0, first).join('').match(new RegExp(`(\\S+\\s+){0,${before}}\\S*$`))[0];
  const cut = first - Array.from(lead).length;
  if (cut <= 1) return m;
  return { text: `…${runes.slice(cut).join('')}`, ranges: m.ranges.map(([start, end]) => [start - cut + 1, end - cut + 1]) };
}

// The line of the page the words stand in. One that says only the amount shown above again is left out.
function found(d, shownAmount) {
  const m = d.match;
  if (!m || d.near) return null;
  if (S.q && !m.quote && says(title(d))) return null;
  if (m.quote) return h('span', { class: 'l-card-found' }, `“${m.text.replace(/\.$/, '')}”`);
  let lines = [m, m.more].filter(Boolean);
  if (shownAmount) {
    const figure = amountText(shownAmount).replace(/^\D*/, '').replaceAll('.', '\\.');
    const sum = new RegExp(`(?<![\\d.,])${figure}(?![\\d]|[.,]\\d)`, 'g');
    lines = lines.filter((l) => l.ranges?.length || l.text.search(sum) < 0 || /\d/.test(l.text.replace(sum, '')));
  }
  const line = lines.find((l) => l.ranges?.length) || lines[0];
  if (!line) return null;
  const { text, ranges } = fromMatch(line, m.page > 1 ? 0 : 2);
  return h('span', { class: 'l-card-found' }, m.page > 1 && h('span', { class: 'l-card-at' }, `Page ${m.page} · `), mark(text, ranges));
}

// What stands where the amount does: the attribute the household shows on its papers, the amount at first.
function extra(d) {
  const key = attributes(M.ctx).find((a) => a.on_rows)?.key ?? 'amount';
  if (key === 'amount') return { amount: d.amount, text: d.amount && amountText(d.amount) };
  if (d.own?.key !== key) return {};
  const value = d.own.account ? d.own.account.id : valueText(d.own);
  // A date alone does not say which one it is.
  return { text: d.own.date ? `${attributes(M.ctx).find((a) => a.key === key).name} ${shortDate(d.own.date)}` : value };
}

// Who a paper is from and for, on a line: the sender, or how it came while it is read, its type, the people and the
// folder. The Household alone says nothing, and neither does the folder that is open.
function about(d) {
  const busy = d.status === 'processing';
  const at = opened();
  const people = busy || (d.people.length === 1 && d.people[0].name === 'Household') ? [] : d.people;
  const folder = !busy && M.ctx.me().collections.length > 1 && d.collection.name !== 'Household'
    && !(at?.kind === 'folder' && at.id === d.collection.id) && d.collection.name;
  const from = busy ? viaText(d.via) : d.sender?.name;
  // A short name is never cut: there would be nothing left of it to read.
  const names = [[from, from?.length > 12 ? 'l-card-from' : 'l-card-whole'], [!busy && d.type?.name],
    [people.map((p) => p.name).join(', '), 'l-card-people'], [folder, 'l-card-folder']].filter(([name]) => name);
  // Each on its own, so that a right-to-left name does not reorder what stands beside it.
  return names.length > 0 && h('span', { class: 'l-card-who', title: names.map(([name]) => name).join(' · ') },
    names.map(([name, cls], i) => h('span', { class: cls }, i > 0 && ' · ', h('bdi', null, name))));
}

function words(d, lead, said, lines, needs) {
  const shown = d.status === 'processing' ? {} : extra(d);
  // A long value of the household's is cut before the sender and the date are.
  const second = said ?? (d.status === 'processing'
    ? stepLabel(d)
    : [lead && d.sender?.name, d.date ? h('span', { class: 'l-card-date' }, shortDate(d.date)) : 'No date', shown.text && h('span', { class: 'l-card-extra', title: shown.text }, shown.text)]
      .filter(Boolean).flatMap((x, i) => (i ? [' · ', x] : [x])));
  const plain = !S.q || d.near || d.match?.quote;
  const name = h('span', { class: ['l-card-title', !d.title && 'l-card-untitled'] }, plain ? title(d) : marked(title(d)));
  const date = h('span', { class: ['l-card-said', d.status === 'processing' && 'l-card-step'] }, second);
  const line = found(d, shown.amount);
  // A line has room to say more, under the title.
  return h('span', { class: 'l-card-words' },
    lines ? [h('span', { class: 'l-card-main' }, name, about(d), line), needs, date] : [name, date, line]);
}

/* ---------- the card ---------- */

function tick(d) {
  return h('button', {
    type: 'button', class: 'check l-card-tick', role: 'checkbox', tabindex: '-1', 'aria-checked': String(T.picked.has(d.id)), 'aria-label': `Select ${title(d)}`,
  }, svg('svg', { class: 'i s', viewBox: '0 0 24 24' }, svg('path', { d: 'M5.5 12.5l4.2 4.2L18.5 7.5' })));
}

// The papers shown where this one lies: on the desk the newest, in piles the one-offs.
function onShow() {
  if (layer() === 'desk') return T.desk?.newest ?? [];
  return piled() ? T.piles?.one_offs ?? [] : T.docs.concat(closeDocs());
}

// lead: the large first one. said: a line to say instead of its date and sender. style: as h() takes it.
// among: the list the large paper steps through, else what is shown around it.
export function card(d, { lead = false, said, style, among } = {}) {
  const lines = S.view === 'lines';
  const needs = d.status === 'needs' && h('span', { class: 'l-card-needs', title: reasonText(d.reason) || 'Needs a look' }, 'Needs a look');
  const page = sheet(d, lead, lines);
  const el = h('a', {
    class: ['l-card', lead && 'l-card-lead', lines && 'l-card-line', T.picked.has(d.id) && 'picked'],
    href: `#/doc/${d.id}${docQuery(d)}`, 'data-id': d.id, 'data-nav': true, style,
    onclick: (e) => {
      // A press on the tick is the picking's, and never follows the link.
      if (e.target.closest('.l-card-tick')) return e.preventDefault();
      if (e.button || e.metaKey || e.ctrlKey || e.shiftKey) return;
      e.preventDefault();
      openPaper(d.id, { among: el.among ?? onShow(), from: page });
    },
  },
  h('span', { class: 'l-card-sheet' }, page, !lines && needs, M.ctx.can('edit') && tick(d)),
  // A line has no corner to hang the slip on.
  words(d, lead, said, lines, needs));
  el.among = among;
  el.drawn = { doc: d, lead, said, style };
  return el;
}

// Redraws one paper's cards in place, leaving the rest of the page, the scroll and the focus alone.
export function patchRow(d) {
  // A reply can come after the session has ended, with the page still up.
  if (!M.ctx.me()) return;
  for (const change of patched) change(d);
  for (const old of T.lib?.querySelectorAll(`.l-card[data-id="${d.id}"]`) || []) {
    const fresh = card(d, { ...old.drawn, among: old.among });
    const at = document.activeElement;
    const focus = at === old ? fresh : old.contains(at) ? fresh.querySelector('.l-card-tick') : null;
    forget(old);
    old.replaceWith(fresh);
    focus?.focus({ preventScroll: true });
  }
}

// A paper that began to be read, or went back to the queue: only its words change, and no list is read again.
export function patchTurn({ id, step, queued }) {
  for (const el of T.lib?.querySelectorAll(`.l-card[data-id="${id}"]`) || []) {
    const said = el.querySelector('.l-card-step');
    if (!said || el.drawn.said !== undefined) continue;
    Object.assign(el.drawn.doc, { step, queued });
    said.textContent = stepLabel(el.drawn.doc);
  }
}

// Told of every change of a paper, for those that have left the page and will be drawn again.
export const patched = new Set();
