// Which documents a person can go through, and the way into going through them.

// Causes only someone who may change the settings can put right.
export const KEY = new Set(['no_key', 'key_refused']);
export const needsKey = (d) => KEY.has(d.cause);

// Of all the waiting documents, listed or not: causes counts them by cause.
export const keyless = (causes) => [...KEY].reduce((n, c) => n + (causes?.[c] || 0), 0);

// How many of the waiting documents this person can go through.
export function reviewable(causes, total, can) {
  if (!can('edit')) return 0;
  return can('manage_settings') ? total : total - keyless(causes);
}

let from = '';

export function openReview(navigate, id) {
  from = location.hash;
  navigate(id ? '#/review/' + id : '#/review');
}

// The screen it was opened from, kept with the history entry so that a reload still knows.
export function cameFrom() {
  if (from) history.replaceState({ ...history.state, from }, '');
  from = '';
  return history.state?.from || '';
}
