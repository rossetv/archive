// The shared check on console errors, against a screen's script that does not arrive.
const { test, expect } = require('./support/fixtures');

test.skip(({ browserName }) => browserName !== 'webkit', 'only WebKit reports a script left loading');

// Asks for the Trash screen from the Library, with its script answered by the handler, once.
async function openTrash(page, handler) {
  // Or the code fetched ahead for the document page would, on a slow machine, bring the script in before it is held.
  await page.addInitScript(() => Object.defineProperty(navigator, 'connection', { value: { saveData: true } }));
  await page.goto('/#/library');
  await expect(page.locator('.l-card').first()).toBeVisible();
  await page.route('**/js/trash.js', handler, { times: 1 });
  const asked = page.waitForRequest('**/js/trash.js');
  await page.evaluate(() => { location.hash = '#/trash'; });
  await asked;
}

test('a script still loading as its page is left is no failure', async ({ context }) => {
  // Now and then WebKit says nothing of it, which would check nothing: then another page is left.
  for (let logged = false; !logged;) {
    const page = await context.newPage();
    page.on('console', (m) => { logged ||= m.text().includes('Importing a module script failed'); });
    // The real script, held until the page that asked for it has been left.
    let release;
    const left = new Promise((resolve) => { release = resolve; });
    await openTrash(page, async (route) => {
      await left;
      await route.continue().catch(() => {});
    });
    await page.reload();
    release();
    await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
    await page.close();
  }
});

test('a script that fails while its page stays is a failure', async ({ page }) => {
  test.fail();
  await openTrash(page, (route) => route.abort());
  await expect(page.getByRole('button', { name: 'Try again' })).toBeVisible();
});

test('a resize told of a frame later is no failure', async ({ page }) => {
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  // Each callback makes a change that only the next frame can tell of.
  const said = await page.evaluate(() => new Promise((resolve) => {
    addEventListener('error', (e) => resolve(e.message), { once: true });
    const box = document.body.appendChild(document.createElement('div'));
    let width = 10;
    new ResizeObserver(() => { if (width < 15) box.style.width = `${++width}px`; }).observe(box);
  }));
  expect(said).toContain('ResizeObserver loop');
});

for (const [name, expected] of [['a refused picture is expected once, though the page asks again whether there is one', true], ['a refused picture that nobody expects is a failure', false]]) {
  test(name, async ({ page, expectError }) => {
    test.fail(!expected);
    if (expected) expectError(404, '/api/documents/99000/thumb');
    await page.goto('/#/settings');
    await page.evaluate(async (src) => {
      const picture = new Image();
      picture.src = src;
      await picture.decode().catch(() => {});
      // As the page does where the browser does not say what became of it.
      await fetch(src, { method: 'HEAD' });
    }, '/api/documents/99000/thumb');
  });
}

const LATE = '/api/documents/99001/thumb';

test.extend({
  // Made before the page and so put away after it: the refusal is there before the findings are counted.
  refusedLate: async ({ context }, use) => {
    const refused = context.waitForEvent('console', (m) => m.location().url.endsWith(LATE));
    await use();
    await refused;
  },
})('a picture refused only once the test is over is no failure', async ({ refusedLate, page }) => {
  let asked = 0;
  await page.route(`**${LATE}`, () => { asked++; });
  await page.goto('/#/settings');
  await page.evaluate((src) => { new Image().src = src; }, LATE);
  await expect.poll(() => asked).toBe(1);
});
