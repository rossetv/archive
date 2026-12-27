// The box that takes a request in plain words, and what the AI suggests for it.
import { h } from '../dom.js';
import { loadStyles } from '../shell.js';

export function ask(el) {
  loadStyles('settings/ask');
  const field = h('textarea', {
    class: 'field', id: 'ask', rows: '1', maxlength: 1000,
    placeholder: 'Say it in your own words, such as “Always write in British English”',
  });
  el.replaceChildren(h('section', { class: 'ask' }, h('label', { class: 'ttl', for: 'ask' }, 'What should the AI do with your documents?'), field));
}
