const { test, expect } = require('./support/fixtures');

// A verdict shows under a rule once it is saved, so each test needs rules of its own.
test.use({ ownStandin: true });

const RULES = {
  'Can’t work': 'Bills: Email me a reminder when one is due.',
  'Could be better': 'Keepsakes: Tag the important stuff.',
  'This rule looks good': 'Garden: Tag garden club papers.',
};

// The icon's colour and middle, against those of the words beside it.
const compare = (line) => line.evaluate((el) => {
  const icon = el.querySelector('svg');
  const next = icon.nextSibling;
  const words = next.nodeType === Node.TEXT_NODE ? el : next;
  const range = document.createRange();
  range.selectNodeContents(next);
  const middle = (box) => box.top + box.height / 2;
  return {
    icon: getComputedStyle(icon).color,
    words: getComputedStyle(words).color,
    off: Math.abs(middle(icon.getBoundingClientRect()) - middle(range.getBoundingClientRect())),
  };
});

async function expectBeside(line) {
  await expect(async () => {
    const { icon, words, off } = await compare(line);
    expect(icon).toBe(words);
    expect(off).toBeLessThanOrEqual(1);
  }).toPass({ timeout: 5_000 });
}

test('the icon beside each verdict has the colour of its words and stands level with them', async ({ page }) => {
  await page.goto('/#/settings/rules');
  const rows = page.locator('.rules-list .rule');
  await expect(rows.first()).toBeVisible();
  const before = await rows.count();
  for (const [i, text] of Object.values(RULES).entries()) {
    await page.getByRole('button', { name: 'Add rule' }).click();
    const field = page.getByRole('textbox', { name: `Rule ${before + i + 1}`, exact: true });
    await field.fill(text);
    await field.press('Enter');
  }
  await page.getByRole('region', { name: 'Unsaved changes' }).getByRole('button', { name: 'Save' }).click();

  for (const [i, verdict] of Object.keys(RULES).entries()) {
    const line = rows.nth(before + i).locator('.adv-line', { hasText: verdict });
    await expect(line).toBeVisible();
    await test.step(verdict, () => expectBeside(line));
    // A good verdict has nothing to open.
    if (await line.getAttribute('aria-expanded') === null) continue;
    const was = await line.getAttribute('aria-expanded');
    await line.click();
    await expect(line).not.toHaveAttribute('aria-expanded', was);
    await test.step(`${verdict}, the other way`, () => expectBeside(line));
  }
});
