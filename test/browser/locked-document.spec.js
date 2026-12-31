const { test, expect } = require('./support/fixtures');
const { openQuestion } = require('./support/helpers');

test.use({ standinFlags: ['-desk'] });

// The desk's one paper that waits for its password.
async function openLocked(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  const { id } = documents.find((d) => d.reason === 'Password protected');
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  return { id, callout: page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout') };
}

test('a locked paper says so and leads to Review, with no password field', async ({ page }) => {
  const { id, callout } = await openLocked(page);
  await expect(callout).toContainText('It is locked with a password. “Looks right” keeps it as it is.');
  await expect(callout.locator('input')).toHaveCount(0);
  await expect(callout.getByRole('button')).toHaveText(['Unlock it', 'Looks right']);
  await callout.getByRole('button', { name: 'Unlock it' }).click();
  await expect(page).toHaveURL(new RegExp(`#/review.*\\b${id}\\b`));
});

test.describe('for someone who may only view', () => {
  test.use({ user: 'robin' });

  test('a locked paper says so and offers nothing', async ({ page }) => {
    const { callout } = await openLocked(page);
    await expect(callout).toContainText('Password protected');
    await expect(callout.locator('input, button')).toHaveCount(0);
  });
});
