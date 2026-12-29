const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const card = (page) => page.locator('.l-open .l-card').first();

for (const how of ['click', 'Enter']) {
  test(`a paper opens large from what is open by ${how}`, async ({ page }) => {
    await page.goto('/#/library?sort=newest');
    const id = await card(page).getAttribute('data-id');
    if (how === 'click') await card(page).click();
    else await card(page).press('Enter');
    await expect(page).toHaveURL(new RegExp(`paper=${id}\\b`));
  });
}

test('a paper the words found leads to its document with the words to mark', async ({ page }) => {
  await page.goto('/#/library?q=insurance');
  await expect(card(page)).toHaveAttribute('href', /^#\/doc\/\d+\?(page=\d+&)?q=insurance$/);
});
