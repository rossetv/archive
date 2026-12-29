// The Trash: what was moved there, each paper at the day it goes. This puts the parts together.
import { h, clear } from './dom.js';
import { icon } from './icons.js';
import { addStylesheet } from './common.js';
import { replace } from './router.js';
import { st, kept, open, close, load, redraw, shown, searching, may, days, asked } from './trash/state.js';
import { where, takeFrom, onChange, arrived, abandon } from './trash/place.js';
import { empty, anyRestoring } from './trash/actions.js';
import { drawTray } from './trash/tray.js';
import { drawDay } from './trash/day.js';
import { drawFolders } from './trash/folders.js';
import { showPaper, hidePaper } from './trash/view.js';
import { drawAsk } from './trash/ask.js';
import { drawFoot } from './trash/foot.js';
import { forget } from './trash/filed.js';
import * as words from './trash/words.js';

export { RESTORING, restoring, DELETING, deletePending, sendDelete, isGone, deletedWords } from './trash/actions.js';

// The screen's slots, filled anew at each drawing.
let ui = null;
// Whether the address has just changed under the reader, which is when a grown paper moves.
let moving = false;
// The day laid out, which a paper opened from it closes back into.
let laid = null;
let hash = '';
// The reading of the list on its way, if any.
let reading = null;
// Set while the list is read after something this person did elsewhere in the app, which its own message has told.
let told = false;
// On a phone emptying stands at the page's end, and comes last for the keyboard too.
const narrow = matchMedia('(width < 700px)');

export async function render(root, params, ctx) {
  addStylesheet('/css/trash.css');
  if (!ctx.can('view') || !(ctx.can('restore') || ctx.can('empty_trash'))) {
    const why = ctx.can('view') ? 'Ask an admin if a document needs removing.' : 'Your groups don’t let you view documents. Ask an admin if you need to.';
    root.append(h('div', { class: 'column' }, h('div', { class: 'empty' }, icon('trash', 'xl'),
      h('h2', null, 'Trash isn’t available to you'), h('p', null, why))));
    return;
  }
  forget();
  open(ctx, draw);
  const slot = () => h('div', { class: 'td-slot' });
  ui = {
    n: h('span', { class: 'td-n', role: 'status' }),
    state: h('span', { class: 'td-state' }),
    empty: may('empty') && h('button', { type: 'button', class: 'btn td-empty', 'data-key': 'empty', onclick: () => empty() }, 'Empty Trash…'),
    desk: slot(), ask: slot(), folders: slot(), foot: slot(),
  };
  ui.head = h('div', { class: 'td-head' }, h('h1', { class: 'title-1', tabindex: '-1' }, 'Trash'), ui.n, ui.state);
  ui.page = h('div', { class: 'column wide td-page' }, ui.head, ui.foot, ui.desk, ui.ask, ui.folders);
  root.append(ui.page);
  placeEmpty();
  narrow.addEventListener('change', placeEmpty);
  onChange(() => { moving = true; redraw(); moving = false; });
  redraw();
  addEventListener('archive:uploaded', reread);
  reading = load();
  await reading;
}

// Something changed elsewhere in the app, such as by an Undo on a message. A read on its way may answer with what was
// there before.
function reread(e) {
  const mine = st;
  reading = reading.then(async () => {
    if (st !== mine) return;
    // An upload says what it added, and takes nothing out of the Trash.
    told = !e.detail;
    await load();
    told = false;
  });
}

function placeEmpty() {
  if (ui?.empty) (narrow.matches ? ui.page : ui.head).append(ui.empty);
}

export function move(params, fresh) {
  const { paper, day } = where();
  if (fresh && (paper || day)) replace(location.hash, { over: true, ...(paper && laid && { under: laid }) });
  arrived();
}

export function destroy() {
  removeEventListener('archive:uploaded', reread);
  narrow.removeEventListener('change', placeEmpty);
  hidePaper({ still: true });
  if (location.hash.startsWith('#/doc/')) kept.at = hash;
  close();
  ui = null;
  laid = null;
}

// A paper or a day that the list does not have is left for the Trash itself.
function check() {
  if (st.phase === 'loading' || st.phase === 'failed') return;
  const { paper, day } = where();
  if (paper && !st.rows.some((d) => d.id === paper)) {
    if (abandon() && !told) st.ctx.toast(words.NOT_THERE);
  } else if (day && !paper && !(day === 'claude' ? asked().length : days().some((d) => d.day === day))) {
    abandon();
  }
}

const put = (slot, el) => { if (slot.firstChild !== el) slot.replaceChildren(...(el ? [el] : [])); };

function draw() {
  if (!ui) return;
  check();
  const { paper, day } = where();
  const at = document.activeElement;
  const key = ui.page.contains(at) && at.dataset.key;
  const loaded = st.phase !== 'loading' && st.phase !== 'failed';
  ui.n.textContent = loaded && st.total ? words.count(st.total, searching() ? shown().length : st.total) : '';
  ui.state.textContent = loaded && st.waiting ? words.waitingFor(st.waiting, may('restore') || may('trash')) : '';
  if (ui.empty) {
    ui.empty.hidden = !loaded || !st.total;
    ui.empty.disabled = anyRestoring();
  }
  // With a day laid out it takes the tray's place.
  put(ui.desk, (loaded && drawDay()) || drawTray());
  put(ui.ask, loaded ? drawAsk() : null);
  put(ui.folders, drawFolders());
  put(ui.foot, drawFoot());
  if (key && !at.isConnected) ui.page.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus({ preventScroll: true });
  if (!loaded) return;
  if (paper) showPaper(paper, { from: takeFrom(), still: !moving });
  else hidePaper({ still: !moving });
  laid = paper ? laid : day;
  hash = location.hash;
}
