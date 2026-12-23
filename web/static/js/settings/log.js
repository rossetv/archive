import { h } from '../dom.js';
import { api, busy } from '../api.js';
import { when, head, leaveRows } from './ui.js';

const LOG_KINDS = [['', 'All'], ['signin', 'Sign-ins'], ['settings', 'Settings'], ['users', 'Users'], ['upload_links', 'Upload links'], ['trash', 'Trash'], ['claude', 'Claude']];
let logKind = '';

export async function log(c, ctx) {
  const body = h('tbody');
  const more = h('div', { class: 'more' });
  let cursor = '';
  let drawn = 0;
  let back = () => {};
  const load = async (append) => {
    const mine = ++drawn;
    const q = new URLSearchParams({ limit: '50' });
    if (logKind) q.set('kind', logKind);
    if (append && cursor) q.set('cursor', cursor);
    let r;
    try {
      r = await api.get('/api/security-log?' + q);
    } catch (e) {
      if (mine !== drawn) return;
      back();
      throw e;
    }
    // A filter pressed since has the list.
    if (mine !== drawn) return;
    back();
    if (!append) body.replaceChildren();
    body.append(...r.entries.map((e) => h('tr', null,
      h('td', { class: 't2 when' }, when(e.at)),
      h('td', null, e.what, e.subject && h('div', { class: 't2' }, e.subject), h('div', { class: 't3 on-phone' }, [e.who, e.where].filter(Boolean).join(' · '))),
      h('td', { class: 'hide-phone t2' }, h('div', { class: 'unbroken' }, e.who)), h('td', { class: 'hide-phone t3' }, h('div', { class: 'unbroken' }, e.where)))));
    if (!body.children.length) body.append(h('tr', null, h('td', { class: 't2', colspan: '4' }, 'Nothing logged here yet.')));
    cursor = r.next_cursor;
    more.replaceChildren(...(cursor ? [h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => load(true).catch((err) => ctx.toast(err.message, { kind: 'bad' }))) }, 'Show more')] : []));
  };
  const kinds = h('div', { class: 'kinds' }, LOG_KINDS.map(([k, l]) => h('button', {
    type: 'button', class: ['chip small', logKind === k && 'on'], 'aria-pressed': String(logKind === k),
    onclick: (e) => {
      logKind = k;
      kinds.querySelectorAll('button').forEach((b) => { b.classList.toggle('on', b === e.currentTarget); b.setAttribute('aria-pressed', String(b === e.currentTarget)); });
      back = leaveRows(c);
      load(false).catch((err) => ctx.toast(err.message, { kind: 'bad' }));
    },
  }, l)));
  c.append(head('Security log', 'Sign-ins, setting and user changes, upload links, Trash emptied and Claude connections.'), kinds,
    h('div', { class: 'card' }, h('table', { class: 'tbl log' },
      h('thead', null, h('tr', null, h('th', null, 'When'), h('th', null, 'What'), h('th', { class: 'hide-phone' }, 'Who'), h('th', { class: 'hide-phone' }, 'From'))), body)), more);
  await load(false);
}
