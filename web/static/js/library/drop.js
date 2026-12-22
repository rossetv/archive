// Dropping files on the window to upload them.
import { h } from '../dom.js';
import { icon } from '../icons.js';
import { dropFiles } from '../upload.js';
import { T, M } from './state.js';
import { load, filed } from './data.js';

export function listen(target, type, fn, opts) {
  target.addEventListener(type, fn, opts);
  M.stops.push(() => target.removeEventListener(type, fn, opts));
}

function hasFiles(e) {
  return e.dataTransfer && [...e.dataTransfer.types].includes('Files');
}

export function dropEvents() {
  let depth = 0;
  let veil = null;
  const hide = () => { depth = 0; if (veil) veil.remove(); veil = null; };
  listen(window, 'dragenter', (e) => {
    if (!M.ctx.can('upload') || !hasFiles(e)) return;
    e.preventDefault();
    if (depth++ === 0) {
      veil = h('div', { class: 'drop-veil' }, h('div', { class: 'card glass solid' }, icon('upload', 'xl'),
        h('h2', { class: 'title-2', style: 'margin-top:12px' }, 'Drop to add to Archive'), h('p', { class: 't2' }, 'Each file is read and filed on its own.')));
      document.body.appendChild(veil);
    }
  });
  listen(window, 'dragover', (e) => { if (hasFiles(e)) e.preventDefault(); });
  listen(window, 'dragleave', (e) => { if (hasFiles(e) && --depth <= 0) hide(); });
  listen(window, 'drop', (e) => {
    if (!hasFiles(e)) return;
    e.preventDefault();
    hide();
    dropFiles(e.dataTransfer);
  });
  M.stops.push(hide);
  // The wait for new arrivals is short again, as after coming back to the tab.
  listen(window, 'archive:uploaded', () => { T.since = Date.now(); load(); });
  listen(window, 'archive:filed', (e) => e.detail.push(filed()));
}
