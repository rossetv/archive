// Adding files: the picker, drops, sending them and the report of what was refused.
import { h } from './dom.js';
import { icon } from './icons.js';
import { api } from './api.js';
import { can, setMe } from './shell.js';
import { sheet } from './sheet.js';
import { toast, dismissToast } from './toast.js';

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
const BIG_BATCH = 5 * 1024 * 1024;

// Lists which files went in and which were refused. Files the server stopped before reaching have no result.
function uploadReport(files, results, stopped) {
  const rows = files.map((f, i) => {
    const r = results[i];
    if (!r) return { name: f.name, ok: false, text: stopped ? `Not sent: ${stopped.replace(/[.!]+$/, '')}` : 'Not sent: the upload stopped before this file' };
    if (r.error) return { name: r.name, ok: false, text: r.error };
    return { name: r.name, ok: true, text: r.duplicate ? 'Already in the archive' : 'Added' };
  });
  const bad = rows.filter((r) => !r.ok);
  rows.sort((a, b) => a.ok - b.ok);
  dismissToast();
  let box;
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, 'Some files weren’t added'),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => box.close() }, icon('close'))),
    h('div', { class: 'panel-body' }, bad.length > 0 && h('p', { class: 'strong' }, `${bad.length} not sent`), h('ul', { class: 'upload-report' }, rows.map((r) => h('li', { class: r.ok ? 'ok' : 'bad' },
      icon(r.ok ? 'check' : 'warning', 's'), h('div', null, h('div', { class: 't' }, r.name), h('div', { class: 'fn t2' }, r.text)))))),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn primary', onclick: () => box.close() }, 'Done')));
  box = sheet(content, { label: 'Upload results' });
}

// What the server takes in one file and in one request; larger files and longer lists are refused there.
const MAX_FILE = 100 * 1024 * 1024;
const MAX_BATCH = 50;

// Sends files from anywhere in the app. As soon as a request returns, `archive:uploaded` tells the open screen to refresh.
export async function uploadFiles(files) {
  if (!can('upload') || !files.length) return;
  const label = files.length === 1 ? `Uploading ${files[0].name}…` : `Uploading ${files.length} files…`;
  const big = files.length > 3 || files.reduce((n, f) => n + f.size, 0) > BIG_BATCH;
  toast(label, { sticky: big });
  // results lines up with files: a missing entry means the file was not sent.
  const results = new Array(files.length);
  const sendable = [];
  files.forEach((f, i) => {
    if (f.size > MAX_FILE) results[i] = { name: f.name, error: 'Too large: files over 100 MB can’t be added' };
    else sendable.push(i);
  });
  const batches = [];
  for (let i = 0; i < sendable.length; i += MAX_BATCH) batches.push(sendable.slice(i, i + MAX_BATCH));
  let shownPct = -1;
  let failure = null;
  let sent = false;
  for (const [n, batch] of batches.entries()) {
    const progress = big ? (frac) => {
      const pct = Math.floor(((n + frac) / batches.length) * 100);
      if (pct === shownPct || (pct < 100 && pct - shownPct < 5)) return;
      shownPct = pct;
      toast(pct >= 100 ? 'Filing…' : `${label.slice(0, -1)} ${pct}%`, { sticky: true });
    } : undefined;
    try {
      const reply = await api.upload('/api/documents', batch.map((i) => files[i]), progress);
      sent = true;
      (reply && reply.results || []).forEach((r, k) => { if (k < batch.length) results[batch[k]] = r; });
    } catch (e) {
      failure = e;
      break;
    }
  }
  if (failure && !sent) {
    toast(failure.message, { kind: 'bad' });
    if (!results.some(Boolean)) return;
  }
  if (sent) {
    dispatchEvent(new CustomEvent('archive:uploaded'));
    api.get('/api/me').then(setMe).catch(() => {});
  }
  const done = [...results].filter(Boolean);
  const added = done.filter((r) => r.document_id && !r.duplicate).length;
  const dupes = done.filter((r) => r.duplicate).length;
  if (failure || done.length < files.length || done.some((r) => r.error)) {
    uploadReport(files, results, failure && failure.message);
    return;
  }
  const out = [];
  if (added) out.push(`${plural(added, 'file', 'files')} added`);
  if (dupes) out.push(`${dupes} already in the archive`);
  toast(out.join(', ') || 'Nothing was added', { kind: added ? 'ok' : '' });
}

const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes('Files');

// Takes files picked or dropped anywhere; the library handles its own drops.
export function listenForUploads(routeName) {
  addEventListener('archive:upload', (e) => uploadFiles([...((e.detail && e.detail.files) || [])]));
  addEventListener('dragover', (e) => { if (routeName() !== 'library' && hasFiles(e)) e.preventDefault(); });
  addEventListener('drop', (e) => {
    if (routeName() === 'library' || !hasFiles(e)) return;
    e.preventDefault();
    uploadFiles([...e.dataTransfer.files]);
  });
}
