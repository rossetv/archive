// The head of a document on a narrow window, above the paper, and the sheet that holds the rest of its details.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { sheet } from '../sheet.js';
import { draw, refresh } from '../document.js';
import { askLine, askSheet, callout, kindOf, newlyAsked, otherKept } from './callout.js';
import { st as open, pill } from './state.js';
import { along, head, summary, details, tags, note, addAttribute, actions, historyList, fitBoxes, savepill } from './side.js';

const phone = matchMedia('(width < 700px)');

const answerAt = (panel, key) => panel.querySelector(`[data-answer="${key}"] > button`) ?? panel.querySelector('.answers :is(input, button)');

// The sheet behind a phone's line, pointed at answer j of question i where a frame was pressed.
export function openQuestion(i, j) {
  const mine = open;
  const key = j === undefined ? null : `${i}-${j}`;
  if (mine.ask) Object.assign(mine.ask, { pointed: key }, key && { at: i });
  if (mine.asking) {
    draw();
    if (key) answerAt(mine.asking.panel, key)?.focus();
    return;
  }
  // The line, pressed twice, must not answer what comes up under the finger.
  if (mine.ask) newlyAsked(mine.ask);
  const content = askSheet(callout());
  if (!content) return;
  const onClose = () => {
    const { panel, byDraw } = opened;
    mine.asking = null;
    if (mine.ask) mine.ask.pointed = null;
    // A date typed and not set is handed over, as the sheet of the details hands over its boxes.
    if (!byDraw) panel.querySelectorAll('input').forEach((box) => { if (!box.dataset.done) box.commit?.(); });
  };
  const opened = sheet(content, { label: content.querySelector('h2').lastChild.textContent, wide: true, stay: true, onClose });
  mine.asking = opened;
  // Escape in a box puts the box back, and leaves the sheet.
  opened.panel.addEventListener('keydown', (e) => { if (e.key === 'Escape' && e.target.matches('input')) e.stopPropagation(); });
  const pointed = key && answerAt(opened.panel, key);
  if (pointed) pointed.focus();
  else opened.panel.querySelector('[aria-label="Close"]').focus({ preventScroll: true });
}

export function shutQuestion(mine) {
  if (!mine.asking) return;
  mine.asking.byDraw = true;
  mine.asking.close();
  // The sheet goes by itself from under the finger: the second tap of a double one is not for what was behind it.
  addEventListener('click', (e) => {
    if (e.detail < 2) return;
    e.preventDefault();
    e.stopPropagation();
  }, { capture: true, signal: AbortSignal.timeout(1000) });
}

// Fills the line on the tabs, or empties it. The tabs grow to hold it.
export function setLine(host, parts) {
  if (!parts) host.replaceChildren();
  else if (host.firstChild) refresh(host.firstChild, h('div', { class: 'ask-host' }, parts));
  else host.append(h('div', { class: 'ask-host' }, parts));
  host.parentElement.classList.toggle('has-line', Boolean(parts));
}

export function mountHead({ st, wide, els, onDraw }) {
  const events = new AbortController();
  const fillSheet = () => {
    const panel = st.sheet?.panel;
    if (!panel) return;
    panel.querySelector('.panel-head h2').textContent = st.doc.title || st.doc.file;
    // A phone says on its tabs that a document is in the Trash, and has the whole notice here.
    refresh(panel.querySelector('.panel-body'), h('div', { class: 'panel-body' }, phone.matches && st.doc.in_trash && callout(), details(true), tags(), note(), addAttribute(), actions(), historyList()));
  };

  const openDetails = () => {
    const mine = st;
    const close = h('button', { type: 'button', class: 'icon-btn', 'aria-label': 'Close', onclick: () => mine.sheet.close() }, icon('close'));
    // A box hands over what it holds a moment after it is left, and by then the document may be left too.
    const handOver = () => {
      const { panel } = mine.sheet;
      mine.sheet = null;
      mine.root.querySelector('#savepill')?.removeAttribute('aria-hidden');
      panel.querySelectorAll('input').forEach((box) => { if (!box.dataset.done) box.commit?.(); });
    };
    mine.sheet = sheet(h('div', { class: 'doc-sheet' }, h('div', { class: 'panel-head' }, h('h2'), close, h('span', { class: 'sheet-pill', role: 'status' }, pill())), h('div', { class: 'panel-body' })),
      { label: 'Details', wide: true, onClose: handOver });
    // Escape in a box puts the box back, and leaves the sheet.
    mine.sheet.panel.addEventListener('keydown', (e) => { if (e.key === 'Escape' && e.target.matches('input, textarea, select')) e.stopPropagation(); });
    mine.root.querySelector('#savepill')?.setAttribute('aria-hidden', 'true');
    fillSheet();
    // Not the first box, which would bring up a phone's keyboard.
    close.focus({ preventScroll: true });
  };

  const paper = matchMedia('print');
  let drawnWide = wide.matches;
  // The line, where a wider window hid it from under the keyboard before the draw.
  let fromLine = null;
  const render = () => {
    // Drawn at the paper's width, so that the check once it has printed sees the difference.
    if (paper.matches) drawnWide = wide.matches;
    if (wide.matches) {
      els.head.replaceChildren();
      setLine(st.ctx.navLine, null);
      shutQuestion(st);
      return;
    }
    // Across a phone's width the notice and the line take each other's place, and the keyboard goes along.
    const onNotice = document.activeElement.closest('.doc-top :is(.callout, .td-kept)');
    const onLine = !phone.matches && (st.ctx.navLine.contains(document.activeElement) || (fromLine && document.activeElement === document.body));
    fromLine = null;
    const card = callout();
    // On a phone what asks something is a line on the tabs, so that nothing stands above the page. The way to the kept
    // scan asks nothing and has no room there, so it stays in sight here.
    const asks = phone.matches ? kindOf(card) : null;
    const next = h('div', null, along(savepill()), head(), summary(openDetails), asks ? st.doc.in_trash && otherKept(st.doc) : card);
    if (els.head.firstChild) refresh(els.head.firstChild, next);
    else {
      els.head.append(next);
      fitBoxes(next);
    }
    // Before the sheet shuts, so that it does not hand the keyboard back to a line that is going.
    setLine(st.ctx.navLine, asks ? askLine(card) : null);
    const heir = onNotice && asks ? st.ctx.navLine.querySelector('button') : onLine && els.head.querySelector('.callout button, .td-kept button');
    if (heir) heir.focus({ preventScroll: true });
    if (!['questions', 'look', 'claude'].includes(asks)) shutQuestion(st);
    // Built only for an open sheet: its piece of the page is a picture to fetch.
    else if (st.asking) {
      const content = askSheet(card);
      const { panel } = st.asking;
      panel.setAttribute('aria-label', content.querySelector('h2').lastChild.textContent);
      refresh(panel.querySelector('.ask-sheet'), content);
    }
    fillSheet();
  };

  // The boxes move to the other layout: what is being typed is handed over first, as leaving it would.
  // The browser takes the keyboard from what the new width hides before it tells of the width.
  let hidden = null;
  document.addEventListener('focusout', (e) => {
    if (paper.matches || e.target.getClientRects().length) return;
    if (wide.matches !== drawnWide) hidden = e.target;
    if (!phone.matches && st.ctx.navLine.contains(e.target)) fromLine = e.target;
  }, { capture: true, signal: events.signal });
  const cross = () => {
    // Laid out for paper, the window has the paper's width, which says nothing of the window.
    if (paper.matches || wide.matches === drawnWide) return;
    drawnWide = wide.matches;
    const box = (document.activeElement === document.body && hidden) || document.activeElement;
    hidden = null;
    // Where the keyboard was, to give it back to what stands there in the other layout.
    const held = box.closest('.doc-side, .doc-top, .doc-sheet, .ask-sheet');
    const { field } = box.dataset;
    const row = box.closest('.drow')?.dataset.key;
    // A question keeps what is typed into it, and draws it again.
    if (box.matches(':is(.doc-side, .doc-top, .doc-sheet, .ask-sheet) :is(input, textarea, select)') && !box.closest('.callout') && !box.dataset.done) {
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
    side.replaceChildren(...(on ? [details(), tags(), note(), historyList()].filter(Boolean) : []));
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
    setLine(st.ctx.navLine, null);
  };
}
