// A save draws its page anew. The person stays where they were, and a rule just saved is shown to them.
let stood = null;

export const keepPlace = () => { stood = { hash: location.hash, y: scrollY }; };
export const keptPlace = () => (stood?.hash === location.hash ? stood.y : null);

// Called once the page is drawn, or given up: a place left over would move a later visit.
export function restorePlace(shown) {
  const y = keptPlace();
  stood = null;
  if (shown && y !== null) scrollTo({ top: y, behavior: 'instant' });
}

// What says that a person has moved on, after which the page is theirs.
const MOVES = ['wheel', 'touchstart', 'pointerdown', 'keydown', 'hashchange'];

// The app's bar at the top, by the row's scroll margin, and whatever floats over the foot of the page.
function room(row) {
  const feet = [...document.querySelectorAll('.nav, .savebar:not(.leaving), .toast')]
    .map((el) => el.getBoundingClientRect()).filter((r) => r.height && r.top > innerHeight / 2);
  return { top: parseFloat(getComputedStyle(row).scrollMarginTop), foot: Math.min(innerHeight, ...feet.map((r) => r.top)) - 8 };
}

// Once loaded, which is when the advice is drawn and the page as tall as it was, puts it back at y and brings
// the rows whose words are new into view. rows() gives them. Returns what stops it.
export function follow(y, loaded, rows) {
  let watch;
  let over = false;
  const stop = () => {
    over = true;
    watch?.disconnect();
    document.documentElement.style.overflowAnchor = '';
    MOVES.forEach((type) => removeEventListener(type, stop, true));
  };
  MOVES.forEach((type) => addEventListener(type, stop, true));
  loaded.then(() => {
    if (over) return;
    scrollTo({ top: y, behavior: 'instant' });
    const fresh = rows();
    // Where the page was last sent from and to: anywhere else, something other than this has moved it.
    let from = scrollY;
    let to = from;
    const reveal = (row) => {
      if (scrollY < Math.min(from, to) - 2 || scrollY > Math.max(from, to) + 2) { stop(); return; }
      const { top, foot } = room(row);
      const r = row.getBoundingClientRect();
      // The smallest scroll that shows the row, and never one that hides its first words.
      const by = r.top < top ? r.top - top : Math.max(0, Math.min(r.bottom - foot, r.top - top));
      if (!by) return;
      from = scrollY;
      to = from + by;
      scrollBy({ top: by, behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' });
    };
    const seen = (row) => {
      const { top, foot } = room(row);
      const r = row.getBoundingClientRect();
      return r.bottom > top && r.top < foot;
    };
    const several = fresh.length > 1;
    if (several && !fresh.some(seen)) reveal(fresh[0]);
    if (!fresh.length) {
      stop();
      return;
    }
    // A row may end with no line at all, so only a check still running is waited for.
    const settled = (row) => !row.querySelector('.spinner');
    // Its verdict may still be on the way, and opens taller than the line that waits for it.
    const settle = () => {
      if (!several) reveal(fresh[0]);
      if (!fresh.every(settled)) return;
      // Of several, the worst is shown once all are judged.
      const worst = several && (fresh.find((row) => row.matches('.has-bad')) || fresh.find((row) => row.matches('.has-warn')));
      if (worst) reveal(worst);
      stop();
    };
    // Lines that grow above the screen would have the browser move the page, which reads as somebody else moving it.
    if (several) document.documentElement.style.overflowAnchor = 'none';
    watch = new MutationObserver(settle);
    fresh.forEach((row) => watch.observe(row, { childList: true, subtree: true }));
    settle();
  });
  return stop;
}
