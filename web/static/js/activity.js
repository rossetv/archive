// What is arriving, what needs a person, mail held for an admin, and what came in lately.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { addStylesheet, fmtDate, stepLabel, steps, thumb, viaText, when } from './document.js';

let st = null;

const reload = () => { if (st) load(); };

export async function render(root, params, ctx) {
  addStylesheet('/css/activity.css');
  st = { root, ctx, data: null, timer: null };
  addEventListener('archive:uploaded', reload);
  await load();
}

export function destroy() {
  removeEventListener('archive:uploaded', reload);
  if (st) clearTimeout(st.timer);
  st = null;
}

async function load() {
  const mine = st;
  let data;
  try {
    data = await mine.ctx.api.get('/api/activity');
  } catch (e) {
    if (st !== mine) return;
    clear(mine.root).append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('warning', 'xl'),
      h('h2', null, 'Activity can’t be shown'), h('p', null, e.message),
      h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn', onclick: load }, 'Try again')))));
    return;
  }
  if (st !== mine) return;
  st.data = data;
  st.ctx.setActivityCount(data.processing_total + data.needs_look_total + data.held.length);
  draw();
  clearTimeout(st.timer);
  if (data.processing.length) st.timer = setTimeout(load, 4000);
}

function fail(e) {
  st.ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
}

async function act(promise, message) {
  try {
    await promise;
    if (message) st.ctx.toast(message, { kind: 'ok' });
    await load();
  } catch (e) { fail(e); }
}

function upload() {
  const input = h('input', {
    type: 'file', multiple: true, hidden: true, accept: 'application/pdf,image/jpeg,image/png,image/heic,.heic',
    onchange: () => {
      const files = [...input.files];
      input.remove();
      if (files.length) dispatchEvent(new CustomEvent('archive:upload', { detail: { files } }));
    },
  });
  document.body.append(input);
  input.click();
}

function draw() {
  const { ctx, data } = st;
  const sections = [
    health(),
    needsLook(),
    arriving(),
    ctx.isAdmin() && held(),
    h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Recently added'),
      data.recent.length ? h('div', null, data.recent.map(recentRow)) : h('p', { class: 't2' }, 'Nothing has been filed yet.')),
  ];
  clear(st.root).append(h('div', { class: 'column wide' },
    h('div', { class: 'page-head' },
      h('div', null, h('h1', { class: 'title-1' }, 'Activity'), h('p', { class: 'sub' }, 'What’s arriving, what needs you, and what came in lately')),
      ctx.can('upload') && h('button', { type: 'button', class: 'btn primary', onclick: upload }, icon('upload', 's'), 'Upload')),
    sections));
}

const count = (text) => h('span', { class: 'fn t3 count-note' }, text);

// Where each part's own page is, and what the person can do from here.
const PART_PAGE = { mail: ['#/settings/email', 'Open email settings'], ai_anthropic: ['#/settings/ai', 'Open AI settings'], ai_openai: ['#/settings/ai', 'Open AI settings'], connector: ['#/settings/claude', 'Open Claude settings'], signin: ['#/settings/signin', 'Open sign-in settings'] };

function health() {
  const bad = st.data.warnings.filter((w) => w.state === 'bad');
  if (!bad.length) return null;
  return h('div', { class: 'sect' }, bad.map((w) => {
    const [href, label] = PART_PAGE[w.key] || [w.link || '#/settings', 'Open settings'];
    // A missing password is not helped by trying again; the person has to enter it.
    const needsPassword = w.fault === 'needs_password';
    return h('div', { class: 'callout bad', role: 'alert' }, icon('warning'), h('div', null,
      h('strong', null, w.summary || w.title),
      needsPassword
        ? h('p', { class: 'fn t2' }, 'Enter it in ', h('a', { href }, 'Settings, Email inbox'), '. Nothing is lost; mail will be read once it connects.')
        : w.explain && h('p', { class: 'fn t2' }, w.explain),
      h('div', { class: 'c-actions' },
        h('a', { class: 'btn small', href }, label),
        w.key === 'mail' && !needsPassword && h('button', { type: 'button', class: 'btn small', onclick: () => act(st.ctx.api.post('/api/settings/mail/poll'), 'Checking the inbox now') }, 'Try again now'))));
  }));
}

function needsLook() {
  const rows = st.data.needs_look;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Needs a look ', count(st.data.needs_look_total || 'Nothing waiting')),
    rows.length ? h('div', { class: 'card list-card' }, rows.map(needsRow)) : h('p', { class: 't2' }, 'Everything has been filed.'),
    st.data.needs_look_total > rows.length && h('p', { class: 't2' }, h('a', {
      href: '#/library',
      onclick: (e) => { e.preventDefault(); import('./library.js').then((lib) => { lib.showNeedsLook(); st.ctx.navigate('#/library'); }); },
    }, `Show all ${st.data.needs_look_total} in the Library`)));
}

function needsRow(d) {
  const name = d.title || d.file;
  let fix;
  if (!st.ctx.can('edit')) fix = null;
  else if (d.fix === 'date') {
    const input = h('input', { class: 'field compact auto', type: 'date', 'aria-label': `Date for ${name}` });
    fix = [input, h('button', { type: 'button', class: 'btn primary small', onclick: () => {
      if (!input.value) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
      act(st.ctx.api.patch(`/api/documents/${d.id}`, { date: input.value }), `Filed under ${fmtDate(input.value)}`);
    } }, 'Set date'),
    h('button', { type: 'button', class: 'btn small', onclick: () => act(st.ctx.api.post(`/api/documents/${d.id}/no-date`), 'Filed without a date') }, 'It has no date')];
  } else if (d.fix === 'retry') {
    fix = h('button', { type: 'button', class: 'btn primary small', onclick: () => act(st.ctx.api.post(`/api/documents/${d.id}/rerun`, { what: 'retry' }), 'Trying again') }, icon('refresh', 's'), 'Retry');
  } else fix = h('a', { class: 'btn primary small', href: '#/doc/' + d.id }, 'Open');
  return h('div', { class: 'li col' }, thumb(d), h('div', { class: 'grow' },
    h('a', { class: 't', href: '#/doc/' + d.id }, name),
    h('div', { class: 's' }, icon('warning', 's'), ' ' + (d.reason || ''))),
  h('div', { class: 'acts' }, fix));
}

function arriving() {
  const rows = st.data.processing;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Arriving ', count(st.data.processing_total || 'Nothing in progress')),
    rows.length > 0 && h('div', { class: 'card list-card' }, rows.map((d) => h('div', { class: 'li col' }, thumb(d), h('div', { class: 'grow' },
      h('div', { class: 't mono' }, d.file), h('div', { class: 's' }, `${viaText(d.via)} · ${when(d.added_at)}`)),
    h('div', { class: 'acts arriving-state' }, h('span', { class: 'fn t2' }, stepLabel(d)), steps(d.step))))));
}

function held() {
  const rows = st.data.held;
  return h('section', { class: 'sect' }, h('h2', { class: 'section-h' }, 'Held mail ', count(rows.length ? 'From senders not on the allow-list' : 'None')),
    rows.length > 0 && h('div', { class: 'card list-card' }, rows.map((m) => h('div', { class: 'li col' },
      h('span', { class: 'avatar small' }, icon('mail', 's')),
      h('div', { class: 'grow' }, h('div', { class: 't' }, m.subject),
        h('div', { class: 's' }, `${m.from} · ${m.files} ${m.files === 1 ? 'attachment' : 'attachments'} · ${when(m.received_at)}`)),
      h('div', { class: 'acts' },
        h('button', { type: 'button', class: 'btn small', onclick: () => holdSheet(m, true) }, 'Allow sender…'),
        h('button', { type: 'button', class: 'btn small', onclick: () => holdSheet(m, false) }, 'File once'),
        h('button', { type: 'button', class: 'btn ghost small', onclick: () => act(st.ctx.api.post(`/api/held/${m.id}/drop`), 'Message dropped') }, 'Drop'))))),
    rows.length > 0 && h('p', { class: 'hint held-hint' }, 'Held mail is not read by the AI until you file it.'));
}

// The user list needs a permission an admin may lack; then the admin can only file as themselves.
async function people() {
  try {
    return (await st.ctx.api.get('/api/users')).users.filter((u) => !u.invited);
  } catch {
    const u = st.ctx.me().user;
    return [{ id: u.id, name: u.name }];
  }
}

// allow: add the sender to the allow-list as well as filing the message; otherwise file it just this once.
async function holdSheet(m, allow) {
  const { ctx } = st;
  const users = await people();
  if (!st) return;
  const select = h('select', { class: 'field', 'aria-label': 'File as' }, users.map((u) => h('option', { value: u.id }, u.name)));
  const attach = `${m.files} ${m.files === 1 ? 'attachment' : 'attachments'}`;
  let sheet;
  const go = h('button', { type: 'button', class: 'btn primary', onclick: () => {
    sheet.close();
    act(ctx.api.post(`/api/held/${m.id}/${allow ? 'allow' : 'accept'}`, { user_id: Number(select.value) }),
      allow ? `${m.from} allowed, ${attach} sent for filing` : `${attach} sent for filing`);
  } }, allow ? 'Allow and file' : 'File once');
  const heading = allow ? 'Allow this sender?' : 'File this mail once?';
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'panel-head' }, h('h2', null, heading),
      h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => sheet.close() }, icon('close'))),
    h('p', { class: 'desc' }, allow
      ? `Mail from ${m.from} is filed with the permissions of the person you choose, and later mail from them is filed the same way.`
      : `Mail from ${m.from} is filed with the permissions of the person you choose. The sender stays off the allow-list.`),
    h('div', { class: 'panel-body' }, h('label', null, h('span', { class: 'label' }, 'File as'), select)),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => sheet.close() }, 'Cancel'), go));
  sheet = ctx.sheet(content, { label: heading });
}

function recentRow(d) {
  const meta = [d.sender && d.sender.name, d.person && d.person.name !== 'Household' && d.person.name].filter(Boolean);
  return h('a', { class: 'entry', href: '#/doc/' + d.id, 'aria-label': d.title || d.file },
    h('span', { class: 'thumbwrap' }, thumb(d)),
    h('span', { class: 'text' },
      h('span', { class: ['ttl', !d.title && 'untitled'] }, d.title || d.file),
      h('span', { class: 'meta' }, meta.flatMap((m, i) => (i ? [h('span', { class: 'sep' }, '·'), h('span', null, m)] : [h('span', null, m)])))),
    h('span', { class: 'side' },
      h('span', { class: 'date' }, d.date ? fmtDate(d.date) : h('span', { class: 't3' }, 'No date')),
      h('span', { class: 'kind' }, (d.type && d.type.name) || '')));
}
