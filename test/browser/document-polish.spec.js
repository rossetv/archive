const { test, expect } = require('./support/fixtures');
const { showText, openDetails, openQuestion } = require('./support/helpers');

const seeded = async (page) => (await (await page.request.get('/api/documents?limit=60')).json()).documents;
const paged = async (page) => (await seeded(page)).find((d) => d.pages === 12 && !d.photo);
const bar = (page) => page.getByRole('toolbar', { name: 'Document' });

// Answers for one document with some of its fields replaced.
async function changed(page, id, fields) {
  await page.route(`**/api/documents/${id}`, async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), ...fields } });
  });
}

test.describe('on a phone', () => {
  test.use({ viewport: { width: 320, height: 700 }, hasTouch: true, isMobile: true });

  test('the bar is one row with the view in it, and the download is with the details', async ({ page }) => {
    const { id } = await paged(page);
    await page.goto('/#/library?sort=newest');
    await expect(page.locator('.l-card img').first()).toBeVisible();
    await page.goto(`/#/doc/${id}`);
    await expect(bar(page).getByRole('status')).toHaveText('Page 1 of 12');
    expect((await bar(page).boundingBox()).height).toBeLessThanOrEqual(52);
    for (const control of await bar(page).locator('a:visible, button:visible').all()) {
      const box = await control.boundingBox();
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(320);
    }
    const text = bar(page).getByRole('button', { name: 'Text', exact: true });
    // The words are asked for only now, and a busy machine answers late.
    const read = page.waitForResponse((r) => r.url().includes(`/api/documents/${id}/text?page=1`));
    await text.press('Enter');
    await read;
    await expect(page.locator('.reader .words').first()).toBeVisible();
    await expect(text).toBeFocused();
    const details = await openDetails(page);
    const download = page.waitForEvent('download');
    await details.getByRole('link', { name: 'Download' }).press('Enter');
    await download;
  });

  test.describe('for someone who may only view', () => {
    test.use({ user: 'robin' });

    test('the document offers its views, and nothing they may not do', async ({ page }) => {
      const { id } = (await seeded(page))[0];
      await page.goto(`/#/doc/${id}`);
      await expect(bar(page).getByRole('button', { name: 'Text', exact: true })).toBeVisible();
      const details = await openDetails(page);
      await expect(details.getByRole('heading', { name: 'Note' })).toBeVisible();
      await expect(page.getByRole('button', { name: 'More actions' })).toHaveCount(0);
      await expect(page.getByRole('button', { name: 'Move to Trash' })).toHaveCount(0);
    });
  });
});

test('a document the AI could not read offers to try again or to file it as it is', async ({ page }) => {
  const { id } = (await seeded(page))[0];
  await changed(page, id, { status: 'needs', fix: 'retry', reason: 'The provider said no.' });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  const callout = page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout');
  await expect(callout).toContainText('The AI couldn’t read this one.');
  await expect(callout).toContainText('The provider said no.');
  await expect(callout.getByRole('button')).toHaveText(['Try again', 'File as it is']);
  // WebKit can draw nothing of a document for a while, and a press sent meanwhile goes astray.
  await expect.poll(() => page.locator('.reader img:not(.page-soft)').first().evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);
  const sent = page.waitForRequest((r) => r.method() === 'PATCH');
  const doc = await (await page.request.get(`/api/documents/${id}`)).json();
  await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
    ? route.fulfill({ json: doc }) : route.fallback()));
  await callout.getByRole('button', { name: 'File as it is' }).click();
  expect((await sent).postDataJSON().confirm).toBe(true);
});

test('the text opens at the page being read', async ({ page }) => {
  const { id } = await paged(page);
  await page.goto(`/#/doc/${id}?page=4`);
  await expect(page.getByRole('img', { name: 'Page 4 of 12' })).toBeVisible();
  await showText(page);
  const words = (n) => page.getByRole('group', { name: `Page ${n} of 12`, exact: true }).locator('.words');
  await expect(words(4)).toBeInViewport();
  await expect(words(1)).not.toBeInViewport();
});

test('a document nothing has happened to has no History heading', async ({ page }) => {
  const { id } = (await seeded(page))[0];
  await changed(page, id, { history: [] });
  await page.goto(`/#/doc/${id}`);
  await openDetails(page);
  await expect(page.getByRole('heading', { name: 'Note' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'History' })).toHaveCount(0);
});

test('what Archive did at once is one row of the history, which opens to each entry', async ({ page }) => {
  const { id } = (await seeded(page))[0];
  const entry = (n, who, at, extra) => ({ id: n, kind: 'edit', what: `Change ${n}`, who, by_claude: false, at, undone: false, can_undo: true, ...extra });
  await changed(page, id, {
    history: [
      entry(6, 'Alex', '2026-03-01T10:00:20Z'),
      entry(5, 'Archive', '2026-03-01T10:00:10Z'),
      entry(4, 'Archive', '2026-03-01T10:00:05Z'),
      entry(3, 'Alex', '2026-03-01T10:00:03Z', { by_claude: true }),
      entry(2, 'Archive', '2026-03-01T10:00:02Z'),
      entry(1, 'Archive', '2026-02-01T10:00:00Z'),
    ],
  });
  await page.goto(`/#/doc/${id}`);
  const history = page.locator('.history');
  await openDetails(page);
  await page.getByRole('button', { name: 'History' }).click();
  const group = history.getByRole('button', { name: /Filed by Archive/ });
  await expect(group).toHaveCount(1);
  await expect(group).toContainText('1 Mar 2026 · 2 details');
  for (const n of [6, 3, 2, 1]) await expect(history.getByText(`Change ${n}`)).toBeVisible();
  await expect(history.getByText('Change 5')).toBeHidden();
  await expect(history.getByRole('button', { name: 'Undo' })).toHaveCount(4);
  await group.press('Enter');
  await expect(group).toHaveAttribute('aria-expanded', 'true');
  await expect(history.getByText('Change 5')).toBeVisible();
  await expect(history.getByRole('button', { name: 'Undo' })).toHaveCount(6);
  await page.route('**/api/history/5/undo', (route) => route.fulfill({ status: 204 }));
  const undone = page.waitForRequest('**/api/history/5/undo');
  await history.locator('.ev', { hasText: 'Change 5' }).getByRole('button', { name: 'Undo' }).press('Enter');
  await undone;
});

for (const [name, viewport] of [['wide', { width: 844, height: 390 }], ['narrow', { width: 667, height: 375 }]]) {
  test.describe(`a ${name} phone on its side`, () => {
    test.use({ viewport, hasTouch: true, isMobile: true });

    test('the document takes the screen once read down, with the Library above the title', async ({ page }) => {
      const { id } = await paged(page);
      await page.goto(`/#/doc/${id}`);
      await expect(page.locator('.along').getByRole('link', { name: 'Library' })).toBeVisible();
      const header = page.locator('.top:not(.static)');
      const tabs = page.getByRole('navigation').first();
      await expect(header).toHaveCSS('opacity', '1');
      await expect(tabs).toBeVisible();
      await page.evaluate(() => scrollBy({ top: 600, behavior: 'instant' }));
      await expect(header).toHaveCSS('opacity', '0');
      await expect(tabs).toHaveCSS('opacity', '0');
    });
  });
}
