// The foot of the Library: the search field with its panel of kinds and tags, and on either side of it the desk in
// small while something is open.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { folder, face } from '../art.js';
import { openMenu } from '../menu.js';
import { T, S, M, fmtN, pageOf, attr, layer, opened, ordered, isOpen, open, narrow, selectionOn, layerClasses } from './state.js';
import * as find from './find.js';
import { changed } from './filters.js';
import { openMore } from './more.js';
import { nameOf } from './open.js';
import { pileName } from './piles.js';
import { facets as shownFacets } from './meaning.js';
import { moveTo } from './keys.js';
import { picking, start, end } from './pick.js';
import { placeOf, asLast } from './desk.js';
import { still } from './fly.js';

// The most tags the panel offers.
const TAGS = 16;
// The folders and faces that stand in the band before the rest go under one button.
const FOLDERS = 5;
const FACES = 4;

// The parts of the band, made once a visit.
let bar, dock, panel, hint, pickBtn;
// What the dock was last drawn from, and whether something was open.
let drawn = '';
let wasOpen = false;
// The next focus of the box does not open the panel.
let quiet = false;
// The picking bar's button the search was asked from, while a phone's search stands in that bar's place.
let over = null;

export function band() {
  drawn = '';
  wasOpen = false;
  quiet = false;
  over = null;
  document.body.classList.remove('l-pick-under');
  T.input = h('input', {
    type: 'search', id: 'q', role: 'combobox', 'aria-label': 'Search', 'aria-expanded': 'false', 'aria-controls': 'l-band-panel',
    autocomplete: 'off', enterkeyhint: 'search', maxlength: 200,
    oninput: () => {
      // Emptied to make room for other words, it must not go back to the desk, which drops what is picked.
      if (over && !T.input.value.trim()) return void (T.clearQ.hidden = true);
      find.typed(T.input.value);
      if (T.input.value) closePanel();
      else openPanel();
    },
    onkeydown: (e) => {
      // Words that stand in the field leave Down to what was found: Up goes to the panel, which lies above.
      if (e.key === 'ArrowUp' && T.input.value) {
        e.preventDefault();
        openPanel(true);
        if (panelOpen()) moveTo(panel.querySelector('[data-nav]'));
      }
      // Not over what Enter goes on to.
      if (e.key === 'Enter' && T.input.value) closePanel();
      if (!over || e.key !== 'Escape') return;
      // Leaves the search, and only that: the page's Escape would end the picking.
      e.preventDefault();
      e.stopPropagation();
      const from = over;
      T.input.blur();
      from.focus();
    },
    onfocus: () => {
      if (!quiet) openPanel();
      quiet = false;
    },
    onclick: () => openPanel(true),
  });
  T.clearQ = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Clear search', onclick: () => clearSearch() }, icon('close', 's'));
  hint = h('span', { class: 'kbd-hint', 'aria-hidden': 'true' }, '/');
  pickBtn = M.ctx.can('edit') ? h('button', { type: 'button', class: 'tool l-band-pick', onclick: () => (picking() ? end() : start()) },
    icon('check', 's'), h('span', { class: 'lbl' }, 'Select')) : null;
  T.selectBtn = pickBtn;
  bar = h('div', {
    class: 'bar glass in-list l-band-bar', role: 'search',
    // Safari gives a pressed button no focus: the bar would go from under the press.
    onpointerdown: (e) => { if (e.target !== T.input && bar.contains(document.activeElement)) e.preventDefault(); },
  },
  h('label', { class: 'find l-band-find' }, icon('search'), h('span', { class: 'vh' }, 'Search'), T.input),
  T.clearQ, hint, pickBtn && h('span', { class: 'sep' }), pickBtn,
  h('button', { type: 'button', class: 'tool l-band-cancel', onclick: cancel }, 'Cancel'));
  dock = h('nav', { class: 'l-band-dock', 'aria-label': 'The desk' });
  panel = h('div', { class: 'l-band-panel glass solid pop-in', id: 'l-band-panel', role: 'group', 'aria-label': 'Ways to choose', hidden: true, onpointerdown: (e) => e.preventDefault() });
  return h('div', { class: 'l-band', onfocusout: left }, h('div', { class: 'l-band-shade', 'aria-hidden': 'true' }), dock, bar, panel);
}

// The focus has gone out of the band. A sheet opened from here gives it back.
function left(e) {
  if (e.currentTarget.contains(e.relatedTarget)) return;
  closePanel();
  if (over) {
    over = null;
    bar.classList.remove('over');
    document.body.classList.remove('l-pick-under');
    if (!T.input.value.trim()) T.input.value = S.q;
  }
  if (!S.q && !e.relatedTarget?.closest('.overlay')) bar.classList.remove('finding');
}

export function drawBand() {
  // An answer can come after the session has ended, with the page still up.
  if (!T.searchEl || !M.ctx.me()) return;
  // With no document to see there is nothing to search.
  const none = Boolean(T.noAccess || T.empty);
  const failed = Boolean(T.error && !T.desk && layer() === 'desk');
  const searching = T.searchEl.contains(document.activeElement);
  T.searchEl.hidden = none || failed;
  if (none && searching) nothingToSearch();
  drawField();
  drawDock();
  if (!panel.hidden) drawPanel();
  document.getElementById('app').classList.toggle('choosing', !none && selectionOn());
  layerClasses();
}

function drawField() {
  // Words the search still holds are not written over.
  if (!find.holds?.() && T.input.value.trim() !== S.q) T.input.value = S.q;
  T.input.placeholder = where();
  T.clearQ.hidden = !T.input.value;
  hint.hidden = Boolean(T.input.value) || isOpen();
  bar.classList.toggle('finding', Boolean(S.q) || bar.contains(document.activeElement));
  if (!pickBtn) return;
  pickBtn.hidden = bar.querySelector('.sep').hidden = !isOpen() && !picking();
  pickBtn.classList.toggle('accent', picking());
  pickBtn.querySelector('.lbl').textContent = picking() ? 'Done' : 'Select';
  pickBtn.setAttribute('aria-label', picking() ? 'Done' : 'Select');
}

/* ---------- the field ---------- */

// Where words typed now would be looked for: among what was chosen by hand, as the filters a search made go with it.
function where() {
  const chosen = ordered().filter(([k, v]) => k !== 'q' && !S.made.some(([a, b]) => a === k && b === v));
  if (!chosen.length) return T.base == null ? 'Search' : `Search ${fmtN(T.base)} ${T.base === 1 ? 'paper' : 'papers'}`;
  // A pile is the name of what is open, also within its folder or face.
  const piles = chosen.filter(([k]) => k === 'pile');
  const [key, value] = piles.length === 1 && chosen.every(([k]) => ['pile', 'collection', 'person'].includes(k)) ? piles[0]
    : chosen.length === 1 ? chosen[0] : [];
  if (key === 'year') return `Search in ${value}`;
  if (key === 'added') return 'Search this week’s papers';
  if (key === 'person' && personName(Number(value))) return `Search ${personName(Number(value))}’s papers`;
  const name = key === 'pile' ? pileName(value, drawBand)
    : key === 'collection' ? folderName(Number(value))
      : ['sender', 'type', 'tag'].includes(key) && nameOf(key, value);
  if (name) return `Search in ${name}`;
  if (!T.matches || T.stale) return 'Search';
  return T.matches === 1 ? 'Search this paper' : `Search these ${fmtN(T.matches)} papers`;
}

// An empty archive has no search box: the press is answered, and the keyboard is not left on nothing.
function nothingToSearch() {
  M.ctx.toast('Nothing to search yet');
  document.getElementById('page').focus({ preventScroll: true });
}

export function focusSearch() {
  if (!T.input) return;
  if (T.empty || T.noAccess) return nothingToSearch();
  // A phone has the bar out of sight until here.
  bar.classList.add('finding');
  // Someone already typing here keeps their place.
  if (document.activeElement === T.input) return;
  T.input.focus({ preventScroll: true });
  T.input.select();
}

export function searchOverPicking(from) {
  over = from;
  bar.classList.add('over');
  document.body.classList.add('l-pick-under');
  focusSearch();
}

// The words go, and the filters they made.
export function clearSearch() {
  const had = document.activeElement === T.clearQ;
  if (over) {
    T.input.value = '';
    T.clearQ.hidden = true;
    return T.input.focus({ preventScroll: true });
  }
  find.close();
  if (T.input) T.input.value = '';
  changed();
  // The cross that was pressed has gone.
  if (had) T.input.focus({ preventScroll: true });
}

function cancel() {
  if (over) return T.input.blur();
  if (S.q || T.input.value) clearSearch();
  closePanel();
  document.activeElement?.blur();
  bar.classList.remove('finding');
}

/* ---------- the panel of the empty field ---------- */

export const panelOpen = () => Boolean(panel && !panel.hidden);

// asked: by a press or a key, which also opens it over words; by itself it stays off what they found.
export function openPanel(asked = false) {
  if (!panel.hidden || (!asked && T.input.value) || selectionOn() || T.searchEl.hidden) return;
  drawPanel();
  panel.hidden = false;
  T.input.setAttribute('aria-expanded', 'true');
}

export function closePanel() {
  if (!panelOpen()) return false;
  const inside = panel.contains(document.activeElement);
  panel.hidden = true;
  T.input.setAttribute('aria-expanded', 'false');
  if (inside) {
    quiet = true;
    T.input.focus({ preventScroll: true });
  }
  return true;
}

// The kinds and tags of what is open, or on the desk of everything.
function choices(key) {
  const facets = (layer() === 'open' && shownFacets()) || T.all;
  return (attr(key) && facets?.[key] || []).filter((v) => v.count && !S.f[key].has(v.value));
}

function pickChoice(key, value, from) {
  const rect = from.getBoundingClientRect();
  closePanel();
  T.input.blur();
  if (layer() === 'desk') open({ [key]: value }, rect);
  else narrow(key, value);
}

function drawPanel() {
  const at = document.activeElement;
  const had = panel.contains(at) ? at.dataset.key : null;
  const group = (title, key, list) => list.length > 0 && [h('h3', null, title), h('div', null, list.map((v) => h('button', {
    type: 'button', class: 'chip small', 'data-nav': true, 'data-key': `${key}:${v.value}`, onclick: (e) => pickChoice(key, v.value, e.currentTarget),
  }, v.name)))];
  panel.replaceChildren(...[
    group(T.input.value ? 'Kind of paper' : 'Or pick a kind of paper', 'type', choices('type')),
    group(T.input.value ? 'Tag' : 'Or a tag', 'tag', choices('tag').sort((a, b) => b.count - a.count).slice(0, TAGS)),
    h('button', {
      type: 'button', class: 'l-band-more', 'data-nav': true, 'data-key': 'more',
      onclick: () => {
        closePanel();
        quiet = true;
        openMore(T.input);
      },
    }, 'More ways to choose'),
  ].flat().filter(Boolean));
  if (had) panel.querySelector(`[data-key="${had}"]`)?.focus({ preventScroll: true });
}

/* ---------- the desk in small ---------- */

const countOf = (id) => Number(T.all?.collection?.find((v) => Number(v.value) === id)?.count || 0);

// As the desk gives them, or as it last gave them; by their papers where it never has.
function folders() {
  return T.desk?.folders ?? asLast('folders', (M.ctx.me().collections || []).map((c) => ({ id: c.id, name: c.name, count: countOf(c.id) })).sort((a, b) => b.count - a.count));
}

// Whoever is signed in first.
function people() {
  if (!attr('person')) return [];
  const list = T.desk?.people ?? asLast('people', (T.all?.person || []).map((v) => ({ id: Number(v.value), name: v.name, count: v.count })));
  const mine = String(M.ctx.me().user.name || '').toLowerCase();
  const me = (p) => mine === p.name.toLowerCase() || mine.startsWith(`${p.name.toLowerCase()} `);
  return [...list].sort((a, b) => me(b) - me(a));
}

const folderName = (id) => (M.ctx.me().collections || []).find((c) => c.id === id)?.name;
const personName = (id) => people().find((p) => p.id === id)?.name;

const thing = (cls, ...kids) => h('span', { class: cls, 'aria-hidden': 'true' }, kids);

function button({ key, name, pic, current, fn, from, label, more }) {
  return h('button', {
    type: 'button', 'data-nav': true, 'data-key': key, title: name, 'aria-label': label, 'aria-current': current ? 'true' : null,
    'aria-haspopup': more ? 'menu' : null, 'aria-expanded': more ? 'false' : null, 'data-from': from && JSON.stringify(from),
    onclick: (e) => fn(e.currentTarget),
  }, pic, h('span', { class: 'l-band-name' }, name));
}

function drawDock() {
  const at = opened();
  const chosen = at?.kind === 'folder' || at?.kind === 'face' ? S.f[at.key] : null;
  const is = (kind, id) => at?.kind === kind && (id === undefined || chosen.has(String(id)));
  const all = folders();
  const faces = people();
  const state = JSON.stringify([at?.kind, chosen && [...chosen], all.map((f) => [f.id, f.name, f.count]), faces.map((p) => [p.id, p.name])]);
  if (state !== drawn) {
    drawn = state;
    const held = dock.contains(document.activeElement) ? document.activeElement.dataset.key : null;
    const shown = all.slice(0, all.length > FOLDERS ? FOLDERS - 1 : FOLDERS);
    const near = faces.slice(0, faces.length > FACES ? FACES - 1 : FACES);
    const folderButton = (f) => button({
      key: `folder-${f.id}`, name: f.name, pic: folder({ id: f.id, name: f.name, documents: f.count }, '', { fly: false }),
      current: is('folder', f.id), from: { folder: f.id }, fn: (el) => open({ collection: f.id }, el),
    });
    const faceButton = (p) => button({
      key: `face-${p.id}`, name: p.name.split(' ')[0], label: p.name, pic: face(p, 'm', { fly: false }),
      current: is('face', p.id), from: { face: p.id }, fn: (el) => open({ person: p.id }, el),
    });
    // What is left over, behind one button that names it all.
    const rest = (key, name, list, count, kind, param) => button({
      key, name, label: `${name}, ${count}`, pic: thing('l-band-rest', name.startsWith('+') ? name : icon('more', 's')), more: true,
      current: list.some((x) => is(kind, x.id)),
      fn: (anchor) => openMenu(anchor, list.map((x) => ({ label: x.name, count: x.count, checked: is(kind, x.id), fn: () => open({ [param]: x.id }, anchor) }))),
    });
    clear(dock).append(
      h('div', null,
        button({ key: 'week', name: 'Just in', pic: thing('l-band-tray'), current: is('week'), from: 'tray', fn: (el) => open({ added: '7d' }, el) }),
        shown.map(folderButton),
        all.length > FOLDERS && rest('folders', 'More', all, pageOf(all.length, 'folder', 'folders'), 'folder', 'collection')),
      h('div', null,
        near.map(faceButton),
        faces.length > FACES && rest('faces', `+${faces.length - near.length}`, faces, 'more people', 'face', 'person'),
        button({ key: 'all', name: 'All', pic: thing('l-band-all', h('i'), h('i'), h('i')), current: is('all'), from: 'all', fn: (el) => open({}, el) })));
    if (held) dock.querySelector(`[data-key="${held}"]`)?.focus({ preventScroll: true });
  }
  const up = layer() === 'open';
  if (up && !wasOpen && T.from) flyIn();
  wasOpen = up;
}

// The folders and faces of the desk come down into the band.
function flyIn() {
  if (still()) return;
  const ease = getComputedStyle(document.documentElement).getPropertyValue('--easing-spring').trim() || 'ease-out';
  for (const el of dock.querySelectorAll('[data-from]')) {
    const source = placeOf(JSON.parse(el.dataset.from));
    const a = (source?.querySelector('.art-bigfold,.art-face') ?? source)?.getBoundingClientRect();
    const pic = el.firstElementChild;
    const z = pic.getBoundingClientRect();
    if (!a?.width || !z.width) continue;
    pic.animate([{
      translate: `${a.left + a.width / 2 - z.left - z.width / 2}px ${a.top + a.height / 2 - z.top - z.height / 2}px`,
      scale: String(Math.min(a.width / z.width, 5.5)),
    }, { translate: '0 0', scale: '1' }], { duration: 400, easing: ease });
  }
}
