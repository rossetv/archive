// What the parts of the Activity screen share.
import { h } from '../dom.js';

// The screen as it is now shown; st is null once the person has left it.
export const A = { st: null };

export const count = (text) => h('span', { class: 'fn t3 count-note' }, text);

export function upload() {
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
