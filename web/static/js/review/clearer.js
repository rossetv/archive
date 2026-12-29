// Clearer words for a rule that keeps causing questions: a quiet button in the foot of the Review card, and what it
// opens beside the card. It is never a step of the sitting: no count holds it, no answer waits for it, and leaving it
// alone is an answer too.
import { h, clear } from '../dom.js';
import { icon } from '../icons.js';
import { api, busy } from '../api.js';
import { loadStyles } from '../shell.js';
import { announce } from '../toast.js';
import { diff } from '../settings/diff.js';

const LABEL = 'A clearer rule';
const glide = () => (matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth');
const nameOf = ({ name, line }) => name || `line ${line}`;
const settings = ({ kind, key, id }) => (kind === 'attribute' ? `#/settings/attributes/${key}` : `#/settings/rules/${id}`);
export const raised = (n) => `Asked about or corrected on ${n} papers`;

// ctx is the page's. leave() puts the keyboard back on the question; changed() has the pile draw the offer again.
export function clearer(ctx, { leave, changed }) {
  let offer = null;
  // Which question it is offered with.
  let asked = null;
  // Taken or turned down at this visit, whatever a paper read before that still says.
  const gone = new Set();

  const opener = h('button', { type: 'button', class: 'btn ghost rv-clearer-open', 'aria-expanded': 'false', 'aria-controls': 'rv-clearer', hidden: true, onclick: () => (panel.hidden ? open() : shut(true)) },
    icon('sparkle', 's'), LABEL);
  const panel = h('section', { class: 'rv-clearer', id: 'rv-clearer', role: 'dialog', 'aria-labelledby': 'rv-clearer-name', tabindex: '-1', hidden: true });
  // On a phone what lies under the card makes room for it.
  const size = new ResizeObserver(() => document.documentElement.style.setProperty('--rv-clearer-height', `${panel.offsetHeight}px`));
  size.observe(panel);
  // A press elsewhere on the desk passes it over; one on the paper or an answer leaves it open.
  const outside = (e) => { if (!panel.hidden && !e.target.closest?.('.dk-pile, .toasts')) shut(false); };
  addEventListener('pointerdown', outside);

  function open() {
    draw();
    panel.hidden = false;
    opener.setAttribute('aria-expanded', 'true');
    panel.focus({ preventScroll: true });
    panel.scrollIntoView({ block: 'nearest', behavior: glide() });
  }

  // back gives the keyboard back, up the place on the page.
  function shut(back, up = back) {
    const had = panel.contains(document.activeElement);
    // In one column opening scrolled down to it, so closing goes back up to the question. Somebody who has scrolled
    // on until it was out of sight stays where they are.
    const r = panel.getBoundingClientRect();
    const followed = up && !panel.hidden && matchMedia('(width < 900px)').matches && r.bottom > 0 && r.top < innerHeight;
    panel.hidden = true;
    opener.setAttribute('aria-expanded', 'false');
    // Once the next question, where one has come, has its height.
    if (followed) requestAnimationFrame(() => panel.parentElement?.querySelector(':scope > .rv-bar').scrollIntoView({ block: 'nearest', behavior: glide() }));
    if (!back && !had) return;
    if (opener.hidden) leave();
    else opener.focus({ preventScroll: true });
  }

  // Another question may have come with an offer of its own while this one was answered.
  const drop = (o) => {
    gone.add(o.id);
    if (offer?.id === o.id) {
      opener.hidden = true;
      shut(true);
    }
    changed();
  };

  async function use(o) {
    try {
      await api.post(`/api/rule-offers/${o.id}/use`);
    } catch (e) {
      // Nothing was saved, and the words were written for a rule that is no more.
      if (e.status === 409) {
        drop(o);
        ctx.toast('Not saved: the rule has changed since.', { kind: 'bad', action: { label: 'See the rule', fn: () => ctx.navigate(settings(o.subject)) } });
      } else ctx.toast(e.message, { kind: 'bad' });
      return;
    }
    drop(o);
    ctx.toast('Rule saved. New papers follow it.', { kind: 'ok', undo: async () => {
      await api.post(`/api/rule-offers/${o.id}/undo`);
      gone.delete(o.id);
      changed();
    } });
  }

  async function keep(o) {
    try {
      await api.post(`/api/rule-offers/${o.id}/keep`);
    } catch (e) {
      // A rule that reads otherwise by now has nothing left to keep.
      if (e.status === 409) drop(o);
      else ctx.toast(e.message, { kind: 'bad' });
      return;
    }
    drop(o);
    announce('You kept this rule as it is');
  }

  function draw() {
    const o = offer;
    clear(panel).append(
      h('div', { class: 'rv-clearer-top' },
        h('div', null, h('h3', { id: 'rv-clearer-name' }, `${LABEL} for ${nameOf(o.subject)}`), h('p', null, raised(o.papers))),
        h('button', { type: 'button', class: 'icon-btn small', 'aria-label': 'Close', onclick: () => shut(true) }, icon('close', 's'))),
      h('div', { class: 'adv' },
        h('p', null, o.reason),
        h('div', { class: 'adv-k' }, 'Now'),
        // What the new words leave out is struck.
        h('p', { class: 'rv-clearer-was' }, diff(o.was, o.words).filter((r) => r.tag !== 'ins').flatMap((r) => (r.tag ? [h('del', null, r.text.trimEnd()), ' '] : [r.text]))),
        h('div', { class: 'adv-k' }, 'Clearer'),
        // Only what is new in it is marked, so that five lines need not be compared by eye.
        h('div', { class: 'adv-fix' }, diff(o.was, o.words).filter((r) => r.tag !== 'del').flatMap((r) => (r.tag ? [h('mark', null, r.text.trimEnd()), ' '] : [r.text])))),
      h('div', { class: 'adv-acts' },
        h('button', { type: 'button', class: 'btn small', onclick: (e) => busy(e.currentTarget, () => use(o)) }, 'Use this'),
        h('button', { type: 'button', class: 'btn small ghost', onclick: (e) => busy(e.currentTarget, () => keep(o)) }, 'Keep mine')));
  }

  return {
    opener, panel,
    get there() { return !opener.hidden; },
    // With each question drawn: what comes with it, or nothing. Open, it stays for the question it was opened on only,
    // though the next may offer the same words.
    show(next, question) {
      const now = next && !gone.has(next.id) ? next : null;
      if (now) loadStyles('settings/advice');
      const same = now && offer?.id === now.id && asked === question;
      offer = now;
      asked = question;
      if (!same && !panel.hidden) shut(false, true);
      opener.hidden = !now;
      if (now) opener.setAttribute('aria-label', `${LABEL} for ${nameOf(now.subject)}`);
    },
    // Whether Escape was for it.
    escape(e) {
      if (panel.hidden || !(panel.contains(e.target) || e.target === opener)) return false;
      shut(true);
      return true;
    },
    stop() {
      size.disconnect();
      removeEventListener('pointerdown', outside);
    },
  };
}
