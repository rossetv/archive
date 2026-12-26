// The row of a secret that is typed in a dialog and afterwards only said to be there.
import { h } from '../dom.js';
import { date, dialog } from './ui.js';

// saved is the server's SecretStatus. noun is what the row calls the secret in running words. moved returns the
// warning for a saved secret that no longer fits what is typed, or ''. value() is undefined to keep the saved
// secret, null to remove it, or the string that replaces it. Call draw() when moved() may answer differently.
export function secretRow(ctx, { label, noun, dialogTitle, field, button, saved, hint, moved, onchange }) {
  let value;
  const row = h('div', { class: 'srow' });
  const set = (next) => { value = next; onchange(); draw(); };
  const ask = () => dialog(ctx, { title: dialogTitle, desc: 'It is used once you save this page, stored encrypted and never shown again.' }, (close) => {
    const typed = h('input', { class: 'field mono', type: 'password', autocomplete: 'off' });
    return { body: [h('label', null, h('span', { class: 'label' }, field), typed)], foot: [
      h('button', { type: 'button', class: 'btn dlg-cancel', onclick: close }, 'Cancel'),
      h('button', { type: 'button', class: 'btn primary', onclick: () => { if (typed.value) { set(typed.value); close(); } } }, button)] };
  });
  const draw = () => {
    const warning = saved.set && value === undefined && moved?.();
    const word = value === null ? 'Will be removed when you save'
      : value !== undefined ? `Will be ${saved.set ? 'replaced' : 'saved'} when you save`
        : saved.set ? `Saved ${date(saved.set_at)}` : `No ${noun} saved`;
    row.replaceChildren(h('div', { class: 'head' }, h('span', null, label)),
      h('div', { class: 'control' }, h('div', { class: 'secret' }, h('span', { class: 'masked' }, word)),
        h('button', { type: 'button', class: 'btn small', onclick: ask }, saved.set || value !== undefined ? 'Replace' : 'Set'),
        // One typed where none is saved is dropped again; a saved one is removed by the save.
        (value === undefined ? saved.set : value !== null) && h('button', { type: 'button', class: 'btn ghost small', onclick: () => set(saved.set ? null : undefined) }, 'Remove')),
      h('p', { class: 'hint', role: warning ? 'alert' : null }, warning || (saved.needs_reentry && value === undefined ? 'It needs to be entered again.' : hint)));
  };
  draw();
  return { row, value: () => value, draw };
}
