// What the Library puts under a hand: every answer on a note, the tick of each paper, and a phone's Select.
const { test, expect } = require('./support/fixtures');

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
