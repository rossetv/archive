const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const DOUBT = 'two different dates';

// The seeded document that waits because of a doubt. Whatever settles it takes the answer back.
async function doubted(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  return documents.find((d) => d.reason.includes(DOUBT));
}

const parts = (page) => ({
  callout: page.locator('.doc-side .callout'),
  button: page.getByRole('button', { name: 'Looks right' }),
  badge: page.locator('[aria-label$=" waiting"]').first(),
});

test.describe('settling', () => {
  test('"Looks right" settles the document in place, and Undo brings the question back', async ({ page }) => {
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    const { callout, button, badge } = parts(page);
    await expect(callout).toContainText(`${DOUBT} appear on it. “Looks right” keeps it as it is.`);
    const waiting = Number(await badge.textContent());
    let sent = 0;
    page.on('request', (r) => { if (r.url().endsWith(`/api/documents/${id}/confirm`)) sent++; });
    await button.dblclick();
    await expect(callout).toBeHidden();
    await expect(page.locator('#page')).toBeFocused();
    await expect(badge).toHaveText(String(waiting - 1));
    expect(sent).toBe(1);
    await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
    await expect(callout).toContainText('Needs a look.');
    await expect(badge).toHaveText(String(waiting));
  });

  test('a refusal says why, and the callout stays', async ({ page, expectError }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}/confirm`, (route) => route.fulfill({ status: 400, json: { error: 'choose a collection first' } }));
    expectError(400, `/api/documents/${id}/confirm`);
    await page.goto(`/#/doc/${id}`);
    const { callout, button } = parts(page);
    await button.click();
    await expect(page.locator('.toast')).toContainText('choose a collection first');
    await expect(callout).toContainText('Needs a look.');
    await expect(button).toBeFocused();
    await expect(button).not.toHaveAttribute('aria-busy', 'true');
  });

  test('a document with no text says an AI may still read it; one the server would refuse is not offered', async ({ page }) => {
    const { id } = await doubted(page);
    let changed = {};
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), ...changed } });
    });
    await page.route(`**/api/documents/${id}/text*`, (route) => route.fulfill({ json: { page: 1, total_pages: 1, text: '', ranges: [] } }));
    await page.goto(`/#/doc/${id}`);
    const { callout, button } = parts(page);
    await expect(callout).toContainText('it is still read once the AI works again');
    for (const refused of [{ waiting: true }, { reason: 'AI provider unavailable, will retry' }]) {
      changed = refused;
      await page.reload();
      await expect(callout).toContainText('Needs a look.');
      await expect(button).toBeHidden();
    }
  });

  test('on a phone the button is on screen and nothing runs off the side', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    const { callout, button } = parts(page);
    await expect(button).toBeInViewport();
    await noSidewaysScroll(page);
  });
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('sees why it waits and is offered nothing', async ({ page }) => {
    // They see none of the seeded ones, so one of theirs is shown as waiting; what they may do to it is the server's.
    const { documents: [{ id }] } = await (await page.request.get('/api/documents?status=ready&limit=1')).json();
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), status: 'needs', fix: 'retry', reason: DOUBT } });
    });
    await page.goto(`/#/doc/${id}`);
    const { callout } = parts(page);
    await expect(callout).toContainText(DOUBT);
    await expect(callout).not.toContainText('Looks right');
    await expect(callout.getByRole('button')).toHaveCount(0);
  });
});
