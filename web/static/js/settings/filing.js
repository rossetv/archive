// Filing's tile and panel. The panel is four modules in one frame: the line on top, what goes through filed documents,
// the sheet of instructions, and beside them the card of details.
import { h } from '../dom.js';
import * as ask from './ask.js';
import * as attributes from './attributes.js';
import * as reprocess from './reprocess.js';
import * as rules from './rules.js';
import { tileHead } from './parts.js';

// rules/<id> is an instruction or a clash, attributes/<key> a detail; without the second part, the whole of it.
function named(arg) {
  const [list, ...rest] = (arg || '').split('/');
  const name = rest.join('/') || undefined;
  return { rule: list === 'rules' ? name : undefined, key: list === 'attributes' ? name : undefined };
}

export const tile = {
  open: 'Open Filing',
  draw: () => [tileHead('Filing')],
};

export const panel = {
  title: 'Filing', width: 1160, height: 790, styles: ['ask', 'rules', 'advice', 'reprocess', 'attributes', 'attribute', 'taxonomy'],
  async fill(p, arg) {
    const { rule, key } = named(arg);
    const askBox = h('div', { class: 'tell-box' });
    const runs = h('div', { class: 'runs' });
    const sheet = h('div', { class: 'sheet-box' });
    const details = h('div', { class: 'side details' });
    p.body.append(askBox, h('div', { class: 'two filing' }, h('div', { class: 'thing' }, runs, sheet), details));

    // The parts call each other, and one may answer before the next is there.
    let line;
    let list;
    let card;
    const changed = (now) => { line?.listsChanged?.(now); p.changed('filing'); };
    const drawn = Promise.all([
      Promise.resolve(rules.sheet?.(sheet, p, { arg: rule, changed, askBox })).then((it) => { list = it; }),
      Promise.resolve(attributes.details?.(details, p, { key, changed })).then((it) => { card = it; }),
    ]);
    line = ask.askLine?.(askBox, p, {
      instructions: () => list?.held(),
      added: (now) => list?.added(now),
      attributesChanged: () => card?.redraw(),
    });
    const strips = reprocess.strips?.(p.ctx, { onEdit: (run) => list?.reworded(run), onChange: (now) => list?.watched(now) });
    if (strips) runs.append(strips);
    await drawn;
  },
};
