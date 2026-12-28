// What can stand in the pile's place besides papers and envelopes.
import { h } from '../dom.js';

// what: 'rule', an instruction alone; 'new', an Archive nothing has come into; 'cup', nothing needs anybody.
export const rest = (what) => h('section', { class: `dk-clear dk-${what}`, 'data-key': what });

// The instruction's note, lying on the pile.
export const pinned = () => null;
