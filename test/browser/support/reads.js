// What a page reads from the server, so that a test can wait until none of it is on its way.
const { expect } = require('@playwright/test');

const reads = new WeakMap();

function watchReads(context) {
  const mine = { asked: 0, open: new Set() };
  reads.set(context, mine);
  context.on('request', (r) => {
    // A page left behind may not say what became of its reads.
    if (r.isNavigationRequest() && !r.frame().parentFrame()) for (const old of mine.open) if (old.frame() === r.frame()) mine.open.delete(old);
    if (r.method() !== 'GET' || !new URL(r.url()).pathname.startsWith('/api/')) return;
    mine.asked++;
    mine.open.add(r);
  });
  context.on('response', (r) => mine.open.delete(r.request()));
  context.on('requestfailed', (r) => mine.open.delete(r));
}

// Every read of the page is answered, and so is any that an answer led to.
async function readsAnswered(page) {
  const mine = reads.get(page.context());
  let asked;
  do {
    await expect.poll(() => [...mine.open].map((r) => r.url()), { message: 'reads on their way' }).toEqual([]);
    asked = mine.asked;
    // What the last answer leads to is asked for before this is answered.
    await page.evaluate(() => fetch('/healthz').then(() => {}));
  } while (mine.asked !== asked);
}

module.exports = { watchReads, readsAnswered };
