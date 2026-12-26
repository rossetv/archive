// One document as a row or card, and the rows grouped by month.
import { h, svg, mark } from '../dom.js';
import { fold, reasonText, showFirstPage } from '../common.js';
import { valueText } from '../attributes.js';
import { icon } from '../icons.js';
import { WIDE, stepLabel, MONTHS, PAPER, fmtN, fmtDate, viaText, title, S, T, M, effectiveSort, selectionOn, attr } from './state.js';
import { drawMain } from './main-view.js';
import { drawPreview, markShown } from './preview.js';
import { pick } from './select.js';

function thumb(d) {
  const kind = d.status === 'processing' ? 'processing'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(d.type && d.type.name) ? 't-bill'
        : ['ID', 'Certificate'].includes(d.type && d.type.name) ? 't-cert' : '';
  const colour = PAPER[(d.sender ? d.sender.id : d.id) % PAPER.length];
  return h('span', { class: ['thumb', kind], style: `--tc:${colour}`, 'aria-hidden': 'true' });
}

// The width the tiles' pictures are asked for at. It only rises: a sharper one had is good for a smaller tile.
let tileWidth = 240;

// A tile's width is known only once it is on the page, so its picture is put in after it. So is the height a
// tile out of sight stands at: its page, and about 80 px of words and padding.
export function tilePictures(within = T.main) {
  const boxes = [...within?.querySelectorAll('.cards .thumb') ?? []];
  if (!boxes.length) return;
  const width = boxes[0].offsetWidth;
  const cards = boxes[0].closest('.cards');
  // A line more where an attribute shows.
  const words = cards.querySelector('.own-line') ? 100 : 80;
  cards.style.setProperty('--tile-height', `${Math.round(width * 1.4142) + words}px`);
  if (width * devicePixelRatio > 240) tileWidth = 480;
  for (const box of boxes) {
    if (!box.dataset.width) showFirstPage(box, box.doc, tileWidth);
    else if (Number(box.dataset.width) < tileWidth) sharpen(box);
  }
}

// The picture on screen stays until the sharper one has come, which a tile far off screen does not ask for yet.
function sharpen(box) {
  box.dataset.width = tileWidth;
  const old = box.querySelector('img');
  if (!old) return;
  // One still on its way gives up its place: nothing is on screen to keep.
  if (!box.classList.contains('has-image')) {
    old.onload = old.onerror = null;
    old.remove();
    showFirstPage(box, box.doc, tileWidth);
    return;
  }
  const img = h('img', { alt: '', loading: 'lazy', src: `/api/documents/${box.doc.id}/thumb`, style: 'opacity:0' });
  img.onload = () => { img.removeAttribute('style'); old.remove(); };
  img.onerror = () => img.remove();
  box.append(img);
}

function checkBox(on, label, fn) {
  return h('button', {
    type: 'button', class: 'check', role: 'checkbox', 'aria-checked': String(on), 'aria-label': label,
    onclick: (e) => { e.stopPropagation(); fn(); },
  }, svg('svg', { class: 'i s', viewBox: '0 0 24 24' }, svg('path', { d: 'M5.5 12.5l4.2 4.2L18.5 7.5' })));
}

// Spans with a dot between each two; a dot takes its neighbour's class, so that both are hidden together.
const dotted = (items) => items.flatMap((x, i) => (i ? [h('span', { class: ['sep', x.className] }, '·'), x] : [x]));
const whole = (items) => items.map((x) => x.textContent).join(' · ');
// The day a row's side already shows is left out of its line's tooltip.
const metaLine = (items, tile) => items.length > 0 && h('span', { class: 'meta', title: whole(items.filter((x) => tile || x.className !== 'day')) }, dotted(items));

const WORD = /[\p{L}\p{N}]/u;

// The title with the words searched for marked, where a word of it starts with one.
function marked(text) {
  if (!S.q) return text;
  // One letter may fold to two (ß) or none (a combining accent): each folded one remembers its own place.
  const folded = [];
  const at = [];
  const runes = Array.from(text);
  runes.forEach((c, i) => { for (const f of fold(c)) { folded.push(f); at.push(i); } });
  const ranges = [];
  for (const word of fold(S.q).split(/[^\p{L}\p{N}']+/u).filter(Boolean)) {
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

// A tile cuts the words found after two short lines: they start a few words before the first match.
function fromMatch(m) {
  if (!m.ranges?.length) return m;
  const runes = Array.from(m.text);
  const first = Math.min(...m.ranges.map(([start]) => start));
  const lead = runes.slice(0, first).join('').match(/(\S+\s+){0,2}\S*$/)[0];
  const cut = first - Array.from(lead).length;
  if (cut <= 1) return m;
  return { text: `…${runes.slice(cut).join('')}`, ranges: m.ranges.map(([start, end]) => [start - cut + 1, end - cut + 1]) };
}

let described = 0;

// A tile has its title and one line: date and sender, or the state it is in. A row has the date and type at its
// side, without the year under a month, and on a phone starts its grey line with the day.
export function entry(d, tile = false, inMonth = false) {
  const picked = T.picked.has(d.id);
  const canEdit = M.ctx.can('edit');
  const m = d.match;
  const busy = d.status === 'processing';
  // Each name on its own, so that a right-to-left one does not reorder what stands beside it.
  const named = (name, cls) => h('span', { class: cls }, h('bdi', null, name));
  const from = busy ? named(viaText(d.via)) : d.sender && named(d.sender.name);
  // The Household alone says nothing; beside somebody else it is one of the names.
  const people = d.people.length === 1 && d.people[0].name === 'Household' ? [] : d.people;
  const who = busy ? [] : [
    people.length > 0 && h('span', { class: ['who', people.length > 1 && 'several'] }, people.flatMap((p, i) => [i ? ', ' : null, h('bdi', null, p.name)])),
    M.ctx.me().collections.length > 1 && d.collection.name !== 'Household' && named(d.collection.name, 'coll'),
  ].filter(Boolean);
  // The one attribute marked to show here. An account shows its ID alone: the sender is beside it.
  const ownValue = !busy && d.own ? (d.own.account ? d.own.account.id : valueText(d.own)) : '';
  // A date alone does not say which one it is.
  const ownName = ownValue && d.own.date ? attr(d.own.key)?.name : '';
  const ownText = ownName ? `${ownName} ${ownValue}` : ownValue;
  // A long value of words gives way on a narrow row; a date or an amount stays whole.
  const long = ownValue.length > 10 && !d.own.date && !d.own.amount;
  const own = ownText ? [h('span', { class: ['own', long && 'long'] }, ownName && h('bdi', { class: 'own-name' }, ownName), ownName && ' ', h('bdi', null, ownValue))] : [];
  const ready = !busy && d.status !== 'needs';
  const date = () => (d.date ? (inMonth ? fmtDate(d.date).slice(0, -5) : fmtDate(d.date)) : 'No date');
  let side;
  if (busy) {
    side = h('span', { class: 'state' }, h('span', { class: 'dot busy' }), h('span', { class: 'st-l' }, stepLabel(d)));
  } else if (!ready) {
    side = h('span', { class: 'state bad', title: reasonText(d.reason) || 'Needs a look' }, icon('warning', 's'), h('span', { class: 'st-l' }, 'Needs a look'));
  } else if (!tile) {
    side = [h('span', { class: 'date' }, d.date ? date() : h('span', { class: 't3' }, 'No date')), d.type && named(d.type.name, 'kind')];
  }
  side = !(tile && ready) && h('span', { class: ['side', ready && 'plain'] }, side);
  const lead = ready && h('span', { class: 'day' }, date());
  const meta = metaLine((tile ? (ready ? [lead, from] : []) : [lead, from, ...own, ...who]).filter(Boolean), tile);
  const ownLine = tile && ready && own.length > 0 && h('span', { class: 'meta own-line', title: ownText }, own);
  const words = m && (tile ? fromMatch(m) : m);
  const match = m && h('p', { class: 'match' }, mark(words.text, words.ranges));
  const page = m && m.page > 1 && h('span', { class: 'match-page' }, `Page ${m.page}`);
  // The row is named by its title. What describes it is written out apart from what is drawn, which changes
  // with the window's width.
  const about = h('span', { class: 'vh' }, [
    // Built apart: a tile draws the attribute on a line of its own, which takes the element with it.
    ...[from?.textContent, ownText, ...who.map((x) => x.textContent)].filter(Boolean),
    ready ? (d.date ? fmtDate(d.date) : 'No date') : busy ? stepLabel(d) : 'Needs a look',
    ready && d.type?.name,
    m && m.text,
    page && page.textContent,
  ].filter(Boolean).join(', '));
  const said = h('span', { class: 'vh said' }, picked ? 'Selected' : '');
  about.id = `about-${++described}`;
  said.id = `about-${++described}`;
  const box = thumb(d);
  // A row's picture is 44 px wide: the small one covers it on every screen.
  if (tile) box.doc = d;
  else showFirstPage(box, d, 240);
  const el = h('div', {
    class: ['entry', T.current === d.id && 'current', picked && 'picked'], role: 'link', tabindex: '0',
    'data-id': String(d.id), 'aria-label': title(d), 'aria-describedby': `${about.id} ${said.id}`,
    onclick: (e) => rowClick(d, e),
    onkeydown: (e) => { if (e.key === 'Enter' && e.target === el && !selectionOn()) { e.preventDefault(); open(d); } },
  },
  h('span', { class: 'thumbwrap' }, box, canEdit && checkBox(picked, 'Select ' + title(d), () => pick(d.id))),
  h('span', { class: 'text' },
    h('span', { class: ['ttl', !d.title && 'untitled'], title: title(d) }, marked(title(d))),
    meta, ownLine, tile && side, match, page, about, said),
  !tile && side);
  return el;
}

// Redraws one document's rows in place, leaving the rest of the list, the scroll and the focus alone.
export function patchRow(d) {
  // A reply can come after the session has ended, with the page still up.
  if (!M.ctx.me()) return;
  for (const old of T.main?.querySelectorAll(`.entry[data-id="${d.id}"]`) || []) {
    const fresh = entry(d, !!old.closest('.cards'), !!old.closest('section.group'));
    const at = document.activeElement;
    const focus = at === old ? fresh : old.contains(at) ? fresh.querySelector('.check') : null;
    old.replaceWith(fresh);
    tilePictures();
    markShown();
    focus?.focus({ preventScroll: true });
  }
}

// Opening a search result carries the search words, so the document opens with the match marked.
export function docQuery(d) {
  const p = new URLSearchParams();
  if (d.match && d.match.page > 1) p.set('page', String(d.match.page));
  if (S.q) p.set('q', S.q);
  const text = p.toString();
  return text ? '?' + text : '';
}

function open(d) {
  M.ctx.navigate(`#/doc/${d.id}${docQuery(d)}`);
}

function rowClick(d, e) {
  if (selectionOn()) return pick(d.id);
  if (innerWidth >= WIDE && e.detail !== 2 && !e.metaKey) { T.current = d.id; drawMain(); drawPreview(); return; }
  open(d);
}

export function groups(shown) {
  const sort = effectiveSort();
  if (S.q || sort === 'title' || sort === 'added') {
    const label = S.q ? 'Best matches' : sort === 'title' ? 'By title' : 'Recently added';
    return h('div', { class: 'group' }, h('div', { class: ['group-h', S.q && 'best'] }, h('span', { class: 'group-name' }, label, h('span', { class: 't3' }, fmtN(T.matches)))), shown.map((d) => entry(d)));
  }
  const out = [];
  for (const d of shown) {
    const k = d.date ? d.date.slice(0, 7) : 'none';
    let g = out[out.length - 1];
    if (!g || g.k !== k) out.push((g = { k, items: [] }));
    g.items.push(d);
  }
  return out.map((g, i) => h('section', { class: 'group' },
    h('h2', { class: 'group-h' }, h('span', { class: 'group-name' }, g.k === 'none' ? 'No date' : `${MONTHS[+g.k.slice(5) - 1]} ${g.k.slice(0, 4)}`,
      // The last month may continue on the next page, so its count would mislead.
      !(T.next && i === out.length - 1) && h('span', { class: 't3' }, g.items.length))),
    g.items.map((d) => entry(d, false, g.k !== 'none'))));
}

let stuck;

// Marks the month label held at the top. The groups follow one another, so the one there is found by halving.
export function markStuck() {
  const all = T.main?.getElementsByClassName('group');
  let head;
  if (all?.length) {
    const line = parseFloat(getComputedStyle(all[0].firstChild).top);
    let low = 0;
    let high = all.length;
    while (low < high) {
      const mid = (low + high) >> 1;
      if (all[mid].getBoundingClientRect().top < line - 1) low = mid + 1;
      else high = mid;
    }
    head = all[low - 1]?.firstChild;
  }
  if (head !== stuck) stuck?.classList.remove('stuck');
  head?.classList.add('stuck');
  stuck = head;
}
