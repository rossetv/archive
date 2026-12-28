const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-mode', 'access'] });

// The link's session stands in for the gateway's token, so it still helps when the gateway fails.
test('behind a gateway somebody can still be helped back in', async ({ page }) => {
  await page.goto('/#/settings/users');
  const panel = page.getByRole('dialog', { name: 'People' });
  await panel.locator('.crowd').getByRole('button', { name: /^Sam/ }).click();
  await panel.getByRole('button', { name: 'Help them back in' }).click();
  await expect(panel.locator('.link-once code')).toContainText('/setup/link/');
  await expect(panel.locator('.link-once')).not.toContainText('gateway');
});
