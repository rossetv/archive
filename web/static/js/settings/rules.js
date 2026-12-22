import { h } from '../dom.js';
import { icon } from '../icons.js';
import { api } from '../api.js';
import { loadStyles } from '../shell.js';
import { say, holdHere, srow, sgroup, head, toggle, savebar, addCleanup, reload } from './ui.js';

export async function rules(c, ctx) {
  const [r] = await Promise.all([api.get('/api/rules'), loadStyles('settings/rules')]);
  const builtin = r.builtin.map((b) => ({ ...b }));
  const own = [...r.own];
  const bar = savebar(ctx, async () => {
    await api.put('/api/rules', { version: r.version, builtin: builtin.map(({ id, enabled }) => ({ id, enabled })), own: own.map((x) => x.trim()).filter(Boolean) });
  }, () => reload(ctx), () => [builtin, own.map((x) => x.trim()).filter(Boolean)]);
  // As tall as its words, so that none are cut off on a narrow screen.
  const fit = (el) => { el.style.height = 'auto'; el.style.height = `${el.scrollHeight + el.offsetHeight - el.clientHeight}px`; };
  const fitAll = () => c.querySelectorAll('textarea').forEach(fit);
  addEventListener('resize', fitAll);
  addCleanup(() => removeEventListener('resize', fitAll));
  const draw = () => {
    c.replaceChildren(head('Classification rules', 'How the AI files documents. Rules apply to new documents and to “File again with AI”.'),
      sgroup('Built-in', 'What the AI is told. Switch a rule off to leave it out.', builtin.map((b) => {
        const row = srow(b.text, toggle(b.enabled, b.text, (v) => { b.enabled = v; bar.mark(); }), '', 'inline');
        if (b.detail) row.append(explain(b));
        return row;
      })),
      sgroup('Your rules', `${own.length} of ${r.max} · written in plain language`,
        own.length ? own.map((text, i) => h('div', { class: 'rule' },
          h('span', { class: 'num' }, i + 1),
          h('div', { class: 'body' }, h('textarea', {
            class: 'field own-rule', rows: '1', maxlength: '300', 'aria-label': `Rule ${i + 1}`,
            // A rule is one line, however many rows it takes to show.
            onkeydown: (e) => { if (e.key === 'Enter') e.preventDefault(); },
            oninput: (e) => { own[i] = e.target.value.replace(/\s*\n\s*/g, ' '); fit(e.target); bar.mark(); },
          }, text)),
          h('div', { class: 'acts' },
            h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Move rule ${i + 1} up`, disabled: i === 0, onclick: (e) => {
              [own[i - 1], own[i]] = [own[i], own[i - 1]];
              bar.mark();
              draw();
              const moved = c.querySelectorAll('textarea.own-rule')[i - 1];
              // At the top its "up" is off. After a tap, focusing the words would raise a phone's keyboard.
              if (i > 1) moved.closest('.rule').querySelector('[aria-label^="Move"]').focus();
              else if (!e.detail) moved.focus();
            } }, icon('chevron-up', 's')),
            h('button', { type: 'button', class: 'icon-btn small', 'aria-label': `Delete rule ${i + 1}`, onclick: () => { own.splice(i, 1); bar.mark(); holdHere(); draw(); say(`Rule ${i + 1} deleted`); } }, icon('trash', 's'))))) : h('div', { class: 'rule t2' }, 'No rules of your own yet.'),
        h('button', { type: 'button', class: 'btn small', disabled: own.length >= r.max, onclick: () => { own.push(''); bar.mark(); draw(); c.querySelector('.rule:last-of-type textarea')?.focus(); } }, icon('plus', 's'), 'Add rule')),
      h('p', { class: 'hint after' }, 'To apply changed rules to older documents, select them in the Library and choose Read again → File again with AI.'));
    requestAnimationFrame(fitAll);
  };
  draw();
}

// The first sentence, with the rest behind a disclosure.
function explain(b) {
  const [, first, rest] = /^(.*?[.!?])(?:\s+(.*))?$/s.exec(b.detail) || [null, b.detail];
  return h('div', { class: 'hint' }, first, rest && h('details', { class: 'more-rule' }, h('summary', { 'aria-label': `More about ${b.text}` }, 'More'), h('span', null, rest)));
}
