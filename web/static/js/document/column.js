// The pages of a document one below the other: a slot for each, at a height of its own, so that where every page
// stands is known without asking the browser.
import { h } from '../dom.js';

const GAP = 28;

export function pageColumn(doc) {
  const total = Math.max(1, doc.pages);
  const slots = Array.from({ length: total }, (_, i) => {
    const n = i + 1;
    const face = h('div', { class: 'face' });
    const leaf = h('div', { class: ['leaf', !doc.photo && 'paper'], role: 'group', 'aria-label': `Page ${n} of ${total}` }, face);
    // top is where the leaf starts, from the top of the column.
    return { n, el: h('div', { class: 'slot' }, leaf), leaf, face, layers: new Map(), key: '', w: 0, h: 0, pad: 0, top: 0 };
  });
  const el = h('div', { class: ['pages-column', doc.photo && 'photo'] }, slots.map((s) => s.el));
  let shared = 0;

  return {
    el,
    slots,
    // The widest page, and the height of them all.
    width: 0,
    height: 0,
    // Gives each slot the size box(n) says, but for those stays(slot) holds back. Returns whether one was.
    lay(box, common, stays = () => false) {
      let top = 0;
      let waits = false;
      this.width = 0;
      if (shared !== common) {
        shared = common;
        el.style.setProperty('--page-width', `${common}px`);
      }
      for (const s of slots) {
        const to = box(s.n);
        const differs = to.w !== s.w || to.h !== s.h || to.pad !== s.pad;
        if (differs && stays(s)) waits = true;
        else if (differs) {
          Object.assign(s, to);
          s.el.style.height = `${s.h + 2 * s.pad}px`;
          s.leaf.style.top = `${s.pad}px`;
          s.leaf.style.height = `${s.h}px`;
        }
        const own = s.w === common ? '' : `${s.w}px`;
        if (s.leaf.style.width !== own) s.leaf.style.width = own;
        s.top = top + s.pad;
        top += s.h + 2 * s.pad + GAP;
        this.width = Math.max(this.width, s.w);
      }
      this.height = top - GAP;
      return waits;
    },
  };
}
