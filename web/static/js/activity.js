// Activity is a desk: the papers that need an answer on a pile, and around it what came in, held mail and what has
// changed. What is pressed grows open over the desk and goes back to its place. This reads, refreshes and hears the
// address; what lies where is desk.js's, how things grow grow.js's, and each thing's own module says what is in it.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { addStylesheet } from './common.js';
import { parse, replace, waiting } from './router.js';
import { uncovered } from './steps.js';
import { cameFrom } from './review/pile.js';
import { drawDesk, emptyDesk } from './activity/desk.js';
import * as everything from './activity/everything.js';
import { grow, growInPlace, panel, shrink, shrinkInPlace } from './activity/grow.js';
import * as mail from './activity/mail.js';
import { flip } from './activity/motion.js';
import * as paper from './activity/paper.js';
import * as pile from './activity/pile.js';
import { arrive, goTo, keepPlace, mark, nameOf, onPopstate, ours } from './activity/place.js';
import { A, hold, lettersOf, middle, narrow, newlyThere, PAGE, patch, REACHABLE } from './activity/ui.js';

// How long until the next look: soon while something is being read, seldom when idle.
const BUSY_MS = 4000;
const IDLE_MS = 30000;
const SLOWEST_MS = 60000;

const DESK = '#/activity';
// What opens in a panel of its own. The pile grows where it lies.
const PARTS = { mail: mail.part, lately: everything.part, paper: paper.part };

const reload = () => { if (A.st) load(); };
// Coming back fires both events; one look is enough.
function back() {
  if (!A.st) return;
  if (document.hidden) clearTimeout(A.st.timer);
  else if (!A.st.loading) load();
}
const redraw = () => { if (A.st?.data) draw(); };
const leaving = () => onPopstate(keepPlaces);

/* ---------- the screen ---------- */

export async function render(root, params, ctx) {
  if (!ctx.can('view')) {
    root.append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('activity', 'xl'),
      h('h2', null, 'Activity isn’t available to you'), h('p', null, 'Your groups don’t let you view documents. Ask an admin if you need to.'))));
    return;
  }
  // The question before an undo that deletes is drawn as Settings draws it.
  addStylesheet('/css/settings/taxonomy.css');
  const place = arrive();
  const { settled, ...kept } = place ?? {};
  if (parse().name === 'review') cameFrom();
  A.st = { ctx, root: h('div', { class: 'dk' }), desk: null, own: null, pile: null, data: null, timer: null, asked: 0, loading: false, stale: false, pause: 0,
    warned: warned(ctx.me()?.warnings), waiting: null,
    // What "Everything lately" shows and how many entries are asked for, those of what is shown, and what a person has opened or closed.
    show: 'all', count: PAGE, from: null, shown: { show: 'all', count: PAGE }, open: new Map(),
    // The pile, and what holds it with its scrim; what has grown open, the topmost last; what stands in the pile's place, and since when.
    grown: [], stands: null, since: 0,
    // The held email on top.
    letter: undefined,
    // How much this person has settled; the place as last kept, the thing last pressed and what was last clicked.
    settled: settled || 0, kept, pressed: null, clicked: null };
  const mine = A.st;
  mine.desk = emptyDesk(waiting());
  mine.root.append(mine.desk);
  root.append(mine.root);
  root.addEventListener('click', (e) => {
    if (!A.st) return;
    A.st.pressed = nameOf(e.target) ?? A.st.pressed;
    A.st.clicked = { el: e.target.closest(REACHABLE), at: e.timeStamp };
  }, true);
  document.addEventListener('click', onActivityLink);
  document.addEventListener('keydown', onEscape);
  addEventListener('popstate', leaving);
  addEventListener('pagehide', keepPlaces);
  addEventListener('archive:uploaded', reload);
  addEventListener('focus', back);
  document.addEventListener('visibilitychange', back);
  for (const width of [narrow, middle]) width.addEventListener('change', redraw);
  if (target().kind === 'lately') listAsKept();
  await load();
}

export function destroy() {
  const mine = A.st;
  if (!mine) return;
  keepPlaces();
  document.removeEventListener('click', onActivityLink);
  document.removeEventListener('keydown', onEscape);
  removeEventListener('popstate', leaving);
  removeEventListener('pagehide', keepPlaces);
  removeEventListener('archive:uploaded', reload);
  removeEventListener('focus', back);
  document.removeEventListener('visibilitychange', back);
  for (const width of [narrow, middle]) width.removeEventListener('change', redraw);
  clearTimeout(mine.timer);
  for (const view of mine.grown) view.part?.closed();
  if (mine.own) pile.unmount();
  A.st = null;
}

// Leaving Activity loses what is typed on the pile; nothing within it does.
export async function canLeave(next) {
  if (!A.st || (next && ours(next))) return true;
  const ok = await pile.mayLeave();
  // Stayed: the address goes back to what is open, which can then be closed again.
  if (!ok && A.st) Object.assign(A.st, { left: false, closing: false });
  return ok;
}

function keepPlaces() {
  keepPlace();
  const list = viewOf('lately');
  if (list) keepPlace(list.part.scroller());
}

/* ---------- what is open ---------- */

const viewOf = (kind) => A.st.grown.find((v) => v.kind === kind);

// What the address names: the desk, or what is open on it.
function target() {
  const { name, params: { what, id } } = parse();
  const number = (text) => (/^\d+$/.test(text ?? '') ? Number(text) : undefined);
  if (name === 'review') return { kind: 'pile', params: { id: number(id) } };
  if (what === 'lately') return { kind: 'lately', params: {} };
  if (what === 'paper' && number(id)) return { kind: 'paper', params: { id: number(id) } };
  if (number(what)) return { kind: 'mail', params: { id: number(what) } };
  return { kind: 'desk', params: {} };
}

// The address changed within Activity.
export function move(params, fresh) {
  const mine = A.st;
  if (!mine) return;
  mine.closing = false;
  const to = target();
  // A step of its own over the desk, which closing takes back. Kept in the entry, for a reload to know.
  mark(fresh && to.kind !== 'desk' && { desk: true });
  if (fresh && to.kind === 'pile') cameFrom();
  if (mine.data) show(to, fresh);
}

// Brings what is open in line with the address.
function show(to, fresh = false, quiet = false) {
  const mine = A.st;
  if (to.kind === 'desk') {
    if (location.hash !== DESK) replace(DESK);
    shutTo(0);
    mine.home = false;
    return;
  }
  const { kind } = to;
  const at = mine.grown.findIndex((v) => v.kind === kind);
  if (at >= 0) {
    shutTo(at + 1);
    const view = mine.grown[at];
    // The pile goes on from the paper it was opened at, rewriting the address: it is told of every one.
    if (kind === 'pile' || view.params.id !== to.params.id) {
      // One that is gone has been told of: what is open stays, and the step made for that address is taken back.
      if (view.part?.opens?.(to.params) === false) {
        if (fresh) history.back();
        else replace(`${DESK}/${view.params.id}`);
        return;
      }
      view.params = to.params;
      (view.part ?? pile).move(to.params);
    }
  } else {
    // Only a paper opened from the list lies over what is open; anything else takes its place.
    const over = fresh && to.kind === 'paper' && mine.grown.at(-1)?.kind === 'lately';
    const swap = !over && mine.grown.length > 0;
    if (swap) shutTo(0, true);
    if (mine.home) { close(); return; }
    open(to, { over, fresh, quiet: quiet || swap });
  }
  if (mine.home) close();
}

function open({ kind, params }, { over, fresh, quiet }) {
  const mine = A.st;
  const { ctx } = mine;
  const part = PARTS[kind];
  // Not for this person, or gone, which the part has then said.
  if (kind === 'pile' ? !ctx.can('edit') : part.opens?.(params) === false) {
    // A step made for it is taken back.
    if (history.state?.desk) history.back();
    else home();
    return;
  }
  // "Everything lately" asked for from a group of notes grows out of it, and goes back to it, also after Back and a reload.
  if (kind === 'lately') params = { group: fresh ? mine.wish?.group : mine.kept.group };
  // Safari gives a clicked button no focus, so a click just made says what was pressed.
  const { clicked } = mine;
  const at = clicked?.el && performance.now() - clicked.at < 1000 ? clicked.el : document.activeElement;
  // A click opens one thing: what Back or Forward opens next is not its doing.
  mine.clicked = null;
  const view = { kind, params, part, over, opener: mine.root.contains(at) ? at : null, name: at?.dataset.f };
  newlyThere();
  if (kind === 'pile') {
    mine.grown.push(view);
    mine.own.hidden = false;
    const from = mine.stands === 'pile' ? mine.pile : null;
    view.pile = growInPlace(mine.pile, { label: 'Papers that need you', shut: close, still: quiet || !from }, () => pile.grow(params, from));
    rest();
    enterPile();
    return;
  }
  Object.assign(view, panel({ kind, label: part.label, shut: close }));
  const within = over ? mine.grown.at(-1).box : mine.desk;
  const from = part.from(params, within);
  mine.grown.push(view);
  mine.root.append(view.layer);
  if (kind === 'lately') fresh ? listAnew() : listAsKept();
  part.draw(view.body, params);
  rest();
  if (!quiet) grow(view, from, { over });
  if (!view.box.contains(document.activeElement)) view.box.focus({ preventScroll: true });
  if (kind !== 'lately') return;
  const { shown } = mine;
  if (mine.show !== shown.show || mine.count !== shown.count || (mine.from && mine.from !== shown.from)) { load(); return; }
  mine.from = null;
  backInList();
}

// The keyboard goes to the field where one is open, else to the main answer.
function enterPile() {
  const box = A.st.pile;
  const at = document.activeElement;
  if (box.contains(at) && at.matches('input, select, textarea')) return;
  const to = [...box.querySelectorAll('input:not([type=hidden]), [data-main]')].find((el) => el.getClientRects().length);
  (to ?? box).focus({ preventScroll: true });
}

// Out of sight and reach where something else has its place, but never taken out.
const hidePile = () => { A.st.own.hidden = A.st.stands !== 'pile' && !viewOf('pile'); };

// Closes what is open until n are left.
function shutTo(n, atOnce = false) {
  const mine = A.st;
  while (mine.grown.length > n) {
    const view = mine.grown.at(-1);
    const { kind, part, params, over } = view;
    const at = document.activeElement;
    if (kind === 'lately') keepPlace(part.scroller());
    mine.grown.pop();
    newlyThere();
    if (kind === 'pile') {
      shrinkInPlace(view.pile, () => pile.shrink(), { atOnce });
      hidePile();
    } else {
      const within = mine.grown.at(-1)?.box ?? mine.desk;
      shrink(view, part.from(params, within), { over, atOnce });
      part.closed();
    }
    if (kind === 'lately') Object.assign(mine, { show: 'all', count: PAGE, from: null });
    rest();
    // Not from under somebody who has gone on elsewhere.
    const lost = !at || at === document.body || at.id === 'page' || !at.isConnected || !at.getClientRects().length || at === mine.pile || view.box?.contains(at);
    // Nor is it left on an answer of the pile's, which Enter would give.
    const onAnswer = kind === 'pile' && mine.pile.contains(at) && !at.matches('input, select, textarea');
    if ((lost || onAnswer) && !atOnce) giveBack(view);
  }
}

// The keyboard returns to what was opened, or where that has gone to what stands for it.
function giveBack({ kind, part, params, opener, name }) {
  const mine = A.st;
  const top = mine.grown.at(-1);
  const within = top?.box ?? mine.desk;
  const can = (el) => el?.isConnected && el.getClientRects().length > 0 && !el.closest('[inert]') && el;
  if (kind === 'pile' && can(mine.pile)) {
    const field = [...mine.pile.querySelectorAll('input:not([type=hidden])')].find(can);
    if (field) { field.focus({ preventScroll: true }); return; }
  }
  const from = part?.from(params, within);
  const to = can(opener) || (name && can(within.querySelector(`[data-f="${CSS.escape(name)}"]`)))
    || (from && (from.matches(REACHABLE) ? can(from) : [...from.querySelectorAll(REACHABLE)].find(can)))
    || (kind === 'pile' && (can(mine.pile.querySelector('.rv-look')) || fileButton())) || top?.box || heading();
  to.focus({ preventScroll: true });
}

// "File…" of the envelope that has taken the pile's place. It only opens the email, so an Enter meant for something
// else gives nothing away.
const fileButton = () => (A.st.stands === 'letters' ? A.st.desk.querySelector('.dk-main [data-f="mfile"]') : null);

// Where the keyboard goes when nothing that opened or held it is left: never to an answer, which an Enter meant
// for something else would give.
function heading() {
  const h1 = A.st.desk.querySelector('h1');
  h1.tabIndex = -1;
  return h1;
}

// What lies under what is open can be neither pressed nor read. The pile stays free of it, as it grows in the desk.
function rest() {
  const { root, desk, own, grown } = A.st;
  root.toggleAttribute('data-open', grown.length > 0);
  const top = grown.at(-1);
  const inPlace = top?.kind === 'pile';
  desk.inert = Boolean(top) && !inPlace;
  for (const el of desk.querySelectorAll(':scope > .dk-head, .dk-side, .dk-main > :not([data-own])')) el.inert = inPlace;
  for (const view of grown) if (view.box) view.box.inert = view !== top;
}

/* ---------- closing ---------- */

// Without a step beneath, as on an old link, the desk takes the address.
function home() {
  replace(DESK);
  show({ kind: 'desk' });
}

// The one way what is open closes, whoever asks: the address moves, and the rest follows from that. Where the step
// was made over the desk, the list, the Library or a document, that is gone back to.
export async function close() {
  const mine = A.st;
  // On the way to the desk, the address may still name what has closed, or has yet to open. One outside Activity
  // is a move the pile is still asking about.
  if (!mine || mine.closing || !ours(parse()) || !(mine.grown.length || mine.home)) return;
  mine.closing = true;
  // Should the step never come.
  setTimeout(() => { mine.closing = false; }, 1000);
  await uncovered();
  if (A.st !== mine) return;
  // From the Library or a document: back there, unless the desk was asked for.
  if (history.state?.desk || (history.state?.from && !mine.home)) { history.back(); return; }
  mine.closing = false;
  home();
}

// Opens another of what is open on the same step of history, such as the next envelope.
export function turnTo(hash) {
  replace(hash);
  show(target());
}

// Opens "Everything lately", with what it shows and the group spread out in it.
// from: the list holds everything since then, so that a group of old changes is in it. also: more of its changes.
export function openLately({ show: what = 'all', group, also = [], from = null } = {}) {
  if (!A.st) return;
  A.st.wish = { show: what, from, group, open: group ? [group, ...also].map((id) => [id, true]) : [] };
  A.st.ctx.navigate('#/activity/lately');
}

function listAnew() {
  const { show: what = 'all', from = null, open: groups, group } = A.st.wish ?? {};
  A.st.kept.group = group;
  Object.assign(A.st, { wish: null, show: what, count: PAGE, from, open: new Map(groups), spot: null });
}
// As it was left, for Back, Forward and a reload.
function listAsKept() {
  const { show: what = 'all', count = PAGE, from = null, open: groups, lately = null } = A.st.kept;
  Object.assign(A.st, { show: what, count, from, open: new Map(groups), spot: lately });
}
function backInList() {
  const { spot } = A.st;
  const list = viewOf('lately');
  if (!spot || !list) return;
  A.st.spot = null;
  goTo(list.body, spot, list.part.scroller());
}

// The tab Activity, pressed on Activity: the desk, from the top.
function onActivityLink(e) {
  if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey || !e.target.closest('a[href="#/activity"]') || !A.st) return;
  e.preventDefault();
  // The pile is asking about a move elsewhere, which is answered first.
  if (!ours(parse())) return;
  A.st.settled = 0;
  if (A.st.grown.length || target().kind !== 'desk') {
    // Through everything that is open, or still to open.
    A.st.home = true;
    close();
  } else redraw();
  scrollTo(0, 0);
}

// What uses the key itself, such as an open box on the pile, prevents its default first.
function onEscape(e) {
  if (e.key !== 'Escape' || e.defaultPrevented || e.repeat || e.isComposing || !A.st?.grown.length || document.querySelector('.menu, .overlay')) return;
  e.preventDefault();
  close();
}

/* ---------- reading ---------- */

export async function load() {
  const mine = A.st;
  if (!mine) return;
  const asked = ++mine.asked;
  // What a person settles after this moment, the answer may not know of.
  const at = performance.now();
  const outdated = () => A.st !== mine || asked !== mine.asked;
  clearTimeout(mine.timer);
  mine.loading = true;
  let data;
  const wanted = { show: mine.show, count: mine.count };
  // The same list read again keeps its end, however much has arrived above it. One far shorter than what is asked
  // for has room enough without.
  const had = mine.data?.lately.entries;
  // Coming back, the end is the one the list had when it was left.
  const same = had && mine.shown.show === wanted.show && had.length > mine.shown.count - PAGE / 2;
  const from = mine.from ?? (viewOf('lately') && same ? had.at(-1)?.at : null);
  try {
    // The server's own defaults are not sent.
    const asks = new URLSearchParams(Object.entries(wanted).filter(([k, v]) => v !== (k === 'show' ? 'all' : PAGE)));
    if (from) asks.set('from', from);
    data = await mine.ctx.api.get(asks.size ? `/api/activity?${asks}` : '/api/activity');
  } catch (e) {
    if (outdated()) return;
    mine.loading = false;
    mine.stale = true;
    // Back to what is shown, but not where this was the first read for a list asked for from a group: "Try again"
    // is to bring that one.
    if (!(mine.from && viewOf('lately'))) Object.assign(mine, mine.shown);
    if (mine.data) draw(at);
    else unreadable(e);
    mine.pause = Math.min(SLOWEST_MS, mine.pause ? mine.pause * 2 : wait(mine.data) * 2);
    later(mine.pause);
    return;
  }
  if (outdated()) return;
  const first = !mine.data;
  Object.assign(mine, { data, shown: { ...wanted, from }, from: null, loading: false, stale: false, pause: 0 });
  draw(at);
  if (first) {
    if (mine.kept.desk) goTo(mine.desk, mine.kept.desk);
    show(target(), false, true);
    if (A.st !== mine) return;
  }
  // Not before the list is the one it was.
  if (wanted.show === mine.show && wanted.count === mine.count) backInList();
  later(wait(data));
  if (A.st === mine) await tellShell(mine, data);
}

const wait = (data) => (data?.processing.length ? BUSY_MS : IDLE_MS);

function later(ms) {
  clearTimeout(A.st.timer);
  if (!document.hidden) A.st.timer = setTimeout(load, ms);
}

// /api/me and /api/activity name the parts differently, so the names are left out.
const warned = (warnings) => JSON.stringify((warnings || []).map((w) => [w.state, w.summary]));

// The pill and the badge belong to the frame, which redraws its navigation when told: only say what changed.
async function tellShell(mine, data) {
  // A file added here may have been filed with no count to show for it.
  dispatchEvent(new Event('archive:looked'));
  const seen = warned(data.warnings);
  if (seen !== mine.warned) {
    mine.warned = seen;
    await mine.ctx.refreshMe();
    mine.waiting = null;
    if (A.st !== mine) return;
  }
  // What is being read needs nobody, and only someone who may edit can settle what needs a look.
  const waiting = (mine.ctx.can('edit') ? data.needs_look_total : 0) + data.held.length
    + (mine.ctx.can('manage_settings') ? data.rules_need.length : 0);
  if (waiting === mine.waiting) return;
  mine.waiting = waiting;
  mine.ctx.setActivityCount(waiting);
}

function unreadable(e) {
  const mine = A.st;
  const again = mine.root.contains(document.activeElement);
  const failed = emptyDesk(h('div', { class: 'dk-fail', role: 'alert' }, icon('warning', 'xl'),
    h('h2', null, 'Activity can’t be shown'), h('p', null, e.message),
    h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')), true);
  clear(mine.root).append(failed);
  mine.desk = failed;
  if (again) failed.querySelector('.btn').focus({ preventScroll: true });
}

// True when it worked; the screen is then read again, if the person is still on it.
export async function act(promise, message) {
  const { ctx } = A.st;
  try {
    await promise;
    if (message) ctx.toast(message, { kind: 'ok' });
    await load();
    return true;
  } catch (e) {
    ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
    return false;
  }
}

// asked: when the data was asked for. Without it only the drawing is new.
function draw(asked) {
  const mine = A.st;
  const { data, root, stands } = mine;
  if (mine.own && asked !== undefined && !mine.stale) pile.feed(data, asked);
  if (!mine.own) {
    mine.pile = h('div', { class: 'dk-pile' });
    mine.own = h('div', { class: 'dk-own', 'data-own': '', 'data-key': 'pile' }, mine.pile);
    pile.mount(mine.pile, mine.ctx);
    pile.feed(data, asked);
  }
  const fresh = drawDesk(mine.own);
  // Another thing in the pile's place, another envelope on top, or a new note pushing the others along.
  const top = `${mine.stands} ${lettersOf(mine)[0]?.id ?? ''} ${data.changed?.[0]?.first.id ?? ''}`;
  // What arrives at the head of the open list pushes its notes along too.
  const lately = `${data.processing.map((d) => d.id)} ${data.lately.entries[0]?.at ?? ''}`;
  if (top !== mine.top || (viewOf('lately') && lately !== mine.lately)) newlyThere();
  Object.assign(mine, { top, lately });
  const main = mine.desk.querySelector('.dk-main');
  const inMain = main?.contains(document.activeElement);
  const retried = stands === null && root.contains(document.activeElement);
  if (stands === null) {
    clear(root).append(fresh);
    mine.desk = fresh;
  } else {
    // The pile itself stays where it is: what the new drawing holds in its place is thrown away.
    flip(() => hold(mine.desk, () => { patch(mine.desk, fresh); hidePile(); }));
  }
  hidePile();
  rest();
  if (retried) heading().focus({ preventScroll: true });
  // What the keyboard was on has gone, such as an envelope somebody else has settled.
  if (inMain && !mine.grown.length && (document.activeElement === document.body || !document.activeElement?.getClientRects().length)) (fileButton() ?? heading()).focus({ preventScroll: true });
  for (const view of [...mine.grown]) view.part?.refresh(data);
}

// For what changes by itself what the desk is drawn from, such as the pile once its last paper is settled.
export { redraw };
