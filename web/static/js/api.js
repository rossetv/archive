// JSON helpers over fetch. Every non-GET carries X-Archive so a cross-site form cannot make a change.
export class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
  }
}

// A wrong password or code answers 401 too; those screens show the message themselves.
const OWN_401 = /^\/api\/(login|stepup|setup|invites)\b/;

// "own" (Archive signs people in) or "sso" (a gateway does); the shell sets it from /api/me.
let mode = 'own';
export const setMode = (m) => { mode = m === 'sso' ? 'sso' : 'own'; };

// Direct mode: go to sign-in. Behind a gateway there is no sign-in page, so the message says what to do.
function unauthorized(path) {
  if (OWN_401.test(path)) return null;
  if (mode === 'sso') return 'Your sign-in has ended. Reload the page to sign in again.';
  if (!/^#\/(login|setup|invite|recover)/.test(location.hash)) location.hash = '#/login';
  return null;
}

async function failure(res) {
  let message = res.statusText || 'Something went wrong';
  try {
    const body = await res.json();
    if (body && typeof body.error === 'string') message = body.error;
  } catch { /* not JSON: keep the status text */ }
  return new ApiError(res.status, message);
}

async function request(method, path, body, opts) {
  const headers = { Accept: 'application/json', ...(opts && opts.headers) };
  const init = { method, credentials: 'same-origin', headers };
  if (method !== 'GET') headers['X-Archive'] = '1';
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, init);
  } catch {
    throw new ApiError(0, 'Can’t reach the archive. Check your connection and try again.');
  }
  if (!res.ok) {
    const err = await failure(res);
    if (res.status === 401) err.message = unauthorized(path) || err.message;
    throw err;
  }
  if (res.status === 204) return null;
  const type = res.headers.get('Content-Type') || '';
  return type.includes('json') ? res.json() : res.text();
}

export const api = {
  // The last argument may carry {headers}, e.g. the step-up token.
  get: (path, opts) => request('GET', path, undefined, opts),
  post: (path, body, opts) => request('POST', path, body ?? {}, opts),
  patch: (path, body, opts) => request('PATCH', path, body ?? {}, opts),
  put: (path, body, opts) => request('PUT', path, body ?? {}, opts),
  del: (path, body, opts) => request('DELETE', path, body, opts),

  // Resolves with the parsed reply; onProgress gets a fraction from 0 to 1, and aborting signal rejects
  // with an AbortError. The last argument may also be onProgress itself.
  upload(path, files, opts) {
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
      xhr.setRequestHeader('Accept', 'application/json');
      if (onProgress && xhr.upload) {
        xhr.upload.onprogress = (e) => { if (e.lengthComputable) onProgress(e.loaded / e.total); };
      }
      xhr.onerror = () => reject(new ApiError(0, 'The upload didn’t reach the archive. Try again.'));
      xhr.onload = () => {
        let data = null;
        try { data = JSON.parse(xhr.responseText); } catch { /* empty or not JSON */ }
        if (xhr.status >= 200 && xhr.status < 300) return resolve(data);
        const gone = xhr.status === 401 ? unauthorized(path) : null;
        reject(new ApiError(xhr.status, gone || (data && data.error) || xhr.statusText || 'Upload failed'));
      };
      const abort = () => xhr.abort();
      signal?.addEventListener('abort', abort, { once: true });
      xhr.onabort = stopped;
      xhr.onloadend = () => signal?.removeEventListener('abort', abort);
      xhr.send(form);
    });
  },
};

// Disables a button while its action runs, so a double click can't send twice.
export async function busy(button, fn) {
  button.disabled = true;
  try { return await fn(); } finally { button.disabled = false; }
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
