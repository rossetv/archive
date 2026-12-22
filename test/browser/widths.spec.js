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

test('a search that finds nothing says so above the search bar on a low screen', async ({ page }) => {
  await page.setViewportSize({ width: 740, height: 360 });
  await page.goto('/#/library');
  await page.getByRole('searchbox').first().fill('zzzqqq');
  const heading = page.getByRole('heading', { name: /Nothing matches/ });
  const help = page.getByText('Check the spelling');
  const bar = page.getByRole('search');
  await expect.poll(async () => {
    const [top, ...said] = await Promise.all([bar, heading, help].map((l) => l.boundingBox()));
    return said.filter((box) => box.y + box.height > top.y).length;
  }).toBe(0);
});

test.describe('seen in pixels', () => {
  // WebKit's screenshot adds a style of its own, which the policy refuses.
  test.use({ bypassCSP: true });

  test('the filter choices show that more follow, until the last is reached', async ({ page }) => {
    await page.setViewportSize({ width: 740, height: 360 });
    await page.goto('/#/library');
    await page.getByRole('button', { name: /^Filters/ }).click();
    const choices = page.locator('.filters > .panel-body');
    await expect(page.getByRole('button', { name: /^Show [\d,]+ documents?$/ })).toBeFocused();
    await page.getByRole('dialog').evaluate((panel) => Promise.all(panel.getAnimations().map((a) => a.finished)));
    // The empty margin beside the choices, at their top and at their foot.
    const margin = async (end) => {
      const { x, y, height } = await choices.boundingBox();
      return page.screenshot({ clip: { x, y: end ? y + height - 2 : y, width: 2, height: 2 } });
    };
    expect((await margin(true)).equals(await margin(false))).toBe(false);
    await choices.evaluate((el) => { el.scrollTop = el.scrollHeight; });
    await expect.poll(async () => (await margin(true)).equals(await margin(false))).toBe(true);
  });
});

test('the settings list shows the page it is on, on a low screen', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await page.goto('/#/settings/rules');
  const list = page.getByRole('navigation', { name: 'Settings' });
  const here = list.getByRole('link', { name: 'Classification rules' });
  await expect(here).toBeVisible();
  await expect.poll(async () => {
    const [outer, inner] = await Promise.all([list, here].map((l) => l.boundingBox()));
    return inner.y >= outer.y && inner.y + inner.height <= outer.y + outer.height;
  }).toBe(true);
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
