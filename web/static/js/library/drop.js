// The list's own listeners, among them the news of files added from anywhere.
import { T, M } from './state.js';
import { load, filed } from './data.js';
import { uploaded } from './arrivals.js';

export function listen(target, type, fn, opts) {
  target.addEventListener(type, fn, opts);
  M.stops.push(() => target.removeEventListener(type, fn, opts));
}

export function dropEvents() {
  // The wait for new arrivals is short again, as after coming back to the tab.
  listen(window, 'archive:uploaded', (e) => { uploaded(e.detail || []); T.since = Date.now(); load(); });
  listen(window, 'archive:filed', (e) => e.detail.push(filed()));
}
