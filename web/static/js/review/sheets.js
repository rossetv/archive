// Adding the missing AI key, and what is known of the paper being asked about.
import { h } from '../dom.js';
import { viaText, when } from '../common.js';
import { current, isAdded, longDate, plural, shown } from './step.js';
import { attributes, valueText } from '../attributes.js';
import { folder } from '../activity/things.js';
import { DOUBT } from './pile.js';

// Asked here, so that nobody has to leave to put it right. ctx.keyBox(box) stands it in the question's place,
// ctx.keyBox(null) takes it away. shown() says whether the person is still on the step it is for, which on a screen
// that keeps one address for all of them the address does not.
export async function addKey(ctx, docs, onWorks, shown) {
  const asked = location.hash;
  const left = () => location.hash !== asked || !shown();
  let s;
  try {
    s = await ctx.api.get('/api/settings/ai');
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
    // Nothing is being asked after all.
    if (!left()) ctx.keyBox(null);
    return;
  }
  if (left()) return;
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
    if (left()) return;
  } else stage = missing('read') ? 'read' : 'classify';
  const provider = s[stage].provider;
  const label = labelOf(provider);
  const title = `${s[provider + '_key'].set ? 'Replace' : 'Add'} the ${label} key`;
  const input = h('input', { class: 'field mono', type: 'password', autocomplete: 'off', spellcheck: 'false', 'aria-label': 'Key', placeholder: `Paste the ${label} key` });
  const problem = h('p', { class: 'rv-problem', role: 'alert' });
  const save = h('button', { type: 'submit', class: 'btn primary' }, 'Save and test');
  let form;
  // Only the box on show takes itself away: by then another paper may be on show, or have a box of its own.
  const close = () => { if (form.isConnected) ctx.keyBox(null); };
  const send = async (e) => {
    e.preventDefault();
    const key = input.value.trim();
    input.removeAttribute('aria-invalid');
    if (!key) { input.setAttribute('aria-invalid', 'true'); input.focus(); return; }
    if (save.disabled) return;
    save.disabled = true;
    problem.textContent = '';
    try {
      await ctx.api.put('/api/settings/ai', { [provider + '_key']: key });
      const test = await ctx.api.post('/api/settings/ai/test', { provider });
      if (!test.ok) throw new Error(test.message || 'The key didn’t work.');
    } catch (e) {
      const why = e.unanswered ? DOUBT : e.message;
      // The person may have gone on, and the box with them.
      if (!input.isConnected) ctx.toast(why, { kind: 'bad' });
      problem.textContent = why;
      input.setAttribute('aria-invalid', 'true');
      save.disabled = false;
      return;
    }
    // A document with text needs no reading; otherwise both keys have to be there.
    const other = stage === 'read' ? 'classify' : 'read';
    const still = s[other].provider !== provider && missing(other) && !(other === 'read' && docs.length === 1 && await hasText());
    close();
    ctx.refreshMe();
    if (still) {
      ctx.toast(`The key works. ${other === 'read' ? 'Reading' : 'Filing'} still needs the ${labelOf(s[other].provider)} key`);
      return;
    }
    onWorks();
    ctx.toast(`The key works. ${plural(docs.length, 'document')} on the way`, { kind: 'ok' });
  };
  form = h('form', {
    class: 'rv-key', role: 'group', 'aria-label': title, onsubmit: send,
    // Escape closes the box and no more.
    onkeydown: (e) => { if (e.key === 'Escape') { e.preventDefault(); close(); } },
  }, input, save, h('button', { type: 'button', class: 'btn ghost', onclick: close }, 'Cancel'),
  problem, h('p', { class: 'rv-hint' }, 'Stored encrypted and never shown again.'));
  ctx.keyBox(form);
}

// What is known of a paper, beside its page: only what is on, by the names the household has. asked is the field in doubt.
export function facts(ctx, doc, asked) {
  const on = attributes(ctx);
  const named = (key, fallback) => {
    const name = on.find((a) => a.key === key)?.name;
    return name === 'Sender' ? 'From' : name === fallback ? fallback : name;
  };
  // Named only from the collections this person sees.
  const collection = ctx.me().collections.find((c) => c.id === doc.collection.id);
  const none = h('span', { class: 't3' }, 'None');
  const row = (key, label, value) => label && (value || (key && key === asked)) && [h('dt', null, label), h('dd', null, value || none)];
  const people = named('person', 'People');
  return h('dl', { class: 'dk-facts' },
    row('title', 'Title', h('a', { href: '#/doc/' + doc.id }, doc.title || doc.file)),
    row('sender', named('sender', 'Sender'), doc.sender?.name),
    row('type', named('type', 'Type'), doc.type?.name),
    row('date', 'Dated', doc.date && longDate(doc.date)),
    row('person', people === 'People' ? 'About' : people, doc.people.length > 0 && shown('person', current(doc, 'person'))),
    row('', 'Pages', doc.pages > 1 && String(doc.pages)),
    on.filter((a) => isAdded(a.key)).map((a) => row(a.key, a.name, valueText(doc.attributes?.find((v) => v.key === a.key)))),
    row('tag', named('tag', 'Tags'), doc.tags.map((t) => t.name).join(', ')),
    row('', 'File', doc.file),
    row('collection', 'Collection', collection && [folder(collection, 'mark'), h('span', null, collection.name)]),
    row('', 'Came in', `${when(doc.added_at)}, ${viaText(doc.via).replace(/^(Email|By|Uploaded)/, (w) => w.toLowerCase())}`));
}
