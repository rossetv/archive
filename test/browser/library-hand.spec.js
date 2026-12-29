// What the Library puts under a hand: every answer on a note, the tick of each paper, a phone's Select, and the flight of an answered one.
const { test, expect } = require('./support/fixtures');
const { newPDF } = require('./support/documents');
const { ready } = require('./support/helpers');

// A test answers a question, so each has an Archive of its own.
test.use({ standinFlags: ['-household'], ownStandin: true });

const note = (page) => page.locator('.l-note-paper');

// No household paper is in doubt about its folder, so the server's word about each paper is changed to say it is.
const askWhereItBelongs = (page) => page.route(/\/api\/documents\/\d+$/, async (route) => {
  const response = await route.fetch();
  await route.fulfill({ response, json: { ...await response.json(), fix: 'collection' } });
});

test('nothing lies over an answer or Not now on a tall note', async ({ page, isMobile }) => {
  await askWhereItBelongs(page);
  // Eight folders make a note that reaches well past the tray on a wide screen too.
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    me.collections.push(...['Garden', 'Holidays', 'Pets'].map((name, i) => ({ id: 900 + i, name })));
    await route.fulfill({ response, json: me });
  });
  await page.goto('/#/library');
  await expect(note(page)).toContainText('Where does it belong?');
  await expect(note(page).getByRole('button', { name: 'Not now' })).toBeVisible();
  const covered = () => note(page).getByRole('button').evaluateAll((all) => all.filter((button) => {
    button.scrollIntoView({ block: 'center' });
    const r = button.getBoundingClientRect();
    return !button.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
  }).map((button) => button.textContent));
  expect(await covered()).toEqual([]);
  if (isMobile) {
    await page.setViewportSize({ width: 360, height: 740 });
    await expect.poll(covered).toEqual([]);
  }
});

test('a paper’s tick lies under the papers that overlap it', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'only a narrow row brings one tick under another paper');
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Household, \d+ papers$/ }).click();
  const [first, second] = [0, 1].map((i) => page.locator('.l-open-fan .l-card').nth(i));
  await first.dispatchEvent('pointerdown', { pointerType: 'touch', bubbles: true });
  await expect(first).toHaveClass(/picked/);
  await first.dispatchEvent('pointerup', { pointerType: 'touch', bubbles: true });
  // How far down the fan lies depends on what the day has in it, so the ticks are brought into the window.
  await second.locator('.l-card-tick').evaluate((el) => el.scrollIntoView({ block: 'center' }));
  // A tap leaves the pointer on a paper, which raises it over its neighbour.
  await first.locator('.l-card-page').hover({ position: { x: 40, y: 120 } });
  const over = await first.locator('.l-card-page').boundingBox();
  const tick = await second.locator('.l-card-tick').boundingBox();
  const at = { x: tick.x + tick.width / 2, y: tick.y + tick.height / 2 };
  expect(at.x).toBeLessThan(over.x + over.width);
  const hit = await page.evaluate(({ x, y }) => document.elementFromPoint(x, y).closest('[data-id]').dataset.id, at);
  expect(hit).toBe(await first.getAttribute('data-id'));
});

test('Select in the head of a folder starts a phone picking', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider screen has it in the bar');
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Household, \d+ papers$/ }).click();
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await page.locator('.l-open-fan .l-card .l-card-page').first().click({ position: { x: 40, y: 120 } });
  await expect(page.locator('.l-pick-count')).toHaveText('1 picked');
});

test('a phone picking has Pick all under More before any paper is picked', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a wider screen has All in the bar');
  await page.goto('/#/library?sort=newest');
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await page.getByRole('toolbar', { name: 'Picked papers' }).getByRole('button', { name: 'More' }).click();
  await page.getByRole('menuitem', { name: /^Pick all \d+$/ }).click();
  await expect(page.locator('.l-pick-count')).toHaveText(/^[1-9]\d* picked$/);
});

for (const [motion, flights] of [['no-preference', 1], ['reduce', 0]]) {
  test(`an answered paper flies to its folder, with motion ${motion}`, async ({ page }) => {
    await page.emulateMedia({ reducedMotion: motion });
    await page.goto('/#/library');
    for (let i = 0; i < 3; i++) {
      await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
      await expect(note(page)).toBeVisible();
      if (await note(page).getByRole('button', { name: 'Sam', exact: true }).isVisible()) break;
      await ready(page);
      await note(page).getByRole('button', { name: 'Not now' }).click();
    }
    await page.evaluate(() => {
      window.flights = 0;
      new MutationObserver((changes) => changes.forEach((c) => c.addedNodes.forEach((n) => {
        if (n.classList?.contains('l-desk-page')) window.flights += 1;
      }))).observe(document.body, { childList: true });
    });
    // A press that comes as the question does was meant for the one before, and is not taken.
    await ready(page);
    await note(page).getByRole('button', { name: 'Sam', exact: true }).click();
    await expect(page.locator('.toasts').getByText('Filed in Car, for Sam')).toBeVisible();
    expect(await page.evaluate(() => window.flights)).toBe(flights);
  });
}

test('an answer beside a large paper sends nothing across the screen', async ({ page }) => {
  await page.goto('/#/library');
  const sam = note(page).getByRole('button', { name: 'Sam', exact: true });
  for (let i = 0; i < 3; i++) {
    await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
    await expect(note(page)).toBeVisible();
    if (await sam.isVisible()) break;
    await ready(page);
    await note(page).getByRole('button', { name: 'Not now' }).click();
  }
  await page.locator('.l-desk-asked').click();
  await expect(page.locator('.l-note[data-at="view"]')).toBeVisible();
  // A flying copy is added to the body, out of reach of any press.
  await page.evaluate(() => {
    window.flights = 0;
    new MutationObserver((changes) => changes.forEach((c) => c.addedNodes.forEach((n) => {
      if (n.inert && n.style.position === 'fixed') window.flights += 1;
    }))).observe(document.body, { childList: true });
  });
  // A press that comes as the question does was meant for the one before, and is not taken.
  await ready(page);
  await sam.click();
  await expect(page.locator('.toasts').getByText('Filed in Car, for Sam')).toBeVisible();
  expect(await page.evaluate(() => window.flights)).toBe(0);
});

// A flying copy is added to the body, out of reach of any press. Each is stopped where it ends, and kept.
const watchFlights = (page) => page.evaluate(() => {
  window.flights = [];
  new MutationObserver((changes) => changes.forEach((c) => c.addedNodes.forEach((n) => {
    if (!n.inert || n.style.position !== 'fixed') return;
    const flight = n.getAnimations()[0];
    flight.pause();
    flight.currentTime = flight.effect.getTiming().duration;
    window.flights.push(n);
  }))).observe(document.body, { childList: true });
});

test('a paper moved from a list ends inside its folder', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no folders in sight to move to');
  await page.goto('/#/library?sort=newest');
  await page.locator('.l-open .l-card').first().focus();
  await page.keyboard.press('x');
  await watchFlights(page);
  await page.getByRole('toolbar', { name: 'Picked papers' }).getByRole('button', { name: 'Move' }).click();
  await page.getByRole('menuitem', { name: 'Car' }).click();
  await expect.poll(() => page.evaluate(() => window.flights.length)).toBe(1);
  const out = await page.evaluate(() => {
    const paper = window.flights[0].getBoundingClientRect();
    const folder = [...document.querySelectorAll('.l-band-dock [data-key^="folder-"]')].find((el) => el.textContent.includes('Car')).getBoundingClientRect();
    return Math.max(folder.left - paper.left, paper.right - folder.right, folder.top - paper.top, paper.bottom - folder.bottom);
  });
  expect(out).toBeLessThanOrEqual(1);
});

test('a paper filed while a large one is read sends nothing across it', async ({ page, standin }) => {
  await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
  const file = newPDF(standin);
  await page.goto('/#/library');
  await expect(page.locator('.l-desk-asked')).toBeVisible();
  await page.evaluate(async ({ name, bytes }) => (await window.appModule('upload.js')).uploadFiles([new File([new Uint8Array(bytes)], name, { type: 'application/pdf' })]), { name: file.name, bytes: [...file.buffer] });
  await page.locator('.l-desk-asked').click();
  await expect(page.locator('.l-note[data-at="view"]')).toBeVisible();
  await watchFlights(page);
  await expect(page.locator('.toasts').getByText(' is filed in ')).toBeVisible({ timeout: 30_000 });
  expect(await page.evaluate(() => window.flights.length)).toBe(0);
});
