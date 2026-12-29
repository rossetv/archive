// What lies where on the desk, for whom, and the line at the top right that says what needs them.
import { h } from '../dom.js';
import { load } from '../activity.js';
import { icon } from '../icons.js';
import { reviewable } from '../review/pile.js';
import { came } from './came.js';
import { changed } from './changed.js';
import * as pile from './pile.js';
import { pinned, rest } from './rest.js';
import { strangers, strangersLarge } from './strangers.js';
import { trouble, troubleLarge } from './trouble.js';
import { A, lettersOf, rulesOf } from './ui.js';

// What lies in the pile's place, the first that applies. lies: whose the papers on the pile are, if there are any.
// An old answer cannot say that nothing has come up since, so the cup waits for a new one: the place stays empty.
export function inPlace({ lies, rules, letters, broken, fresh, stale }) {
  if (lies) return 'pile';
  if (rules) return 'rule';
  if (letters) return 'letters';
  if (broken) return 'trouble';
  if (stale) return 'nothing';
  return fresh ? 'new' : 'cup';
}

const many = (n, one) => `${n} ${one}${n === 1 ? '' : 's'}`;
const listed = (parts) => (parts.length > 1 ? `${parts.slice(0, -1).join(', ')} and ${parts.at(-1)}` : parts[0]);

// What needs this person, in words; what it says when nothing does.
export function needs({ papers, letters, rules, lies, fresh }) {
  const all = papers + letters + rules;
  if (all) return `${listed([papers && many(papers, 'paper'), letters && many(letters, 'letter'), rules && many(rules, 'instruction')].filter(Boolean))} ${all === 1 ? 'needs' : 'need'} you`;
  if (lies) return 'Nothing needs you';
  return fresh ? 'Ready' : 'All settled';
}

function line(papers, letters, rules, lies) {
  const { data, stale } = A.st;
  if (stale) {
    return h('div', { class: 'dk-state old', 'data-key': 'old', role: 'status' }, h('span', null, 'Couldn’t refresh. This may be out of date.'),
      h('button', { type: 'button', class: 'btn small ghost', onclick: load }, 'Try again'));
  }
  const said = needs({ papers, letters, rules, lies, fresh: data.new });
  return trouble() ?? h('div', { class: ['dk-state', !(papers + letters + rules) && 'ok'], 'data-key': 'line' }, h('i'), h('span', null, said));
}

const head = (state) => h('div', { class: 'dk-head', 'data-box': '', 'data-key': 'head' }, h('h1', { class: 'title-1' }, 'Activity'), state);

// The desk without anything on it but what says why.
export const emptyDesk = (says, whole = false) => h('div', { class: 'dk-desk' }, head(null), h('div', { class: 'dk-top' }, h('div', { class: ['dk-main', whole && 'dk-whole'] }, says)));

// Draws it all anew from A.st, whose own is where the pile lies. On a desk already shown that is opaque to patch().
export function drawDesk(own) {
  const mine = A.st;
  const { data, ctx, stale } = mine;
  const letters = lettersOf(mine);
  const rules = rulesOf(mine);
  const lies = pile.lies();
  const back = pile.canGoBack();
  const papers = lies === 'mine' ? reviewable(data.needs_look_causes, data.needs_look_total, ctx.can) : 0;
  const place = mine.stands = inPlace({ lies, rules: rules.length, letters: letters.length, broken: data.warnings.length, fresh: data.new, stale });
  const beside = letters.length > 0 && place !== 'letters';
  const main = {
    pile: () => rules.length > 0 && pinned(),
    letters: strangersLarge,
    trouble: troubleLarge,
    nothing: () => null,
  }[place] ?? (() => rest(place));
  const low = [beside && strangers(), changed(beside ? 2 : 4)].filter(Boolean);
  return h('div', { class: 'dk-desk' },
    head(line(papers, letters.length, rules.length, lies)),
    h('div', { class: 'dk-top', 'data-box': '', 'data-key': 'top' },
      h('div', { class: `dk-main dk-has-${place}`, 'data-box': '', 'data-key': 'main' },
        own.isConnected ? h('div', { 'data-own': '', 'data-key': 'pile' }) : own, main(),
        // Once no paper waits, the way back to the last one answered stands where the pile lay.
        back && place !== 'pile' && h('button', { type: 'button', class: 'btn ghost dk-back', 'data-key': 'back', 'data-f': 'back', onclick: pile.goBack }, icon('chevron-left', 's'), 'Back to the last paper')),
      h('div', { class: 'dk-side', 'data-box': '', 'data-key': 'side' }, came(),
        low.length > 0 && h('div', { class: 'dk-low', 'data-box': '', 'data-key': 'low' }, low))));
}
