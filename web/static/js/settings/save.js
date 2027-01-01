// The one keeper of what Settings saves. It holds what the server last said of each resource, makes every request
// from that, version included, and sends one at a time. A page never builds such a request and never changes what
// was read: it passes a change, applied to the newest copy when its turn comes.
//
// A resource is 'mail' 'confirmations' 'signin' 'proxies' 'ai' 'rules' 'collections' 'collection-rules',
// 'user/<id>', 'group/<id>' or 'attribute/<key>'. A change is (copy) => {…}: it sets on the copy what is to be as the
// server names it (copy.on = true; copy.groups = […] of a user, copy.collections = […] of a group, as they were read),
// and returns false for nothing to do. A typed secret is set there too, as text, or null to remove it: copy.password,
// copy.secret_key, copy.anthropic_key, copy.openai_key. It goes with that request and is kept nowhere.
//
//   read(name)       reads a resource, or 'users', 'groups', 'attributes', and keeps it; resolves to the answer
//   held(resource)   a copy of what was last read or saved, or undefined
//   saveNow(p, resource, change, { undo, at, send, ask, done })
//                    for what saves by itself. Shows "Saving…" and "Saved" in the panel, and has the tiles read anew.
//                    Resolves to the server's answer, or to null when it is not saved, which is told already: refused,
//                    undo() puts the control back and the reason stands beside at (else the control last pressed).
//                    A refusal that asks for something, such as a new way to sign in, is the caller's when
//                    ask(error) returns true: nothing is told then, and it resolves to null.
//                    done(answer) is what follows a save: awaited once it is made, also by a "Try again" pressed after no
//                    answer came, whose answer nobody else receives. It runs although the panel is closed meanwhile.
//   serverForm(p, resource, { … })   the foot of a page of server settings, which one press tests and saves:
//     fields(copy)     puts what is typed on the copy; returns { missing: 'Why', at: field } when something is missing
//     test(body)       tries the request that would be saved; resolves to { ok, message, … }. Leave out for no test
//     ask(result, { anyway })   { title, text, yes, no } to ask first, or nothing
//     put(body)        saves in another way than the resource's own
//     anyway(result)   whether a failed test may be saved all the same
//     label, busy, found, done   the words on the button, while testing, over the question, and once saved; what was
//                      saved anyway ends with "Saved." and never with done, which may tell of a test that passed
//     then(answer)     once saved; else the page turns back
//   request(resource, change)   the body a save would send, for a test of one's own. Sends nothing
//   post(resource, fn)   for a request of another form that needs the version, such as adding one instruction:
//                    fn(copy) makes it, in its turn. Its answer is kept as the resource. Throws what fn throws
//   words(p, field, resource, change, after)   is p.words()
//   released()       await it before moving what is on the page: it is there at once, or once a press going on has done
//                    what it was aimed at. Every save waits for it before it answers
import { h } from '../dom.js';
import { api, SAVE_LIMIT } from '../api.js';
import { askLeave, say, sentence } from './ui.js';

const SOURCES = {
  mail: ['/api/settings/mail'], confirmations: ['/api/settings/confirmations'], signin: ['/api/settings/signin'], proxies: ['/api/settings/proxies'],
  ai: ['/api/settings/ai'], rules: ['/api/rules'], collections: ['/api/collections'], 'collection-rules': ['/api/collection-rules'],
  users: ['/api/users', 'user', (r) => r.users.map((x) => [x.id, x])],
  groups: ['/api/groups', 'group', (r) => r.groups.map((x) => [x.id, x])],
  attributes: ['/api/attributes', 'attribute', (r) => r.attributes.map((x) => [x.key, x])],
};
const LISTS = { user: 'users', group: 'groups', attribute: 'attributes' };
const MAIL_PORTS = { tls: 993, starttls: 143, none: 143 };
const SENDING_PORTS = { tls: 465, starttls: 587, none: 25 };

const split = (resource) => {
  const at = resource.indexOf('/');
  return at < 0 ? [resource] : [resource.slice(0, at), resource.slice(at + 1)];
};
const pick = (from, names) => Object.fromEntries(names.map((k) => [k, from[k]]));
// What was read tells of a secret with an object; one typed is text, and null removes it.
const secret = (copy, name) => (typeof copy[name] === 'string' || copy[name] === null ? { [name]: copy[name] } : {});
const trimmed = (text) => String(text ?? '').trim();

/* ---------- the requests ---------- */

const BUILD = {
  // Only the chosen kind's fields go: the server leaves the other's as they are.
  mail(copy) {
    const ses = copy.kind === 'ses';
    const security = copy.security || 'tls';
    return {
      ...pick(copy, ['kind', 'require_authenticated_sender', 'version']),
      ...pick(copy, ses ? ['region', 'bucket', 'folder', 'access_key_id'] : ['server', 'login', 'read_folder', 'processed_folder', 'trusted_authserv_id']),
      ...(!ses && { security, port: Number(copy.port) || MAIL_PORTS[security] }),
      accept_for: ses ? copy.ses_accept_for : copy.accept_for,
      interval_minutes: Number(copy.interval_minutes) || 10,
      senders: copy.senders.filter((x) => trimmed(x.address)).map((x) => ({ address: trimmed(x.address), user_id: x.user.id })),
      ...secret(copy, ses ? 'secret_key' : 'password'),
    };
  },
  confirmations: (copy) => ({
    ...pick(copy, ['on', 'server', 'security', 'login', 'from', 'version']), port: Number(copy.port) || SENDING_PORTS[copy.security], ...secret(copy, 'password'),
  }),
  signin(copy) {
    const [web, mcp] = [0, 1].map((i) => trimmed(copy.gateway.audiences[i]));
    return { ...copy, public_url: trimmed(copy.public_url), gateway: { team_name: trimmed(copy.gateway.team_name), audiences: mcp ? [web, mcp] : [web] } };
  },
  proxies: (copy) => ({ cidrs: copy.cidrs.map(trimmed).filter(Boolean), header: trimmed(copy.header), version: copy.version }),
  // A key goes without the steps, so that a fresh install can save one before any model is chosen.
  ai(copy, was) {
    const steps = ['read', 'classify', 'embed'];
    const chosen = steps.some((k) => JSON.stringify(copy[k]) !== JSON.stringify(was[k]));
    const keys = { ...secret(copy, 'anthropic_key'), ...secret(copy, 'openai_key') };
    return { version: copy.version, ...(chosen || !Object.keys(keys).length ? pick(copy, steps) : {}), ...keys };
  },
  rules: (copy) => ({ version: copy.version, rules: copy.rules.filter((r) => trimmed(r.text)).map((r) => ({ ...(r.id > 0 && { id: r.id }), text: r.text })) }),
  collections: (copy) => ({
    version: copy.version, default_id: copy.default_id, collections: copy.collections.map((x) => ({ ...(x.id > 0 && { id: x.id }), name: trimmed(x.name) })),
  }),
  // The rules of somebody removed are gone with the next save of any of them.
  'collection-rules': (copy) => ({
    version: copy.version,
    rules: copy.rules.filter((r) => !r.user_removed).map((r) => ({
      kind: r.kind, ...(r.kind === 'uploader' ? { user_id: r.user?.id ?? r.user_id } : { value: r.value }), collection_id: r.collection?.id ?? r.collection_id,
    })),
  }),
  user: (copy) => ({ name: trimmed(copy.name), email: copy.email, group_ids: copy.groups.map((g) => g.id), version: copy.version, ...(copy.end_sign_in && { end_sign_in: true }) }),
  group: (copy) => ({
    name: trimmed(copy.name), perms: copy.perms, all_collections: copy.all_collections,
    collection_ids: copy.all_collections ? [] : (copy.collections || []).map((x) => x.id).filter(Boolean), version: copy.version, ...(copy.end_sign_in && { end_sign_in: true }),
  }),
  // The server keeps what is left out, and has a version for the rule alone: the rule the new one was made from.
  attribute(copy, was) {
    const body = {};
    for (const k of ['name', 'rule', 'on', 'unsure', 'everywhere', 'on_rows']) if (copy[k] !== was[k]) body[k] = copy[k];
    if ('rule' in body) body.rule_was = was.rule;
    const ids = (x) => JSON.stringify([...(x.collections || [])].sort((a, b) => a - b));
    if (!copy.everywhere && ('everywhere' in body || ids(copy) !== ids(was))) Object.assign(body, { everywhere: false, collections: copy.collections || [] });
    return body;
  },
};
// The routes check nothing when a version is missing, and somebody else's change would be written over.
const UNVERSIONED = ['attribute'];

function build(resource, copy, was) {
  const [kind] = split(resource);
  const body = BUILD[kind](copy, was);
  if (!UNVERSIONED.includes(kind) && !body.version) throw new Error(`No version was read of ${kind}.`);
  return body;
}

const PATHS = { user: '/api/users/', group: '/api/groups/', attribute: '/api/attributes/' };
function send(resource, body) {
  const [kind, id] = split(resource);
  return id === undefined ? api.put(SOURCES[kind][0], body) : api.patch(PATHS[kind] + id, body, { timeout: SAVE_LIMIT });
}

/* ---------- what was read ---------- */

const kept = new Map();
// Read again before their next save: a save of something else has changed the version they share.
const old = new Set();
const FILING = ['collections', 'collection-rules'];
const SHARES = { collections: FILING, 'collection-rules': FILING, group: FILING, user: FILING };

let saves = 0;
const savedAt = new Map();

// What the open panel, and each form in it, was drawn from: { resource, version }. A form sends that version, however
// often the resource is read again meanwhile, so that the server refuses it once somebody else has changed it.
const drawn = new Set();
const drawnOf = (resource) => [...drawn].find((x) => x.resource === resource && !x.form);
function draws(resource, version) {
  const it = drawnOf(resource);
  if (it) it.version = version;
  else drawn.add({ resource, version });
}
// A panel is filled anew.
export const drawnAnew = () => drawn.clear();
// One's own save takes them along.
function follow(resource, sent, version) {
  for (const it of drawn) if (it.resource === resource && it.version === sent) it.version = version;
}

const copyOf = (resource) => structuredClone(kept.get(resource));
function keep(resource, data) {
  kept.set(resource, structuredClone(data));
  old.delete(resource);
  if (!drawnOf(resource)) draws(resource, data.version);
  follow(resource, undefined, data.version);
}
export function held(resource) {
  if (kept.has(resource)) draws(resource, kept.get(resource).version);
  return copyOf(resource);
}

const asking = new Map();
export function read(name) {
  const since = saves;
  const going = asking.get(name);
  // One asked for before a save may answer with what stood before it.
  if (going?.since === since) return going.answer;
  const [path, kind, rows] = SOURCES[name];
  const answer = api.get(path, { timeout: SAVE_LIMIT }).then((got) => {
    // What a save has answered meanwhile is newer than this.
    const newer = (resource) => (savedAt.get(resource) ?? 0) > since;
    if (!rows) { if (!newer(name)) keep(name, got); } else for (const [id, one] of rows(got)) if (!newer(`${kind}/${id}`)) keep(`${kind}/${id}`, one);
    return got;
  }, (e) => {
    // Nothing of a save has been sent yet, whatever became of this.
    throw Object.assign(e, { unanswered: false });
  }).finally(() => { if (asking.get(name)?.answer === answer) asking.delete(name); });
  asking.set(name, { since, answer });
  return answer;
}

async function newest(resource) {
  if (!kept.has(resource) || old.has(resource)) {
    const [kind] = split(resource);
    await read(LISTS[kind] || kind);
  }
  if (!kept.has(resource)) throw new Error('This is gone. Someone else may have deleted it.');
  return kept.get(resource);
}

/* ---------- a press going on ---------- */

// The click comes this long after a finger is lifted at most; often there is none.
const CLICK_MS = 400;
let pressing = null; // the pointer that is down, or 'key'
let behind = [];
let ending = null; // the wait for the click of a press that is lifted

function letGo() {
  press(null);
  const all = behind;
  behind = [];
  for (const go of all) go();
}
function press(by) {
  clearTimeout(ending);
  ending = null;
  pressing = by;
}
// After ms, unless a click comes first.
function lifted(ms) {
  if (pressing === null) return;
  clearTimeout(ending);
  ending = setTimeout(letGo, ms);
}
export const released = () => (pressing === null ? undefined : new Promise((go) => { behind.push(go); }));

const PRESSES = {
  pointerdown: (e) => { if (e.isPrimary && !e.button) press(e.pointerId); },
  pointerup: (e) => { if (e.pointerId === pressing) lifted(CLICK_MS); },
  // Enter clicks on its way down, Space on its way up.
  keydown: (e) => { if (e.key === ' ' && e.target.closest?.('button')) press('key'); },
  keyup: (e) => { if (pressing === 'key' && e.key === ' ') lifted(CLICK_MS); },
  // Once its own handlers have run.
  click: () => lifted(0),
  // The rest are presses that end without a click, some without being lifted here.
  pointercancel: letGo,
  contextmenu: letGo,
  pointermove: (e) => { if (e.pointerId === pressing && !e.buttons && !ending) lifted(CLICK_MS); },
  blur: (e) => { if (e.target === window) letGo(); },
};
for (const [type, on] of Object.entries(PRESSES)) addEventListener(type, on, true);

/* ---------- one at a time ---------- */

// Longer than any request that is meant to take long. One without an answer by then is not cut off: the next no longer
// wait for it.
const LINE_MS = 180_000;
let line = Promise.resolve();
function turn(fn) {
  const mine = line.then(fn);
  line = line.then(() => new Promise((next) => {
    const late = setTimeout(next, LINE_MS);
    mine.catch(() => {}).then(() => { clearTimeout(late); next(); });
  }));
  return mine;
}

function answered(resource, answer, sent) {
  const [kind, id] = split(resource);
  saves += 1;
  savedAt.set(resource, saves);
  follow(resource, sent, answer?.version);
  // An answer without what was saved leaves it to be read again.
  if (answer && (id === undefined ? answer.version : 'name' in answer)) keep(resource, answer);
  else old.add(resource);
  for (const other of SHARES[kind] || []) if (other !== resource) { savedAt.set(other, saves); old.add(other); }
  // Which collections there are stands on each group.
  if (kind === 'collections') for (const name of kept.keys()) if (name.startsWith('group/')) { savedAt.set(name, saves); old.add(name); }
}

// from: what the form saved was drawn from.
async function made(resource, change, from) {
  const was = { ...await newest(resource), ...(from?.version && { version: from.version }) };
  const copy = structuredClone(was);
  return change(copy) === false ? {} : build(resource, copy, was);
}

const save = (resource, change, put, from) => turn(async () => {
  try {
    const body = await made(resource, change, from);
    if (!Object.keys(body).length) return copyOf(resource);
    const answer = await (put ? put(body) : send(resource, body));
    answered(resource, answer, body.version);
    return answer;
  } finally {
    // The press that left a field sent this, and what follows moves and redraws what it is aimed at.
    await released();
  }
});

export const post = (resource, fn) => turn(async () => {
  const was = await newest(resource);
  const { version } = was;
  const answer = await fn(structuredClone(was));
  answered(resource, answer, version);
  return answer;
});

export const request = (resource, change) => made(resource, (copy) => { change(copy); });

/* ---------- from a panel ---------- */

const TILES = {
  mail: ['email'], confirmations: ['email'], signin: ['signin'], proxies: ['signin'], ai: ['ai'], rules: ['filing'], attribute: ['filing'],
  collections: ['collections'], 'collection-rules': ['collections'], user: ['users', 'account'], group: ['users'],
};
const tilesOf = (resource) => TILES[split(resource)[0]];

const later = (text) => (text ? ` ${sentence(text)}` : '');

// What is said of a save that did not work. again() sends the same once more; there: what it was made on still is.
function tell(p, e, { resource, at, undo, again, there = p.open }) {
  if (!there) {
    const why = e.stale ? ' Someone else changed it while you were here, so yours was dropped.' : later(e.message);
    p.ctx.toast(e.unanswered ? `No answer: ${p.name}. It may or may not have been saved.` : `Not saved: ${p.name}.${why}`, { kind: 'bad', sticky: true, dismiss: () => {} });
    return;
  }
  if (e.unanswered) p.unsaved({ again, resource });
  else if (e.stale) p.unsaved({ stale: true, undo, resource });
  else {
    undo?.();
    p.refuse(e.message, at);
  }
}

export async function saveNow(p, resource, change, { undo, at = p.pressed, send: put, ask, done } = {}) {
  const over = p.saving();
  let answer;
  try {
    answer = await save(resource, change, put);
    p.saved(resource);
    p.refuse('', at);
    p.changed(...tilesOf(resource));
  } catch (e) {
    if (p.open && ask?.(e)) return null;
    tell(p, e, { resource, at, undo, again: () => saveNow(p, resource, change, { undo, at, send: put, ask, done }) });
    // It may have been made all the same.
    if (e.unanswered) p.changed(...tilesOf(resource));
    return null;
  } finally {
    over();
  }
  // It is saved, whatever goes wrong in what follows it.
  try { await done?.(answer); } catch (e) { console.error(e); }
  return answer;
}

// after(answer) runs each time what was typed is saved, with what the server said.
export function words(p, field, resource, change, after) {
  const typed = () => field.value.trim();
  const it = {
    field, was: typed(), going: null, refused: null, doubt: false,
    // Typed and not saved.
    left: () => typed() !== it.was,
    // Resolves to whether what stands there is saved.
    async keep() {
      if (it.going) await it.going;
      const now = typed();
      if (now === it.was) return true;
      if (now === it.refused) return false;
      it.going = attempt(now);
      try { return await it.going; } finally { it.going = null; }
    },
  };
  async function attempt(now) {
    it.doubt = false;
    field.removeAttribute('aria-invalid');
    const done = p.saving();
    try {
      const answer = await save(resource, (copy) => change(copy, now));
      it.was = now;
      // It is saved, whatever goes wrong in what follows it.
      try { after?.(answer); } catch (e) { console.error(e); }
      it.refused = null;
      p.settle(field);
      p.saved(resource);
      p.refuse('', field);
      p.changed(...tilesOf(resource));
      return true;
    } catch (e) {
      it.refused = now;
      it.doubt = Boolean(e.unanswered);
      if (!e.unanswered && !e.stale) field.setAttribute('aria-invalid', 'true');
      tell(p, e, { resource, at: field, again: () => { it.refused = null; it.keep(); } });
      if (e.unanswered) p.changed(...tilesOf(resource));
      return false;
    } finally {
      done();
    }
  }
  // Taken away with its panel it loses the focus too, and what was given up is not saved.
  field.addEventListener('blur', () => { if (p.open) it.keep(); });
  field.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.isComposing || (field.tagName === 'TEXTAREA' && e.shiftKey)) return;
    e.preventDefault();
    // Pressed again on what was refused, it is tried again.
    if (!e.repeat) { it.refused = null; it.keep(); }
  });
  field.addEventListener('input', () => { field.removeAttribute('aria-invalid'); p.refuse('', field); });
  return it;
}

/* ---------- tested, then saved ---------- */

const NOT_SAVED = 'Nothing is saved.';
const SHOWN_MS = 1100; // long enough to read that it is saved

export function serverForm(p, resource, o) {
  const bar = h('div', { class: 'finish-area', tabindex: '-1' });
  const words_ = { label: 'Test and save', busy: 'Trying it…', done: 'Saved.', ...o };
  // What is tested is what is saved: the page takes nothing between the two.
  const hold = (on) => { for (const el of bar.parentElement?.children || []) if (el !== bar && !el.matches('.go-back')) el.inert = on; };
  const button = (label, press, kind) => h('button', { type: 'button', class: ['btn', kind], onclick: press }, label);
  const result = (tone, text) => h('p', { class: ['result', tone === 'bad' && 'bad'], role: tone === 'bad' ? 'alert' : 'status' }, h('span', { class: ['dot', tone] }), h('span', null, tone === 'bad' ? sentence(text) : text));
  const show = (...nodes) => {
    // The button pressed goes, and the keyboard would go with it.
    const mine = bar.contains(document.activeElement);
    bar.replaceChildren(h('div', null, nodes));
    bar.replaceChildren(...bar.firstChild.childNodes);
    if (mine) (bar.querySelector('button') || bar).focus({ preventScroll: true });
  };
  const alive = () => p.open && bar.isConnected;
  const from = { resource, version: (drawnOf(resource) || kept.get(resource))?.version, form: true };
  drawn.add(from);
  let marked = null; // the field said to be missing

  function rest(why, failed) {
    hold(false);
    show(why && result('bad', why), h('div', { class: 'finish' }, button(words_.label, press, 'primary'),
      failed && o.anyway?.(failed) && button('Save anyway', () => { hold(true); consider(failed, true); }, 'ghost'),
      button('Cancel', () => { p.clean(bar.parentElement); p.back(); }, 'ghost')));
  }

  function press() {
    marked?.removeAttribute('aria-invalid');
    let missing;
    // Read once to see whether all is there; the request itself is made in its turn.
    const seen = (copy) => { missing = o.fields(copy); return undefined; };
    run(async () => {
      const body = await made(resource, seen, from);
      if (missing?.missing) {
        rest(missing.missing);
        marked = missing.at;
        marked?.setAttribute('aria-invalid', 'true');
        if (marked) p.focus(marked, {});
        return;
      }
      if (!o.test) { await consider({ ok: true }, false); return; }
      show(result('busy', words_.busy));
      const got = await o.test(body).catch((e) => ({ ok: false, message: e.unanswered ? 'No answer came back.' : e.message, error: e }));
      if (!alive()) return;
      if (got.ok) await consider(got, false);
      else rest(`${got.message.replace(/([^.!?…])$/, '$1.')} ${NOT_SAVED}`, got);
    });
  }

  async function consider(got, anyway) {
    const q = o.ask?.(got, { anyway });
    if (!q) { await store(anyway); return; }
    const at = h('div');
    show(!anyway && o.test && result('ok', words_.found || got.message || 'It works.'), at);
    let yes = false;
    const safe = button(q.no || 'Cancel', () => asked.close(), 'ghost');
    const asked = p.ctx.sheet([h('p', null, h('b', null, q.title), h('br'), q.text),
      h('div', { class: 'acts' }, button(q.yes, () => { yes = true; asked.close(); run(() => store(anyway)); }, q.danger ? 'danger' : 'primary'), safe)], {
      label: q.title, at,
      // However it is closed but by its yes, that is the safe answer.
      onClose() {
        if (yes) return;
        rest();
        p.focus(bar.querySelector('button'));
      },
    });
    p.focus(safe);
  }

  async function store(anyway) {
    show(result('busy', 'Saving…'));
    const sent = save(resource, (copy) => { o.fields(copy); }, o.put, from);
    p.sending(bar.parentElement, sent);
    let answer;
    try {
      answer = await sent;
    } catch (e) {
      if (alive()) {
        if (!e.unanswered && !e.stale) { rest(e.message); return; }
        rest();
      }
      tell(p, e, { resource, there: alive(), again: () => { if (alive()) { hold(true); run(() => store(anyway)); } } });
      return;
    }
    p.changed(...tilesOf(resource));
    if (!p.open) return;
    p.clean(bar.parentElement);
    p.saved(resource);
    show(result('ok', anyway ? 'Saved.' : words_.done));
    setTimeout(() => {
      if (!alive()) return;
      hold(false);
      if (o.then) o.then(answer);
      else p.back();
    }, SHOWN_MS);
  }

  // One press at a time, and an error of the page's own is told and does not leave it held.
  async function run(fn) {
    hold(true);
    try { await fn(); } catch (e) {
      console.error(e);
      if (alive()) rest(e.message);
    }
  }

  rest();
  bar.fail = (why) => rest(why);
  return bar;
}

/* ---------- leaving with something typed ---------- */

const TYPED = 'What you typed here is not saved.';
const SENDING = 'Your changes are still being saved. If that fails, they are lost.';
const IN_DOUBT = 'What you typed here may not have been saved.';

// Asks in the panel. landing: a save on its way, resolving to whether it was made: made, there is nothing left to ask.
export function leaveQuestion(p, landing) {
  const said = h('span', null, landing ? SENDING : TYPED);
  const q = askLeave(p.ctx, said, undefined, { foot: true });
  landing?.then((how) => {
    if (how === true) q.leave();
    else { said.textContent = how === 'doubt' ? IN_DOUBT : TYPED; say(said.textContent); }
  });
  return q;
}
