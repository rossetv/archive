// The sheets over the review: adding the missing AI key, and the details of the document.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { fmtDate, viaText } from '../common.js';
import { current, isAdded, longDate, plural, shown } from './step.js';
import { attributes, valueText } from '../attributes.js';
import { DOUBT } from './pile.js';

const sheetHead = (title, close) => h('div', { class: 'panel-head' }, h('h2', null, title),
  h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: close }, icon('close')));

// Asked here, so that nobody has to leave to put it right.
export async function addKey(ctx, docs, onWorks) {
  const asked = location.hash;
  let s;
  try {
    s = await ctx.api.get('/api/settings/ai');
  } catch (e) { ctx.toast(e.message, { kind: 'bad' }); return; }
  if (location.hash !== asked) return;
  // With no model chosen a key alone would read nothing.
  if (!s.read.model || !s.classify.model) { ctx.navigate('#/settings/ai'); return; }
  // Reading a scan and filing it may use different providers: the key to ask for is the one that stopped these.
  const keyOf = (stage) => s[s[stage].provider + '_key'];
  const missing = (stage) => !keyOf(stage).set || keyOf(stage).needs_reentry;
  const labelOf = (provider) => (provider === 'openai' ? 'OpenAI' : 'Anthropic');
  const hasText = () => ctx.api.get(`/api/documents/${docs[0].id}/text?page=1`).then((t) => !!t.text.trim(), () => false);
  let stage;
  if (docs.every((d) => d.cause === 'key_refused')) {
    // The reason names the provider that refused.
    stage = docs[0].reason?.includes(labelOf(s.read.provider)) ? 'read' : 'classify';
  } else if (missing('read') && missing('classify') && s.read.provider !== s.classify.provider) {
    stage = await hasText() ? 'classify' : 'read';
    if (location.hash !== asked) return;
  } else stage = missing('read') ? 'read' : 'classify';
  const provider = s[stage].provider;
  const label = labelOf(provider);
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
      problem.textContent = e.unanswered ? DOUBT : e.message;
      save.disabled = false;
      return;
    }
    // A document with text needs no reading; otherwise both keys have to be there.
    const other = stage === 'read' ? 'classify' : 'read';
    const still = s[other].provider !== provider && missing(other) && !(other === 'read' && docs.length === 1 && await hasText());
    box.close();
    ctx.refreshMe();
    if (still) {
      ctx.toast(`The key works. ${other === 'read' ? 'Reading' : 'Filing'} still needs the ${labelOf(s[other].provider)} key`);
      return;
    }
    onWorks();
    ctx.toast(`The key works. ${plural(docs.length, 'document')} on the way`, { kind: 'ok' });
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
    key && key === field && h('span', { class: 'rv-flag', title: 'Needs a look' }, icon('warning', 's'), h('span', { class: 'vh' }, 'Needs a look'))));
  const title = doc.title || doc.file;
  // Named only from the collections this person sees.
  const collection = ctx.me().collections.find((c) => c.id === doc.collection.id);
  // Only what is on, by the names the household has; an added one has a row when it holds something or is asked about.
  const on = attributes(ctx);
  const named = (key, fallback) => (on.find((a) => a.key === key)?.name === fallback ? fallback : on.find((a) => a.key === key)?.name);
  const people = named('person', 'People');
  const added = on.filter((a) => isAdded(a.key)).map((a) => {
    const value = valueText(doc.attributes?.find((v) => v.key === a.key));
    return (value || a.key === field) && row(a.key, a.name, value);
  });
  let box;
  const content = document.createDocumentFragment();
  content.append(
    sheetHead(title, () => box.close()),
    h('div', { class: 'panel-body' }, h('div', null,
      row('date', 'Date', doc.date && longDate(doc.date)),
      named('sender', 'Sender') && row('sender', named('sender', 'Sender'), doc.sender?.name),
      named('type', 'Type') && row('type', named('type', 'Type'), doc.type?.name),
      people && row('person', people === 'People' && doc.people.length < 2 ? 'Person' : people, doc.people.length && shown('person', current(doc, 'person'))),
      collection && row('collection', 'Collection', collection.name),
      added,
      named('tag', 'Tags') && row('tag', named('tag', 'Tags'), doc.tags.map((t) => t.name).join(', ')),
      row('', 'File', `${doc.file} · ${plural(doc.pages, 'page')}`), row('', 'Came in', `${viaText(doc.via)}, ${fmtDate(doc.added_at)}`))),
    h('div', { class: 'panel-foot' }, h('a', { class: 'btn', href: '#/doc/' + doc.id }, 'Open the document')));
  box = ctx.sheet(content, { label: title });
}
