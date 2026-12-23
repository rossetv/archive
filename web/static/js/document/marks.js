// What is marked on the paper: the words the answers to open questions are printed in.
import { h } from '../dom.js';
import { draw } from '../document.js';
import { showAnswer } from './callout.js';

let questions = [];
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

const percent = (part) => `${part * 100}%`;

// The boxes of one page. Two answers printed in the same words share one.
function boxes(n, layer) {
  for (const q of questions) {
    const places = new Map();
    for (const a of q.answers) {
      if (a.page !== n || !a.box) continue;
      const key = JSON.stringify(a.box);
      places.set(key, [...places.get(key) ?? [], a]);
    }
    for (const list of places.values()) {
      const [{ at, box }] = list;
      layer.append(h('button', {
        type: 'button', class: 'asked-box', 'data-at': `${q.at}-${at}`,
        'aria-label': `${q.number ? `Question ${q.number}, ` : ''}possible answer: ${list.map((a) => a.value).join(' or ')}. ${q.ask}`,
        style: { left: percent(box.x), top: percent(box.y), width: percent(box.w), height: percent(box.h) },
        onclick: () => showAnswer(q.at, at),
      }, q.number > 0 && h('span', { class: 'asked-n', 'aria-hidden': 'true' }, String(q.number))));
    }
  }
}

// Frames the answers on the pages of a scroll. Returns what stops doing so as they change.
export function frames(scroll) {
  const redo = scroll.decorate(boxes);
  redos.add(redo);
  return () => redos.delete(redo);
}

export function mountMarks({ scroll }) {
  const stop = scroll && frames(scroll);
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
    stop?.();
    phone.removeEventListener('change', redraw);
    removeEventListener('afterprint', redraw);
  };
}
