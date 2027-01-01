// The tray at the foot of the screen: the files added here, from being sent to being filed.
import { h } from './dom.js';
import { icon } from './icons.js';
import { pin, takeOut } from './toast.js';
import { WAITS } from './common.js';

const LEAVE_MS = 7000;
const GOING = new Set(['wait', 'send']);
const DONE = new Set(['filed', 'added', 'same']);

let el = null;
let list, line, meter;
let open = false;
let hovered = false;
let timer;

const count = (rows, ...states) => rows.filter((r) => states.includes(r.state)).length;
const files = (n) => `${n} ${n === 1 ? 'file' : 'files'}`;

/* ---------- words ---------- */

// A very long name keeps its start and its end, or the one line would fill the screen.
function short(name) {
  const all = Array.from(name);
  return all.length > 48 ? `${all.slice(0, 32).join('')}…${all.slice(-12).join('')}` : name;
}

// Every state a file can be in here.
export const STATES = new Set(['wait', 'send', 'read', 'added', 'filed', 'same', 'needs', 'failed', 'skipped']);

// What the one line says of a single file.
function ofOne(r) {
  switch (r.state) {
    case 'wait':
    case 'send': return `Uploading ${short(r.name)}…`;
    case 'read':
      if (r.waits) return `${short(r.name)} is waiting for someone else to answer a question about it`;
      if (r.queued) return `${short(r.name)} is waiting its turn`;
      return r.slow ? `${short(r.name)} is still being read` : `Reading ${short(r.name)}…`;
    case 'added': return `${short(r.name)} added`;
    case 'filed': return `Filed: ${short(r.title)}`;
    case 'same': return r.dropped ? `${short(r.name)} wasn’t kept, you already have this paper` : `${short(r.name)} is already in the archive`;
    case 'needs': return `${short(r.title)} needs a look`;
    default: return short(r.name);
  }
}

// What a file's own row says under its name.
function ofRow(r) {
  switch (r.state) {
    case 'wait': return 'Waiting';
    case 'send': return 'Uploading';
    case 'read':
      if (r.waits) return WAITS;
      if (r.queued) return 'Waiting its turn';
      return r.slow ? 'Still being read' : 'Being read';
    case 'added': return 'Added';
    case 'filed': return `Filed from ${r.name}`;
    case 'same': return r.dropped ? 'Not kept, you already have this paper' : 'Already in the archive';
    case 'needs': return 'Needs a look';
    default: return r.reason;
  }
}

// What the one line says of all the files.
export function words(rows) {
  if (rows.length === 1) return ofOne(rows[0]);
  const going = count(rows, ...GOING);
  const reading = count(rows, 'read');
  const needs = count(rows, 'needs');
  if (going) return `Uploading ${files(going)}…`;
  const failed = count(rows, 'failed');
  if (reading) {
    // Those that only wait are counted apart: nothing is being read of them.
    const waits = rows.filter((r) => r.state === 'read' && r.waits).length;
    const queued = rows.filter((r) => r.state === 'read' && r.queued && !r.waits).length;
    const busy = reading - queued - waits;
    const slow = rows.some((r) => r.slow);
    const held = [[queued, `waiting ${queued === 1 ? 'its' : 'their'} turn`], [waits, 'waiting for someone else']].filter(([n]) => n);
    const read = busy ? [slow ? `${files(busy)} still being read` : `Reading ${files(busy)}`] : [];
    // The first count of the line names its files.
    const said = [...read, ...held.map(([n, what], i) => `${busy || i ? n : files(n)} ${what}`)].join(', ');
    return said + (failed ? `, ${failed} not added` : slow || held.length ? '' : '…');
  }
  return [
    [count(rows, 'filed'), 'filed'], [count(rows, 'added'), 'added'], [needs, needs === 1 ? 'needs a look' : 'need a look'],
    [failed, 'not added'], [rows.filter((r) => r.state === 'same' && !r.dropped).length, 'already here'],
    [rows.filter((r) => r.dropped).length, 'not kept'], [count(rows, 'skipped'), 'skipped'],
  ].filter(([n]) => n).map(([n, what]) => `${n} ${what}`).join(', ');
}

/* ---------- drawing ---------- */

function mark(state) {
  if (DONE.has(state)) return icon('check', 's');
  if (state === 'failed') return icon('warning', 's');
  return h('span', { class: ['dot', state === 'needs' ? 'warn' : (state === 'send' || state === 'read') && 'busy'], 'aria-hidden': 'true' });
}

// Replaces what a box holds only when it would say something else, and gives the focus back to what took its place.
function fill(box, sign, build) {
  if (box.dataset.as === sign) return;
  const held = box.contains(document.activeElement) && document.activeElement;
  box.dataset.as = sign;
  box.replaceChildren(...build().filter(Boolean));
  if (!held) return;
  (box.querySelector(`[data-key="${held.dataset.key}"]`) || box.querySelector('a, button') || line.querySelector('button') || document.getElementById('page'))?.focus({ preventScroll: true });
}

function button({ label, href, fn, name }, key) {
  const attrs = { class: 'btn small', 'data-key': key, 'aria-label': name };
  if (!href) return h('button', { type: 'button', ...attrs, onclick: fn }, label);
  return h('a', { href, ...attrs, onclick: fn && ((e) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    fn();
  }) }, label);
}

function drawRow(row, act) {
  row.li ||= h('li');
  row.li.className = row.state;
  fill(row.li, JSON.stringify([row.state, row.title, row.reason, row.slow, row.queued, row.waits, act?.label]), () => [
    mark(row.queued ? 'wait' : row.state),
    h('div', null, h('div', { class: 't' }, row.title || row.name), h('div', { class: 'fn t2' }, ofRow(row), row.state === 'send' && h('span', { class: 'pct' }))),
    act && (act.icon ? h('button', { type: 'button', class: 'icon-btn small', 'data-key': 'act', 'aria-label': act.name, onclick: act.fn }, icon(act.icon, 's')) : button(act, 'act')),
  ]);
  return row.li;
}

function drawLine(rows, { main, dismiss }) {
  const many = rows.length > 1;
  const [first] = rows;
  const text = words(rows);
  const reason = !many && ['failed', 'skipped'].includes(first.state) && first.reason;
  const worst = ['send', 'wait', 'read', 'failed', 'needs', 'skipped', 'filed', 'added', 'same'].find((s) => count(rows, s));
  fill(line, JSON.stringify([text, reason, worst, many, main?.label, Boolean(dismiss)]), () => {
    const inside = [mark(worst === 'read' && rows.every((r) => r.state !== 'read' || r.queued) ? 'wait' : worst), h('span', { class: 'msg' }, text, h('span', { class: 'pct', 'aria-hidden': 'true' }), reason && h('span', { class: 'why fn t2' }, reason))];
    return [
      many ? h('button', { type: 'button', class: 'tray-fold', 'data-key': 'fold', 'aria-controls': 'tray-list', onclick: () => fold(!open) }, inside, icon('chevron-up', 's'))
        : h('span', { class: 'tray-fold' }, inside),
      (main || dismiss) && h('span', { class: 'acts' }, main && button(main, 'main'),
        dismiss && h('button', { type: 'button', class: 'icon-btn small', 'data-key': 'dismiss', 'aria-label': 'Dismiss', onclick: dismiss }, icon('close', 's'))),
    ];
  });
  line.className = `tray-line ${worst}`;
}

// How far the files now being sent have got, which is all that changes many times a second.
export function progress(rows) {
  if (!el) return;
  const going = rows.filter((r) => r.batch);
  const total = going.reduce((n, r) => n + r.file.size, 0) || 1;
  const sent = going.reduce((n, r) => n + r.file.size * (r.state === 'send' ? r.part : r.state === 'wait' ? 0 : 1), 0) / total;
  const on = count(rows, ...GOING) > 0;
  line.querySelector('.pct').textContent = on ? ` ${Math.floor(sent * 100)}%` : '';
  meter.hidden = !on;
  meter.style.setProperty('scale', `${sent} 1`);
  for (const r of rows) if (r.state === 'send') r.li.querySelector('.pct').textContent = ` ${Math.floor(r.part * 100)}%`;
}

export function fold(to) {
  open = to && Boolean(el?.classList.contains('many'));
  if (!el) return;
  el.classList.toggle('open', open);
  line.querySelector('[aria-controls]')?.setAttribute('aria-expanded', String(open));
}

function build() {
  list = h('ul', { id: 'tray-list', class: 'tray-list' });
  line = h('div', { class: 'tray-line' });
  meter = h('span', { class: 'meter', 'aria-hidden': 'true' });
  el = h('section', { class: 'toast glass solid tray', 'aria-label': 'Files being added' }, list, line, meter);
  // A finger leaves nothing hovering.
  el.addEventListener('pointerenter', (e) => { hovered = e.pointerType === 'mouse'; });
  el.addEventListener('pointerleave', () => { hovered = false; });
  pin(el);
}

// What became of a scan that wasn't kept stays until seen to.
const over = (r) => DONE.has(r.state) && !r.dropped;

// Closed in the end by itself, though not while unfolded, out of sight, or under a pointer or the keyboard.
function leaveSoon(gone) {
  clearTimeout(timer);
  timer = setTimeout(() => {
    const held = open || hovered || document.hidden || !el?.getClientRects().length || el.querySelector(':focus-visible');
    if (held) leaveSoon(gone);
    else gone();
  }, LEAVE_MS);
}

// rows: the files, first added first. act(row): what can be done about one. main and dismiss: the same for all of
// them. gone(): told when everything is filed and has been up long enough.
export function drawTray(rows, { act, main, dismiss, gone }) {
  clearTimeout(timer);
  if (!rows.length) {
    if (!el) return;
    const old = el;
    el = null;
    open = hovered = false;
    if (old.contains(document.activeElement)) document.getElementById('page')?.focus({ preventScroll: true });
    old.inert = true;
    takeOut(old);
    setTimeout(() => old.remove(), 250);
    return;
  }
  if (!el) build();
  el.classList.toggle('many', rows.length > 1);
  drawLine(rows, { main, dismiss });
  const items = rows.map((r) => drawRow(r, act(r)));
  // Put back only when they are not the same, or the list would lose its place and its focus.
  if (items.length !== list.children.length || items.some((li, i) => li !== list.children[i])) {
    const held = list.contains(document.activeElement) && document.activeElement;
    list.replaceChildren(...items);
    if (held) (held.isConnected ? held : line.querySelector('button') || document.getElementById('page'))?.focus({ preventScroll: true });
  }
  fold(open);
  progress(rows);
  if (rows.every(over)) leaveSoon(gone);
}
