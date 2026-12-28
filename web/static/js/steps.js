// Every step in the browser's history is taken here, so that a Back of our own never crosses a navigation.
// An open menu or sheet on a phone, and a locked dialog, sit on an extra entry of the address beneath.
const phone = matchMedia('(width < 700px), (pointer: coarse) and (height < 500px)');
const LOST_MS = 1000; // only should a popstate never come

let overlays = { open: () => false, back: () => {} };
let router = { moved: () => {}, redraw: () => {} };
let told = location.href; // the latest address the router knows of
let covered = null; // the address under the overlays' extra entry
let way = null; // a step of our own that has not landed yet
let land = null;
let held = null; // where the app asked to go meanwhile
let locked = false;
let move = null; // a move the screen has yet to allow
let own = false; // the screen puts its reader back itself

// Whether the browser restores the scroll, when no overlay has asked it not to.
const rest = () => { history.scrollRestoration = own ? 'manual' : 'auto'; };
// Said by a screen that keeps the place itself, as it is drawn and as it is left.
export function ownScroll(on) {
  own = on;
  if (covered === null && !locked) rest();
}

export function attach(o) { overlays = o; }
export function watch(r) { router = r; }
export function heard() { told = location.href; }

// A step of our own. Resolves once it has landed and `then` has run.
function step(delta, then = settle) {
  way = new Promise((resolve) => {
    const done = () => { clearTimeout(timer); way = land = null; resolve(); };
    const timer = setTimeout(done, LOST_MS);
    land = done;
  }).then(then);
  // Only now: `way` is set for whatever runs as the step is asked for.
  history.go(delta);
  return way;
}
async function landed() { while (way) await way; }

// Takes away the extra entry of what has just closed, ahead of its own time. To be awaited before the app
// rewrites the address: the step back would otherwise land on top of the new one.
export async function uncovered() {
  uncover();
  await landed();
}

// One step back, of which the router is told nothing: whoever asks sees to the address there.
export async function under() {
  await uncovered();
  await step(-1, () => {});
}

function hear() {
  if (location.href === told) return;
  told = location.href;
  router.moved();
}

// Once no step is on its way, history is brought in line with what the app has asked for meanwhile.
function settle() {
  if (way || locked) return;
  if (held !== null) {
    const to = held;
    held = null;
    navigate(to);
    return;
  }
  hear();
  if (overlays.open()) cover(); else uncover();
}

export function navigate(hash) {
  if (way || locked) held = hash;
  else if (hash === location.hash) router.redraw();
  else if (history.state?.overlay) {
    // The new page takes the extra entry's place, so no dead step is left.
    covered = null;
    history.scrollRestoration = 'auto';
    // WebKit would hand the entry's state on to the address that replaces it.
    history.replaceState(null, '');
    location.replace(hash);
  } else location.hash = hash;
}

// Leaves the app. A step of ours still on its way would cancel the navigation, and WebKit can still be on
// one that it has said is done: while the page is here, ask again, each time after twice as long.
export async function leaveFor(url) {
  await landed();
  let pause = 1000;
  let again;
  const go = () => {
    again = setTimeout(go, pause);
    pause *= 2;
    location.assign(url);
  };
  // A page brought back by Back must not leave a second time.
  addEventListener('pagehide', () => clearTimeout(again), { once: true });
  go();
}

// Loads the page anew at hash, so that nothing in memory is carried over.
export async function reloadAt(hash) {
  await landed();
  if (history.state?.overlay) {
    covered = null;
    await step(-1, () => {});
  }
  history.replaceState(history.state, '', hash);
  location.reload();
}

// Something opened over the page.
export function cover() {
  if (way || locked) return; // settle() comes back to it
  if (move?.delta && !move.undone) {
    // The question belongs to the screen being left: go back to its step before adding one.
    move.undone = true;
    step(-move.delta, () => { heard(); settle(); });
    return;
  }
  if (!phone.matches) return;
  if (!history.state?.overlay) {
    history.scrollRestoration = 'manual';
    // A step of ours always lands on an entry with a state, which tells it from a new address.
    history.replaceState({ ...history.state, overlay: false }, '');
    history.pushState({ ...history.state, overlay: true }, '');
  }
  covered = location.href;
}

// Nothing is open any more.
export function uncover() {
  if (way || locked || covered === null) return;
  covered = null;
  // WebKit puts the old scroll back after popstate unless restoration is still manual then, undoing a scroll
  // made meanwhile. A page waiting to be opened takes a new entry, so then this one is set back at once.
  const back = () => {
    if (held !== null) rest();
    else setTimeout(() => { if (covered === null && !locked) rest(); });
    settle();
  };
  if (history.state?.overlay) step(-1, back);
  else rest();
}

// Until the returned function is called, Back and navigation leave the page and what is over it alone.
export async function lock() {
  await landed();
  history.scrollRestoration = 'manual';
  history.replaceState({ ...history.state }, '');
  history.pushState({ ...history.state, overlay: true, lock: true }, '');
  locked = true;
  return async () => {
    await landed();
    locked = false;
    if (history.state?.lock) await step(-1, () => {});
    if (covered === null) rest();
    else history.scrollRestoration = 'manual';
    settle();
  };
}

// The router's move of `delta` entries, which the screen being left has not allowed yet.
export function deciding(delta) {
  const m = move = { delta, url: location.href, state: history.state, undone: false };
  const drop = () => { if (move === m) move = null; };
  return {
    drop,
    async stay() {
      drop();
      await landed();
      if (!m.undone && m.delta) await step(-m.delta);
    },
    async leave() {
      drop();
      await landed();
      if (!m.undone) return;
      if (history.state?.overlay) {
        covered = null;
        await step(-1, () => {});
      }
      told = m.url;
      if (m.delta < 0) await step(m.delta, () => {});
      else {
        // The overlay's entry took the place of those ahead: add the step again.
        location.hash = new URL(m.url).hash;
        history.replaceState({ ...m.state, n: m.state.n - m.delta + 1 }, '');
      }
      settle();
    },
  };
}

// A reload keeps the extra entries of what is gone: go back under them all.
function unwind() {
  if (history.state?.overlay) step(-1, unwind);
  else {
    rest();
    settle();
  }
}
if (history.state?.overlay) unwind();

addEventListener('popstate', () => {
  if (locked) {
    // Forward again until the locked entry is back on top.
    land?.();
    if (!history.state?.lock) step(1, () => {});
    return;
  }
  if (way) {
    // A new address set meanwhile has no state.
    if (history.state === null) held = location.hash;
    else land();
    return;
  }
  if (covered !== null && history.state === null && location.href !== covered) {
    // Set on top of the extra entry without asking navigate(): let it take that entry's place.
    held = location.hash;
    step(-1);
  } else if (covered !== null && !history.state?.overlay) {
    const back = location.href === covered;
    covered = null;
    rest();
    if (!back) return;
    overlays.back();
    if (overlays.open()) cover();
  } else if (covered === null && history.state?.overlay) step(-1); // left over from something closed
});

addEventListener('hashchange', () => { if (!way && !locked) hear(); });

// A link followed now would cross a step on its way, or leave the extra entry behind.
addEventListener('click', (e) => {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
  const href = e.target.closest?.('a[href^="#/"]:not([target])')?.getAttribute('href');
  if (!href || !(way || locked || history.state?.overlay)) return;
  e.preventDefault();
  navigate(href);
});
