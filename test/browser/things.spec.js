const { test, expect } = require('./support/fixtures');

// Puts what `make` draws, given the module, into a box on the page.
const draw = (page, make, arg) => page.evaluate(`window.appModule('activity/things.js').then((t) => {
  const box = document.body.appendChild(document.createElement('div'));
  box.id = 'drawn';
  box.append(...(${make})(t, ${JSON.stringify(arg ?? null)}));
})`);

test('what a stranger or a document calls something is shown as text, set apart from the words around it', async ({ page }) => {
  await page.goto('/#/library');
  const words = '<img src=x onerror=alert(1)> "quoted"';
  await draw(page, (t, words) => [
    t.card({ id: 1, title: words, status: 'ready', cause: 'locked', added_at: '2026-01-05T12:00:00Z', collection: { id: 1 } }, () => {}),
    t.letterbox({ id: 2, file: words, step: 1 }),
    t.note({ text: words, by: { id: 1, name: words }, when: '11:02' }),
    t.envelope({ id: 3, from: words, subject: words }),
  ], words);
  const drawn = page.locator('#drawn');
  await expect(drawn.locator('img')).toHaveCount(0);
  await expect(drawn.locator('bdi')).toHaveText(Array(6).fill(words));
});

test('a person or a collection has the colour its id has in Settings', async ({ page }) => {
  await page.goto('/#/library');
  await draw(page, (t) => [t.face({ id: 8, name: 'Sam' }), t.folder({ id: 2 }, 'mark')]);
  // Settings counts six colours round, so id 8 and id 2 are the second.
  for (const thing of ['.dk-face', '.dk-tab .art-back']) {
    await expect(page.locator(`#drawn ${thing}`)).toHaveCSS('background-color', 'rgb(126, 159, 196)');
  }
});

test('only mail whose sender could not be checked is marked as maybe forged', async ({ page }) => {
  await page.goto('/#/library');
  await draw(page, (t) => [t.envelope({ id: 1, from: 'billing@example.net', reason: 'auth' }), t.envelope({ id: 2, from: 'office@example.com', reason: 'unknown' })]);
  await expect(page.locator('#drawn .dk-env').filter({ hasText: 'May be forged' })).toContainText('billing@example.net');
  await expect(page.locator('#drawn .fg')).toHaveCount(1);
});

test('a time of today is given as the time, and an older one as its day', async ({ page }) => {
  await page.goto('/#/library');
  const got = await page.evaluate(async () => {
    const { shortWhen } = await window.appModule('activity/things.js');
    const now = new Date(2026, 11, 28, 14, 0);
    return [[28, 9, 5], [27, 23, 59], [24, 8, 0], [21, 8, 0]].map(([day, h, m]) => shortWhen(new Date(2026, 11, day, h, m).toISOString(), now));
  });
  expect(got).toEqual(['09:05', 'Yesterday', 'Thursday', '21 December']);
});
