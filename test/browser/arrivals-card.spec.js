const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// The card as it is for the given counts, made of real documents told apart by their state.
async function showCard(page, { arriving, needs }) {
  const { documents } = await (await page.request.get('/api/documents?limit=10')).json();
  const processing = documents.slice(0, arriving).map((d) => ({ ...d, status: 'processing' }));
  const needsLook = documents.slice(arriving, arriving + needs).map((d) => ({ ...d, status: 'needs' }));
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: { processing, processing_total: arriving, needs_look: needsLook, needs_look_total: needs },
  }));
  await page.goto('/#/library');
  return { card: page.getByRole('region', { name: 'Arriving and needing a look' }), processing, needsLook };
}

test('arriving documents come first in the card', async ({ page }) => {
  const { card, processing } = await showCard(page, { arriving: 1, needs: 5 });
  await expect(card).toContainText('1 arriving · 5 need a look');
  await expect(card.locator('.entry')).toHaveCount(4);
  await expect(card.locator('.entry').first()).toHaveAttribute('data-id', String(processing[0].id));
  await expect(card.getByRole('button', { name: 'Show 2 more' })).toBeVisible();
  await noSidewaysScroll(page);
});

test('with nothing arriving the card is one line and the documents stay in the list', async ({ page }) => {
  const { card, needsLook } = await showCard(page, { arriving: 0, needs: 1 });
  await expect(card).toContainText('1 needs a look');
  await expect(card).not.toContainText('arriving');
  await expect(card.locator('.entry')).toHaveCount(0);
  await expect(page.locator(`#results .entry[data-id="${needsLook[0].id}"]`)).toHaveCount(1);
  await noSidewaysScroll(page);
  const filtered = page.waitForRequest((r) => r.url().includes('/api/documents?') && new URL(r.url()).searchParams.get('status') === 'needs');
  await card.getByRole('button', { name: 'Show documents that need a look' }).click();
  await filtered;
  await expect(card).toHaveCount(0);
});

test('the card leads into going through the documents that need a look', async ({ page }) => {
  const { card } = await showCard(page, { arriving: 0, needs: 2 });
  await card.getByRole('button', { name: 'Review 2' }).click();
  await expect(page).toHaveURL(/#\/review/);
  await expect(page.getByRole('button', { name: 'Leave review' })).toBeVisible();
  await page.getByRole('button', { name: 'Leave review' }).click();
  await expect(page).toHaveURL(/#\/library$/);
});

// Arrivals as answered at each asking, over the real list: change what comes, then look again.
async function changingArrivals(page, needs) {
  const { documents } = await (await page.request.get('/api/documents?limit=60')).json();
  const needsLook = documents.slice(-needs - 2, -2).map((d) => ({ ...d, status: 'needs' }));
  const now = { processing: [] };
  await page.route('**/api/arrivals', (route) => route.fulfill({
    json: {
      processing: now.processing, processing_total: now.processing.length,
      needs_look: needs ? needsLook : [], needs_look_total: needs,
    },
  }));
  await page.goto('/#/library');
  const row = page.locator('#results section.group .entry').first();
  await expect(row).toBeVisible();
  const top = () => row.evaluate((el) => el.getBoundingClientRect().top);
  const before = await top();
  const look = () => page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  const arriving = documents.slice(-2).map((d) => ({ ...d, status: 'processing' }));
  return { now, look, arriving, card: page.locator('#results .arrivals'), stillThere: async () => expect(await top()).toBe(before) };
}

for (const needs of [8, 0]) {
  test(`arrivals that land while the list is read do not push its rows, with ${needs} needing a look`, async ({ page }) => {
    const { now, look, arriving, card, stillThere } = await changingArrivals(page, needs);
    const asked = () => page.waitForResponse(/\/api\/documents\?/);
    now.processing = arriving;
    let done = asked();
    await look();
    await done;
    await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');
    if (needs) await expect(card).toContainText('2 arriving · 8 need a look');
    await stillThere();
    now.processing = [];
    done = asked();
    await look();
    await done;
    if (needs) await expect(card).not.toContainText('arriving');
    await stillThere();
  });
}
