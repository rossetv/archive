// A tab left open while Archive is updated: it says so, and loads the new version when that loses nothing.
import { h } from './dom.js';
import { api, saving, session, updatedTo, writeWaiting } from './api.js';
import { toast } from './toast.js';

const SAID = 'Archive was updated';
const RELOADED = 'archive-updated';

// Screens and uploads already say what a page being left would lose; a dialog marks what was typed into it.
const wouldLose = () => saving() || writeWaiting()
  || !dispatchEvent(new Event('beforeunload', { cancelable: true }))
  || Boolean(document.querySelector('.sheet-layer [data-typed]'));

function reload() {
  // Asked in words: Safari on a phone asks nothing of its own before a reload.
  if (wouldLose()) toast('Save or finish what you started first, then reload.', { kind: 'bad' });
  else location.reload();
}

// Reloads in place of showing a screen, when nothing is unsaved. Once a version, so that a server that keeps
// answering with another cannot send the page round.
export function loadFresh() {
  const to = updatedTo();
  if (!to || session.get(RELOADED) === to || wouldLose()) return false;
  session.set(RELOADED, to);
  // Where the browser refuses to keep it, nothing would stop a second reload.
  if (session.get(RELOADED) !== to) return false;
  location.reload();
  return true;
}

// Asks which version is serving, for a script that would not load: it may be one an update took away.
export async function updated() {
  await api.get('/api/me', { ask: false }).catch(() => {});
  return Boolean(updatedTo());
}

export const updatedCard = () => h('div', { class: 'column' }, h('div', { class: 'empty', role: 'alert' },
  h('h2', null, SAID),
  h('p', null, 'Reload to open this page.'),
  h('div', { class: 'actions' }, h('button', { type: 'button', class: 'btn primary', onclick: reload }, 'Reload'))));

addEventListener('archive:updated', () => toast(SAID, { sticky: true, dismiss: () => {}, action: { label: 'Reload', fn: reload } }));
