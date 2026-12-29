// The list's own listeners, among them the news of files added from anywhere.
import { T, M } from './state.js';
import { added, filed } from './data.js';
import { heal } from './pick.js';
import { patchTurn } from './card.js';
import { otherTabs } from '../upload.js';

export function listen(target, type, fn, opts) {
  target.addEventListener(type, fn, opts);
  M.stops.push(() => target.removeEventListener(type, fn, opts));
}

export function dropEvents() {
  // Picks in piles may still be waiting for their ids, with nothing else due to ask again.
  listen(window, 'online', () => heal());
  // The wait for new arrivals is short again, as after coming back to the tab.
  listen(window, 'archive:uploaded', () => { T.since = Date.now(); added(); });
  listen(window, 'archive:filed', (e) => e.detail.push(filed()));
  listen(window, 'archive:queued', (e) => e.detail.forEach(patchTurn));
  const tabs = otherTabs();
  if (tabs) listen(tabs, 'message', () => { T.since = Date.now(); added({ quiet: true }); });
}
