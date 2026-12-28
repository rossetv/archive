// The list's own listeners, among them the news of files added from anywhere.
import { T, M } from './state.js';
import { added, filed } from './data.js';
import { uploaded } from './arrivals.js';
import { otherTabs } from '../upload.js';

export function listen(target, type, fn, opts) {
  target.addEventListener(type, fn, opts);
  M.stops.push(() => target.removeEventListener(type, fn, opts));
}

export function dropEvents() {
  // The wait for new arrivals is short again, as after coming back to the tab.
  listen(window, 'archive:uploaded', (e) => { uploaded(e.detail || []); T.since = Date.now(); added(); });
  listen(window, 'archive:filed', (e) => e.detail.push(filed()));
  const tabs = otherTabs();
  if (tabs) listen(tabs, 'message', (e) => { uploaded(e.data); T.since = Date.now(); added({ quiet: true }); });
}
