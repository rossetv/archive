// A secret in a form: never shown, only said to be there, and replaced or removed by typing or pressing.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { date } from './ui.js';
import { textButton } from './parts.js';

// saved is the server's SecretStatus. moved() is the warning for a saved secret that no longer fits what is typed, or
// ''. value() is undefined to keep the saved secret, null to remove it, or the text that replaces it. Call check()
// when moved() may answer differently. reset() forgets what was typed or pressed.
export function secretField({ label, saved, moved, hint = 'Never shown again.' }) {
  const el = h('div', { class: 'labelled' });
  let typed; // the field while it is shown
  let removed = false;
  let value = '';
  const note = h('small');
  const say = () => {
    const warning = saved.set && !value ? moved?.() : '';
    note.textContent = warning || (saved.needs_reentry ? 'Saved, but it needs to be entered again.' : hint);
    note.className = warning ? 'warnish' : '';
    if (warning) note.setAttribute('role', 'alert');
    else note.removeAttribute('role');
  };
  const field = () => {
    typed = h('input', {
      class: 'field', type: 'password', 'aria-label': label, autocomplete: 'off', placeholder: saved.set ? 'Type the new one' : '',
      oninput: () => { value = typed.value; say(); },
    });
    value = '';
    el.replaceChildren(h('span', null, label), typed, note);
    say();
  };
  const kept = () => {
    typed = null;
    const press = (text, on) => textButton(text, () => { on(); el.querySelector('input, button')?.focus(); });
    const line = h('div', { class: 'kept' }, !removed && !saved.needs_reentry && icon('check', 's'),
      removed ? 'Removed when you save' : saved.needs_reentry ? 'Needs to be entered again' : `Saved ${date(saved.set_at)}`,
      h('span', { class: 'kept-acts' }, removed
        ? press('Keep it', () => { removed = false; kept(); })
        : [press('Replace', () => { field(); typed.focus(); }), press('Remove', () => { removed = true; kept(); })]));
    el.replaceChildren(h('span', null, label), line);
    if (saved.needs_reentry && !removed) el.append(h('small', null, 'Saved, but it needs to be entered again.'));
  };
  // Whether the saved one can stand as it is.
  const fits = () => saved.set && (removed || !moved?.());
  const check = () => {
    if (typed) {
      // Typed text is never thrown away: an empty field goes back to the saved line once it fits again.
      if (!value && fits() && saved.set && !saved.needs_reentry) kept();
      else say();
    } else if (!fits() && !removed) field();
  };
  if (fits()) kept();
  else field();
  return {
    el, check,
    value: () => (removed ? null : value || undefined),
    // The field, shown for typing into: the caller gives it the keyboard, as its panel may not be shown yet.
    type() { if (!typed) { removed = false; field(); } return typed; },
    reset() { removed = false; value = ''; if (typed) typed.value = ''; },
  };
}
