// What is marked on the paper: the words the answers to open questions are printed in, and where the document's IDs
// were read.
import { h } from '../dom.js';
import { draw } from '../document.js';
import { showAnswer } from './callout.js';
import { url } from './state.js';

let questions = [];
// Where each ID is printed, as {key, page, box}.
let places = [];
const ears = new Set();
const redos = new Set();

// The pages with an open question. listen(fn) calls fn() as they change, and returns what ends that.
export const asked = {
  pages: [],
  listen(fn) {
    ears.add(fn);
    return () => ears.delete(fn);
  },
};

// list: per open question {at, number, ask, answers: [{at, page, box, value}]}. number is 0 where there is only one.
export function setQuestions(list) {
  if (JSON.stringify(list) === JSON.stringify(questions)) return;
  questions = list;
  asked.pages = [...new Set(list.flatMap((q) => q.answers.map((a) => a.page)).filter(Boolean))].sort((a, b) => a - b);
  redos.forEach((redo) => redo());
  ears.forEach((fn) => fn());
}

function setPlaces(list) {
  if (JSON.stringify(list) === JSON.stringify(places)) return;
  places = list;
  redos.forEach((redo) => redo());
}

const percent = (part) => `${part * 100}%`;
const at = (box) => ({ left: percent(box.x), top: percent(box.y), width: percent(box.w), height: percent(box.h) });
const over = (a, b) => a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;

// The frames of one page's answers, those keep(box) takes. Two answers printed in the same words share one.
export function framesOf(n, layer, keep = () => true) {
  for (const q of questions) {
    const shared = new Map();
    for (const a of q.answers) {
      if (a.page !== n || !a.box || !keep(a.box)) continue;
      const key = JSON.stringify(a.box);
      shared.set(key, [...shared.get(key) ?? [], a]);
    }
    for (const list of shared.values()) {
      const [{ at: answer, box }] = list;
      layer.append(h('button', {
        type: 'button', class: 'asked-box', 'data-at': `${q.at}-${answer}`,
        'aria-label': `${q.number ? `Question ${q.number}, ` : ''}possible answer: ${list.map((a) => a.value).join(' or ')}. ${q.ask}`,
        style: at(box),
        onclick: () => showAnswer(q.at, answer),
      }, q.number > 0 && h('span', { class: 'asked-n', 'aria-hidden': 'true' }, String(q.number))));
    }
  }
}

// The boxes of one page.
function boxes(n, layer) {
  framesOf(n, layer);
  const framed = questions.flatMap((q) => q.answers.filter((a) => a.page === n && a.box).map((a) => a.box));
  for (const p of places) {
    // A question framing the same words has its frame there.
    if (p.page === n && !framed.some((box) => over(box, p.box))) layer.append(h('span', { class: 'read-box', 'data-of': p.key, style: at(p.box) }));
  }
}

// Frames the answers on the pages of a scroll. Returns what stops doing so as they change.
export function frames(scroll) {
  const redo = scroll.decorate(boxes);
  redos.add(redo);
  return () => redos.delete(redo);
}

// The outline of the ID whose row is pointed at or holds the keyboard is filled in.
function lightUp(root) {
  const key = root.querySelector('.drow.id-row:is(:hover, :focus-within)')?.dataset.key;
  root.querySelectorAll('.read-box').forEach((box) => box.classList.toggle('lit', box.dataset.of === key));
}

// Asks where the IDs are printed, and again when they change. The server opens the file for it, so only once the
// page is drawn, and never for a scan.
function readPlaces(st, onDraw) {
  let shown = '';
  let frame;
  let gone = false;
  const look = () => {
    const d = st.doc;
    const ids = (d.attributes || []).filter((v) => v.account).map((v) => [v.key, v.account.value_id, v.account.id]);
    const now = JSON.stringify([d.file_info, d.photo, ids]);
    if (now === shown) return;
    shown = now;
    setPlaces([]);
    if (!ids.length || d.photo) return;
    const path = url('/places');
    const ask = () => st.ctx.api.get(path).then((r) => { if (!gone && now === shown) { setPlaces(r.places); lightUp(st.root); } }, () => {});
    frame = requestAnimationFrame(() => { frame = requestAnimationFrame(ask); });
  };
  look();
  const stop = onDraw(look);
  return () => {
    gone = true;
    cancelAnimationFrame(frame);
    stop();
    setPlaces([]);
  };
}

export function mountMarks({ st, scroll, onDraw }) {
  const stop = scroll && frames(scroll);
  const forget = scroll && readPlaces(st, onDraw);
  const events = new AbortController();
  // Looked at a moment later, when the pointer or the keyboard has arrived where it goes.
  const later = () => setTimeout(lightUp, 0, st.root);
  for (const type of ['pointerover', 'focusin', 'focusout']) st.root.addEventListener(type, later, { signal: events.signal });
  // The questions stand one at a time on a phone.
  const phone = matchMedia('(width < 700px)');
  const paper = matchMedia('print');
  let drawn = phone.matches;
  const redraw = () => {
    // Laid out for paper, the window has the paper's width, and a redraw would take from the print what was put there.
    if (paper.matches || phone.matches === drawn) return;
    drawn = phone.matches;
    draw();
  };
  phone.addEventListener('change', redraw);
  addEventListener('afterprint', redraw);
  return () => {
    forget?.();
    stop?.();
    events.abort();
    phone.removeEventListener('change', redraw);
    removeEventListener('afterprint', redraw);
  };
}
