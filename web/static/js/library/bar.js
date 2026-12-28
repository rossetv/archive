// The floating bars: search, and above it the selection tools.
import { clear } from '../dom.js';
import { leave } from '../sheet.js';
import { T, selectionOn, filterCount } from './state.js';
import { drawBarCount, nothingToSearch } from './search.js';
import { selectionBar } from './select.js';
import { place as placePanel } from './panel.js';

export function drawBar() {
  if (!T.barHost) return;
  // A phone gives the navigation's room to the choosing.
  document.getElementById('app').classList.toggle('choosing', !T.empty && selectionOn());
  if (T.empty) {
    // A search asked for before the list had answered holds the keyboard.
    const searching = T.searchEl.contains(document.activeElement);
    clear(T.barHost);
    if (searching) nothingToSearch();
    return placeBar();
  }
  // Never taken out and put back: that would drop the focus and replay the entrance.
  if (!T.barHost.contains(T.searchEl)) T.barHost.append(T.searchEl, T.panel, T.said);
  const old = T.barHost.querySelector('.selection:not(.leaving)');
  const tools = selectionOn() ? selectionBar() : null;
  if (old && old !== tools) {
    // Or what had the focus is still taken to have it while the bar leaves.
    if (old.contains(document.activeElement)) document.activeElement.blur();
    // leave() strips the names inside it, not its own.
    old.removeAttribute('role');
    leave(old);
  }
  if (tools && !tools.isConnected) T.barHost.prepend(tools);
  // Choosing has begun, so there is nothing for Select to do.
  if (T.selectBtn) {
    T.selectBtn.hidden = selectionOn();
    T.barSep.classList.toggle('only-narrow', selectionOn());
  }
  drawBarCount();
  // On a phone the button shows only its icon and the count.
  const n = filterCount();
  T.filterBtn?.setAttribute('aria-label', n ? `Filters, ${n} on` : 'Filters');
  placeBar();
}

// A floating bar stays inside the list column on wide screens.
export function placeBar() {
  centreMessages();
  for (const bar of T.barHost ? T.barHost.querySelectorAll('.bar') : []) {
    bar.classList.remove('tight');
    bar.style.removeProperty('left');
    bar.style.removeProperty('max-width');
    if (T.main && innerWidth >= 700) {
      const r = T.main.getBoundingClientRect();
      bar.style.left = r.left + r.width / 2 + 'px';
      bar.style.maxWidth = Math.max(0, r.width - 16) + 'px';
      if (bar.scrollWidth > bar.clientWidth + 1) bar.classList.add('tight');
    }
  }
  placePanel();
}

// Messages stand over the list, as the bars do: how far its middle is from the window's.
function centreMessages() {
  const page = document.documentElement;
  const r = innerWidth >= 700 && T.barHost?.firstChild && T.main?.getBoundingClientRect();
  if (r?.width) page.style.setProperty('--bar-shift', `${r.left + r.width / 2 - page.clientWidth / 2}px`);
  else page.style.removeProperty('--bar-shift');
}
