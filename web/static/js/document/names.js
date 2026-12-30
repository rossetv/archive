// What a box for a name or an ID offers as one types: those there are that hold what was typed, and the adding of it.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { sameName, spelled } from '../common.js';

// How long a list may take before the box does without it.
const PATIENCE_MS = 5000;

// Whether a mouse is pressed: a list that goes then would move what is under it before the press is a click.
let pressed = false;
addEventListener('mousedown', () => { pressed = true; }, true);
addEventListener('mouseup', () => { pressed = false; }, true);

// An ID as it is matched: spaces, dashes, dots and capitals make no difference.
const bare = (id) => id.replace(/[\s.\p{Pd}]/gu, '').toUpperCase();

// What there is of one kind for what was typed, just that first, and whether it can be taken at its word: one of them
// is called so, or none is anything like it. ids, for those known by an ID; of, the sender whose values alone count.
export async function lookUp(api, kind, typed, { ids, of } = {}) {
  const { values = [] } = await api.get(`/api/values/${kind}?q=${encodeURIComponent(typed)}${of ? `&of=${encodeURIComponent(of())}` : ''}`, { timeout: PATIENCE_MS });
  const found = ids
    ? values.flatMap((v) => (v.ids ?? []).filter((id) => bare(id).includes(bare(typed)))
      .map((id) => ({ name: id, count: v.count, exact: bare(id) === bare(typed) })))
    // Two stored names may differ by an apostrophe alone, so the very spelling comes before what the server calls the same.
    : values.map((v) => ({ name: v.name, id: v.id, count: v.count, exact: sameName(v.name, typed), very: spelled(v.name, typed) }));
  found.sort((a, b) => Boolean(b.very) - Boolean(a.very) || b.exact - a.exact || (b.count ?? 0) - (a.count ?? 0));
  return { found, sure: Boolean(typed) && (!found.length || found[0].exact) };
}

// The list under a box. look(typed) is a lookUp(); take(name, ref, e) gets what was chosen, ref being {id} or
// {name}, and e the click on its row, if it was one.
// Returns the list; enter(), which takes at once only what was typed, or the adding of it where that is all there is,
// and else points at the nearest and waits to be told; settle(), which only says whether it would be taken;
// lit(), the row pointed at; known(typed), the ref of what was typed where the list already tells; and
// unanswered(), whether the list was made without an answer. With retry, Enter then looks up again and adds nothing.
export function offers(input, listId, { look, take, retry = false }) {
  let latest = 0;
  let timer;
  let drawn = null; // the text the rows stand for
  let word = null; // what is sent for that text, where it can be taken at its word
  let unanswered = false; // the look-up for that text failed
  let at = -1;
  let asked = 0; // the Enter that may still choose: typing or another Enter ends it

  const list = h('div', { class: 'drop glass solid offers', id: listId, role: 'listbox', 'aria-label': 'Suggestions', hidden: true });
  for (const [name, value] of Object.entries({ role: 'combobox', 'aria-autocomplete': 'list', 'aria-controls': listId, 'aria-expanded': 'false' })) input.setAttribute(name, value);
  // A redraw may keep the box and swap the list beside it.
  const beside = () => input.nextSibling;
  const rows = () => [...beside().children];
  const over = () => !input.isConnected || Boolean(input.dataset.done);

  const lit = () => rows()[at];

  function point(to) {
    at = to;
    rows().forEach((row, i) => row.setAttribute('aria-selected', String(i === at)));
    if (at < 0) input.removeAttribute('aria-activedescendant');
    else {
      input.setAttribute('aria-activedescendant', rows()[at].id);
      rows()[at].scrollIntoView({ block: 'nearest' });
    }
  }
  function show(on) {
    const box = beside();
    if (!box) return;
    box.hidden = !on || !box.firstChild;
    input.setAttribute('aria-expanded', String(!box.hidden));
    if (box.hidden) return;
    box.style.top = `${input.offsetTop + input.offsetHeight + 4}px`;
    box.scrollIntoView({ block: 'nearest' });
  }
  const row = (name, ref, i, label = name, lead = null) => h('div', { class: 'm-item', role: 'option', id: `${listId}-${i}`, 'aria-selected': 'false',
    // A press would take the keyboard from the box, which hands over what it holds when it is left.
    onmousedown: (e) => e.preventDefault(), onclick: (e) => take(name, ref, e) }, lead, h('span', null, label));

  async function fill() {
    const mine = ++latest;
    const typed = input.value.trim();
    clearTimeout(timer);
    // With no list to go by, adding is still said.
    const got = await look(typed).catch(() => ({ found: [], sure: false, unanswered: true }));
    // A row pointed at meanwhile is about to be taken, and stays.
    if (mine !== latest || over() || lit()) return;
    // The server, which knows every stored name, matches one that is spelled another way.
    const ref = (v) => (v.id && (v.very || !v.exact) ? { id: v.id } : { name: v.name });
    const made = got.found.map((v, i) => row(v.name, ref(v), i));
    if (typed && !got.found.some((v) => v.exact)) made.push(row(typed, { name: typed }, made.length, `Add “${typed}”`, icon('plus', 's')));
    clear(beside()).append(...made);
    drawn = typed;
    unanswered = Boolean(got.unanswered);
    word = !got.sure ? null : got.found.length && got.found[0].very ? ref(got.found[0]) : { name: typed };
    point(-1);
  }

  // Whether what is typed can be taken at its word; if not, the nearest is pointed at.
  async function settle() {
    const typed = input.value.trim();
    const mine = ++asked;
    // Asked again, as a row lit by the failed try would keep the list from being filled.
    if (unanswered) point(-1);
    if (drawn !== typed || !rows().length || unanswered) await fill();
    if (mine !== asked || over() || drawn !== typed) return false;
    if (word) return true;
    input.focus({ preventScroll: true });
    show(true);
    if (rows().length) point(0);
    return false;
  }
  async function enter() {
    if (lit() && !(retry && unanswered)) lit().click();
    else if (await settle()) take(drawn, word);
  }

  input.addEventListener('input', () => {
    asked++;
    point(-1);
    clearTimeout(timer);
    timer = setTimeout(() => fill().then(() => show(document.activeElement === input)), 150);
  });
  // A redraw leaves the box a list with nothing in it.
  const refill = () => !rows().length && fill();
  input.addEventListener('click', async () => {
    await refill();
    show(document.activeElement === input);
  });
  const left = () => { if (document.activeElement !== input) show(false); };
  input.addEventListener('blur', () => {
    if (pressed) addEventListener('mouseup', () => setTimeout(left), { once: true });
    else left();
  });
  input.addEventListener('keydown', async (e) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    if (!rows().length) {
      e.preventDefault();
      await refill();
    }
    const { length } = rows();
    // A list for other words than those typed offers nothing that was asked for.
    if (!length || drawn !== input.value.trim()) return;
    e.preventDefault();
    show(true);
    const by = e.key === 'ArrowDown' ? 1 : -1;
    point(at < 0 ? (by > 0 ? 0 : length - 1) : (at + by + length) % length);
  });
  fill();
  return { list, enter, settle, lit, known: (typed) => (drawn === typed ? word : null), unanswered: () => unanswered };
}
