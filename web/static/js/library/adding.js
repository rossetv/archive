// A paper on its way in: the first place of the tray on the desk, and a message with the steps over anything else.
// upload.js sends and follows the files; this only says where they are.
import { h, clear } from '../dom.js';
import { parse } from '../router.js';
import { can, me } from '../shell.js';
import { toast } from '../toast.js';
import { showFirstPage, WAITS } from '../common.js';
import { words } from '../tray.js';
import { openPicker, openTray, cancelUploads, retryUploads, forgetRows, showAdded, redraw } from '../upload.js';
import { T, S, layer } from './state.js';
import { redrawDesk, placeOf } from './desk.js';
import { feed } from './note.js';
import { openPaper } from './view.js';
import { send, still, MOTION } from './fly.js';

const SENDING = new Set(['wait', 'send']);
const PENDING = new Set(['wait', 'send', 'read']);
// From here on a file takes long enough to say how far it is.
const BIG = 1024 * 1024;

let rows = [];
// The state each row was in when last told, so that only what changed is said.
const told = new WeakMap();
// Rows added since the last time nothing was on its way.
let batch = new Set();
// The paper just filed, held in the place for the rest of the visit to the desk: {id, title, collection, cause}.
let landed = null;
// Every paper that has been held there.
const wasHeld = new Set();
// Papers being read that this tab did not send, such as those that came by email.
let elsewhere = new Map();
let box = null;
// What the place was last drawn from, so that the light does not start over.
let drawn = '';
let inPlace = false;
// The tray was left up for want of a place to show the files in.
let unplaced = false;
let flying = false;
// The messages: the steps while something is open, and what did not arrive.
let steps = null;
let problem = null;
let problems = new Set();

function dropProblem() {
  problem?.close();
  problem = null;
  problems = new Set();
}

const isShown = () => Boolean(T.lib) && parse().name === 'library' && Boolean(me()) && can('view') && !T.noAccess;
const atDesk = () => layer() === 'desk' && !S.paper;

const filesOnWay = () => rows.filter((r) => SENDING.has(r.state));
const beingRead = () => rows.filter((r) => r.state === 'read');
// How many of these are being read, and how many only wait in the queue, in the tray's words: a line each, as both
// on one are cut short on a phone.
function counted(papers) {
  const waits = papers.filter((p) => p.waits).length;
  const queued = papers.filter((p) => p.queued && !p.waits).length;
  const busy = papers.length - queued - waits;
  const turns = queued && `${queued} waiting ${queued === 1 ? 'its' : 'their'} turn`;
  return [busy && `${busy} being read`, turns, waits && `${waits} waiting for someone else`].filter(Boolean);
}

// The household's one folder is left out of every line, and a paper filed out of this person's sight has none.
function folderOf(d) {
  const mine = me()?.collections;
  return mine && mine.length < 2 ? '' : d.collection?.name || '';
}
const filedWords = (d, name) => (folderOf(d) ? `${name} is filed in ${folderOf(d)}` : `${name} is filed`);

// How far the files now being sent have got, or '' for those too small to take long.
function sent() {
  const sending = filesOnWay().filter((r) => r.file);
  const total = sending.reduce((n, r) => n + r.file.size, 0);
  if (total < BIG) return '';
  return `${Math.floor(sending.reduce((n, r) => n + r.file.size * (r.part || 0), 0) / total * 100)}%`;
}

// What the place holds: files on their way, papers being read, or the one filed last.
function held() {
  const going = filesOnWay();
  const reading = beingRead();
  const others = [...elsewhere.values()];
  if (going.length) {
    const all = [...going, ...reading];
    return { kind: 'going', ids: reading.map((r) => r.id), title: all.length > 1 ? `${all.length} on their way` : going[0].name, step: all.length > 1 ? '' : 'On its way' };
  }
  const n = reading.length + others.length;
  if (n) {
    const only = reading[0]?.name ?? others[0].file;
    const all = [...reading, ...others];
    const queued = all.every((p) => p.queued);
    const step = all.every((p) => p.waits) ? WAITS : queued ? 'Waiting its turn' : reading.some((r) => r.slow) ? 'Still being read' : 'Being read';
    const [title, ...rest] = n > 1 ? counted(all) : [only, step];
    return { kind: 'reading', queued, ids: all.map((p) => p.id), title, step: rest.join(', ') };
  }
  return landed && { kind: 'filed', ids: [landed.id], title: landed.title, step: folderOf(landed) ? `In ${folderOf(landed)}` : 'Filed', doc: landed };
}

/* ---------- the place on the desk ---------- */

const sheet = (reading) => h('span', { class: ['l-add-sheet', reading && 'l-add-reading'], 'aria-hidden': 'true' }, Array.from({ length: 6 }, () => h('i')));

function press(kind) {
  if (kind === 'filed') return openPaper(landed.id, { among: [landed], from: box.querySelector('.l-add-stand') });
  if (rows.some((r) => PENDING.has(r.state))) return openTray();
  return openPaper([...elsewhere.keys()][0], { from: box.querySelector('.l-add-stand') });
}

function draw(now) {
  const pct = now.kind === 'going' ? sent() : '';
  const as = JSON.stringify([now.kind, now.title, now.step, now.ids, now.doc?.id]);
  if (as === drawn) {
    const at = box.querySelector('.l-add-pct');
    if (at) at.textContent = pct;
    return;
  }
  drawn = as;
  const focused = box.contains(document.activeElement) && (document.activeElement.className || 'l-add-press');
  const picture = now.doc ? showFirstPage(h('span', { class: 'l-add-page', 'aria-hidden': 'true' }), now.doc, matchMedia('(width < 700px)').matches ? 240 : 480) : sheet(now.kind === 'reading' && !now.queued);
  box.classList.toggle('l-add-going', now.kind === 'going');
  clear(box).append(
    h('button', { type: 'button', class: 'l-add-press', 'data-nav': true, 'data-id': now.ids.length === 1 && now.doc ? now.ids[0] : null, onclick: () => press(now.kind) },
      h('span', { class: 'l-add-stand' }, picture),
      h('span', { class: 'l-add-cap' }, h('b', null, now.title),
        h('i', { class: now.kind === 'filed' ? null : 'l-add-step' }, now.step, pct || now.kind === 'going' ? [' ', h('span', { class: 'l-add-pct' }, pct)] : null))),
    ...(now.kind === 'going' ? [h('button', { type: 'button', class: 'l-add-cancel', onclick: () => cancelUploads() }, 'Cancel')] : []));
  if (focused) box.querySelector(`.${focused.split(' ')[0]}`)?.focus({ preventScroll: true });
}

// The tray's first place while something is on its way, or null. One element, updated where it stands.
export function slot() {
  noteOthers();
  letGo();
  const now = held();
  inPlace = Boolean(now);
  if (!now) return null;
  box ||= h('div', { class: 'l-add-slot' });
  draw(now);
  if (unplaced) {
    unplaced = false;
    // Once the desk has put the place on the page, so that the tray can go.
    queueMicrotask(redraw);
  }
  return box;
}

// The ids of the papers in that place, which the other places leave out.
export const arriving = () => (held()?.ids || []).filter(Boolean);

/* ---------- papers that came another way ---------- */

function hold(d) {
  landed = d;
  wasHeld.add(d.id);
}

// The place goes to a paper that came in after the one held there.
function letGo() {
  if (landed && T.desk?.newest.some((d) => d.added_at > landed.added_at && !wasHeld.has(d.id))) landed = null;
}

function noteOthers() {
  const list = T.deskArrivals?.processing;
  if (!list) return;
  const sentHere = new Set(rows.map((r) => r.id));
  const now = new Map(list.filter((d) => !sentHere.has(d.id)).map((d) => [d.id, d]));
  const done = [...elsewhere.keys()].filter((id) => !now.has(id));
  elsewhere = now;
  if (!done.length) return;
  const newest = [...(T.deskArrivals.newest || []), ...(T.desk?.newest || [])];
  for (const d of done.map((id) => newest.find((x) => x.id === id)).filter(Boolean)) {
    hold(d);
    queueMicrotask(() => arrived(d, d.title));
  }
}

/* ---------- where things fly ---------- */

const inSight = (el) => Boolean(el?.getClientRects().length);
// A folder or "Just in" of the desk in small, which stands beside the search.
const inBand = (key) => T.searchEl?.querySelector(`[data-key="${key}"]`);
// A phone has no band: what arrives goes to the Library's own tab.
const justIn = () => [inBand('week'), document.querySelector('.nav [data-tab="library"]')].find(inSight);

let dropped = null;
addEventListener('drop', (e) => { dropped = { left: e.clientX - 20, top: e.clientY - 28, width: 40, height: 56, at: Date.now() }; }, true);

function from() {
  if (dropped && Date.now() - dropped.at < 2000) return dropped;
  const add = [...document.querySelectorAll('.top-tool.add, .nav button')].find((b) => /^(Upload|Add)$/.test(b.textContent.trim()) && b.getClientRects().length);
  return add?.getBoundingClientRect() || { left: innerWidth / 2 - 20, top: innerHeight - 90, width: 40, height: 56 };
}

// A blank sheet goes from Upload, or where it was dropped, to the tray.
function fly() {
  const to = atDesk() ? box?.querySelector('.l-add-stand') : justIn();
  if (still() || flying || !to) return;
  const start = from();
  const end = to.getBoundingClientRect();
  const width = atDesk() ? end.width : 40;
  const left = end.left + (end.width - width) / 2;
  // In a box of its own width, which the sheet's margins are a share of.
  const copy = h('div', { class: 'l-add-flying' }, sheet(false));
  Object.assign(copy.style, { left: `${left}px`, top: `${end.top}px`, width: `${width}px` });
  document.body.append(copy);
  flying = true;
  if (atDesk()) box.classList.add('l-add-landing');
  const home = atDesk() ? 'rotate(-2.4deg)' : 'none';
  copy.animate([
    { transform: `translate(${start.left - left}px, ${start.top - end.top}px) scale(${40 / width})`, opacity: 0 },
    { opacity: 1, offset: 0.15 },
    { transform: 'translateY(-50px) rotate(3deg)', offset: 0.7 },
    { transform: home, opacity: 1 },
  ], { duration: MOTION.arrive.ms, easing: MOTION.arrive.ease }).finished.catch(() => {}).then(() => {
    flying = false;
    copy.remove();
    box?.classList.remove('l-add-landing');
  });
}

/* ---------- what became of them ---------- */

// A copy goes to the folder: from the paper where the desk shows it, else from "Just in". One not drawn takes none,
// nor does one that lies behind a large paper.
export function intoFolder(folder, paper, motion = MOTION.filed) {
  const to = !folder ? null : atDesk() ? placeOf({ folder }) : inBand(`folder-${folder}`);
  const source = atDesk() ? paper : justIn();
  if (source && !S.paper && inSight(to)) send(source, to, motion);
}

function arrived(d, name) {
  intoFolder(d.collection?.id, box?.querySelector('.l-add-stand'));
  toast(filedWords(d, name), { action: { label: 'Look', fn: () => openPaper(d.id, { among: [d], from: box?.querySelector('.l-add-stand') }) } });
}

// The steps of what is on its way, said over what is open, where the tray's place cannot be seen.
function sayStepsOver(shown) {
  const now = shown && !atDesk() && held();
  if (!now || now.kind === 'filed') {
    steps?.handle.close();
    steps = null;
    return;
  }
  const slow = beingRead().some((r) => r.slow) && !filesOnWay().length;
  const pending = [...filesOnWay(), ...beingRead()];
  let text = now.title;
  // A quarter at a time, so that a screen reader is not told of every per cent.
  if (now.kind === 'going') {
    const pct = parseInt(sent(), 10);
    if (pending.length === 1) text = `${now.title} is on its way`;
    if (pct >= 25) text += `, ${pct - (pct % 25)}%`;
  } else if (now.ids.length > 1) text = [now.title, now.step].filter(Boolean).join(', ');
  else if (now.step === WAITS) text = `${now.title} is waiting for someone else to answer a question about it`;
  else text = `${now.title} is ${now.queued ? 'waiting its turn' : `${slow ? 'still ' : ''}being read`}`;
  const action = now.kind === 'going' ? { label: 'Cancel', fn: cancelUploads } : null;
  // A paper that takes long may be put out of sight, as the tray may.
  const dismiss = slow ? () => { steps.hidden = true; } : undefined;
  if (steps?.hidden) return;
  const as = JSON.stringify([text, now.kind, slow]);
  if (steps?.handle.shown()) {
    if (steps.as === as) return;
    if (steps.slow === slow) {
      steps.as = as;
      return steps.handle.update({ text, action });
    }
    steps.handle.close();
  }
  steps = { as, slow, handle: toast(text, { sticky: true, action, dismiss }) };
}

// What did not arrive, said in today's words with what can be done about it.
function sayProblems() {
  const bad = rows.filter((r) => ['failed', 'skipped', 'same'].includes(r.state));
  if (!bad.length) return dropProblem();
  if (filesOnWay().length || bad.every((r) => problems.has(r))) return;
  problems = new Set(bad);
  const [one] = bad;
  const many = bad.length > 1;
  const same = bad.every((r) => r.state === 'same');
  // A single one is said and done with; several stay, for Show to list, and so does a scan that wasn't kept, whose
  // message would give way to that of a paper filed at the same time.
  const over = same && !many && !one.dropped;
  const text = many || same ? words(bad) : `${one.name}: ${one.reason}`;
  const action = many ? { label: 'Show', fn: openTray }
    : same ? { label: 'Look', fn: () => { forgetRows(bad); openPaper(one.id); } }
      : one.retry ? { label: 'Try again', fn: retryUploads }
        : one.lost && can('upload') ? { label: 'Add again', fn: openPicker }
          : null;
  // The one before is told again here, and nothing else would take it away.
  problem?.close();
  // What is only already here is over; the rest stays until seen to, as in the tray.
  if (over) queueMicrotask(() => forgetRows(bad));
  const handle = toast(text, {
    kind: bad.some((r) => r.state === 'failed') ? 'bad' : '',
    action: action || undefined,
    sticky: !over,
    dismiss: over ? undefined : () => forgetRows(bad),
  });
  // One that is over leaves by itself, and is not closed with the rows that went.
  problem = over ? null : handle;
}

function sayChanges(changed) {
  for (const r of changed) {
    if (r.state === 'filed' && r.doc) {
      arrived(r.doc, r.title);
    } else if (r.state === 'needs') {
      // It joins the questions without taking the place of the one in front.
      feed();
      toast(words([r]), { action: { label: 'Look', fn: () => openPaper(r.id, { among: r.doc ? [r.doc] : [] }) } });
    } else if (r.state === 'added') toast(words([r]));
  }
  // Once nothing is on its way, a batch is summed up, and what has nothing more to offer is let go.
  if (rows.some((r) => PENDING.has(r.state))) return;
  const all = [...batch].filter((r) => rows.includes(r));
  batch = new Set();
  if (all.length > 1 && all.some((r) => r.state === 'filed')) {
    toast(words(all), { action: all.every((r) => r.state === 'filed') ? { label: 'Show', fn: showAdded } : undefined });
  }
}

addEventListener('archive:rows', (e) => {
  rows = e.detail.rows;
  const changed = rows.filter((r) => told.get(r) !== r.state);
  const fresh = changed.filter((r) => !told.has(r) && SENDING.has(r.state));
  for (const r of changed) told.set(r, r.state);
  for (const r of fresh) batch.add(r);
  if (!isShown()) {
    steps?.handle.close();
    steps = null;
    dropProblem();
    return;
  }
  if (fresh.length) landed = null;
  // Before the place is drawn, which it now fills.
  if (atDesk()) for (const r of changed) if (r.state === 'filed' && r.doc) hold(r.doc);
  // The place comes and goes with the desk, which is drawn again only then.
  const desk = atDesk();
  if (desk && (Boolean(held()) !== inPlace || (inPlace && !box?.isConnected))) redrawDesk('arrivals');
  else if (inPlace && box && held()) draw(held());
  // Where the desk shows no place for them, the tray stays up as anywhere else.
  if (desk && held() && !box?.isConnected) {
    unplaced = true;
    return;
  }
  e.preventDefault();
  if (fresh.length) fly();
  sayStepsOver(true);
  // The tray tells of them while it is up, and once it goes the message is owed again.
  if (e.detail.asked) return dropProblem();
  sayProblems();
  sayChanges(changed);
  // Let go once said, so that the tray does not tell it again elsewhere.
  if (!rows.some((r) => PENDING.has(r.state))) {
    const done = rows.filter((r) => ['filed', 'added'].includes(r.state));
    if (done.length) queueMicrotask(() => forgetRows(done));
  }
});

addEventListener('archive:progress', () => {
  if (!isShown()) return;
  if (inPlace && box?.isConnected) draw(held());
  sayStepsOver(true);
});

// The Library says which layer is up on the body: that is when the files change hands with the tray, and when what
// was held in the place for this visit to the desk is let go.
if (typeof MutationObserver === 'function') {
  let was = '';
  new MutationObserver(() => {
    const now = ['l-at-desk', 'l-at-open', 'l-at-view'].filter((c) => document.body.classList.contains(c)).join(' ');
    if (now === was) return;
    was = now;
    if (!now.includes('l-at-desk')) landed = null;
    // The messages are placed from this sheet too, which names them by a class of its own.
    document.querySelector('.toasts')?.classList.add('l-add-messages');
    redraw();
  }).observe(document.body, { attributes: true, attributeFilter: ['class'] });
}
