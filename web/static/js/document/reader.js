// The pages or the text of the document.
import { h, clear, mark } from '../dom.js';
import { stepLabel, thumb } from '../common.js';
import { draw } from '../document.js';
import { st, url } from './state.js';

export function reader() {
  const d = st.doc;
  if (d.status === 'processing') {
    return h('div', { class: 'paper waiting' }, h('div', { class: 'passkey-wait' }, h('span', { class: 'spinner big' }), h('p', { class: 't2' }, stepLabel(d) + '…')));
  }
  if (st.mode === 'text') return textReader();
  const img = (n) => h('img', { src: `/api/documents/${d.id}/pages/${n}`, alt: `Page ${n} of ${d.pages}`, loading: 'lazy', decoding: 'async' });
  if (d.photo) return h('div', { class: 'photo-stage' }, img(1));
  return h('article', { class: 'paper scan', 'aria-label': `Page ${st.page} of ${d.pages}` }, img(st.page));
}

// Each page's text is fetched when it scrolls into view.
function textReader() {
  const d = st.doc;
  const blocks = Array.from({ length: Math.max(1, d.pages) }, (_, i) => {
    const body = h('span', { class: 'text-body t2' }, 'Loading…');
    return { n: i + 1, body, el: h('div', { class: 'text-page' }, h('span', { class: 'pb' }, `Page ${i + 1}`), body) };
  });
  const load = async (b) => {
    const mine = st;
    try {
      const t = await st.ctx.api.get(url(`/text?page=${b.n}${st.q ? '&q=' + encodeURIComponent(st.q) : ''}`));
      if (st !== mine) return;
      b.body.className = 'text-body';
      clear(b.body).append(...(t.text ? mark(t.text, t.ranges) : [h('span', { class: 't3' }, 'No text on this page')]));
    } catch (e) {
      if (st === mine) { b.body.className = 'text-body t2'; b.body.textContent = e.message; }
    }
  };
  if ('IntersectionObserver' in window) {
    st.observer = new IntersectionObserver((entries) => {
      for (const e of entries) {
        if (!e.isIntersecting) continue;
        st.observer.unobserve(e.target);
        load(blocks.find((b) => b.el === e.target));
      }
    }, { rootMargin: '400px' });
    blocks.forEach((b) => st.observer.observe(b.el));
  } else blocks.forEach(load);
  if (st.jump) {
    const target = blocks[st.jump - 1];
    st.jump = 0;
    if (target) requestAnimationFrame(() => target.el.scrollIntoView({ block: 'start' }));
  }
  return h('article', { class: 'paper text-mode', 'aria-label': 'Text of the document' }, blocks.map((b) => b.el));
}

export function strip() {
  const d = st.doc;
  if (st.mode !== 'page' || d.pages < 2 || d.photo || d.status === 'processing') return null;
  return h('div', { class: 'pager-strip', role: 'group', 'aria-label': 'Pages' },
    Array.from({ length: d.pages }, (_, i) => h('button', {
      type: 'button', 'aria-current': String(st.page === i + 1), 'aria-label': `Page ${i + 1}`,
      onclick: () => { st.page = i + 1; draw(); },
    }, thumb(d), h('div', { class: 'pn' }, i + 1))));
}
