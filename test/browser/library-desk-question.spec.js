// The desk's question card on a phone and in a narrow window, over papers whose questions have many answers.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-desk'] });

test('in one column the title of the paper asked about stands clear below a question of any height', async ({ page }) => {
  for (const width of [320, 390, 850]) {
    await page.setViewportSize({ width, height: 800 });
    await page.goto('/#/library');
    const title = page.locator('.l-desk-ask-cap');
    await expect(title).toBeVisible();
    for (let n = 0; n < 3; n++) {
      const card = page.locator('.l-desk-note');
      await expect(card.getByRole('button', { name: 'Not now' })).toBeVisible();
      await expect.poll(async () => {
        const [note, words, tray] = await Promise.all([card, title, page.locator('.l-desk-tray')].map((el) => el.boundingBox()));
        return words.y >= note.y + note.height && words.y + words.height <= tray.y + tray.height;
      }, `${width} wide, question ${n + 1}`).toBe(true);
      const asked = await title.innerText();
      await card.getByRole('button', { name: 'Not now' }).click();
      await expect(title).not.toHaveText(asked);
    }
    await page.goto('about:blank');
  }
});
