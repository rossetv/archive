// Adding files: the picker, drops, sending them and following each until it is filed.
import { h } from './dom.js';
import { icon } from './icons.js';
import { api, session } from './api.js';
import { can, me, setMe } from './shell.js';
import { navigate, parse } from './router.js';
import { uncovered } from './steps.js';
import { leave, closeSheet } from './sheet.js';
import { announce, toast, clearToasts } from './toast.js';
import { drawTray, fold, progress, words, STATES } from './tray.js';
import { needsKey, openReview } from './review/pile.js';
import { setPlace } from './library/context.js';

// Carries what was added to the other tabs; a channel does not hear itself, so this tab is not told twice.
let channel;
export const otherTabs = () => (channel ??= window.BroadcastChannel && new BroadcastChannel('archive-added'));

let picker;

export function openPicker() {
  if (!picker) {
    // No capture attribute: phones offer the camera and the library, and nothing is forced.
    picker = h('input', {
      type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
      onchange: () => {
        const files = [...picker.files];
        picker.value = '';
        if (files.length) dispatchEvent(new CustomEvent('archive:upload', { detail: { files } }));
      },
    });
    document.body.appendChild(picker);
  }
  picker.click();
}

const sentence = (s) => s.charAt(0).toUpperCase() + s.slice(1);

// What the server takes in one file; a larger one is refused there.
const MAX_FILE = 100 * 1024 * 1024;
const LIMIT = '100 MB a file';
// Rounded up, so that a file just over never reads as the limit itself.
const size = (file) => `${(Math.ceil(file.size / 1048576 * 10) / 10).toFixed(1)} MB`;

// After these the next file would fail the same way, so the rest are not tried.
const stopsAll = (e) => !e.status || [401, 403, 429].includes(e.status) || e.status >= 500;

// A file moved, changed or deleted after it was picked fails to send just as a lost connection does.
const readable = (file) => file.slice(0, 1).arrayBuffer().then(() => true, () => false);
const UNREADABLE = 'Couldn’t be read: it was moved, changed or deleted. Pick it again.';

/* ---------- the files ---------- */

// Every file added here that the tray still shows. state: wait, send, read (sent, and being read), filed, needs (a
// look), added (sent by somebody who may not view), same (already in the archive), failed or skipped.
let rows = [];
// Goes up when the person leaves, so nothing started for them says or keeps anything afterwards.
let era = 0;
let sending = false;

const waiting = (r) => r.state === 'wait' || r.state === 'send';
const canRetry = (r) => r.state === 'failed' && r.retry;

// How many files are still on their way.
export const uploading = () => rows.filter(waiting).length;
// How many files failed or were cancelled and would be lost with the page.
export const unsent = () => rows.filter(canRetry).length;

// A file that can't be read while the page is going was cut off by that, not lost on the device.
let leaving = false;
const going = () => { leaving = true; };
addEventListener('pagehide', going);
// Someone pressing something is someone who stayed.
for (const type of ['pointerdown', 'keydown', 'pageshow']) addEventListener(type, () => { leaving = false; }, true);

const warnLeaving = (e) => { going(); e.preventDefault(); e.returnValue = ''; };

// Drops everything held for whoever was here: uploads under way, unsent files and messages.
export function forgetPerson() {
  era++;
  sending = false;
  const old = rows;
  rows = [];
  session.drop(KEPT);
  for (const r of old) r.abort?.abort();
  changed();
  clearToasts();
}

// Says why, and returns false, when files can't be sent right now.
function maySend() {
  if (can('upload')) return true;
  toast(me() ? 'You can’t add files' : 'Sign in to send these files', { kind: 'bad' });
  return false;
}

function retry(some) {
  if (!maySend()) return;
  for (const r of some) Object.assign(r, { state: 'wait', reason: '', retry: false });
  send();
}

function cancel(some) {
  for (const r of some.filter(waiting)) {
    r.abort?.abort();
    Object.assign(r, { state: 'failed', reason: 'Not sent: you cancelled it', retry: true });
  }
  changed();
}

function drop(some) {
  rows = rows.filter((r) => !some.includes(r));
  changed();
}

/* ---------- the tray ---------- */

// Whether the person asked, where the Library tells of the files itself, to see the tray all the same.
let asked = false;

export function openTray() {
  asked = true;
  changed();
  fold(true);
}

export const cancelUploads = () => cancel(rows);
export const retryUploads = () => retry(rows.filter(canRetry));
export const forgetRows = (some) => drop(some);
// Nothing to redraw with no files, and doing it anyway would drop what a reload kept before it is read.
export const redraw = () => { if (rows.length) changed(); };

const review = (d) => can('edit') && (can('manage_settings') || !needsKey(d));

function act(r) {
  if (waiting(r)) return { icon: 'close', name: `Cancel ${r.name}`, fn: () => cancel([r]) };
  if (canRetry(r)) return { label: 'Retry', name: `Retry ${r.name}`, fn: () => retry([r]) };
  if (r.lost && can('upload')) return { label: 'Add again', name: `Add ${r.name} again`, fn: openPicker };
  if (r.state === 'needs' && review(r)) return { label: 'Review', name: `Review ${r.title}`, href: `#/review/${r.id}`, fn: () => openReview(navigate, r.id) };
  if (['filed', 'needs', 'same'].includes(r.state) && can('view')) {
    const href = `#/doc/${r.id}`;
    return r.dropped ? { label: 'Open', name: 'Open the scan you have', href, fn: () => { drop([r]); navigate(href); } } : { label: 'Open', name: `Open ${r.title || r.name}`, href };
  }
  return null;
}

// What the one line offers for all the files together.
function main() {
  const going = rows.filter(waiting);
  const again = rows.filter(canRetry);
  if (going.length) return { label: 'Cancel', fn: () => cancel(going) };
  if (again.length) return { label: again.length === 1 ? 'Retry' : `Retry ${again.length} files`, fn: () => retry(again) };
  if (rows.length === 1) return act(rows[0]);
  return rows.every((r) => r.state === 'filed') && { label: 'Show', fn: showAdded };
}

function changed() {
  // Files on their way, or offered to be sent again, exist only in this page.
  if (rows.some((r) => waiting(r) || canRetry(r))) addEventListener('beforeunload', warnLeaving);
  else removeEventListener('beforeunload', warnLeaving);
  const busy = rows.some((r) => waiting(r) || (r.state === 'read' && !r.slow));
  if (!rows.length) asked = false;
  // The Library shows the files where they land, and says so by taking the event.
  const taken = !dispatchEvent(new CustomEvent('archive:rows', { cancelable: true, detail: { rows, asked } }));
  drawTray(taken && !asked ? [] : rows, { act, main: main(), dismiss: !busy && (() => drop(rows)), gone: () => drop(rows) });
  keep();
}

/* ---------- across a reload ---------- */

const KEPT = 'archive-tray';

function keep() {
  const left = rows.filter((r) => !['filed', 'added', 'same', 'skipped'].includes(r.state));
  if (!left.length) return session.drop(KEPT);
  // With the sign-in ended, what is kept stays for whoever it was to come back to.
  if (!me()) return;
  session.set(KEPT, JSON.stringify({ person: me().user.id, rows: left.map(({ id, name, title, state, cause, reason, retry: again, lost, cut }) => ({ id, name, title, state, cause, reason, retry: again, lost, cut })) }));
}

// The page that was reloaded took the files with it; what had been sent is still followed.
function restore() {
  if (!me() || rows.length) return;
  const { person, rows: left = [] } = JSON.parse(session.get(KEPT) || '{}');
  // Somebody else's names have no business staying in this tab.
  if (person !== me().user.id) return session.drop(KEPT);
  const unsentThen = (r) => waiting(r) || canRetry(r) || r.cut;
  rows = left.filter((r) => STATES.has(r.state)).map((r) => (unsentThen(r) ? { ...r, state: 'failed', retry: false, lost: true, reason: 'Not sent: the page was reloaded' } : r));
  changed();
  // What the reload lost is worth seeing without a press.
  if (rows.some((r) => r.lost)) fold(true);
  // The reload is a fresh look, also for those no longer asked about on their own.
  ask();
  follow();
}

/* ---------- what became of them ---------- */

// The one line, and for a single file that did not arrive the reason, which the line shows beside it.
function sayAll() {
  const [only] = rows;
  announce(rows.length === 1 && only.reason && ['failed', 'skipped'].includes(only.state) ? `${words(rows)}: ${only.reason}` : words(rows));
}

const turn = () => new Promise((resolve) => setTimeout(resolve));

// The Library with the latest additions first and no search or filter in the way, at its top.
export async function showAdded() {
  closeSheet();
  await uncovered();
  // What the closing sheet left unwritten is written first, or it would take the place of the new address. That
  // write waits one turn itself, which may have been asked for after this one, hence two.
  await turn();
  await turn();
  // At the top before leaving, so that no place further down is kept for the same address.
  scrollTo(0, 0);
  setPlace(null);
  if (parse().name !== 'library') return navigate('#/library?sort=added');
  const { open } = await import('./library/state.js');
  return open({ sort: 'added' });
}

// How often the server is asked while files are being read: often, as Activity does, and seldom once nothing has
// moved for long.
const SOON = 2000;
const OFTEN = 4000;
const LONG = 120_000;
const SELDOM = 30_000;
const LIST_WAIT = 3000;
// The newest the server is asked for; one further down is asked for by itself, a few at a time.
const NEWEST = 100;
const ALONE = 5;

// Somebody who can't see the Trash is not shown a paper Archive dropped, only, of their own, which scan it kept. That
// one is then told of as it is to whoever can see the Trash.
const one = (id) => api.get(`/api/documents/${id}`).catch(async (e) => {
  if (e.status !== 404) throw e;
  const { kept } = await api.get(`/api/documents/${id}/kept`);
  return kept ? { id, kept, in_trash: true, trash: { by_archive: true } } : { id, unseen: true };
});
// Without a scan to name, which may be gone or hidden from this person, it is a trashed paper like any other.
const droppedByArchive = (d) => d.trash?.by_archive && d.kept;

const stateOf = (d) => (d.status === 'processing' ? 'read' : d.status === 'needs' ? 'needs' : 'filed');
// Answered here or elsewhere: an Undo can put its question back.
const unsettled = (r) => r.state === 'needs' || r.answered;

let asking = false;
let askAgain = false;
// When a file being read last got further.
let movedAt = 0;

// Asks once what became of the files being read, and of those that need a look.
async function ask(answered) {
  const open = rows.filter((r) => r.state === 'read' || unsettled(r));
  if (!open.length || !can('view')) return;
  // An answer heard while the server is asked may not be in what it says; other news can wait.
  if (asking) {
    askAgain ||= Boolean(answered) && rows.some(unsettled);
    return;
  }
  asking = true;
  const mine = era;
  try {
    let docs = open.length === 1 ? [] : (await api.get(`/api/documents?sort=added&limit=${NEWEST}`)).documents;
    // The newest is read first, so of those too far down the last added are asked about, and those still being read
    // before those already answered.
    const far = open.filter((r) => !docs.some((d) => d.id === r.id)).sort((a, b) => (a.state === 'read') - (b.state === 'read')).slice(-ALONE);
    docs = docs.concat(await Promise.all(far.map((r) => one(r.id))));
    if (mine !== era) return;
    const found = open.map((r) => [r, docs.find((d) => d.id === r.id)]).filter(([, d]) => d);
    // Turned from waiting its turn to waiting for someone else, or back, with nothing else changed.
    const held = ([r, d]) => Boolean(d.waits) !== Boolean(r.waits);
    const news = found.filter(([r, d]) => d.in_trash || d.unseen || stateOf(d) !== r.state || Boolean(d.queued) !== Boolean(r.queued) || held([r, d]));
    // Said on the first answer too: a list may have been read while the paper still waited.
    const turned = found.filter(([r, d]) => d.status === 'processing' && r.queued !== Boolean(d.queued));
    for (const [r, d] of turned) r.queued = Boolean(d.queued);
    if (turned.length) dispatchEvent(new CustomEvent('archive:queued', { detail: turned.map(([, d]) => d) }));
    // A new step is movement too, though the tray says nothing of it.
    if (news.length || found.some(([r, d]) => d.step !== r.step)) {
      for (const [r, d] of found) r.step = d.step;
      movedAt = Date.now();
      const slow = rows.filter((r) => r.slow);
      for (const r of slow) r.slow = false;
      if (slow.length && !news.length) changed();
    }
    if (!news.length) return;
    // A paper that only begins to be read, or goes back to the queue, is not worth reading the Library again for.
    if (news.some(([r, d]) => d.in_trash || d.unseen || stateOf(d) !== r.state || held([r, d]))) {
      // The Library shows them first, so that the tray and the new rows come together.
      const shown = [];
      dispatchEvent(new CustomEvent('archive:filed', { detail: shown }));
      // A list that is slow to answer holds the tray only so long.
      await Promise.race([Promise.all(shown), new Promise((resolve) => setTimeout(resolve, LIST_WAIT))]);
      if (mine !== era) return;
    }
    // Nothing is followed once the last one was read, so one put back to be read starts it again.
    const back = news.some(([r, d]) => r.state !== 'read' && !d.in_trash && !d.unseen && stateOf(d) === 'read');
    for (const [r, d] of news) {
      // A scan Archive did not keep ends as a file that was already there, and leads to the one it kept.
      if (droppedByArchive(d)) Object.assign(r, { state: 'same', dropped: true, id: d.kept, doc: undefined, title: undefined, answered: false, queued: false, waits: false });
      else if (d.in_trash || (d.unseen && r.state === 'needs')) rows = rows.filter((other) => other !== r);
      // Filed where this person can't see it.
      else if (d.unseen) Object.assign(r, { state: 'added', answered: false });
      else Object.assign(r, { state: stateOf(d), doc: d, answered: r.answered || (r.state === 'needs' && stateOf(d) === 'filed'), title: d.title || r.name, cause: d.cause, queued: Boolean(d.queued), waits: Boolean(d.waits) });
    }
    changed();
    if (back) follow();
    if (rows.length && !rows.some((r) => waiting(r) || r.state === 'read')) sayAll();
  } catch { /* asked again later */ } finally {
    asking = false;
    if (askAgain) {
      askAgain = false;
      ask();
    }
  }
}

let following = 0;

// Asks again and again while files are being read, not while the tab is hidden. Once nothing has moved for long they
// are said to be still being read, which lets the tray be closed.
async function follow() {
  const mine = ++following;
  const reading = () => rows.filter((r) => r.state === 'read');
  const still = () => Date.now() - movedAt >= LONG;
  movedAt = Date.now();
  for (let gap = SOON; reading().length; gap = still() ? SELDOM : OFTEN) {
    await new Promise((resolve) => setTimeout(resolve, gap));
    if (document.hidden) await new Promise((resolve) => document.addEventListener('visibilitychange', resolve, { once: true }));
    if (mine !== following) return;
    await ask();
    const fresh = still() ? reading().filter((r) => !r.slow) : [];
    for (const r of fresh) r.slow = true;
    if (fresh.length) changed();
  }
}

function hearNews() {
  // An answer given anywhere has the app ask who is signed in again; with nothing held, a reload may have.
  addEventListener('archive:me', () => {
    if (!rows.length) restore();
    else if (rows.some(unsettled)) ask(true);
  });
  // An answer given in Review, or a page that has just asked the server itself.
  addEventListener('archive:uploaded', (e) => { if (!e.detail) ask(true); });
  // The badge changed, or Activity has just read what is being filed.
  for (const news of ['archive:count', 'archive:looked']) addEventListener(news, () => { if (rows.some((r) => r.slow)) ask(); });
  addEventListener('hashchange', () => { asked = false; fold(false); ask(); if (rows.length) changed(); });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) ask(); });
}

/* ---------- sending ---------- */

async function sendOne(row) {
  if (!await readable(row.file)) return Object.assign(row, { state: 'failed', reason: UNREADABLE, cut: leaving });
  if (row.state !== 'wait') return row;
  row.abort = new AbortController();
  Object.assign(row, { state: 'send', part: 0 });
  changed();
  try {
    const reply = await api.upload('/api/documents', [row.file], { signal: row.abort.signal, onProgress: (part) => { row.part = part; progress(rows); dispatchEvent(new Event('archive:progress')); } });
    const result = reply?.results?.[0];
    if (!result) throw new Error('The archive didn’t say what happened to this file.');
    if (result.error) return Object.assign(row, { state: 'failed', reason: sentence(result.error) });
    return Object.assign(row, { id: result.document_id, dropped: result.dropped, state: result.duplicate ? 'same' : can('view') ? 'read' : 'added' });
  } catch (e) {
    // Cancelled, which has said so already.
    if (e.name === 'AbortError') return row;
    const gone = !e.status && !await readable(row.file);
    row.state = 'failed';
    // The same file would be refused again, so it is not offered.
    if (e.status === 413) row.reason = `Too large (${size(row.file)}). ${sentence(e.message)}`;
    // WebKit fails the file being sent as the page goes, and calls it unreadable.
    else Object.assign(row, gone ? { reason: UNREADABLE, cut: leaving } : { reason: sentence(e.message), retry: true });
    if (!gone && stopsAll(e)) for (const r of rows) if (r.state === 'wait') Object.assign(r, { state: 'failed', reason: 'Not sent yet', retry: true });
    return row;
  }
}

// One file per request, so a cancel or a lost connection costs only the files not yet sent. `archive:uploaded` then
// tells the open screen to refresh.
async function send() {
  const starting = rows.filter((r) => r.state === 'wait' && !r.batch);
  for (const r of starting) r.batch = true;
  if (starting.length) announce(words(starting));
  changed();
  if (sending) return;
  sending = true;
  const mine = era;
  const sent = [];
  let followed = false;
  for (let row; (row = rows.find((r) => r.state === 'wait'));) {
    await sendOne(row);
    if (mine !== era) return;
    if (row.id) sent.push(row);
    // Followed from the first one being read: many files take a while to send.
    if (row.state === 'read' && !followed) {
      followed = true;
      follow();
    }
    changed();
  }
  sending = false;
  const failed = rows.some((r) => (r.batch || r.refused) && r.state === 'failed');
  for (const r of rows) r.batch = r.refused = false;
  // The reasons are worth seeing without a press, so they come first.
  if (failed) {
    rows.sort((a, b) => (b.state === 'failed') - (a.state === 'failed'));
    changed();
    fold(true);
  }
  sayAll();
  if (!sent.length) return;
  const added = sent.filter((r) => r.state !== 'same').map((r) => r.id);
  dispatchEvent(new CustomEvent('archive:uploaded', { detail: added }));
  if (added.length) otherTabs()?.postMessage(added);
  api.get('/api/me').then(setMe).catch(() => {});
  follow();
}

// Takes files from anywhere in the app. skipped lists what a dropped folder held that was not taken.
export function uploadFiles(files, skipped = []) {
  if (!can('upload') || !(files.length || skipped.length)) return;
  const fresh = files.map((file) => ({
    file, name: file.name, ...(file.size > MAX_FILE ? { state: 'failed', refused: true, reason: `Too large: ${size(file)}. The limit is ${LIMIT}.` } : { state: 'wait' }),
  }));
  // A file added again takes the place of the one that failed. Phones give every photo one name, so a file still
  // offered for Retry, perhaps the only copy, is replaced by itself alone.
  const replaces = (r) => files.some((f) => f.name === r.name && (!r.retry || (f.size === r.file.size && f.lastModified === r.file.lastModified)));
  // What is done has been said, unless the sending it belongs to is still going.
  rows = rows.filter((r) => (r.state === 'failed' ? !replaces(r) : ['wait', 'send', 'read', 'needs'].includes(r.state) || (sending && r.batch)))
    .concat(fresh, skipped.map((r) => ({ ...r, state: 'skipped' })));
  send();
}

const SUPPORTED = /\.(pdf|jpe?g|png|heic)$/i;

async function walk(entry, files, skipped, inFolder) {
  // Hidden files are the system's own, not something anyone meant to add.
  if (inFolder && entry.name.startsWith('.')) return;
  const skip = (why) => skipped.push({ name: entry.name, reason: `Skipped: ${why}` });
  try {
    if (entry.isDirectory) {
      const reader = entry.createReader();
      // A reader hands out a folder in batches, ending with an empty one.
      for (;;) {
        const batch = await new Promise((resolve, reject) => reader.readEntries(resolve, reject));
        if (!batch.length) break;
        for (const child of batch) await walk(child, files, skipped, true);
      }
    } else if (inFolder && !SUPPORTED.test(entry.name)) skip('not a PDF or photo');
    else files.push(await new Promise((resolve, reject) => entry.file(resolve, reject)));
  } catch {
    skip('it couldn’t be read');
  }
}

// Sends what was dropped, looking inside folders. The entries must be taken before the drop event ends.
export async function dropFiles(transfer) {
  const entries = [...transfer.items].map((i) => i.webkitGetAsEntry?.()).filter(Boolean);
  const loose = [...transfer.files];
  if (!entries.some((e) => e.isDirectory)) return uploadFiles(loose);
  const files = [];
  const skipped = [];
  for (const entry of entries) await walk(entry, files, skipped, false);
  if (!files.length && !skipped.length) toast('There are no files in that folder');
  return uploadFiles(files, skipped);
}

// A picture dragged within the page carries a file too, and is not one being added.
let dragging = false;
const dragOver = () => { dragging = false; };
function watchOwnDrags() {
  addEventListener('dragstart', (e) => {
    dragging = true;
    e.target.addEventListener('dragend', dragOver, { once: true });
    // A row redrawn during the drag may take its dragend with it: no pointer moves are reported until a drag is over.
    addEventListener('pointermove', dragOver, { once: true });
  });
}

const hasFiles = (e) => !dragging && e.dataTransfer && [...e.dataTransfer.types].includes('Files');

const TEXT_FIELD = 'textarea, [contenteditable]:not([contenteditable="false"]), input:not([type="checkbox"], [type="radio"], [type="button"])';

// Copied cells come as words and markup with a picture of them beside: the words are what was copied.
function isText(data) {
  if (!data.types.includes('text/plain') || !data.types.includes('text/html')) return false;
  // Copying a picture in Safari says both too, its markup holding only the picture.
  const { body } = new DOMParser().parseFromString(data.getData('text/html'), 'text/html');
  return Boolean(body.textContent.trim()) || !body.querySelector('img');
}

// A file aimed at a dialog is not aimed at the archive behind it.
const dialogOpen = () => Boolean(document.querySelector('.overlay'));

// The sign that a drop will be taken, up while files are held over the window.
function dropSign() {
  let depth = 0;
  let veil = null;
  const hide = () => { depth = 0; if (veil) leave(veil); veil = null; };
  addEventListener('dragenter', (e) => {
    if (!can('upload') || !hasFiles(e) || dialogOpen()) return;
    e.preventDefault();
    // Entering a child is reported before leaving its parent, so only a count says when the window is left.
    if (depth++ === 0) {
      const onDesk = parse().name === 'library';
      veil = h('div', { class: 'drop-veil' }, h('div', { class: 'card glass solid' }, icon('upload', 'xl'),
        h('h2', { class: 'title-2' }, onDesk ? 'Drop it on the desk' : 'Drop to add to Archive'), h('p', { class: 't2' }, onDesk ? 'Archive reads it and files it' : 'Each file is read and filed on its own.')));
      document.body.appendChild(veil);
    }
  });
  // Leaving for nowhere is leaving the window. An element redrawn under the pointer is entered and never left, so
  // the count alone can stay above zero.
  addEventListener('dragleave', (e) => { if (hasFiles(e) && (--depth <= 0 || !e.relatedTarget)) hide(); });
  addEventListener('keydown', (e) => { if (e.key === 'Escape') hide(); });
  for (const type of ['drop', 'hashchange', 'archive:signout']) addEventListener(type, hide);
}

// Takes files picked or dropped anywhere in the app.
export function listenForUploads() {
  addEventListener('archive:signout', forgetPerson);
  hearNews();
  addEventListener('archive:upload', (e) => uploadFiles([...((e.detail && e.detail.files) || [])]));
  watchOwnDrags();
  dropSign();
  // Taken even from someone who may not upload, or the browser would open the file in place of the app.
  addEventListener('dragover', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    if (dialogOpen()) e.dataTransfer.dropEffect = 'none';
  });
  addEventListener('drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    if (!dialogOpen()) dropFiles(e.dataTransfer);
  });
  addEventListener('paste', (e) => {
    const files = [...(e.clipboardData?.files ?? [])];
    if (!files.length || e.target.closest?.(TEXT_FIELD) || dialogOpen() || isText(e.clipboardData)) return;
    e.preventDefault();
    uploadFiles(files);
  });
}
