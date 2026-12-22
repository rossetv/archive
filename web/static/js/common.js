// Dates, processing steps and paper thumbnails, used by the document, activity and trash screens.
import { h } from './dom.js';
import { loadStyles } from './shell.js';

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

// A date box writes a year typed short as 00xx. Two digits are this century's, but one digit, 19 and 20 may
// be a year half typed.
export const thisCentury = (date) => (/^00(?!19|20)[1-9]/.test(date) ? '20' + date.slice(2) : date);

export function fmtDate(iso) {
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(iso || '');
  return m ? `${Number(m[3])} ${MONTHS[Number(m[2]) - 1]} ${m[1]}` : '';
}

export function fmtSize(bytes) {
  return bytes >= 1048576 ? (bytes / 1048576).toFixed(1) + ' MB' : Math.max(1, Math.round(bytes / 1024)) + ' KB';
}

// A timestamp as a person says it: "just now", "5 min ago", "Today 09:12", "13 Dec, 18:20".
export function when(iso) {
  const t = new Date(iso);
  if (Number.isNaN(t.getTime())) return '';
  const mins = Math.round((Date.now() - t.getTime()) / 60000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins} min ago`;
  const hm = t.toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
  if (t.toDateString() === new Date().toDateString()) return 'Today ' + hm;
  const year = t.getFullYear() === new Date().getFullYear() ? '' : ` ${t.getFullYear()}`;
  return `${t.getDate()} ${MONTHS[t.getMonth()]}${year}, ${hm}`;
}

export function viaText(v) {
  if (!v) return '';
  if (v.how === 'email') return `Email from ${v.from}`;
  if (v.how === 'upload') return `Uploaded by ${v.by}`;
  return `Claude, for ${v.for}`;
}

export const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];

// A document still being read has no step yet; that is the reading step.
export const stepLabel = (d) => STEPS[d.step ?? 1];

export function steps(n) {
  const at = Math.min(Math.max(n ?? 1, 0), STEPS.length - 1);
  return h('span', { class: 'steps', 'aria-label': `Step ${at + 1} of 4: ${STEPS[at]}` },
    STEPS.map((_, i) => h('i', { class: i < at ? 'done' : i === at ? 'now' : null })));
}

// Paper thumbnails are drawn in CSS by kind.
export function thumb(d, extra) {
  const type = d.type && d.type.name;
  const kind = d.status === 'processing' ? 'processing'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(type) ? 't-bill'
        : ['ID', 'Certificate'].includes(type) ? 't-cert' : null;
  return h('span', { class: ['thumb', kind, extra], 'aria-hidden': 'true' });
}

const shown = new Set(); // pictures this page load has had, which come back without a fade
const none = new Set(); // documents whose file gives no picture

// Whether the server answered that there is nothing to show, not that it could not be reached. A browser
// that records no status (WebKit) records nothing at all for a lost connection.
function noPicture(src) {
  const seen = performance.getEntriesByName(src).pop();
  return [200, 204, 404].includes(seen?.responseStatus ?? (seen && 204));
}
// A full record would drop later answers, which would then pass for lost connections.
performance.onresourcetimingbufferfull = () => performance.clearResourceTimings();

addEventListener('online', () => {
  for (const el of document.querySelectorAll('.thumb[data-lost]')) showFirstPage(el, { id: el.dataset.lost });
});

// Lays the first page over a drawn thumbnail once it has loaded; until then, and where there is none, the drawing stays.
export function showFirstPage(el, d) {
  const src = `/api/documents/${d.id}/thumb`;
  if (!d.id || d.status === 'processing' || none.has(src)) return el;
  const img = h('img', { alt: '', decoding: 'async', loading: shown.has(src) ? null : 'lazy', src });
  const reveal = () => {
    if (!shown.has(src)) img.classList.add('fresh');
    shown.add(src);
    el.classList.add('has-image');
    el.classList.toggle('wide-page', img.naturalWidth > img.naturalHeight);
  };
  img.onload = reveal;
  img.onerror = () => {
    if (noPicture(img.src)) none.add(src);
    else el.dataset.lost = d.id;
    img.remove();
  };
  delete el.dataset.lost;
  el.append(img);
  if (img.complete && img.naturalWidth) reveal();
  return el;
}

export function addStylesheet(href) {
  loadStyles(href.slice('/css/'.length, -'.css'.length));
}
