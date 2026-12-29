// JSON helpers over fetch. Every non-GET carries X-Archive so a cross-site form cannot make a change.
export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

// What a page says when a save is refused because someone changed what it was made from.
export const CHANGED = 'Not saved: this changed since you opened it. What you typed stays here until you reload.';

// A wrong password or code answers 401 too; those screens show the message themselves.
const OWN_401 = /^\/api\/(login|setup|invites)\b/;
// The pages a signed-out visitor may be on.
export const ENTRY = /^#\/(login|setup|invite|recover)/;
// What the server, or the proxy in front of it, answers while it can't be reached.
const DOWN = new Set([0, 502, 503, 504]);
const UNREACHABLE = 'Can’t reach the archive. Check your connection and try again.';
// An Access-style gateway answers 401 to a request marked like this, not a redirect to another site.
const MARK = ['X-Requested-With', 'XMLHttpRequest'];

// sessionStorage, which some private modes refuse.
export const session = {
  get(key) { try { return sessionStorage.getItem(key) || ''; } catch { return ''; } },
  set(key, value) { try { sessionStorage.setItem(key, value); } catch { /* kept until reload only */ } },
  drop(key) { try { sessionStorage.removeItem(key); } catch { /* nothing kept */ } },
};

// "own" (Archive signs people in) or "sso" (a gateway does); the shell sets it from /api/me.
let mode = 'own';
export const setMode = (m) => { mode = m === 'sso' ? 'sso' : 'own'; };

// The id of whom this tab's pages belong to, kept past a reload with an ended session.
export const PERSON = 'archive-person';

// Set by signing out on purpose, until somebody is in again: a page gone Back to meanwhile is kept for nobody.
// An address newly opened has no number from the router yet, or gets its first one now.
const LEFT = 'archive-left';
addEventListener('archive:signout', () => { session.drop('archive-return'); session.set(LEFT, '1'); });
export const signedIn = () => session.drop(LEFT);

// Goes to sign-in, remembering the page (and whose it was) to come back to.
export function toSignIn(user = Number(session.get(PERSON)) || undefined, opened = history.state?.n === undefined) {
  if (ENTRY.test(location.hash)) return;
  if (!session.get(LEFT) || opened) session.set('archive-return', JSON.stringify({ hash: location.hash, user }));
  // At boot the router has not numbered it yet, and Back to it would pass for a new opening.
  if (history.state?.n === undefined) history.replaceState({ ...history.state, n: 0 }, '');
  location.hash = '#/login';
}

// The remembered page, unless it was someone else's.
export function takeReturn(userId) {
  const kept = session.get('archive-return');
  session.drop('archive-return');
  const { hash, user } = kept ? JSON.parse(kept) : {};
  return user && user !== userId ? '' : hash || '';
}

// Set by the app: asks whoever is signed in to sign in again, resolving true when held requests may be sent.
// Returns null when nobody is signed in.
let askAgain = () => null;
export const onSignedOut = (fn) => { askAgain = fn; };
let asking = null;
// The question of signing in, while it is up: resolves true once somebody is in again.
export const askingSignIn = () => asking;
let signIns = 0;
let writes = 0;
// Whether a save is held back until someone signs in again.
export const writeWaiting = () => writes > 0;

// Whether a request refused with 401 should be sent again. Every request refused meanwhile waits on the one question.
async function resend(sentAt) {
  if (sentAt !== signIns) return true;
  asking ||= askAgain()?.then((ok) => { if (ok) signIns++; return ok; }).finally(() => { asking = null; });
  if (asking) return asking;
  if (mode === 'own') toSignIn();
  return false;
}

// The command that prints a recovery link to this page's address, for somebody to paste: nothing is put in it
// that a shell would read as more than an address.
export const recoverCommand = () => `docker exec archive /archive recover --base ${/^https?:\/\/[\w.:[\]-]+$/.test(location.origin) ? location.origin : 'https://YOUR-ADDRESS'}`;

const signedOutMessage = () => (mode === 'sso'
  ? 'Your sign-in has ended. Reload the page to sign in again.'
  : 'You’re signed out. Sign in to carry on.');

// Whether the person has done anything since the last request that counted as theirs. What the page sends with
// nothing done since, such as a refresh on a timer, is marked, so that it does not keep them signed in.
let acted = true;
const act = () => { acted = true; };
for (const type of ['pointerdown', 'pointermove', 'keydown', 'wheel', 'touchstart', 'click', 'popstate']) addEventListener(type, act, { capture: true, passive: true });
// Coming back to the page. Not captured, which would count every element the page itself focuses.
addEventListener('focus', act);
document.addEventListener('visibilitychange', () => { if (!document.hidden) act(); });

// How often a read has found the server unreachable.
let losses = 0;
export const lost = () => losses;

// The release these pages came from, as their addresses say, and the one that last answered.
const BUILD = /\/s\/(\w+)\//.exec(import.meta.url)?.[1];
let serving = BUILD;
function heard(version) {
  if (!BUILD || !version || version === serving) return;
  serving = version;
  if (serving !== BUILD) dispatchEvent(new Event('archive:updated'));
}
export const updatedTo = () => (serving === BUILD ? '' : serving);

// Changes on their way, which a reload would cut off.
let changing = 0;
export const saving = () => changing > 0;
// A save not answered in this time is given up on, so that it cannot hold its page for ever.
export const SAVE_LIMIT = 60_000;

// A refusal not in Archive's words is from a proxy or a gateway on the way to it.
function inFront(status) {
  if (status === 413) return 'Something in front of Archive refused a file of this size';
  return status >= 400 && status < 500 ? 'Something in front of Archive refused this file, perhaps for its size' : '';
}

// The server words its refusals in lower case; a page shows them as sentences. A name such as iCloud keeps its own.
const asSentence = (m) => m.replace(/^[a-z](?=[a-z]*(?:[\s,.:;]|$))/, (c) => c.toUpperCase());

async function failure(res) {
  let message = res.statusText || 'Something went wrong';
  let stale = false;
  let newSignIn = false;
  let ours = false;
  let impact;
  try {
    const body = await res.json();
    ours = typeof body?.error === 'string';
    if (ours) message = asSentence(body.error);
    stale = body?.stale === true;
    newSignIn = body?.new_sign_in === true;
    impact = body?.impact;
  } catch { /* not JSON: keep the status text */ }
  // Set on a save refused because what it was made from has changed.
  return Object.assign(new ApiError(res.status, message), { stale, newSignIn, ours, impact });
}

// The papers this page has changed, by id, so that the Library can tell what the person did from news.
export const touched = new Set();
function touch(path, body) {
  const id = /^\/api\/documents\/(\d+)/.exec(path)?.[1];
  for (const x of path === '/api/bulk' ? body.ids : id ? [id] : []) touched.add(Number(x));
}

async function request(method, path, body, opts, again) {
  const headers = { Accept: 'application/json', [MARK[0]]: MARK[1], ...(opts && opts.headers) };
  const init = { method, credentials: 'same-origin', headers };
  if (method !== 'GET') headers['X-Archive'] = '1';
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  if (!acted) headers['X-Archive-Unprompted'] = '1';
  acted = false;
  const sentAt = signIns;
  // Set here, so that a request sent again after signing in gets the whole time again.
  if (opts?.timeout) init.signal = AbortSignal.timeout(opts.timeout);
  let res;
  const change = method === 'GET' ? 0 : 1;
  // With no network at all, nothing was sent.
  const offline = !navigator.onLine;
  changing += change;
  try {
    res = await fetch(path, init);
  } catch {
    if (method === 'GET') losses++;
    // A change that was sent may have been made, however its answer was lost.
    if (change && !offline) touch(path, body);
    throw Object.assign(new ApiError(0, UNREACHABLE), { unanswered: Boolean(init.signal?.aborted) || (Boolean(change) && !offline) });
  } finally {
    changing -= change;
  }
  heard(res.headers.get('Archive-Version'));
  if (!res.ok) {
    const err = await failure(res);
    // In Archive's own words it is Archive's refusal, not a proxy that has lost it.
    if (DOWN.has(res.status) && !err.ours) {
      if (method === 'GET') losses++;
      err.message = UNREACHABLE;
      err.unanswered = Boolean(change);
      if (change) touch(path, body);
    }
    if (res.status === 401 && !OWN_401.test(path)) {
      // A 401 means nothing was done, so sending it again is safe.
      if (!again && opts?.ask !== false) {
        const write = method === 'GET' ? 0 : 1;
        writes += write;
        try {
          if (await resend(sentAt)) return request(method, path, body, opts, true);
        } finally { writes -= write; }
      }
      err.message = signedOutMessage();
    }
    throw err;
  }
  if (change) touch(path, body);
  if (res.status === 204) return null;
  const type = res.headers.get('Content-Type') || '';
  try {
    return await (type.includes('json') ? res.json() : res.text());
  } catch {
    // The time limit or the network can cut off a reply that has begun.
    if (method === 'GET') losses++;
    throw Object.assign(new ApiError(0, UNREACHABLE), { unanswered: Boolean(change) || Boolean(init.signal?.aborted) });
  }
}

// Has the browser empty its cache of what this person saw. Never waited for: Chrome can take minutes over it.
export function emptyCache() {
  fetch('/api/logout/cache', { method: 'POST', credentials: 'same-origin', keepalive: true, headers: { 'X-Archive': '1', [MARK[0]]: MARK[1] } }).catch(() => {});
}

export const api = {
  // The last argument may carry {headers}, e.g. the step-up token, {timeout} in ms, or {ask: false} to leave a 401 alone.
  get: (path, opts) => request('GET', path, undefined, opts),
  post: (path, body, opts) => request('POST', path, body ?? {}, opts),
  patch: (path, body, opts) => request('PATCH', path, body ?? {}, opts),
  put: (path, body, opts) => request('PUT', path, body ?? {}, { timeout: SAVE_LIMIT, ...opts }),
  del: (path, body, opts) => request('DELETE', path, body, opts),

  // Resolves with the parsed reply; onProgress gets a fraction from 0 to 1, and aborting signal rejects
  // with an AbortError. The last argument may also be onProgress itself.
  upload(path, files, opts, again) {
    const { signal, onProgress } = typeof opts === 'function' ? { onProgress: opts } : opts || {};
    return new Promise((resolve, reject) => {
      const stopped = () => reject(new DOMException('Upload cancelled', 'AbortError'));
      if (signal?.aborted) return stopped();
      const form = new FormData();
      for (const f of files) form.append('files', f, f.name);
      const xhr = new XMLHttpRequest();
      xhr.open('POST', path);
      xhr.withCredentials = true;
      xhr.setRequestHeader('X-Archive', '1');
      xhr.setRequestHeader(...MARK);
      xhr.setRequestHeader('Accept', 'application/json');
      if (onProgress && xhr.upload) {
        xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
      }
      xhr.onerror = () => reject(new ApiError(0, UNREACHABLE));
      const sentAt = signIns;
      xhr.onload = async () => {
        heard(xhr.getResponseHeader('Archive-Version'));
        let data = null;
        try { data = JSON.parse(xhr.responseText); } catch { /* empty or not JSON */ }
        if (xhr.status >= 200 && xhr.status < 300) return resolve(data);
        let message = DOWN.has(xhr.status) ? UNREACHABLE : (data?.error && asSentence(data.error)) || inFront(xhr.status) || xhr.statusText || 'Upload failed';
        if (xhr.status === 401) {
          try {
            if (!again && await resend(sentAt)) return resolve(this.upload(path, files, { signal, onProgress }, true));
          } catch (e) {
            return reject(e);
          }
          message = signedOutMessage();
        }
        reject(new ApiError(xhr.status, message));
      };
      const abort = () => xhr.abort();
      signal?.addEventListener('abort', abort, { once: true });
      xhr.onabort = stopped;
      xhr.onloadend = () => signal?.removeEventListener('abort', abort);
      xhr.send(form);
    });
  },
};

// Holds a button while its action runs, so a double press can't send twice. Not with disabled, which would
// take the keyboard's place with it.
export async function busy(button, fn) {
  if (button.hasAttribute('aria-busy')) return;
  button.setAttribute('aria-busy', 'true');
  button.setAttribute('aria-disabled', 'true');
  button.style.minWidth = `${button.offsetWidth}px`;
  // A spinner only for what is slow enough to be noticed.
  const slow = setTimeout(() => button.setAttribute('data-waiting', ''), 300);
  try {
    return await fn();
  } finally {
    clearTimeout(slow);
    for (const name of ['aria-busy', 'aria-disabled', 'data-waiting']) button.removeAttribute(name);
    button.style.minWidth = '';
  }
}

/* ---------- passkeys: JSON from the API to the browser and back ---------- */

const b64u = {
  dec(s) {
    const p = String(s).replace(/-/g, '+').replace(/_/g, '/');
    return Uint8Array.from(atob(p + '='.repeat((4 - (p.length % 4)) % 4)), (c) => c.charCodeAt(0)).buffer;
  },
  enc: (buf) => btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, ''),
};

function decodeOptions(pk) {
  const o = { ...pk, challenge: b64u.dec(pk.challenge) };
  if (pk.user) o.user = { ...pk.user, id: b64u.dec(pk.user.id) };
  for (const k of ['excludeCredentials', 'allowCredentials']) {
    if (pk[k]) o[k] = pk[k].map((c) => ({ ...c, id: b64u.dec(c.id) }));
  }
  return o;
}

function encodeCredential(c) {
  const r = c.response;
  const response = { clientDataJSON: b64u.enc(r.clientDataJSON) };
  if (r.attestationObject) {
    response.attestationObject = b64u.enc(r.attestationObject);
    if (r.getTransports) response.transports = r.getTransports();
  } else {
    response.authenticatorData = b64u.enc(r.authenticatorData);
    response.signature = b64u.enc(r.signature);
    if (r.userHandle) response.userHandle = b64u.enc(r.userHandle);
  }
  return { id: c.id, rawId: b64u.enc(c.rawId), type: c.type, response, clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {} };
}

// Runs the browser's passkey dialog for the options a begin call returned: creating one when the options
// carry a relying party (enrolment), asserting otherwise. Resolves with the JSON the finish call takes.
export async function passkey(options) {
  const pk = options && options.publicKey;
  if (!pk || !navigator.credentials) throw new ApiError(0, 'This browser can’t use passkeys on this page. Passkeys need a secure (https) address.');
  try {
    const cred = pk.rp
      ? await navigator.credentials.create({ publicKey: decodeOptions(pk) })
      : await navigator.credentials.get({ publicKey: decodeOptions(pk) });
    if (!cred) throw new ApiError(0, 'No passkey was chosen.');
    return encodeCredential(cred);
  } catch (e) {
    if (e instanceof ApiError) throw e;
    if (e && (e.name === 'NotAllowedError' || e.name === 'AbortError')) throw new ApiError(0, 'The passkey step was cancelled or timed out. Try again.');
    if (e && e.name === 'InvalidStateError') throw new ApiError(0, 'This device already has a passkey for Archive.');
    throw new ApiError(0, 'The passkey step failed. Try again, or use another method.');
  }
}
