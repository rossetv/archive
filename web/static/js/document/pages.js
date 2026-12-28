// Where the pictures of a document's pages come from: their shapes, what is asked for, and what has come.
import { api } from '../api.js';
import { pageSrc, pageWidth } from '../common.js';

const AT_ONCE = 2;
// Pictures kept in memory beyond those anyone wants, for a reader who goes back a little.
const KEPT = 8;
const SMALL = 480;
const SMALL_KEPT = 40;
const SETTLE_MS = 90;
// How long a small picture that could not be had is left alone.
const AGAIN_MS = 5000;
const A4 = Math.SQRT2;
// A drawn page is cut to whole pixels, which is not another shape.
const alike = (a, b) => Math.abs(a / b - 1) < 0.02;

export function pageStore(doc) {
  const pages = Array.from({ length: Math.max(1, doc.pages) }, (_, i) => ({
    n: i + 1, state: 'idle', ratio: null, text: null, src: null, width: 0, image: null, refused: 0, small: null, noSmall: 0,
  }));
  const leases = new Set();
  const ears = new Set();
  const jobs = new Set();
  const dropped = new Set();
  let recent = [];
  let smalls = [];
  let glance = null;
  let sought = 0;
  let seeking = 0;
  let common = A4;
  let over = false;
  // Whether the shapes are to be asked for once more, as no answer came.
  let unread = false;

  const tell = (n) => ears.forEach((fn) => fn(n));

  // The widest anyone wants page n shown, in css pixels.
  const wanted = (n) => Math.max(0, ...[...leases].map((list) => list.get(n) ?? 0));

  // A page not seen yet most likely has the shape most others have.
  function vote() {
    const votes = new Map([[A4.toFixed(2), 1]]);
    for (const { ratio } of pages) if (ratio) votes.set(ratio.toFixed(2), (votes.get(ratio.toFixed(2)) ?? 0) + 1);
    const most = Math.max(...votes.values());
    if (votes.get(common.toFixed(2)) === most) return;
    const [key] = [...votes].find(([, count]) => count === most);
    common = pages.find((p) => p.ratio?.toFixed(2) === key)?.ratio ?? A4;
  }

  function shape(p, ratio) {
    if (p.ratio && alike(p.ratio, ratio)) return;
    p.ratio = ratio;
    vote();
  }

  // The width to ask for page p at now, or 0.
  function lacking(p) {
    const css = wanted(p.n);
    if (!css || p.state === 'failed') return 0;
    const to = Math.max(pageWidth(css), p.width);
    if (p.state !== 'ok') return to;
    // Narrower than asked for means there is no larger one.
    const had = p.image.naturalWidth;
    return to > p.width && had >= p.width - 1 && css * devicePixelRatio > had && to !== p.refused ? to : 0;
  }

  function stop(job) {
    jobs.delete(job);
    job.image.onload = job.image.onerror = null;
    job.image.removeAttribute('src');
  }

  function fetchPicture(p, width, small = false) {
    const image = new Image();
    const job = { p, small, image };
    jobs.add(job);
    const ended = (then) => {
      if (!jobs.delete(job)) return;
      then();
      tell(p.n);
      pump();
    };
    image.onload = () => image.decode().catch(() => {}).then(() => ended(() => {
      if (small) {
        p.small = image;
        smalls.push(p);
        if (smalls.length > SMALL_KEPT) smalls.shift().small = null;
      } else Object.assign(p, { state: 'ok', image, width, src: image.getAttribute('src') });
      shape(p, image.naturalHeight / image.naturalWidth);
      // The server answers again.
      if (unread) readSizes();
    }));
    image.onerror = () => ended(() => {
      if (small) p.noSmall = Date.now();
      // The picture there is stays, until the width wanted changes.
      else if (p.state === 'ok') p.refused = width;
      else p.state = 'failed';
    });
    image.src = pageSrc(doc.id, p.n, width);
  }

  const underway = (p, small) => [...jobs].some((job) => job.p === p && job.small === small);

  function pump() {
    if (over) return;
    for (const job of jobs) {
      if (job.small ? job.p.n !== glance : !wanted(job.p.n)) stop(job);
    }
    for (const p of pages) {
      const on = p.state !== 'ok' && p.state !== 'failed' && wanted(p.n) > 0;
      if (p.state === 'waiting' && !on) p.state = 'idle';
      else if (on) p.state = 'waiting';
      if (pageWidth(wanted(p.n)) < p.refused) p.refused = 0;
    }
    const order = [...new Set([...leases].filter((list) => !dropped.has(list)).flatMap((list) => [...list.keys()]))].map((n) => pages[n - 1]);
    // Every page before any sharper one.
    const next = [...order.filter((p) => p.state === 'waiting'), ...order.filter((p) => p.state === 'ok')];
    for (const p of next) {
      if (jobs.size >= AT_ONCE) return;
      const width = underway(p, false) ? 0 : lacking(p);
      if (width) fetchPicture(p, width);
    }
    const p = pages[glance - 1];
    if (p && !p.small && Date.now() - p.noSmall > AGAIN_MS && !underway(p, true) && jobs.size < AT_ONCE) fetchPicture(p, SMALL, true);
  }

  function letGo() {
    const now = pages.filter((p) => wanted(p.n));
    recent = [...recent.filter((p) => !now.includes(p)), ...now];
    for (const p of recent.splice(0, Math.max(0, recent.length - now.length - KEPT))) {
      if (p.state !== 'ok') continue;
      Object.assign(p, { state: 'idle', image: null, src: null });
      tell(p.n);
    }
  }

  function readSizes(first = false) {
    unread = false;
    api.get(`/api/documents/${doc.id}/sizes`).then((sizes) => {
      if (over) return;
      sizes.pages.slice(0, pages.length).forEach(({ w, h, text }, i) => {
        const p = pages[i];
        p.text = text;
        // A picture that has come knows its own shape.
        if (w && h) p.ratio ??= h / w;
      });
      vote();
      tell(0);
    }, (e) => { unread = first && !(e.status >= 400 && e.status < 500); }); // the shapes seen do instead
  }
  readSizes(true);

  return {
    // {state: 'idle' | 'waiting' | 'ok' | 'failed', ratio, text, src, width} of page n, ratio being height over
    // width and text the number of characters on it. What is not known is null.
    at: (n) => pages[n - 1],
    guess: () => common,
    lease() {
      const list = new Map();
      leases.add(list);
      return {
        // The pages this one needs, the first the most, and the css width each is shown at: a number, or a function of n.
        want(ns, css) {
          list.clear();
          dropped.delete(list);
          for (const n of ns) list.set(n, typeof css === 'function' ? css(n) : css);
          letGo();
          pump();
        },
        // Nothing more is started for this one until it wants again. What is on its way still comes.
        drop() { dropped.add(list); },
        end() {
          leases.delete(list);
          letGo();
          pump();
        },
      };
    },
    // The address of any picture held of page n. With none, null, and a small one is asked for once no other page
    // has been peeked at for a moment.
    peek(n) {
      const p = pages[n - 1];
      const held = p.src ?? p.small?.getAttribute('src') ?? null;
      if (held || n !== sought) {
        clearTimeout(seeking);
        sought = held ? 0 : n;
        if (!held) {
          seeking = setTimeout(() => {
            sought = 0;
            glance = n;
            pump();
          }, SETTLE_MS);
        }
      }
      return held;
    },
    retry(n) {
      if (pages[n - 1].state !== 'failed') return;
      Object.assign(pages[n - 1], { state: 'idle', noSmall: 0 });
      pump();
      tell(n);
    },
    // fn is told the number of a page that changed, or 0 once the shapes of all are known. Returns what ends it.
    listen(fn) {
      ears.add(fn);
      return () => ears.delete(fn);
    },
    end() {
      over = true;
      clearTimeout(seeking);
      jobs.forEach(stop);
      ears.clear();
    },
  };
}
