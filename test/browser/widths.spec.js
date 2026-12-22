const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test('no page runs off the side on a narrow phone, a phone on its side or a very wide screen', async ({ page }) => {
  const { documents: [{ id }] } = await (await page.request.get('/api/documents?status=ready&limit=1')).json();
  for (const hash of ['library', `doc/${id}`, 'activity', 'trash', 'settings/users']) {
    await page.goto(`/#/${hash}`);
    await expect(page.locator('#page h1, #page .doc-title').first()).toBeVisible();
    for (const [width, height] of [[360, 740], [844, 390], [2560, 1440]]) {
      await page.setViewportSize({ width, height });
      await noSidewaysScroll(page);
    }
  }
});

test('the filters on a low screen open at their title', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await page.goto('/#/library');
  await page.getByRole('button', { name: /^Filters/ }).click();
  await expect(page.getByRole('button', { name: /^Show [\d,]+ documents?$/ })).toBeFocused();
  await expect.poll(() => page.locator('.filters > .panel-body').evaluate((body) => body.scrollTop)).toBe(0);
});

test('the pile on Activity asks for the small picture', async ({ page }) => {
  const asked = [];
  page.on('request', (r) => { if (r.url().includes('/thumb')) asked.push(new URL(r.url()).search); });
  await page.goto('/#/activity');
  await expect(page.locator('.pile-stack .thumb.has-image').first()).toBeVisible();
  expect([...new Set(asked)]).toEqual(['?w=240']);
});

test.describe('by touch', () => {
  test.use({ hasTouch: true, isMobile: true });

  test('the log filters are as tall as a small button', async ({ page }) => {
    await page.goto('/#/settings/log');
    const filter = page.locator('.kinds button').first();
    await expect(filter).toBeVisible();
    expect((await filter.boundingBox()).height).toBeGreaterThanOrEqual(36);
  });
});
