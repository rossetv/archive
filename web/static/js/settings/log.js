import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { when, head, leaveRows, failed } from './ui.js';

const LOG_KINDS = [['', 'All'], ['signin', 'Sign-ins'], ['settings', 'Settings'], ['users', 'Users'], ['upload_links', 'Upload links'], ['trash', 'Trash'], ['claude', 'Claude']];
const CLOCK = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' });
let logKind = '';

export async function log(c, ctx) {
  const body = h('tbody');
  const more = h('div', { class: 'more' });
  let cursor = '';
  let drawn = 0;
  let back = () => {};
  // The filter whose rows are in the table, and whether any read has put them there.
  let shown = logKind;
  let filled = false;
  const press = () => kinds.querySelectorAll('button').forEach((b, i) => {
    const on = LOG_KINDS[i][0] === logKind;
    b.classList.toggle('on', on);
    b.setAttribute('aria-pressed', String(on));
  });
  const load = async (append) => {
    const mine = ++drawn;
    const kind = logKind;
    const q = new URLSearchParams({ limit: '50' });
    if (kind) q.set('kind', kind);
    if (append && cursor) q.set('cursor', cursor);
    let r;
    try {
      r = await api.get('/api/security-log?' + q);
    } catch (e) {
      if (mine !== drawn) return;
      back();
      // With no rows to go back to, the failure takes their place.
      if (!filled) {
        const retry = () => { back = leaveRows(c); load(false); };
        body.replaceChildren(h('tr', null, h('td', { colspan: '4' }, failed(e, retry))));
        return;
      }
      // The chip goes back to the rows still there, which "Show more" carries on from.
      logKind = shown;
      press();
      throw e;
    }
    // A filter pressed since has the list.
    if (mine !== drawn) return;
    back();
    shown = kind;
    filled = true;
    if (!append) body.replaceChildren();
    // A line that counts an hour's refusals also says when the last one was.
    const detail = (e) => [e.last_at && `last at ${CLOCK.format(new Date(e.last_at))}`, e.subject].filter(Boolean).join(', ');
    body.append(...r.entries.map((e) => h('tr', null,
      h('td', { class: 't2 when' }, when(e.at)),
      h('td', null, e.what, detail(e) && h('div', { class: 't2' }, detail(e)), h('div', { class: 't3 on-phone' }, [e.who, e.where].filter(Boolean).join(' · '))),
      h('td', { class: 'hide-phone t2' }, h('div', { class: 'unbroken' }, e.who)), h('td', { class: 'hide-phone t3' }, h('div', { class: 'unbroken' }, e.where)))));
    if (!body.children.length) body.append(h('tr', null, h('td', { class: 't2', colspan: '4' }, 'Nothing logged here yet.')));
    cursor = r.next_cursor;
    more.replaceChildren(...(cursor ? [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => load(true).catch((err) => ctx.toast(err.message, { kind: 'bad' }))) }, 'Show more')] : []));
  };
  const kinds = h('div', { class: 'kinds' }, LOG_KINDS.map(([k, l]) => h('button', {
    type: 'button', class: ['chip small', logKind === k && 'on'], 'aria-pressed': String(logKind === k),
    onclick: () => {
      logKind = k;
      press();
      back = leaveRows(c);
      load(false).catch((err) => ctx.toast(err.message, { kind: 'bad' }));
    },
  }, l)));
  c.append(head('Security log', 'Sign-ins, setting and user changes, upload links, Trash emptied and Claude connections.'), kinds,
    h('div', { class: 'card' }, h('table', { class: 'tbl log' },
      h('thead', null, h('tr', null, h('th', null, 'When'), h('th', null, 'What'), h('th', { class: 'hide-phone' }, 'Who'), h('th', { class: 'hide-phone' }, 'From'))), body)), more);
  await load(false);
}
