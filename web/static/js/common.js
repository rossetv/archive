// Dates, processing steps and paper thumbnails, used by the document, activity and trash screens.
import { h, svg } from './dom.js';
import { icon } from './icons.js';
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
  if (v.how === 'email') return v.from ? `Email from ${v.from}` : 'By email';
  if (v.how === 'upload') return `Uploaded by ${v.by}`;
  return `Claude, for ${v.for}`;
}

export const STEPS = ['Arrived', 'Reading text', 'Classifying', 'Indexing'];

// Said of a paper that waits for somebody else, without the full stop, which each place adds as it does to a step.
export const WAITS = 'Waiting for someone else to answer a question about it';

// A document still being read has no step yet; that is the reading step.
export const stepLabel = (d) => (d.waits ? WAITS : d.queued ? 'Waiting its turn' : STEPS[d.step ?? 1]);

export const firstSentence = (text) => text.slice(0, text.indexOf('.') + 1);

export function steps(d) {
  const at = Math.min(Math.max(d.step ?? 1, 0), STEPS.length - 1);
  return h('span', { class: 'steps', 'aria-label': d.queued ? stepLabel(d) : `Step ${at + 1} of 4: ${STEPS[at]}` },
    STEPS.map((_, i) => h('i', { class: i < at ? 'done' : i === at ? 'now' : null })));
}

// Paper thumbnails are drawn in CSS by kind.
export function thumb(d, extra) {
  const type = d.type && d.type.name;
  const kind = d.status === 'processing' ? 'processing'
    : d.cause === 'locked' ? 'locked'
    : d.photo ? 't-photo'
      : ['Bill', 'Statement', 'Payslip'].includes(type) ? 't-bill'
        : ['ID', 'Certificate'].includes(type) ? 't-cert' : null;
  return h('span', { class: ['thumb', kind, extra], 'aria-hidden': 'true' }, kind === 'locked' && icon('lock'));
}

// The widths the server draws a page at; the one that covers what is shown on this screen is asked for.
const PAGE_WIDTHS = [480, 800, 1200, 1600, 2400];
export const pageWidth = (css) => PAGE_WIDTHS.find((w) => w >= Math.round(css * Math.max(1, devicePixelRatio))) ?? 2400;
export const pageSrc = (id, n, width) => `/api/documents/${id}/pages/${n}?w=${width}`;
const widthOf = (img) => Number(new URLSearchParams(img?.getAttribute('src')?.split('?')[1]).get('w'));

// Gives a page's picture that is too coarse a sharper one, once that has arrived. then runs when it shows.
export function sharpen(img, css, then, to = pageWidth(css)) {
  const had = widthOf(img);
  // Narrower than asked means there is no larger one.
  if (img.dataset.sharpening || !img.naturalWidth || img.naturalWidth < had - 1 || to <= had || css * devicePixelRatio <= img.naturalWidth) return;
  img.dataset.sharpening = 'yes';
  const next = new Image();
  next.src = img.getAttribute('src').replace(/w=\d+/, `w=${to}`);
  const done = () => delete img.dataset.sharpening;
  next.decode().then(() => {
    if (!img.isConnected) return done();
    img.addEventListener('load', () => { done(); then?.(); }, { once: true });
    img.src = next.getAttribute('src');
  }, done);
}

const shown = new Set(); // pictures this page load has had, which come back without a fade
const none = new Set(); // documents whose file gives no picture; one known only by its id may be locked, and get one yet

// Whether the server answered that there is nothing to show, not that it could not be reached; null where the browser
// does not say. WebKit records no status, and a lost connection not at all or, as at times a real answer, as one that
// never began.
function noPicture(src) {
  // Only pictures: what is asked below has the same address.
  const seen = performance.getEntriesByName(src).filter((e) => e.initiatorType === 'img').pop();
  if (!seen) return false;
  if (seen.responseStatus !== undefined) return [200, 204, 404].includes(seen.responseStatus);
  return seen.responseStart > 0 || null;
}
// A full record would drop later answers, which would then pass for lost connections.
performance.onresourcetimingbufferfull = () => performance.clearResourceTimings();

addEventListener('online', () => {
  for (const el of document.querySelectorAll('.thumb[data-lost]')) showFirstPage(el, { id: el.dataset.lost });
});

// The document page's code, fetched while nothing else is going on, so that the first one opened is quick.
// No window where a check loads the modules without a page.
if (typeof window !== 'undefined' && !navigator.connection?.saveData) {
  const idle = window.requestIdleCallback ?? ((run) => setTimeout(run, 1000));
  // A failure is the router's to say, once someone opens a document.
  idle(() => import('./document.js').catch(() => {}));
}

// The address of a first page already loaded here, to stand in for it at no cost.
export const loadedThumb = (id) => [`/api/documents/${id}/thumb?w=240`, `/api/documents/${id}/thumb`].findLast((src) => shown.has(src));

// That picture of page one, blurred, to lie under the page while it comes; nothing where the browser has none.
export function standIn(id) {
  const src = loadedThumb(id);
  return src ? h('img', { class: 'page-soft', alt: '', src }) : null;
}

// Fades the page in over its stand-in, which then goes. False with motion turned down, for the caller to swap them.
export function fadeOver(soft, page) {
  if (matchMedia('(prefers-reduced-motion: reduce)').matches) return false;
  page.classList.add('page-in');
  page.onanimationend = () => { page.classList.remove('page-in'); soft.remove(); };
  return true;
}

// A page's own padlock, finer than the icon; name is the class that sizes it.
export const padlock = (name = 'page-lock') => svg('svg', { class: name, viewBox: '0 0 24 24' }, svg('path', { d: 'M7 11V8a5 5 0 0 1 10 0v3M6 11h12v9H6zM12 14.5v2' }));

// Lays the first page over a drawn thumbnail once it has loaded; until then, and where there is none, the drawing stays.
export function showFirstPage(el, d, width = Number(el.dataset.width) || 480) {
  const path = `/api/documents/${d.id}/thumb`;
  // A locked file has no picture to give, only a padlock, which some boxes are made with.
  if (d.cause === 'locked' && !el.querySelector('svg')) el.append(padlock());
  if (!d.id || d.status === 'processing' || d.cause === 'locked' || none.has(path)) return el;
  const src = width === 240 ? path + '?w=240' : path;
  el.dataset.width = width;
  const img = h('img', { alt: '', decoding: 'async', loading: shown.has(src) ? null : 'lazy', src });
  const reveal = () => {
    if (!shown.has(src)) img.classList.add('fresh');
    shown.add(src);
    el.classList.add('has-image');
    el.classList.toggle('wide-page', img.naturalWidth > img.naturalHeight);
  };
  img.onload = reveal;
  img.onanimationend = () => img.classList.remove('fresh');
  img.onerror = () => {
    const nothing = noPicture(img.src);
    if (!nothing) el.dataset.lost = d.id;
    else if (d.status) none.add(path);
    img.remove();
    if (nothing !== null) return;
    // Taken for lost until the server says otherwise. Nobody asked for it, so it keeps no session alive.
    fetch(img.src, { method: 'HEAD', headers: { 'X-Archive-Unprompted': '1' } }).then(({ status }) => {
      if (![204, 404].includes(status)) return;
      if (d.status) none.add(path);
      delete el.dataset.lost;
    }, () => {});
  };
  delete el.dataset.lost;
  el.append(img);
  if (img.complete && img.naturalWidth) reveal();
  return el;
}

export function addStylesheet(href) {
  loadStyles(href.slice('/css/'.length, -'.css'.length));
}

// Some stored reasons tell the reader to open the document they are already reading.
export const reasonText = (reason = '') => reason.replace('; open it to press Retry or fill in its details', '');

// A joiner ending a word may or may not have been typed; one standing alone stays.
const straight = (s) => s.replace(/[‘’ʼ‛＇]/g, "'").replace(/(?<=[^ ])[\u200c\u200d]+(?= |$)/g, '');
// Whether two names are one spelling to the server: capitals and the encoding of accents aside.
export const spelled = (a, b) => a.normalize('NFC').toLowerCase() === b.normalize('NFC').toLowerCase();
// Whether they are one name to it, unless both are stored: an apostrophe’s shape and an end joiner aside too.
export const sameName = (a, b) => spelled(straight(a), straight(b));
// What a search compares, so that neither case, accents nor the shape of an apostrophe has to be typed.
const PLAIN = { ø: 'o', ł: 'l', ß: 'ss', æ: 'ae', đ: 'd', œ: 'oe', ð: 'd', þ: 'th', ħ: 'h', ı: 'i' };
export const fold = (s) => straight(s.normalize('NFD').replace(/\p{M}/gu, '')).toLowerCase().replace(/[øłßæđœðþħı]/g, (c) => PLAIN[c]);
