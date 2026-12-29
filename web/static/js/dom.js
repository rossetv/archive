// The only way pages are built: elements and text nodes, never markup strings.
const SVG_NS = 'http://www.w3.org/2000/svg';

const URL_ATTRS = new Set(['href', 'src', 'action', 'formaction', 'xlink:href']);

// Browsers ignore whitespace and control characters inside a URL scheme, so strip them before looking.
function unsafeURL(attr, value) {
  const u = String(value).replace(/[\u0000-\u0020\u007f-\u009f]/g, '').toLowerCase();
  return u.startsWith('javascript:') || u.startsWith('vbscript:') || (attr.endsWith('href') && u.startsWith('data:'));
}

// The page's CSP blocks a style attribute, so styles go through the CSSOM.
function setStyle(el, v) {
  const decls = typeof v === 'string'
    ? v.split(';').map((d) => { const i = d.indexOf(':'); return i < 0 ? null : [d.slice(0, i), d.slice(i + 1)]; })
    : Object.entries(v);
  for (const d of decls) {
    if (!d || d[1] == null || d[1] === false) continue;
    const name = d[0].trim();
    const value = String(d[1]).trim();
    if (name) el.style.setProperty(/^--|-/.test(name) ? name : name.replace(/[A-Z]/g, (c) => '-' + c.toLowerCase()), value);
  }
}

function apply(el, attrs) {
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === false || v == null) continue;
    if (/^on/i.test(k)) {
      if (typeof v === 'function') el.addEventListener(k.slice(2).toLowerCase(), v);
    } else if (k === 'style') setStyle(el, v);
    else if (URL_ATTRS.has(k.toLowerCase()) && unsafeURL(k.toLowerCase(), v)) continue;
    else if (k === 'class') el.setAttribute('class', Array.isArray(v) ? v.filter(Boolean).join(' ') : v);
    else el.setAttribute(k, v === true ? '' : String(v));
  }
}

function append(el, children) {
  for (const c of children.flat(Infinity)) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
}

export function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  apply(el, attrs);
  append(el, children);
  return el;
}

export function svg(tag, attrs, ...children) {
  const el = document.createElementNS(SVG_NS, tag);
  apply(el, attrs);
  append(el, children);
  return el;
}

// The field for a 6-digit code. Codes are often copied with a space in the middle; a
// maxlength would cut the last digit off, so the digits are picked out as they arrive.
export function codeField(attrs) {
  const el = h('input', { class: 'field code', inputmode: 'numeric', autocomplete: 'one-time-code', pattern: '[0-9]{6}', placeholder: '••••••', 'aria-label': 'Code', ...attrs });
  // Says 'complete' when six digits arrive, once for each new value, so that no code is tried twice by
  // itself. More than six is not a code, so what is cut down to six is not one either.
  let told = '';
  el.addEventListener('input', () => {
    const all = el.value.replace(/\D/g, '');
    const digits = all.slice(0, 6);
    if (digits !== el.value) el.value = digits;
    if (all.length === 6 && digits !== told) {
      told = digits;
      el.dispatchEvent(new Event('complete'));
    }
  });
  return el;
}

// Gives a group of role=radio buttons the keys of radio buttons: only the chosen one is a tab stop, and the arrows
// move the choice. Call what it returns after changing which one is checked.
export function radios(group) {
  const paint = () => { for (const el of group.children) el.tabIndex = el.getAttribute('aria-checked') === 'true' ? 0 : -1; };
  group.addEventListener('keydown', (e) => {
    const step = { ArrowDown: 1, ArrowRight: 1, ArrowUp: -1, ArrowLeft: -1 }[e.key];
    if (!step) return;
    e.preventDefault();
    const all = [...group.children];
    const next = all[(all.indexOf(e.target.closest('[role=radio]')) + step + all.length) % all.length];
    next.focus();
    next.click();
  });
  paint();
  return paint;
}

// How many times larger an element shows than its own lengths say. Not by currentCSSZoom, which some WebKit lacks.
export function zoomOf(el) {
  let zoom = 1;
  for (let n = el; n; n = n.parentElement) zoom *= Number(getComputedStyle(n).zoom) || 1;
  return zoom;
}

// Runs fn once what was just drawn is on the screen, which on a slow machine is well after.
export const onceSeen = (fn) => requestAnimationFrame(() => setTimeout(fn));

export function clear(el) {
  el.replaceChildren();
  return el;
}

// Ranges are [start, end) offsets in code points (runes), as the API sends them.
export function mark(text, ranges) {
  const runes = Array.from(String(text ?? ''));
  const out = [];
  let at = 0;
  for (const [s, e] of [...(ranges || [])].sort((a, b) => a[0] - b[0])) {
    const start = Math.max(s, at), end = Math.min(e, runes.length);
    if (end <= start) continue;
    if (start > at) out.push(runes.slice(at, start).join(''));
    out.push(h('mark', null, runes.slice(start, end).join('')));
    at = end;
  }
  if (at < runes.length) out.push(runes.slice(at).join(''));
  return out;
}
