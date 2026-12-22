// Dates, processing steps and paper thumbnails, used by the document, activity and trash screens.
import { h } from './dom.js';

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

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
  return `${t.getDate()} ${MONTHS[t.getMonth()]}, ${hm}`;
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

// Whether the server has thumbnails at all: asked once per page load, so a server without them sees one request.
let offered = null;
let has = false;
const shown = new Set(); // loaded before, so a redraw need not wait to come on screen

function offers(src) {
  offered ||= fetch(src, { credentials: 'same-origin' }).then(
    (res) => (has = res.status !== 404),
    () => { offered = null; return false; }, // unreachable says nothing either way
  );
  return offered;
}

// Lays the first page over a drawn thumbnail once it has loaded; until then, and if it fails, the drawing stays.
export function showFirstPage(el, d) {
  if (!d.id || d.status === 'processing') return el;
  const src = `/api/documents/${d.id}/thumb`;
  const add = () => {
    const img = h('img', { alt: '', loading: shown.has(src) ? null : 'lazy', src });
    const reveal = () => { shown.add(src); el.classList.add('has-image'); };
    img.onload = reveal;
    img.onerror = () => img.remove();
    el.append(img);
    if (img.complete && img.naturalWidth) reveal();
  };
  if (has) add();
  else offers(src).then((yes) => yes && add());
  return el;
}

export function addStylesheet(href) {
  if (!document.head.querySelector(`link[href="${href}"]`)) {
    document.head.append(h('link', { rel: 'stylesheet', href }));
  }
}
