// What a line of changes did: what each thing was before and is now, and the one Undo for all of it. Names and
// rules in it come from documents and people, so they are only ever set as text.
import { busy } from '../api.js';
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { load } from '../activity.js';
import { ask, fromNote, listed, noteEl, readAgain, told } from './claude.js';
import { differ, near, side } from './diff.js';
import { shortWhen } from './things.js';
import { A } from './ui.js';

const clock = (iso) => new Date(iso).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });

// When it was: "18:27", "17:20 to 18:27", with the day before it unless that is today, and
// "Yesterday, 23:55 to today, 00:10" past midnight.
function span(from, at) {
  const day = (iso) => new Date(iso).toDateString();
  const today = day(at) === new Date().toDateString();
  const first = clock(from);
  const last = clock(at);
  const named = (iso) => (day(iso) === new Date().toDateString() ? 'today' : shortWhen(iso).replace('Yesterday', 'yesterday'));
  if (day(from) !== day(at)) return `${shortWhen(from)}, ${first} to ${named(at)}, ${last}`;
  return [!today && shortWhen(at), first === last ? last : `${first} to ${last}`].filter(Boolean).join(', ');
}

// What Undo does. A time in it is written here, as only the page knows the reader's clock.
function doesOf({ does, does_before: before }) {
  if (!before) return does;
  const time = clock(before);
  const day = shortWhen(before);
  const when = day === time ? time : day === 'Yesterday' ? `${time} yesterday` : `${time} on ${day}`;
  const end = /\.(?=\s|$)/;
  return end.test(does) ? does.replace(end, ` before ${when}.`) : `${does} before ${when}.`;
}

/* ---------- before and after ---------- */

const MARKS = { gone: 's', come: 'ins' };
// The space after a marked word is not marked with it.
const marked = (parts) => parts.map(([text, state]) => (state ? [h(MARKS[state], null, text.trimEnd()), text.slice(text.trimEnd().length)] : text));

// One side of a rule. What is empty says so in words.
const half = (name, parts) => h('div', { class: 'dk-side-of' }, h('small', null, name),
  h('p', { class: !parts && 'none' }, parts ? h('bdi', null, marked(parts)) : 'No rule'));

// A rule before and now, with what differs marked. Where they share much, only what stands near a change is shown
// until the whole is asked for.
function compared(c) {
  const box = h('div', { class: 'dk-two' });
  const found = c.was && c.now ? differ(c.was, c.now) : null;
  const short = found && near(found);
  const cut = Boolean(short?.some(([text], i) => text !== found[i][0]));
  const put = (parts) => box.replaceChildren(
    half('Before', parts ? side(parts, 'gone') : c.was && [[c.was, '']]),
    half('Now', parts ? side(parts, 'come') : c.now && [[c.now, '']]));
  put(short);
  if (!cut) return [box];
  const all = h('button', { type: 'button', class: 'btn ghost small dk-whole-rule', 'aria-expanded': 'false', onclick: () => {
    const open = all.getAttribute('aria-expanded') !== 'true';
    all.setAttribute('aria-expanded', String(open));
    all.textContent = open ? 'Show only what changed' : 'Show the whole rule';
    put(open ? found : short);
  } }, 'Show the whole rule');
  return [box, all];
}

// A short value before and now, on one line.
const pair = (c) => h('p', { class: 'dk-pair' }, h('span', { class: 'vh' }, 'was '), c.was ? h('s', null, h('bdi', null, c.was)) : h('span', null, 'Nothing'),
  h('span', { 'aria-hidden': 'true' }, ' → '), h('span', { class: 'vh' }, ', now '), c.now ? h('b', null, h('bdi', null, c.now)) : h('span', null, 'Nothing'));

// One save of a rule: the words around what it changed.
function save(s, act) {
  const found = s.was && s.now ? differ(s.was, s.now) : null;
  // A side that only lost or gained words says it all.
  const has = (state) => found?.some(([, x]) => x === state);
  const show = (state) => h('bdi', null, marked(side(near(found, 4), state)));
  return h('li', { class: s.undone && 'undone' }, h('time', { datetime: s.at }, clock(s.at)),
    h('span', null, !found ? h('bdi', null, s.now || 'No rule') : [has('gone') && show('gone'), has('gone') && has('come') && h('br'), (has('come') || !has('gone')) && show('come')]),
    act);
}

/* ---------- the sheet ---------- */

const undoButton = (label, name, press, more = {}) => {
  const el = h('button', { type: 'button', class: ['btn', more.class], 'aria-label': name, onclick: () => busy(el, press) }, icon('undo', 's'), label);
  return el;
};

export async function seeLine(r, from) {
  const { ctx } = A.st;
  const address = `/api/changes/${r.id}/${r.first}`;
  const read = () => ctx.api.get(address);
  let line;
  try {
    line = await read();
  } catch (e) {
    ctx.toast(e.message, { kind: 'bad' });
    return;
  }
  if (!A.st) return;
  const find = () => (from?.isConnected ? from : document.querySelector(`[data-k="n-${CSS.escape(r.first)}"] .dk-note, .dk-note[data-k="n-${CSS.escape(r.first)}"]`) ?? noteEl(r));
  // Known now, as the note is drawn anew once something is undone.
  const listedIn = Boolean(from?.closest('.of-lately'));
  let handle;
  let back;
  const close = () => handle.close();
  // Which of the lists of saves are open, by the change they are of.
  const open = new Set();
  const body = h('div', { class: 'dk-runbody dk-linebody' });
  const foot = h('div', { class: 'dk-runfoot dk-linefoot' });

  // all: the one for the whole line, after which there is nothing left to look at. The server is told how many
  // things the reader was shown, and refuses where that is no longer so.
  const undo = (undoing, what, all) => async () => {
    const whole = Boolean(all);
    const shown = whole ? { can: all.can } : undefined;
    const after = async (out) => {
      if (whole) close();
      A.st?.refused?.clear();
      ctx.toast(told(r, out), { kind: 'ok' });
      await readAgain(ctx);
      await load();
      if (whole) keepKeyboard();
      else await again();
    };
    try {
      await after(await ctx.api.post(undoing, shown));
    } catch (e) {
      // It deletes something papers carry: that is shown first, from the same note.
      if (e.impact) {
        close();
        const lost = whole ? line.changes.filter((c) => c.deletes) : [];
        const others = lost.length ? all.can - lost.length : 0;
        // Something changed between the question and the answer: it is said, and the line is read again.
        const failed = async (err) => {
          ctx.toast(err.message, { kind: 'bad' });
          await load();
          await seeLine(r, find());
        };
        if (A.st) ask({ ...r, what: lost.map((c) => c.what).join('. ') || what, undo: undoing }, e.impact, from, { then: after, others, body: shown, failed });
        return;
      }
      ctx.toast(e.message || 'Something went wrong', { kind: 'bad' });
      await load();
      await again();
    }
  };
  // The note the sheet came from is drawn anew once all of it is undone, which would leave the keyboard nowhere.
  function keepKeyboard() {
    const on = document.activeElement;
    if (on && on !== document.body && on.id !== 'page') return;
    const note = find();
    let to = note?.querySelector('[data-act="see"]');
    if (!to) {
      to = note?.querySelector('.what') ?? document.querySelector('#page h1');
      if (to) to.tabIndex = -1;
    }
    to?.focus({ preventScroll: true });
  }
  async function again() {
    if (!A.st || !handle.panel.isConnected || handle.panel.closest('.leaving')) return;
    const at = document.activeElement?.dataset?.f;
    try { line = await read(); } catch { return; }
    draw();
    const to = (at && handle.panel.querySelector(`[data-f="${CSS.escape(at)}"]`)) || handle.panel.querySelector('h2');
    if (to.matches('h2')) to.tabIndex = -1;
    to.focus({ preventScroll: true });
  }

  // What stands at the end of a change's line: its own Undo where there are others, else why it has none.
  function actOf(c, alone) {
    if (c.undone) return h('span', { class: 'dk-said' }, 'Undone');
    if (!c.undo) return c.why ? h('span', { class: 'dk-said' }, c.why) : null;
    if (alone) return null;
    const el = undoButton('Undo', `Undo: ${c.what}`, undo(c.undo, c.what), { class: 'small ghost' });
    el.dataset.f = `u-${c.id}`;
    return el;
  }

  function saves(c) {
    if (!(c.steps?.length > 1)) return null;
    const list = h('ol', { class: 'dk-saves' }, c.steps.map((s) => {
      const el = s.undo && undoButton('Undo this save', `Undo the save of ${clock(s.at)}`, undo(s.undo, c.what), { class: 'small ghost' });
      return save(s, s.undone ? h('span', { class: 'dk-said' }, 'Undone') : el || null);
    }));
    const el = h('details', { class: 'dk-fold', open: open.has(c.id), ontoggle: () => (el.open ? open.add(c.id) : open.delete(c.id)) },
      h('summary', null, icon('chevron-right', 's'), `Each of the ${c.steps.length} saves`), list);
    return el;
  }

  const unseen = (c) => c.unseen && h('p', { class: 'hint' }, 'There may be more in collections you can’t see.');

  function papers(c) {
    const list = h('ul', { class: 'changes' }, c.documents.map((d) => listed(d, close)));
    let { next } = c;
    const more = h('button', { type: 'button', class: 'btn small dk-moreb', hidden: !next, onclick: (e) => busy(e.currentTarget, async () => {
      try {
        const got = await ctx.api.get(`/api/changes/${c.id}/papers?after=${encodeURIComponent(next)}`);
        next = got.next;
        const rows = got.documents.map((d) => listed(d, close));
        list.append(...rows);
        more.hidden = !next;
        rows[0]?.querySelector('a')?.focus();
      } catch (err) {
        ctx.toast(err.message, { kind: 'bad' });
      }
    }) }, 'Show more');
    return [list, more, unseen(c)];
  }

  function one(c, alone) {
    // One paper names itself: its Undo stands at the end of its own row.
    if (!alone && c.documents?.length === 1 && !c.next) {
      const row = listed(c.documents[0], close);
      row.append(actOf(c, false) ?? '');
      return h('li', { class: ['dk-onepaper', c.undone && 'undone'] }, h('ul', { class: 'changes' }, row), unseen(c));
    }
    const inside = c.documents ? papers(c) : c.rule ? compared(c) : (c.was || c.now) ? pair(c) : null;
    const head = !alone && h('div', { class: 'dk-linehead' }, h('div', null, h('h3', null, h('bdi', null, c.what)), c.tally && h('small', null, c.tally)), actOf(c, alone));
    // Why a change alone can't be undone is said at the foot.
    const said = alone && c.undone ? actOf(c, true) : null;
    return h('li', { class: c.undone && 'undone' }, head, inside, saves(c), said);
  }

  function draw() {
    const { changes, undo: all } = line;
    const alone = changes.length === 1;
    body.replaceChildren(h('ul', { class: 'dk-changes' }, changes.map((c) => one(c, alone))));
    foot.replaceChildren(...[
      listedIn && h('button', { type: 'button', class: 'btn ghost', onclick: close }, icon('chevron-left', 's'), 'Back to lately'),
      h('p', { class: 'dk-does' }, line.undone ? 'All of this has been undone.' : all ? doesOf(all) : line.stays),
      all?.at && undoButton(all.of === 1 ? 'Undo' : all.can === all.of ? (all.of === 2 ? 'Undo both' : `Undo all ${all.of}`) : `Undo ${all.can} of ${all.of}`,
        `Undo: ${line.what}`, undo(all.at, line.what, all), { class: 'undo-all' }),
    ].filter(Boolean));
    foot.hidden = !foot.textContent;
  }
  const who = line.claude ? (line.who ? `Claude, for ${line.who}` : 'Claude') : line.who;
  // A thing alone in its line has no head of its own, so what it alone counts is said here.
  const count = line.tally || (line.changes.length === 1 && !line.changes[0].documents && line.changes[0].tally);
  const content = document.createDocumentFragment();
  content.append(
    h('div', { class: 'dk-runhead' }, h('h2', null, h('bdi', null, line.what)),
      h('p', { class: 'dk-why' }, [who, count, span(line.from, line.at)].filter(Boolean).join(' · ')),
      h('button', { type: 'button', class: 'icon-btn dk-x', 'aria-label': 'Close', onclick: close }, icon('close'))),
    body, foot);
  draw();
  handle = ctx.sheet(content, { label: 'What changed', wide: true, onClose: () => back?.() });
  handle.panel.classList.add('dk-runsheet', 'dk-linesheet');
  back = fromNote(handle, find);
}
