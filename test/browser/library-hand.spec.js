// What the Library puts under a hand: every answer on a note.
const { test, expect } = require('./support/fixtures');

// A test answers a question, so each has an Archive of its own.
test.use({ standinFlags: ['-household'], ownStandin: true });

const note = (page) => page.locator('.l-note-paper');

// No household paper is in doubt about its folder, so the server's word about each paper is changed to say it is.
const askWhereItBelongs = (page) => page.route(/\/api\/documents\/\d+$/, async (route) => {
  const response = await route.fetch();
  await route.fulfill({ response, json: { ...await response.json(), fix: 'collection' } });
});

test('nothing lies over an answer or Not now on a tall note', async ({ page, isMobile }) => {
  await askWhereItBelongs(page);
  // Eight folders make a note that reaches well past the tray on a wide screen too.
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    me.collections.push(...['Garden', 'Holidays', 'Pets'].map((name, i) => ({ id: 900 + i, name })));
    await route.fulfill({ response, json: me });
  });
  await page.goto('/#/library');
  await expect(note(page)).toContainText('Where does it belong?');
  await expect(note(page).getByRole('button', { name: 'Not now' })).toBeVisible();
  const covered = () => note(page).getByRole('button').evaluateAll((all) => all.filter((button) => {
    button.scrollIntoView({ block: 'center' });
    const r = button.getBoundingClientRect();
    return !button.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2));
  }).map((button) => button.textContent));
  expect(await covered()).toEqual([]);
  if (isMobile) {
    await page.setViewportSize({ width: 360, height: 740 });
    await expect.poll(covered).toEqual([]);
  }
});
