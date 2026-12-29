// What is close in meaning to the search: when it is asked for, what was answered this visit, and what comes of it.
import { askingSignIn, ENTRY, touched } from '../api.js';
import { S, T, M } from './state.js';
import { apiQuery, listed, writeAddress, stay, isMine } from './data.js';
import { filterParams } from './filters.js';
import { learnNames } from './more.js';
import { fallBack, unread, drawFound as show, say } from './find.js';
import { drawBand } from './band.js';
import { moveToFirst } from './keys.js';

// The wait after the last key.
const REST = 700;

// The answers of this visit, by the text asked and the filters, for one person with the access they had then.
const answers = new Map();
let holder = '';
// The text that got no answer since the last key: not asked again until another is typed.
let silent = '';
let due = 0;
let timer = null;
let flight = null; // {key, aborter}
// How many times what is up has been asked for again.
let refreshes = 0;
// Null, or that what is up is to be asked for again: true where it stays as it lies but for what the person did.
let again = null;

const forget = () => { answers.clear(); silent = ''; };
addEventListener('archive:signout', forget);
addEventListener('hashchange', () => { if (ENTRY.test(location.hash)) forget(); });

// What was answered may hold a document that has left this person's reach since: it is asked for again, not kept.
export const forgetAnswers = () => answers.clear();

export function typed() {
  due = Date.now() + REST;
  clearTimeout(timer);
  timer = null;
  silent = '';
  T.follow = false;
}

// Enter: asked at once.
export function hurry() {
  due = 0;
  if (!timer) return;
  clearTimeout(timer);
  timer = null;
  send();
}

export function stop() {
  clearTimeout(timer);
  timer = null;
  flight?.aborter.abort();
  flight = null;
}

// The list was asked for again under the search. By the person: what was answered is too, and stands until it comes.
export function changedList(hold) {
  if (again !== false) again = hold;
}

// What is to be asked for the list as it stands, or null. needs: the words came with the address, and the text to send
// has still to be read.
function wanted() {
  if (!S.q) return null;
  // A link whose words no page has, and which does not say it was by meaning, is left to say so.
  if (S.ask === null && (S.near || T.matches)) return { needs: true, key: `read ${filterParams()}` };
  if (!S.ask) return null;
  const params = filterParams();
  // Only where the list has documents with the words are they left out of the answer.
  if (!T.matches) params.delete('q');
  return { ask: S.ask, params, key: JSON.stringify([S.ask, String(filterParams())]) };
}

function sameHolder() {
  const me = M.ctx.me();
  const now = JSON.stringify([me.user.id, me.perms, me.all_collections, me.collections?.map((c) => c.id)]);
  if (now !== holder) forget();
  holder = now;
}

// Brings T.close in step with the list on screen, and sees to what it lacks. Does nothing while a list is on its way.
export function sync() {
  if (!T.lib || !T.loaded || T.busy || T.stale || T.error || !M.ctx.me() || T.query !== apiQuery()) return;
  sameHolder();
  const hold = again;
  again = null;
  const want = wanted();
  if (!want) {
    if (T.close) {
      T.close = null;
      listed();
    }
    stop();
    return;
  }
  if (T.close?.key !== want.key) {
    const kept = answers.get(want.key);
    if (kept) T.close = { key: want.key, ...kept };
    else if (want.ask && silent === want.ask) T.close = { key: want.key, state: 'silent', documents: [] };
    else T.close = { key: want.key, state: 'due', documents: [] };
    // What a document steps through follows what is now up.
    listed();
    // Also what was kept from before the person went elsewhere, where they may have changed one of them.
    if (kept) refresh(want, hold ?? true);
  } else if (hold !== null && T.close.state === 'ok') refresh(want, hold);
  // Words still being read are not to be sent: what comes of the reading brings it back here.
  if ((T.close.state === 'due' || T.close.state === 'wait') && !timer && !unread()) schedule(want);
}

function schedule(want) {
  if (flight?.key === want.key) return;
  // An older search's request goes. The server sends a text once, whoever stops waiting for it.
  stop();
  clearTimeout(timer);
  timer = setTimeout(() => { timer = null; send(); }, Math.max(0, want.needs ? 0 : due - Date.now()));
}

async function post(params, text, signal) {
  try {
    const res = await fetch(`/api/search/close?${params}`, {
      method: 'POST', signal, credentials: 'same-origin', body: JSON.stringify({ text }),
      headers: { Accept: 'application/json', 'Content-Type': 'application/json', 'X-Archive': '1', 'X-Requested-With': 'XMLHttpRequest' },
    });
    if (res.ok) return await res.json();
  } catch { /* as below */ }
  return { state: 'silent', documents: [] };
}

// A result close in meaning opens at its page with no words to mark.
function kept(res) {
  if (res.facets) learnNames(res.facets);
  return { state: res.state, documents: res.documents.map((d) => ({ ...d, near: true })), facets: res.facets };
}

const standing = (key) => answers.get(key) || (T.close?.key === key && T.close);

// Takes out of a kept answer what is in Trash by now, or out of this person's reach. Each document is asked for by
// itself, so that nothing is sent to be heard by meaning again.
async function prune(key, mine, hold) {
  const lib = T.lib;
  const kept = standing(key);
  if (!kept) return;
  const gone = new Set();
  await Promise.all(kept.documents.filter((d) => !hold || isMine(d)).map(async (d) => {
    try {
      if ((await M.ctx.api.get(`/api/documents/${d.id}`, { ask: false })).in_trash) gone.add(d.id);
    } catch (e) {
      if (e.status === 403 || e.status === 404) gone.add(d.id);
    }
  }));
  if (left(lib) || mine !== refreshes || !gone.size) return;
  const got = { ...kept, documents: kept.documents.filter((d) => !gone.has(d.id)) };
  answers.set(key, got);
  if (T.close?.key !== key) return;
  if (gone.has(T.current)) T.current = null;
  inPlace(gone, () => {
    T.close = { key, ...got };
    show();
  });
  listed();
}

// Draws, and scrolls by what the row being read has moved.
function inPlace(gone, draw) {
  const seen = [...T.openEl.querySelectorAll('.l-card[data-id]')].filter((r) => {
    const box = r.getBoundingClientRect();
    return !gone.has(Number(r.dataset.id)) && box.bottom > 0 && box.top < innerHeight;
  });
  const row = seen.find((r) => r.contains(document.activeElement)) || seen[0];
  const top = row?.getBoundingClientRect().top;
  draw();
  const now = row && T.openEl.querySelector(`.l-card[data-id="${row.dataset.id}"]`);
  // Rounded here: WebKit rounds down, and one draw after another would add up to more than a pixel.
  if (now && scrollY > 0) scrollBy(0, Math.round(now.getBoundingClientRect().top - top));
}

// Whether there is nobody to show an answer to: the Library was left, or nobody is signed in, which comes a moment
// before it is taken down.
const left = (lib) => !lib || T.lib !== lib || !M.ctx.me();

async function send() {
  // Words typed go nowhere while their sign-in is asked for.
  const held = askingSignIn();
  const visit = T.lib;
  if (held) return held.then((ok) => { if (ok && T.lib === visit) send(); }, () => {});
  const want = wanted();
  if (!want || left(T.lib)) return;
  if (want.needs) return readAsk(want);
  if (T.close?.key !== want.key || T.close.state !== 'due') return;
  T.close.state = 'wait';
  show();
  const aborter = new AbortController();
  const lib = T.lib;
  flight = { key: want.key, aborter };
  const res = await post(want.params, want.ask, aborter.signal);
  if (aborter.signal.aborted || left(lib)) return;
  flight = null;
  const got = kept(res);
  if (got.state === 'ok') answers.set(want.key, got);
  else if (got.state === 'silent') silent = want.ask;
  // A reply to an older search is dropped, and what waited for it is asked now. The search may have moved on while
  // the list for it is still on its way.
  if (wanted()?.key !== want.key) T.close = null;
  if (T.close?.key !== want.key) return sync();
  T.close = { key: want.key, ...got };
  arrive();
}

// hold: as in load(), and then only what the person did is worth asking for.
async function refresh(want, hold) {
  if (hold && !touched.size) return;
  const lib = T.lib;
  const mine = ++refreshes;
  const res = await post(want.params, want.ask);
  // One asked for earlier may come after a later one, and would bring back what has gone since.
  if (left(lib) || mine !== refreshes) return;
  // With no answer, what is kept stands, less what has gone.
  if (res.state !== 'ok') return prune(want.key, mine, hold);
  const got = kept(res);
  const had = standing(want.key);
  if (hold && had) got.documents = stay(had.documents, got.documents, isMine, isMine);
  answers.set(want.key, got);
  if (T.close?.key !== want.key || wanted()?.key !== want.key) return;
  const still = new Set(got.documents.concat(T.docs).map((d) => d.id));
  const gone = new Set(T.close.documents.map((d) => d.id).filter((id) => !still.has(id)));
  if (gone.has(T.current)) T.current = null;
  T.close = { key: want.key, ...got };
  arrive(gone);
}

// Words from an address are read once, for the text to send.
async function readAsk(want) {
  const aborter = new AbortController();
  const lib = T.lib;
  flight = { key: want.key, aborter };
  let data = null;
  try {
    const res = await fetch(`/api/search/read?${filterParams()}`, { signal: aborter.signal, credentials: 'same-origin', headers: { Accept: 'application/json', 'X-Requested-With': 'XMLHttpRequest' } });
    if (res.ok) data = await res.json();
  } catch { /* shown as no answer */ }
  if (aborter.signal.aborted || left(lib)) return;
  flight = null;
  if (wanted()?.key !== want.key) return sync();
  S.ask = data?.ask || '';
  if (!S.ask) S.near = false;
  else writeAddress();
  T.close = null;
  sync();
  // Rows already up stay as they are: what comes goes under them.
  if (!T.docs.length) show();
}

// gone: the documents that were up and are no longer.
function arrive(gone = new Set()) {
  // Not set up after all: nothing on the screen speaks of meaning.
  if (T.close.state === 'off') S.near = false;
  if (T.docs.length) {
    inPlace(gone, show);
    listed();
    say();
    return;
  }
  const nothing = T.close.state !== 'off' && !T.close.documents.length;
  if (nothing && S.near && fallBack()) return followFallback();
  const free = keyboardFree();
  inPlace(gone, show);
  drawBand();
  listed();
  say();
  follow(free);
}

// Whether the keyboard is where it may be moved from. The search box counts: typing there ends the wait (typed).
function keyboardFree() {
  const at = document.activeElement;
  return at === document.body || at === T.input || T.openEl.contains(at);
}

// Enter was pressed with nothing come yet: the keyboard goes to the first of it.
function follow(free) {
  const row = T.follow && free && T.openEl.querySelector('.l-card[data-id]');
  if (!row) return;
  T.follow = false;
  if (matchMedia('(hover: hover) and (pointer: fine)').matches) moveToFirst(row);
}

// The next reading's list may still be on its way.
async function followFallback() {
  const lib = T.lib;
  await T.listing;
  if (T.lib === lib) follow(keyboardFree());
}

// The documents close in meaning that are listed, under the words or alone. One that has the words is listed for them.
export const closeDocs = () => (S.q && T.close?.state === 'ok' ? T.close.documents.filter((d) => !T.docs.some((x) => x.id === d.id)) : []);
const waiting = () => T.close?.state === 'due' || T.close?.state === 'wait';

// What stands where no page has the words and meaning stands alone: {waiting, documents}, or null.
export function alone() {
  if (T.docs.length || !S.q || !T.close || !(waiting() || closeDocs().length)) return null;
  return { waiting: waiting(), documents: closeDocs() };
}

// The counts beside the list are those of what came close where it stands alone.
export const facets = () => (alone() && !alone().waiting && T.close.facets) || T.facets;
