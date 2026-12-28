// One paper, large.
import { h, clear } from '../dom.js';
import { T, M, S, title } from './state.js';

export function openPaper(id, { among = [], from } = {}) {
  T.among = among.map((d) => d.id);
  T.from = from?.getBoundingClientRect ? from.getBoundingClientRect() : from ?? null;
  S.paper = Number(id);
  return M.commit();
}

export function closePaper() {
  if (!S.paper) return Promise.resolve(true);
  S.paper = null;
  return M.commit();
}

// The paper whose view is up, to give it the focus back.
let shown = null;

export function drawPaper() {
  const host = T.viewEl;
  if (!host) return;
  const id = S.paper;
  const was = shown;
  shown = id;
  if (!id) {
    clear(host);
    if (was) (T.openEl.hidden ? T.deskEl : T.openEl).querySelector(`.l-card[data-id="${was}"]`)?.focus({ preventScroll: true });
    return;
  }
  const name = h('h2', { id: 'l-view-title' }, 'Loading');
  const link = h('a', { class: 'btn', href: `#/doc/${id}` }, 'Open');
  const cross = h('button', { type: 'button', class: 'btn', 'data-nav': true, onclick: () => closePaper() }, 'Close');
  const box = h('div', { class: 'l-view-box', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'l-view-title' }, name, link, cross);
  host.replaceChildren(box);
  cross.focus({ preventScroll: true });
  M.ctx.api.get(`/api/documents/${id}`).then((d) => {
    if (box.isConnected) name.textContent = title(d);
  }, (e) => { if (box.isConnected) name.textContent = e.message; });
}
