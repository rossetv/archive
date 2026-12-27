// Fills the scroll with the pictures of the pages: how large each is shown, and what stands there until it has come.
import { h } from '../dom.js';
import { fadeOver, standIn } from '../common.js';

export function pictures(doc, store) {
  const lease = store.lease();

  // The size of page n on screen, with the room kept above and below it.
  function box(n, { fit, room, z, high }) {
    const ratio = store.at(n).ratio ?? store.guess();
    let w = fit;
    let pad = 0;
    if (doc.photo) {
      // A receipt is shown by width and scrolled, not squeezed to the window's height.
      w = Math.min(fit * 0.86, 2 * ratio > 5 ? 480 : (high * 0.8) / ratio);
      pad = fit * 0.06;
    } else if (ratio > 2.6) w = Math.min(fit, 560);
    else if (ratio < 0.95) w = Math.min(Math.max(room, fit), fit * 1.25);
    w = Math.round(w * z);
    return { w, h: Math.round(w * ratio), pad: Math.round(pad * z) };
  }

  function image(slot, p) {
    const had = slot.face.querySelector('img:not(.page-soft)');
    // One already on screen is swapped in one go, with no frame between the two. It stays the same element, as a
    // press on one that is taken away before it is let go is no click.
    if (had) {
      had.decoding = 'sync';
      had.src = p.src;
      return;
    }
    const soft = slot.face.querySelector('.page-soft');
    const img = h('img', { alt: `Page ${slot.n} of ${doc.pages}`, draggable: 'false', decoding: 'async', src: p.src });
    if (soft && fadeOver(soft, img)) {
      slot.face.replaceChildren(soft, img);
      return;
    }
    img.classList.add('page-in');
    img.onanimationend = () => img.classList.remove('page-in');
    slot.face.replaceChildren(img);
  }

  const failed = (slot) => h('div', { class: 'page-fail', role: 'alert' },
    h('p', null, 'This page couldn’t be shown.'),
    h('button', {
      type: 'button', class: 'btn small', onclick: () => {
        // The button goes, and would take the keyboard with it.
        slot.leaf.tabIndex = -1;
        slot.leaf.focus({ preventScroll: true });
        store.retry(slot.n);
      },
    }, 'Try again'));

  const waiting = (slot) => h('div', { class: 'page-wait' }, h('span', { class: 'spinner' }), h('span', null, `Page ${slot.n}`));

  return {
    box,
    // The shape of the picture page n shows, height over width.
    picture: (n) => (store.at(n).state === 'ok' ? store.at(n).ratio : null),
    draw(slot) {
      const p = store.at(slot.n);
      const state = p.state === 'idle' ? 'waiting' : p.state;
      const key = `${state} ${p.src}`;
      if (slot.key === key) return;
      slot.key = key;
      slot.leaf.dataset.state = state;
      if (state === 'waiting') slot.leaf.setAttribute('aria-busy', 'true');
      else slot.leaf.removeAttribute('aria-busy');
      if (state === 'ok') image(slot, p);
      else if (state === 'failed') slot.face.replaceChildren(failed(slot));
      else slot.face.replaceChildren(...[slot.n === 1 && standIn(doc.id), waiting(slot)].filter(Boolean));
    },
    want: (ns, view) => lease.want(ns, (n) => box(n, view).w),
    taps: (n) => store.at(n).state === 'ok',
    drop: lease.drop,
    listen: store.listen,
    end: lease.end,
  };
}
