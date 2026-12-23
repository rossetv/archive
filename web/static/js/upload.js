// Adding files: the picker, drops, sending them and saying what became of each.
import { h } from './dom.js';
import { icon } from './icons.js';
import { api } from './api.js';
import { can, me, setMe } from './shell.js';
import { navigate } from './router.js';
import { uncovered } from './steps.js';
import { sheet, leave, closeSheet } from './sheet.js';
import { toast, clearToasts } from './toast.js';
import { getPlace, setPlace } from './library/context.js';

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

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
const sentence = (s) => s.charAt(0).toUpperCase() + s.slice(1);
const open = (id) => can('view') && { label: 'Open', fn: () => navigate(`#/doc/${id}`) };
const who = () => me()?.user?.email;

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

// Goes up when the person leaves, so nothing started for them says or keeps anything afterwards.
let era = 0;
const running = new Map(); // abort controller to the rows it sends
const lists = new Set();
const kept = new Set(); // files not sent, still offered to be sent again

let sending = 0;
const warnLeaving = (e) => { e.preventDefault(); e.returnValue = ''; };

// How many files are still on their way.
export const uploading = () => [...running.values()].flat().filter((r) => !r.sent && !r.reason).length;
// How many files failed or were cancelled and would be lost with the page.
export const unsent = () => kept.size + [...running.values()].flat().filter((r) => r.retry).length;
// Files on their way, or offered to be sent again, exist only in this page.
function holdPage(change = 0) {
  sending += change;
  if (sending || kept.size) addEventListener('beforeunload', warnLeaving);
  else removeEventListener('beforeunload', warnLeaving);
}
const keep = (files) => { files.forEach((f) => kept.add(f)); holdPage(); };
const letGo = (files) => { files.forEach((f) => kept.delete(f)); holdPage(); };

// Drops everything held for whoever was here: uploads under way, unsent files, lists and messages.
export function forgetPerson() {
  era++;
  kept.clear();
  for (const abort of running.keys()) abort.abort();
  holdPage(-sending);
  // Those still waiting first, or closing the open one would show the next.
  for (const list of [...lists].reverse()) list.close();
  clearToasts();
}

// Says why, and returns false, when files can't be sent right now.
function maySend(user) {
  if (who() === user && can('upload')) return true;
  toast(who() ? 'You can’t add files' : 'Sign in to send these files', { kind: 'bad' });
  return false;
}

// Lists what happened to each file. Files that could not be sent are kept until the person lets them go.
function report(rows, user) {
  if (who() && who() !== user) return;
  const mine = era;
  const again = rows.filter((r) => r.retry).map((r) => r.file);
  keep(again);
  const failed = rows.filter((r) => r.reason && !r.skipped);
  let box;
  let retried = false;
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, failed.length ? `${plural(failed.length, 'file wasn’t', 'files weren’t')} added` : 'Upload results'),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => box.close() }, icon('close'))),
    h('div', { class: 'panel-body' },
      again.length > 0 && h('p', { class: 't2' }, 'Keep this page open to try again: leaving it lets these files go.'),
      h('ul', { class: 'upload-report' }, [...rows].sort((a, b) => Boolean(b.reason) - Boolean(a.reason)).map((r) => h('li', { class: r.reason ? 'bad' : 'ok' },
        icon(r.reason ? 'warning' : 'check', 's'),
        h('div', null, h('div', { class: 't' }, r.name), h('div', { class: 'fn t2' }, r.reason || (r.duplicate ? 'Already in the archive' : 'Added'))),
        r.id && can('view') && h('a', { class: 'btn small', href: `#/doc/${r.id}`, 'aria-label': `Open ${r.name}` }, 'Open'))))),
    h('div', { class: 'panel-foot' },
      h('button', { type: 'button', class: ['btn', !again.length && 'primary'], onclick: () => box.close() }, again.length ? 'Close' : 'Done'),
      again.length > 0 && h('button', {
        type: 'button', class: 'btn primary', onclick: () => {
          if (!maySend(user)) return;
          retried = true;
          box.close();
          letGo(again);
          uploadFiles(again);
        },
      }, again.length === 1 ? 'Retry' : `Retry ${again.length} files`)));
  box = sheet(content, {
    label: 'Upload results',
    queue: true,
    onClose: () => {
      lists.delete(box);
      // A tap outside or a change of screen must not lose a photo that exists nowhere else.
      if (retried || !again.length || mine !== era) return;
      toast(`${plural(again.length, 'file wasn’t', 'files weren’t')} sent`, {
        kind: 'bad', sticky: true, dismiss: () => letGo(again), action: { label: 'Show', fn: () => report(rows, user) },
      });
    },
  });
  lists.add(box);
}

const turn = () => new Promise((resolve) => setTimeout(resolve));

// The Library with the latest additions first and no search or filter in the way, at its top, in the view last used.
async function showAdded() {
  const last = location.hash.startsWith('#/library') ? location.hash : getPlace()?.query;
  const hash = `#/library?sort=added${last?.includes('view=grid') ? '&view=grid' : ''}`;
  closeSheet();
  await uncovered();
  // What the closing sheet left unwritten is written first, or it would take the place of the new address. That
  // write waits one turn itself, which may have been asked for after this one, hence two.
  await turn();
  await turn();
  // At the top before leaving, so that no place further down is kept for the same address.
  scrollTo(0, 0);
  setPlace(null);
  navigate(hash);
}

const GAPS = [2000, 4000, 8000, 15000, 30000, 60000];
const LIST_WAIT = 3000;

// Says what the new documents were filed as. A few requests with growing gaps, none while the tab is hidden;
// those not seen filed by then are counted, and left for Activity to show.
async function watch(ids, user, said) {
  const waiting = new Set(ids);
  const reading = new Set();
  const done = [];
  for (const gap of GAPS) {
    await new Promise((resolve) => setTimeout(resolve, gap));
    if (document.hidden) await new Promise((resolve) => document.addEventListener('visibilitychange', resolve, { once: true }));
    if (who() !== user) return;
    let docs;
    try {
      docs = waiting.size === 1
        ? [await api.get(`/api/documents/${[...waiting][0]}`)]
        : (await api.get('/api/documents?sort=added&limit=100')).documents;
    } catch (e) {
      if (e.status === 404) reading.clear();
      continue;
    }
    // Only what this answer shows: a document moved to Trash or out of sight is not known to be read any more.
    reading.clear();
    for (const d of docs) {
      if (d.in_trash) waiting.delete(d.id);
      else if (d.status === 'processing') reading.add(d.id);
      else if (waiting.delete(d.id)) done.push(d);
    }
    if (!waiting.size) break;
  }
  if (who() !== user) return;
  if (!waiting.size && !done.length) return;
  if (done.length) {
    // The Library shows them first, so that the message and the new rows come together.
    const shown = [];
    dispatchEvent(new CustomEvent('archive:filed', { detail: shown }));
    // A list that is slow to answer holds the message only so long.
    await Promise.race([Promise.all(shown), new Promise((resolve) => setTimeout(resolve, LIST_WAIT))]);
    if (who() !== user) return;
  }
  // A message still up changes where it is, so that two are never read through each other.
  const say = (text, how) => (said?.shown() ? said.update({ kind: '', ...how, text }) : toast(text, how));
  const needs = done.filter((d) => d.status === 'needs');
  const looks = needs.length && `${needs.length} ${needs.length === 1 ? 'needs' : 'need'} a look`;
  if (waiting.size) {
    // One beyond the newest listed, or out of this person's sight, may well have been filed.
    const left = [...waiting].every((id) => reading.has(id)) ? 'still being read' : 'not confirmed yet';
    const filed = done.length - needs.length;
    const parts = [filed && `${filed} filed`, looks, `${waiting.size} ${done.length ? '' : waiting.size === 1 ? 'document ' : ''}${left}`];
    say(parts.filter(Boolean).join(', '), { action: { label: 'Activity', fn: () => navigate('#/activity') } });
    return;
  }
  if (done.length === 1) {
    const [d] = done;
    const title = d.title || d.file;
    say(needs.length ? `${title} needs a look` : `Filed: ${title}`, { kind: needs.length ? '' : 'ok', action: open(d.id) });
    return;
  }
  const text = needs.length
    ? `${done.length - needs.length} filed, ${looks}`
    : `${done.length} documents filed`;
  say(text, {
    kind: needs.length ? '' : 'ok',
    action: needs.length === 1 ? open(needs[0].id) : { label: 'Show', fn: showAdded },
  });
}

// Sends one file per request, filling in each row, so a cancel or a lost connection costs only the files not yet sent.
async function send(rows, signal, message) {
  const total = rows.reduce((n, r) => n + r.file.size, 0) || 1;
  let before = 0;
  for (const [i, row] of rows.entries()) {
    if (!await readable(row.file)) {
      row.reason = UNREADABLE;
      before += row.file.size;
      continue;
    }
    if (signal.aborted) return;
    try {
      const reply = await api.upload('/api/documents', [row.file], {
        signal,
        onProgress: (part) => {
          if (i === rows.length - 1 && part >= 1) message.update({ text: 'Filing…', progress: null, action: null });
          else message.update({ progress: (before + part * row.file.size) / total });
        },
      });
      const result = reply?.results?.[0];
      if (!result) throw new Error('The archive didn’t say what happened to this file.');
      if (result.error) row.reason = sentence(result.error);
      else Object.assign(row, { id: result.document_id, duplicate: Boolean(result.duplicate), sent: true });
    } catch (e) {
      if (e.name === 'AbortError') return;
      const gone = !e.status && !await readable(row.file);
      // The same file would be refused again, so it is not offered.
      if (e.status === 413) row.reason = `Too large (${size(row.file)}). ${sentence(e.message)}`;
      else Object.assign(row, gone ? { reason: UNREADABLE } : { reason: sentence(e.message), retry: true });
      if (!gone && stopsAll(e)) {
        for (const rest of rows.slice(i + 1)) Object.assign(rest, { reason: 'Not sent yet', retry: true });
        return;
      }
    }
    before += row.file.size;
  }
}

// Sends files from anywhere in the app; `archive:uploaded` then tells the open screen to refresh.
// skipped lists what a dropped folder held that was not taken.
export async function uploadFiles(files, skipped = []) {
  if (!can('upload') || !(files.length || skipped.length)) return;
  const user = who();
  const mine = era;
  const rows = files.map((file) => ({ file, name: file.name, reason: file.size > MAX_FILE ? `Too large: ${size(file)}. The limit is ${LIMIT}.` : '' }));
  const sendable = rows.filter((r) => !r.reason);
  // The results come only once the others are sent; these are said before that.
  const big = rows.filter((r) => r.reason);
  if (big.length && sendable.length) toast(`Too large to add (the limit is ${LIMIT}): ${big.map((r) => `${r.name}, ${size(r.file)}`).join('; ')}`, { kind: 'bad' });
  const abort = new AbortController();
  if (sendable.length) {
    const label = sendable.length === 1 ? `Uploading ${sendable[0].name}…` : `Uploading ${sendable.length} files…`;
    const message = toast(label, { sticky: true, progress: 0, action: { label: 'Cancel', fn: () => abort.abort() } });
    holdPage(1);
    running.set(abort, sendable);
    try {
      await send(sendable, abort.signal, message);
    } finally {
      running.delete(abort);
      if (mine === era) holdPage(-1);
      message.close();
    }
  }
  if (mine !== era) return;
  const sent = rows.filter((r) => r.sent);
  const added = sent.filter((r) => !r.duplicate);
  if (sent.length) {
    dispatchEvent(new CustomEvent('archive:uploaded', { detail: added.map((r) => r.id) }));
    if (added.length) otherTabs()?.postMessage(added.map((r) => r.id));
    api.get('/api/me').then(setMe).catch(() => {});
  }
  // A plain message, which then changes to say what was filed.
  let said;
  const all = rows.concat(skipped);
  const unfinished = abort.signal.aborted ? sendable.filter((r) => !r.sent && !r.reason) : [];
  if (abort.signal.aborted && !all.some((r) => r.reason)) {
    const rest = unfinished.map((r) => r.file);
    keep(rest);
    toast(sent.length ? `Upload cancelled. ${sent.length} of ${files.length} files were sent` : 'Upload cancelled', {
      sticky: true, dismiss: () => letGo(rest),
      // A refusal is a bad message, which keeps this one and with it the files.
      action: { label: 'Retry', fn: () => { if (maySend(user)) { letGo(rest); uploadFiles(rest); } } },
    });
  } else if (abort.signal.aborted || rows.some((r) => r.reason)) {
    for (const r of unfinished) Object.assign(r, { reason: 'Not sent: the upload was cancelled', retry: true });
    report(all, user);
  } else if (all.length === 1 && sent.length) {
    const [r] = sent;
    toast(r.duplicate ? `${r.name} is already in the archive` : `${r.name} added`, { kind: r.duplicate ? '' : 'ok', action: open(r.id) });
  } else {
    const dupes = sent.length - added.length;
    const out = [
      added.length && `${plural(added.length, 'file', 'files')} added`,
      dupes && `${dupes} already in the archive`,
      skipped.length && `${skipped.length} skipped`,
    ].filter(Boolean);
    const more = Boolean(dupes || skipped.length);
    // What was left out stays until it is dismissed, so news of the filing cannot take its place.
    const message = toast(out.join(', ') || 'Nothing was added', {
      kind: added.length ? 'ok' : '',
      ...(more && { sticky: true, dismiss: () => {}, action: { label: 'Details', fn: () => report(all, user) } }),
    });
    if (!more) said = message;
  }
  // What became of them can be neither asked nor shown without View.
  if (added.length && can('view')) watch(added.map((r) => r.id), user, said);
}

const SUPPORTED = /\.(pdf|jpe?g|png|heic)$/i;

async function walk(entry, files, skipped, inFolder) {
  // Hidden files are the system's own, not something anyone meant to add.
  if (inFolder && entry.name.startsWith('.')) return;
  const skip = (why) => skipped.push({ name: entry.name, reason: `Skipped: ${why}`, skipped: true });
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
      veil = h('div', { class: 'drop-veil' }, h('div', { class: 'card glass solid' }, icon('upload', 'xl'),
        h('h2', { class: 'title-2' }, 'Drop to add to Archive'), h('p', { class: 't2' }, 'Each file is read and filed on its own.')));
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
