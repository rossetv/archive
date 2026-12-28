// Deleting an attribute, which first shows what its documents lose.
import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { dialog, submitter, notice } from './ui.js';
import { saveNow } from './save.js';

// The names the ready-made ones start with, by builtin.
export const DEFAULTS = { sender: 'Sender', type: 'Type', person: 'People', tag: 'Tags', note: 'Note', account: 'Account', amount: 'Amount', due: 'Due', expires: 'Expires', about: 'About', number: 'Number' };

const count = (n) => n.toLocaleString('en-GB');
export const docs = (n) => `${count(n)} ${n === 1 ? 'document' : 'documents'}`;

// Whether the reader may be told what the Trash holds.
export const seesTrash = (ctx) => ctx.can('view') && ['trash', 'restore', 'empty_trash'].some((p) => ctx.can(p));

// What a sender is called on these pages: the household's own name for Sender once it has given one.
export const senderWord = (attributes) => {
  const a = attributes.find((x) => x.builtin === 'sender');
  return a && a.name !== DEFAULTS.sender ? a.name : 'sender';
};

// What the server's names_accounts means, to whoever is about to lose Sender.
export const unnamed = (sender) => `Accounts named after their ${sender} will show only their ID.`;

// What the documents lose with an attribute, from the server's impact. word(one) names what goes from each
// document and noun one value of its list. holds is the name of one that is no thing a document has, such as Expires.
export function lossLines(ctx, i, { word, holds, noun, sender = 'sender' }) {
  const sees = seesTrash(ctx);
  // Those in Trash lose it too.
  const affected = () => {
    if (!sees) return i.documents ? `${docs(i.documents)}, and any in the Trash,` : 'Any in the Trash';
    if (!i.in_trash) return docs(i.documents);
    return i.documents ? `${docs(i.documents + i.in_trash)}, ${count(i.in_trash)} of them in Trash,` : `${docs(i.in_trash)} in Trash`;
  };
  const total = i.documents + (i.in_trash || 0);
  const shown = i.samples.slice(0, 3);
  const some = total > 0 || !sees;
  const one = sees ? total === 1 : !i.documents;
  const lost = () => (holds ? `what ${holds} holds` : `${one ? 'its' : 'their'} ${word(one)}`);
  return [
    h('p', null, some ? `${affected()} will lose ${lost()}.` : 'No document has it filled in.'),
    shown.length > 0 && h('ul', { class: 'samples' }, shown.map((t) => h('li', null, t))),
    shown.length > 0 && total > shown.length && h('p', { class: 'fn t3' }, `and ${count(total - shown.length)} more`),
    i.values > 0 && h('p', null, i.values === 1 ? `Its 1 ${noun} goes too, with its other names.` : `Its ${count(i.values)} ${noun}s go too, with their other names.`),
    i.names_accounts && h('p', null, unnamed(sender)),
  ].filter(Boolean);
}

// attribute is {key, builtin, name, on}. after('deleted' | 'off') draws what follows. p is the panel it is asked in,
// and at the element whose place the question takes there.
export function deleteAttribute(ctx, attribute, after, { p, at }) {
  const { key, name } = attribute;
  const path = `/api/attributes/${key}`;
  // A name somebody chose may be a proper noun, so only a default one reads as a common word.
  const word = name === DEFAULTS[attribute.builtin] ? name.toLowerCase() : name;

  dialog(ctx, { title: `Delete “${name}”?`, desc: 'It is cleared from its documents, which keep everything else.', at }, (close) => {
    const done = async (what, text) => {
      close();
      ctx.toast(text, { kind: 'ok' });
      // What is on has changed; a failure here says nothing of what was just done.
      await ctx.refreshMe().catch(() => {});
      await after(what);
      return true;
    };
    const { note, btn } = submitter(`Delete ${name}`, async () => {
      await api.del(`${path}?confirm=1`);
      return done('deleted', `${name} deleted. You can undo this in Activity.`);
    }, { danger: true });
    // Its label holds a name of any length.
    btn.classList.add('sb-long');
    btn.disabled = true;
    const impact = h('div', { class: 'sb-loss', role: 'status' }, h('span', { class: 'spinner' }));
    const hint = h('p', null, 'You can undo this in Activity for 30 days.');
    const off = h('button', {
      type: 'button', class: 'sb-words', onclick: () => busy(off, async () => {
        await saveNow(p, `attribute/${key}`, (copy) => { copy.on = false; }, { done: () => done('off', `${name} is off. Its values are kept, and come back when you turn it on.`) });
      }),
    }, 'turn it off instead');

    api.get(`${path}/impact`).then((i) => {
      const total = i.documents + (i.in_trash || 0);
      const noun = attribute.kind === 'id' ? 'account' : attribute.builtin === 'sender' && name === DEFAULTS.sender ? 'sender' : 'name';
      const holds = ['date', 'amount', 'text'].includes(attribute.kind) && name;
      const lines = lossLines(ctx, i, { word: () => word, holds, noun, sender: senderWord([attribute]) });
      // Those two names are Activity's own.
      for (const line of lines) if (line.matches('.samples')) line.className = 'sb-titles';
      impact.replaceChildren(...lines);
      if (attribute.on !== false && total > 0) hint.append(' To stop filling it in and keep what is there, ', off, '.');
      btn.disabled = false;
      impact.closest('.asked')?.scrollIntoView({ block: 'nearest' });
    }).catch((e) => {
      impact.replaceChildren(notice(`Couldn’t see what would be lost, so nothing can be deleted. ${e.message}`));
    });

    return { body: [impact, hint, note], foot: [h('button', { type: 'button', class: 'btn', onclick: close }, 'Cancel'), btn] };
  });
}
