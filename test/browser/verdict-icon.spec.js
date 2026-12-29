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
    await page.locator('.p-filing').getByRole('button', { name: 'Save', exact: true }).click();
    await expect(page.getByRole('textbox', { name: 'Instruction', exact: true })).toHaveCount(0);
  }
  await expect(lines.nth(0)).toContainText('Can’t work');
  await expect(lines.nth(1)).toContainText('Could be better');
  expect(await mark(lines.nth(0))).not.toBe(await mark(lines.nth(1)));
  await expect(lines.nth(2).locator('.adv')).toHaveCount(0);
  await expect(lines.nth(2).getByText(/checking/i)).toHaveCount(0);
});

test('one press on a line opens it, though the verdict on the line above comes before it is let go', async ({ page }) => {
  let come;
  const gate = new Promise((resolve) => { come = resolve; });
  await page.route('**/api/rule-advice/check', async (route) => {
    const { text } = route.request().postDataJSON();
    if (!text.includes('Tag the important stuff.')) return route.fallback();
    await gate;
    return route.fulfill({ json: { text, verdict: 'improve', reason: 'It doesn’t say what is important.', rewrite: 'Tag every bill and contract as important.' } });
  });
  const checked = page.waitForResponse((r) => r.url().endsWith('/api/rule-advice/check') && r.request().postData().includes('Tag the important stuff.'));
  await page.goto('/#/settings/rules');
  const words = page.getByRole('textbox', { name: 'Instruction', exact: true });
  const second = page.getByRole('button', { name: /^Change line 2:/ });
  await page.getByRole('button', { name: /^Change line 1:/ }).click();
  await words.fill('Tag the important stuff.');
  await words.press('Enter');
  await expect(page.getByRole('group', { name: /saved for new documents$/ })).toBeVisible();
  const wanted = await second.locator('span').last().textContent();
  await second.hover();
  await page.mouse.down();
  come();
  await (await checked).finished();
  // Whatever the verdict would redraw has been drawn by then.
  await page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(done)); }));
  await page.mouse.up();
  await expect(words).toHaveValue(wanted);
  await expect(page.locator('.p-filing .sb-line').first()).toContainText('Could be better');
});
