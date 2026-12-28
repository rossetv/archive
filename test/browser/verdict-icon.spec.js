const { test, expect } = require('./support/fixtures');

// A verdict shows under a line once it is saved, so this needs instructions of its own.
test.use({ ownStandin: true });

const mark = (line) => line.locator('.adv').evaluate((el) => getComputedStyle(el).borderLeftColor);

test('a verdict is marked by how bad it is, and a good line says nothing', async ({ page }) => {
  await page.goto('/#/settings/rules');
  const lines = page.locator('.p-filing .sb-line');
  await expect(lines.first()).toBeVisible();
  const written = ['Email me a reminder when a bill is due.', 'Tag the important stuff.', 'Tag garden club papers.'];
  for (const [i, text] of written.entries()) {
    await page.getByRole('button', { name: new RegExp(`^Change line ${i + 1}:`) }).click();
    await expect(lines.nth(i)).toHaveClass(/open/);
    await page.getByRole('textbox', { name: 'Instruction', exact: true }).fill(text);
    await page.locator('.p-filing').getByRole('button', { name: 'Done' }).click();
  }
  await expect(lines.nth(0)).toContainText('Can’t work.');
  await expect(lines.nth(1)).toContainText('Could be better.');
  expect(await mark(lines.nth(0))).not.toBe(await mark(lines.nth(1)));
  await expect(lines.nth(2).locator('.adv')).toHaveCount(0);
  await expect(lines.nth(2).getByText(/checking/i)).toHaveCount(0);
});
