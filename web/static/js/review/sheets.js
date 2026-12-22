// The sheets over the review: adding the missing AI key, and the details of the document.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, viaText } from '../common.js';
import { longDate, plural } from './step.js';

const sheetHead = (title, close) => h('div', { class: 'panel-head' }, h('h2', null, title),
  h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close')));

// Asked here, so that nobody has to leave to put it right.
export async function addKey(ctx, waitingCount, onWorks) {
  const asked = location.hash;
  let s;
  try {
    s = await ctx.api.get('/api/settings/ai');
  } catch (e) { ctx.toast(e.message, { kind: 'bad' }); return; }
  if (location.hash !== asked) return;
  // With no model chosen a key alone would read nothing.
  if (!s.read.model || !s.classify.model) { ctx.navigate('#/settings/ai'); return; }
  const provider = s.classify.provider;
  const label = provider === 'openai' ? 'OpenAI' : 'Anthropic';
  const title = `${s[provider + '_key'].set ? 'Replace' : 'Add'} the ${label} key`;
  const input = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', spellcheck: 'false' });
  const problem = h('p', { class: 'hint rv-problem', role: 'alert' });
  let box;
  const save = h('button', { type: 'button', class: 'btn primary', onclick: async () => {
    const key = input.value.trim();
    if (!key) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
    if (save.disabled) return;
    save.disabled = true;
    problem.textContent = '';
    try {
      await ctx.api.put('/api/settings/ai', { [provider + '_key']: key });
      const test = await ctx.api.post('/api/settings/ai/test', { provider });
      if (!test.ok) throw new Error(test.message || 'The key didn’t work.');
    } catch (e) {
      problem.textContent = e.message;
      save.disabled = false;
      return;
    }
    box.close();
    ctx.refreshMe();
    onWorks();
    ctx.toast(`The key works. ${plural(waitingCount, 'document')} on the way`, { kind: 'ok' });
  } }, 'Save and test');
  const content = document.createDocumentFragment();
  content.append(
    sheetHead(title, () => box.close()),
    h('p', { class: 'desc' }, 'It is stored encrypted and never shown again. You can change it later in Settings, AI providers.'),
    h('div', { class: 'panel-body' }, h('label', null, h('span', { class: 'label' }, 'Key'), input), problem),
    h('div', { class: 'panel-foot' }, h('button', { type: 'button', class: 'btn', onclick: () => box.close() }, 'Cancel'), save));
  box = ctx.sheet(content, { label: title });
}

export function details(ctx, doc, field) {
  const row = (key, label, value) => h('div', { class: 'drow' }, h('span', { class: 'k' }, label), h('span', { class: 'v' },
    value || h('span', { class: 'none t3' }, 'None'),
    key === field && h('span', { class: 'rv-flag', title: 'Needs a look' }, icon('warning', 's'), h('span', { class: 'vh' }, 'Needs a look'))));
  const title = doc.title || doc.file;
  let box;
  const content = document.createDocumentFragment();
  content.append(
    sheetHead(title, () => box.close()),
    h('div', { class: 'panel-body' }, h('div', null,
      row('date', 'Date', doc.date && longDate(doc.date)), row('sender', 'Sender', doc.sender?.name), row('type', 'Type', doc.type?.name),
      row('person', 'Person', doc.person?.name), row('tags', 'Tags', doc.tags.map((t) => t.name).join(', ')),
      row('', 'File', `${doc.file} · ${plural(doc.pages, 'page')}`), row('', 'Came in', `${viaText(doc.via)}, ${fmtDate(doc.added_at)}`))),
    h('div', { class: 'panel-foot' }, h('a', { class: 'btn', href: '#/doc/' + doc.id }, 'Open the document')));
  box = ctx.sheet(content, { label: title });
}
