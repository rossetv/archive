// A document: its pages and text on the left, its details, note, tags and history on the right.
// The shared helpers at the top (dates, thumbnails, the passkey check) are also used by the activity and trash screens.
import { h, clear, mark } from './dom.js';
import { icon } from './icons.js';
import { api, passkey, session } from './api.js';
import { loadStyles } from './shell.js';

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

export function fmtDate(iso) {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(iso || '');
  return m ? `${Number(m[3])} ${MONTHS[Number(m[2]) - 1]} ${m[1]}` : '';
}

export function fmtSize(bytes) {
  return bytes >= 1048576 ? (bytes / 1048576).toFixed(1) + ' MB' : Math.max(1, Math.round(bytes / 1024)) + ' KB';
}

// A timestamp as a person says it: "just now", "5 min ago", "Today 09:12", "13 Dec, 18:20".
export function when(iso) {
  const t = new Date(iso);
  if (Number.isNaN(t.getTime())) return '';
  const mins = Math.round((Date.now() - t.getTime()) / 60000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins} min ago`;
  const hm = t.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  if (t.toDateString() === new Date().toDateString()) return 'Today ' + hm;
  return `${t.getDate()} ${MONTHS[t.getMonth()]}, ${hm}`;
}

export function viaText(v) {
  if (!v) return '';
  if (v.how === 'email') return `Email from ${v.from}`;
  if (v.how === 'upload') return `Uploaded by ${v.by}`;
  return `Claude, for ${v.for}`;
}

export const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];

// A document still being read has no step yet; that is the reading step.
export const stepLabel = (d) => STEPS[d.step ?? 1];

export function steps(n) {
  const at = Math.min(Math.max(n ?? 1, 0), STEPS.length - 1);
  return h('span', { class: 'steps', 'aria-label': `Step ${at + 1} of 4: ${STEPS[at]}` },
    STEPS.map((_, i) => h('i', { class: i < at ? 'done' : i === at ? 'now' : null })));
}

// Paper thumbnails are drawn in CSS by kind; the API sends no image.
export function thumb(d, extra) {
  const type = d.type && d.type.name;
  const kind = d.status === 'processing' ? 'processing'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(type) ? 't-bill'
        : ['ID', 'Certificate'].includes(type) ? 't-cert' : null;
  return h('span', { class: ['thumb', kind, extra], 'aria-hidden': 'true' });
}

export function addStylesheet(href) {
  loadStyles(href.slice('/css/'.length, -'.css'.length));
}

/* ---------- the passkey check before deleting for good ---------- */

async function passkeyGrant(action) {
  const begin = await api.post('/api/stepup/begin', { action });
  const credential = await passkey(begin.options);
  return (await api.post('/api/stepup/finish', { ceremony: begin.ceremony, credential })).token;
}

// The delete calls carry the step-up token in X-Archive-Stepup.
export const sendStepup = (method, path, token) => {
  const opts = { headers: { 'X-Archive-Stepup': token } };
  return method === 'DELETE' ? api.del(path, undefined, opts) : api.post(path, undefined, opts);
};

// Asks for a passkey, then runs run(token). Resolves true once run has finished, false if the person gave up.
export function confirmStepUp(ctx, { action, title, what, run }) {
  return new Promise((resolve) => {
    let ok = false;
    let shut = false;
    let sheet;
    const desc = h('p', { class: 'desc' }, 'This can’t be undone, and Claude can’t do it for you. Archive asks for your passkey to be sure it’s you.');
    const body = h('div', { class: 'panel-body' });
    const foot = h('div', { class: 'panel-foot' });
    const cancel = () => h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel');
    const waiting = (done, text, sub) => {
      clear(body).append(h('div', { class: 'passkey-wait', 'aria-live': 'polite' },
        h('div', { class: ['passkey-ring', done && 'ok'] }, done ? icon('check', 'xl') : h('span', { class: 'spinner big' })),
        h('strong', null, text), h('p', { class: 't2' }, sub)));
    };
    const ask = (problem) => {
      desc.hidden = false;
      clear(body).append(h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what)));
      if (problem) body.append(h('p', { class: 'step-error', role: 'alert' }, problem));
      clear(foot).append(cancel(), h('button', { type: 'button', class: 'btn danger', onclick: go }, icon('passkey', 's'), problem ? 'Try again' : 'Confirm with passkey'));
    };
    const addOne = () => {
      clear(body).append(h('div', { class: 'callout bad' }, icon('warning'), h('div', null, what)),
        h('p', { class: 'step-error', role: 'alert' }, 'Deleting for good takes a passkey, and you have none that works here. Add one under Your account, and you’ll be brought back.'));
      clear(foot).append(cancel(), h('a', { class: 'btn primary', href: '#/settings/account', onclick: () => session.set('archive-back', location.hash) }, 'Add a passkey'));
    };
    async function go() {
      desc.hidden = true;
      waiting(false, 'Waiting for your passkey', 'Use your fingerprint, face or security key when your device asks.');
      clear(foot).append(cancel());
      let token;
      try {
        token = await passkeyGrant(action);
      } catch (e) {
        // With no passkey to use, trying again cannot work.
        const usable = await api.get('/api/passkeys').then((r) => r.passkeys.some((k) => !k.other_address), () => true);
        return usable ? ask(e.message) : addOne();
      }
      // Cancelled while the passkey was being checked.
      if (shut) return;
      waiting(true, 'Confirmed', 'Deleting…');
      clear(foot);
      try {
        await run(token);
      } catch (e) {
        return ask(e.message);
      }
      ok = true;
      sheet.close();
    }
    const content = document.createDocumentFragment();
    content.append(
      h('div', { class: 'panel-head' }, h('h2', null, title),
        h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'))),
      desc, body, foot);
    sheet = ctx.sheet(content, { label: title, onClose: () => { shut = true; resolve(ok); } });
    ask();
  });
}

/* ---------- the screen ---------- */

const FIELD_LABEL = { date: 'Date', sender: 'Sender', type: 'Type', person: 'Person', collection: 'Collection' };
const KIND_ICON = { created: 'mail', reread: 'paragraph', reclassify: 'sparkle', edit: 'edit' };

let st = null;

export async function render(root, params, ctx) {
  addStylesheet('/css/document.css');
  const query = new URLSearchParams(location.hash.split('?')[1] || '');
  const q = query.get('q') || '';
  const page = Math.max(1, parseInt(query.get('page'), 10) || 1);
  st = { root, ctx, id: params.id, doc: null, mode: q ? 'text' : 'page', page, jump: page > 1 && q ? page : 0, q, editing: null, addingTag: false, pill: null, timer: null, observer: null };
  addEventListener('resize', placeBar);
  await load();
}

export function destroy() {
  if (!st) return;
  removeEventListener('resize', placeBar);
  clearTimeout(st.timer);
  if (st.observer) st.observer.disconnect();
  clear(st.ctx.barHost);
  document.title = 'Archive';
  st = null;
}

const url = (suffix = '') => `/api/documents/${encodeURIComponent(st.id)}${suffix}`;
const can = (action) => st.doc.actions.includes(action);

async function load() {
  const mine = st;
  let doc;
  try {
    doc = await mine.ctx.api.get(url());
  } catch (e) {
    if (st !== mine) return;
    return missing(e.status === 404 || e.status === 403 ? null : e.message);
  }
  if (st !== mine) return;
  st.doc = doc;
  st.page = Math.min(st.page, Math.max(1, doc.pages));
  draw();
  clearTimeout(st.timer);
  if (doc.status === 'processing') st.timer = setTimeout(load, 3000);
}

function missing(problem) {
  clear(st.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('document', 'xl'),
    h('h2', null, problem ? 'This document can’t be shown' : 'This document isn’t here'),
    h('p', null, problem || 'It may have moved to a collection you can’t see, or been deleted.'),
    h('div', { class: 'actions' }, h('a', { class: 'btn', href: '#/library' }, 'Back to Library')))));
  clear(st.ctx.barHost);
}

function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

async function patch(body) {
  setPill('saving');
  try {
    st.doc = await st.ctx.api.patch(url(), body);
    st.editing = null;
    st.addingTag = false;
    draw();
    setPill('saved');
    return true;
  } catch (e) {
    st.editing = null;
    st.addingTag = false;
    draw();
    fail(e);
    return false;
  }
}

function setPill(kind) {
  if (!st.pill) return;
  clear(st.pill).append(h('span', { class: ['pill', kind] }, h('span', { class: 'dot' }), kind === 'saving' ? 'Saving' : 'Saved'));
}

async function rerun(what, message) {
  try {
    st.doc = await st.ctx.api.post(url('/rerun'), { what });
    draw();
    st.ctx.toast(message + '…');
    clearTimeout(st.timer);
    st.timer = setTimeout(load, 3000);
  } catch (e) { fail(e); }
}

async function moveToTrash() {
  const { api, navigate, toast, refreshMe, can: allowed } = st.ctx;
  const id = st.id;
  try {
    await api.post(url('/trash'));
  } catch (e) { return fail(e); }
  navigate('#/library');
  refreshMe();
  const problem = (e) => toast(e.message || 'Something went wrong', { kind: 'bad' });
  toast('Moved to Trash. Deleted for good in 30 days.', {
    undo: allowed('restore')
      ? () => api.post(`/api/documents/${encodeURIComponent(id)}/restore`)
        .then(() => { navigate('#/doc/' + id); toast('Restored', { kind: 'ok' }); refreshMe(); }).catch(problem)
      : undefined,
  });
}

async function restore() {
  try {
    await st.ctx.api.post(url('/restore'));
    st.ctx.toast('Restored', { kind: 'ok' });
    st.ctx.refreshMe();
    await load();
  } catch (e) { fail(e); }
}

async function deleteForever() {
  const { ctx } = st;
  const d = st.doc;
  const path = url();
  const done = await confirmStepUp(ctx, {
    action: 'delete_forever:' + d.id,
    title: 'Delete 1 document for good?',
    what: `“${d.title || d.file}” and its history will be gone.`,
    run: (token) => sendStepup('DELETE', path, token),
  });
  if (done) {
    ctx.navigate('#/trash');
    ctx.toast('Deleted for good', { kind: 'ok' });
  }
}

async function noDate() {
  setPill('saving');
  try {
    await st.ctx.api.post(url('/no-date'));
    st.ctx.refreshMe();
    await load();
    setPill('saved');
  } catch (e) { fail(e); }
}

async function undo(entry) {
  setPill('saving');
  try {
    const doc = await st.ctx.api.post(`/api/history/${entry.id}/undo`);
    st.ctx.refreshMe();
    // No document back: the undo applied and it is no longer ours to see.
    if (!doc) { st.ctx.toast('Undone'); st.ctx.navigate('#/library'); return; }
    st.doc = doc;
    draw();
    setPill('saved');
  } catch (e) { fail(e); }
}

/* ---------- drawing ---------- */

function draw() {
  const { root, doc } = st;
  const y = scrollY;
  st.pill = h('span', { id: 'savepill' });
  if (st.observer) st.observer.disconnect();
  clear(root).append(h('div', { class: 'docframe' },
    h('div', { class: 'reader' }, reader(), strip()),
    h('aside', { class: 'doc-side', 'aria-label': 'Details' }, callout(), head(), details(), tags(), note(), historyList())));
  drawBar();
  document.title = (doc.title || doc.file) + ' · Archive';
  scrollTo(0, y);
}

function canEdit() { return can('edit') && st.doc.status !== 'processing'; }

function reader() {
  const d = st.doc;
  if (d.status === 'processing') {
    return h('div', { class: 'paper waiting' }, h('div', { class: 'passkey-wait' }, h('span', { class: 'spinner big' }), h('p', { class: 't2' }, stepLabel(d) + '…')));
  }
  if (st.mode === 'text') return textReader();
  const img = (n) => h('img', { src: `/api/documents/${d.id}/pages/${n}`, alt: `Page ${n} of ${d.pages}`, loading: 'lazy', decoding: 'async' });
  if (d.photo) return h('div', { class: 'photo-stage' }, img(1));
  return h('article', { class: 'paper scan', 'aria-label': `Page ${st.page} of ${d.pages}` }, img(st.page));
}

// Each page's text is fetched when it scrolls into view.
function textReader() {
  const d = st.doc;
  const blocks = Array.from({ length: Math.max(1, d.pages) }, (_, i) => {
    const body = h('span', { class: 'text-body t2' }, 'Loading…');
    return { n: i + 1, body, el: h('div', { class: 'text-page' }, h('span', { class: 'pb' }, `Page ${i + 1}`), body) };
  });
  const load = async (b) => {
    const mine = st;
    try {
      const t = await st.ctx.api.get(url(`/text?page=${b.n}${st.q ? '&q=' + encodeURIComponent(st.q) : ''}`));
      if (st !== mine) return;
      b.body.className = 'text-body';
      clear(b.body).append(...(t.text ? mark(t.text, t.ranges) : [h('span', { class: 't3' }, 'No text on this page')]));
    } catch (e) {
      if (st === mine) { b.body.className = 'text-body t2'; b.body.textContent = e.message; }
    }
  };
  if ('IntersectionObserver' in window) {
    st.observer = new IntersectionObserver((entries) => {
      for (const e of entries) {
        if (!e.isIntersecting) continue;
        st.observer.unobserve(e.target);
        load(blocks.find((b) => b.el === e.target));
      }
    }, { rootMargin: '400px' });
    blocks.forEach((b) => st.observer.observe(b.el));
  } else blocks.forEach(load);
  if (st.jump) {
    const target = blocks[st.jump - 1];
    st.jump = 0;
    if (target) requestAnimationFrame(() => target.el.scrollIntoView({ block: 'start' }));
  }
  return h('article', { class: 'paper text-mode', 'aria-label': 'Text of the document' }, blocks.map((b) => b.el));
}

function strip() {
  const d = st.doc;
  if (st.mode !== 'page' || d.pages < 2 || d.photo || d.status === 'processing') return null;
  return h('div', { class: 'pager-strip', role: 'group', 'aria-label': 'Pages' },
    Array.from({ length: d.pages }, (_, i) => h('button', {
      type: 'button', 'aria-current': String(st.page === i + 1), 'aria-label': `Page ${i + 1}`,
      onclick: () => { st.page = i + 1; draw(); },
    }, thumb(d), h('div', { class: 'pn' }, i + 1))));
}

function callout() {
  const d = st.doc;
  if (d.in_trash) {
    return h('div', { class: 'callout neutral', role: 'status' }, icon('trash'), h('div', null,
      h('strong', null, 'This document is in the Trash.'), ' Restore it to edit or open it from the library again.',
      h('div', { class: 'c-actions' },
        can('restore') && h('button', { type: 'button', class: 'btn primary small', onclick: restore }, icon('restore', 's'), 'Restore'),
        can('delete_forever') && h('button', { type: 'button', class: 'btn ghost small', onclick: deleteForever }, 'Delete forever…'))));
  }
  if (d.status === 'needs') {
    let fix;
    if (d.fix === 'date' && can('edit')) {
      const input = h('input', { class: 'field compact auto', type: 'date', 'aria-label': 'Date of the document' });
      fix = [input, h('button', { type: 'button', class: 'btn primary small', onclick: () => {
        if (!input.value) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
        patch({ date: input.value }).then(() => st && st.ctx.refreshMe());
      } }, 'Set date'), h('button', { type: 'button', class: 'btn small', onclick: noDate }, 'It has no date')];
    } else if (can('rerun')) {
      fix = h('button', { type: 'button', class: 'btn primary small', onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now');
    }
    // The collection picker cannot confirm the one already chosen, and is not offered to someone with only one.
    const keep = d.fix === 'collection' && can('edit') && ((st.ctx.me() || {}).collections || []).find((c) => c.id === d.collection.id);
    if (keep) {
      fix = [h('button', { type: 'button', class: 'btn primary small keep', onclick: () => patch({ collection: keep.id }).then((ok) => ok && st && st.ctx.refreshMe()) },
        icon('check', 's'), h('span', null, `Keep in ${keep.name}`)), can('rerun') && h('button', { type: 'button', class: 'btn small', onclick: () => rerun('retry', 'Trying again') }, icon('refresh', 's'), 'Retry now')];
    }
    return h('div', { class: 'callout', role: 'status' }, icon('warning'), h('div', null,
      h('strong', null, 'Needs a look.'), ' ' + (d.reason || ''), fix && h('div', { class: 'c-actions' }, fix)));
  }
  if (d.status === 'processing') {
    return h('div', { class: 'callout neutral', role: 'status' }, icon('clock'), h('div', null,
      h('strong', null, stepLabel(d) + '.'), ' Usually ready within a minute. You can leave this page.',
      h('div', { class: 'c-actions' }, steps(d.step))));
  }
  return null;
}

function head() {
  const d = st.doc;
  let title;
  if (canEdit()) {
    title = h('textarea', { class: 'doc-title', rows: '1', 'aria-label': 'Title' }, d.title || '');
    const fit = () => { title.style.height = 'auto'; title.style.height = title.scrollHeight + 'px'; };
    title.addEventListener('input', fit);
    title.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); title.blur(); } });
    title.addEventListener('change', () => { const v = title.value.trim(); if (v !== (d.title || '')) patch({ title: v }); });
    queueMicrotask(fit);
    requestAnimationFrame(fit);
  } else {
    title = h('h1', { class: 'doc-title readonly' }, d.title || d.file);
  }
  return h('div', { class: 'doc-head' }, title,
    h('div', { class: 'byline' }, h('span', null, (d.sender && d.sender.name) || 'Sender not known yet'), st.pill));
}

function shown(f) {
  const d = st.doc;
  if (f === 'date') return fmtDate(d.date);
  return (d[f] && d[f].name) || '';
}

function drow(f) {
  const editable = canEdit() && (f !== 'collection' || ((st.ctx.me() || {}).collections || []).length > 1);
  const v = shown(f);
  const label = FIELD_LABEL[f];
  let slot;
  if (editable && st.editing === f) slot = editor(f);
  else if (editable) {
    slot = h('button', { type: 'button', class: 'edit', 'aria-label': `${label}: ${v || 'unknown'}. Change`, onclick: () => { st.editing = f; draw(); focusEditor(); } },
      v || h('span', { class: 'none' }, 'Unknown'));
  } else slot = h('span', { class: 'ro' }, v || h('span', { class: 'none' }, 'Unknown'));
  return h('div', { class: 'drow' }, h('span', { class: 'k' }, label), h('span', { class: 'v' }, slot));
}

function focusEditor() {
  const el = st.root.querySelector('.drow .v input, .drow .v select');
  if (el) { el.focus(); if (el.showPicker && el.type === 'date') try { el.showPicker(); } catch { /* needs a gesture */ } }
}

function editor(f) {
  const d = st.doc;
  const cancel = () => { if (st.editing === f) { st.editing = null; draw(); } };
  if (f === 'date') {
    const input = h('input', { class: 'field compact', type: 'date', value: d.date || '', 'aria-label': 'Date' });
    input.addEventListener('change', () => patch({ date: input.value }));
    input.addEventListener('blur', () => setTimeout(cancel, 200));
    input.addEventListener('keydown', (e) => { if (e.key === 'Escape') cancel(); });
    return input;
  }
  if (f === 'collection') {
    const list = (st.ctx.me() || {}).collections || [];
    const sel = h('select', { class: 'field compact', 'aria-label': 'Collection' },
      list.map((c) => h('option', { value: c.id, selected: c.id === (d.collection && d.collection.id) }, c.name)));
    sel.addEventListener('change', () => {
      const to = list.find((c) => String(c.id) === sel.value);
      patch({ collection: Number(sel.value) }).then((ok) => ok && to && st.ctx.toast(`Moved to ${to.name}. Who can see it changed.`, { kind: 'ok' }));
    });
    sel.addEventListener('blur', () => setTimeout(cancel, 200));
    sel.addEventListener('keydown', (e) => { if (e.key === 'Escape') cancel(); });
    return sel;
  }
  return namePicker(f, shown(f), (ref) => patch({ [f]: ref }), cancel, FIELD_LABEL[f]);
}

// A text field that offers existing values of one kind as you type. onPick gets {id}, {name}, or {} to clear.
function namePicker(kind, current, onPick, onCancel, label) {
  const listId = 'values-' + kind;
  const list = h('datalist', { id: listId });
  const input = h('input', { class: 'field compact', list: listId, value: current, autocomplete: 'off', placeholder: 'Name', 'aria-label': label });
  let known = [];
  let timer;
  let done = false;
  const fill = async () => {
    try {
      const r = await st.ctx.api.get(`/api/values/${kind}?q=${encodeURIComponent(input.value.trim())}`);
      known = r.values || [];
      clear(list).append(...known.map((v) => h('option', { value: v.name })));
    } catch { /* suggestions are optional */ }
  };
  fill();
  input.addEventListener('input', () => { clearTimeout(timer); timer = setTimeout(fill, 150); });
  const commit = () => {
    if (done) return;
    done = true;
    const name = input.value.trim();
    if (name === current) return onCancel();
    if (!name) return onPick({});
    const hit = known.find((v) => v.name.toLowerCase() === name.toLowerCase());
    onPick(hit ? { id: hit.id } : { name });
  };
  input.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') { e.preventDefault(); commit(); }
    if (e.key === 'Escape') { done = true; onCancel(); }
  });
  input.addEventListener('change', commit);
  input.addEventListener('blur', () => setTimeout(commit, 200));
  return h('span', { class: 'picker' }, input, list);
}

function details() {
  const d = st.doc;
  return h('section', { 'aria-label': 'Details' }, h('div', null,
    drow('date'), drow('sender'), drow('type'), drow('person'), drow('collection'),
    h('div', { class: 'drow' }, h('span', { class: 'k' }, 'File'), h('span', { class: 'v ro' }, `${d.file} · ${fmtSize(d.size_bytes)} · ${d.pages} ${d.pages === 1 ? 'page' : 'pages'}`)),
    h('div', { class: 'drow' }, h('span', { class: 'k' }, 'Came in'), h('span', { class: 'v ro' }, viaText(d.via)))));
}

function tags() {
  const d = st.doc;
  const edit = canEdit();
  const chips = d.tags.map((t) => h('span', { class: ['chip', edit && 'has-x'] }, t.name,
    edit && h('button', { type: 'button', class: 'x', 'aria-label': `Remove tag ${t.name}`, onclick: () => patch({ remove_tags: [t.id] }) }, icon('close', 's'))));
  let add = null;
  if (edit && st.addingTag) {
    const stop = () => { st.addingTag = false; draw(); };
    const picker = namePicker('tag', '', (ref) => {
      const dup = d.tags.some((t) => t.id === ref.id || t.name.toLowerCase() === (ref.name || '').toLowerCase());
      if ((!ref.id && !ref.name) || dup) stop();
      else patch({ add_tags: [ref] });
    }, stop, 'New tag');
    add = h('span', { class: 'tag-add' }, picker);
    queueMicrotask(() => picker.querySelector('input').focus());
  } else if (edit) {
    add = h('button', { type: 'button', class: 'chip outline', onclick: () => { st.addingTag = true; draw(); } }, icon('plus', 's'), 'Add tag');
  }
  return h('section', null, h('h2', { class: 'section-h' }, 'Tags'),
    h('div', { class: 'tags-edit' }, chips, add, !edit && !d.tags.length && h('span', { class: 't3' }, 'No tags')));
}

function note() {
  const d = st.doc;
  if (!canEdit()) return h('section', null, h('h2', { class: 'section-h' }, 'Note'), h('p', { class: 't2' }, d.note || 'No note'));
  const area = h('textarea', { class: 'field', rows: '2', placeholder: 'Add a note for the household', 'aria-label': 'Note' }, d.note || '');
  area.addEventListener('change', () => { if (area.value !== (d.note || '')) patch({ note: area.value }); });
  return h('section', null, h('h2', { class: 'section-h' }, 'Note'), area);
}

function historyList() {
  const d = st.doc;
  const rows = d.history.map((e) => h('div', { class: ['ev', e.undone && 'undone'] },
    h('span', { class: ['mk', e.by_claude && 'claude'] }, icon(KIND_ICON[e.kind] || 'edit')),
    h('div', null, h('div', { class: 'what' }, e.what),
      h('div', { class: 'who' }, `${e.by_claude ? 'Claude for ' : ''}${e.who} · ${when(e.at)}`)),
    e.can_undo && !e.undone && can('edit')
      ? h('button', { type: 'button', class: 'btn ghost small', onclick: () => undo(e) }, icon('undo', 's'), 'Undo')
      : h('span')));
  return h('section', null,
    h('h2', { class: 'section-h' }, 'History ', h('span', { class: 'fn t3 count-note' }, `${d.history.length} ${d.history.length === 1 ? 'event' : 'events'}`)),
    h('div', { class: 'history' }, rows));
}

/* ---------- the floating bar ---------- */

function drawBar() {
  const { ctx, doc: d } = st;
  const paged = st.mode === 'page' && d.pages > 1 && !d.photo && d.status !== 'processing';
  const items = [];
  if (!d.in_trash) {
    if (can('rerun')) {
      items.push({ label: 'Re-read text', icon: 'paragraph', fn: () => rerun('text', 'Reading the text again') },
        { label: 'Classify again', icon: 'sparkle', fn: () => rerun('classify', 'Classifying again') });
    }
    if (can('trash')) items.push({ sep: true }, { label: 'Move to Trash', icon: 'trash', danger: true, fn: moveToTrash });
  } else {
    if (can('restore')) items.push({ label: 'Restore', icon: 'restore', fn: restore });
    if (can('delete_forever')) items.push({ label: 'Delete forever…', icon: 'trash', danger: true, fn: deleteForever });
  }
  const step = (by) => () => { st.page += by; draw(); };
  const bar = h('div', { class: 'bar glass fit doc', role: 'toolbar', 'aria-label': 'Document' },
    h('a', { class: 'tool', href: '#/library' }, icon('chevron-left'), h('span', { class: 'lbl' }, 'Library')), h('span', { class: 'sep' }),
    paged && h('span', { class: 'stepper-tools row-flex' },
      h('button', { type: 'button', class: 'tool', 'aria-label': 'Previous page', disabled: st.page <= 1, onclick: step(-1) }, icon('chevron-up', 's')),
      h('span', { class: 'count' }, `${st.page} of ${d.pages}`),
      h('button', { type: 'button', class: 'tool', 'aria-label': 'Next page', disabled: st.page >= d.pages, onclick: step(1) }, icon('chevron-down', 's')),
      h('span', { class: 'sep' })),
    d.status !== 'processing' && h('div', { class: 'seg', role: 'group', 'aria-label': 'Show' },
      ['page', 'text'].map((m) => h('button', { type: 'button', 'aria-pressed': String(st.mode === m), onclick: () => { st.mode = m; draw(); } },
        m === 'text' ? 'Text' : d.photo ? 'Photo' : 'Page'))),
    h('span', { class: 'sep' }),
    can('download') && h('a', { class: 'tool', href: url('/download'), download: '' }, icon('download', 's'), h('span', { class: 'lbl' }, 'Download')),
    items.length > 0 && h('button', { type: 'button', class: 'tool', 'aria-haspopup': 'menu', 'aria-expanded': 'false', 'aria-label': 'More actions', onclick: (e) => ctx.menu(e.currentTarget, items) }, icon('more')));
  clear(ctx.barHost).append(bar);
  placeBar();
}

// The bar stays inside the reader's column on wide screens.
function placeBar() {
  if (!st) return;
  const bar = st.ctx.barHost.querySelector('.bar');
  const col = st.root.querySelector('.reader');
  if (!bar) return;
  bar.classList.remove('tight');
  bar.style.removeProperty('left');
  bar.style.removeProperty('max-width');
  if (col && innerWidth >= 700) {
    const r = col.getBoundingClientRect();
    bar.style.left = r.left + r.width / 2 + 'px';
    bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
    if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
  }
}
