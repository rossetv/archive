// The head of a document on a narrow window, above the paper, and the sheet that holds the rest of its details.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { sheet } from '../sheet.js';
import { draw, refresh } from '../document.js';
import { callout } from './callout.js';
import { pill } from './state.js';
import { along, head, summary, details, tags, note, actions, historyList, fitBoxes, savepill } from './side.js';

export function mountHead({ st, wide, els, onDraw }) {
  const events = new AbortController();
  const fillSheet = () => {
    const panel = st.sheet?.panel;
    if (!panel) return;
    panel.querySelector('.panel-head h2').textContent = st.doc.title || st.doc.file;
    refresh(panel.querySelector('.panel-body'), h('div', { class: 'panel-body' }, details(true), tags(), note(), actions(), historyList()));
  };

  const openDetails = () => {
    const mine = st;
    const close = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => mine.sheet.close() }, icon('close'));
    // A box hands over what it holds a moment after it is left, and by then the document may be left too.
    const handOver = () => {
      const { panel } = mine.sheet;
      mine.sheet = null;
      mine.root.querySelector('#savepill')?.removeAttribute('aria-hidden');
      els.head.removeAttribute('aria-hidden');
      panel.querySelectorAll('input').forEach((box) => { if (!box.dataset.done) box.commit?.(); });
    };
    mine.sheet = sheet(h('div', { class: 'doc-sheet' }, h('div', { class: 'panel-head' }, h('h2'), close, h('span', { class: 'sheet-pill', role: 'status' }, pill())), h('div', { class: 'panel-body' })),
      { label: 'Details', wide: true, onClose: handOver });
    // Escape in a box puts the box back, and leaves the sheet.
    mine.sheet.panel.addEventListener('keydown', (e) => { if (e.key === 'Escape' && e.target.matches('input, textarea, select')) e.stopPropagation(); });
    mine.root.querySelector('#savepill')?.setAttribute('aria-hidden', 'true');
    // What the head says behind the sheet the sheet says too, and once is enough.
    els.head.setAttribute('aria-hidden', 'true');
    fillSheet();
    // Not the first box, which would bring up a phone's keyboard.
    close.focus({ preventScroll: true });
  };

  const paper = matchMedia('print');
  let drawnWide = wide.matches;
  const render = () => {
    // Drawn at the paper's width, so that the check once it has printed sees the difference.
    if (paper.matches) drawnWide = wide.matches;
    if (wide.matches) {
      els.head.replaceChildren();
      return;
    }
    // Its pill stands beside the way back: under the title it would cover the line of details.
    const next = h('div', null, along(savepill()), head(null), summary(openDetails), callout());
    if (els.head.firstChild) refresh(els.head.firstChild, next);
    else {
      els.head.append(next);
      fitBoxes(next);
    }
    fillSheet();
  };

  // The boxes move to the other layout: what is being typed is handed over first, as leaving it would.
  // The browser takes the keyboard from what the new width hides before it tells of the width.
  let hidden = null;
  document.addEventListener('focusout', (e) => {
    if (!paper.matches && wide.matches !== drawnWide && !e.target.getClientRects().length) hidden = e.target;
  }, { capture: true, signal: events.signal });
  const cross = () => {
    // Laid out for paper, the window has the paper's width, which says nothing of the window.
    if (paper.matches || wide.matches === drawnWide) return;
    drawnWide = wide.matches;
    const box = (document.activeElement === document.body && hidden) || document.activeElement;
    hidden = null;
    // Where the keyboard was, to give it back to what stands there in the other layout.
    const held = box.closest('.doc-side, .doc-top, .doc-sheet');
    const { field } = box.dataset;
    const row = box.closest('.drow')?.dataset.key;
    // A question keeps what is typed into it, and draws it again.
    if (box.matches(':is(.doc-side, .doc-top, .doc-sheet) :is(input, textarea, select)') && !box.closest('.callout') && !box.dataset.done) {
      box.commit?.();
      box.blur();
    }
    if (wide.matches) st.sheet?.close();
    draw();
    const kept = document.activeElement;
    // A sheet on its way out still holds the keyboard for a moment.
    if (!held || (kept !== document.body && kept.isConnected && !kept.closest('[inert]'))) return;
    const same = (field && st.root.querySelector(`.docframe [data-field="${field}"]`))
      || (row && st.root.querySelector(`.docframe .drow[data-key="${row}"] .edit`));
    same?.focus({ preventScroll: true });
    // What is shut away in the sheet leaves the page with the keyboard.
    if (document.activeElement !== same) document.getElementById('page').focus({ preventScroll: true });
  };

  // Paper has no sheet to open: what a narrow window keeps in one is laid under the pages for as long as it prints.
  const print = (on) => {
    if (wide.matches) return;
    const side = st.root.querySelector('.docframe > .doc-side');
    side.replaceChildren(...(on ? [details(), tags(), note(), historyList()] : []));
    fitBoxes(side);
  };

  render();
  const stop = onDraw(render);
  wide.addEventListener('change', cross);
  addEventListener('beforeprint', () => print(true), events);
  addEventListener('afterprint', () => {
    print(false);
    // The window may have changed size meanwhile.
    cross();
  }, events);
  return () => {
    stop();
    events.abort();
    wide.removeEventListener('change', cross);
  };
}
