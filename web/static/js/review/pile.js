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

// What is said of a change whose answer was lost, which the server may yet have made.
export const DOUBT = 'No answer came back, so it may or may not have been saved.';
export const LEFT_IN_DOUBT = 'What you changed on this page may not have been saved.';

// A gateway that gave up waiting, which says nothing of what the server goes on to do.
export const late = (e) => e.status >= 502 && e.status <= 504;

// How long leaving waits for a save before asking.
const PATIENCE = 3000;
export const patiently = (saved) => Promise.race([saved, new Promise((done) => setTimeout(done, PATIENCE))]);

// The question about leaving, asked while saved is on its way. Once it is over, said() words what would still be
// lost: with nothing to lose the question goes, as answered with Leave, and went is told; else it says that.
export function askOn({ answer, leave }, words, saved, said, went) {
  let asking = true;
  saved.then(() => {
    if (!asking) return;
    const still = said();
    if (still) words.textContent = still;
    else {
      leave();
      went?.();
    }
  });
  return answer.finally(() => { asking = false; });
}

// Whether a "Try again" has reached the document: it is being read, or has been. had names the history before it.
export const ran = (doc, had) => doc.status === 'processing'
  || doc.history.some((e) => !had.has(e.id) && (e.kind === 'reread' || e.kind === 'reclassify'));

const WAITS = [2000, 5000, 15_000, 30_000, 60_000];

// Runs read once the line may be back: after a few widening waits and when the browser says it is, until read
// stops throwing. Returns what calls it off.
export function whenBack(read) {
  let timer;
  let tries = 0;
  let over = false;
  const stop = () => {
    over = true;
    clearTimeout(timer);
    removeEventListener('online', attempt);
  };
  const later = () => { if (tries < WAITS.length) timer = setTimeout(attempt, WAITS[tries++]); };
  async function attempt() {
    clearTimeout(timer);
    try {
      await read();
      stop();
    } catch { if (!over) later(); }
  }
  addEventListener('online', attempt);
  later();
  return stop;
}

// The message of how a password went. While it stands, one that nobody asked for holds back: who has one asks telling().
let told = null;
export function tell(ctx, text, kind) { told = ctx.toast(text, { kind }); }
export const telling = () => (told?.shown() ? told : null);

let from = '';
// The message of a password that stood as Review was last opened, if any.
export let stoodBefore = null;

export function openReview(navigate, id) {
  from = location.hash;
  stoodBefore = telling();
  navigate(id ? '#/review/' + id : '#/review');
}

// The screen it was opened from, kept with the history entry so that a reload still knows.
export function cameFrom() {
  if (from) history.replaceState({ ...history.state, from }, '');
  from = '';
  return history.state?.from || '';
}
