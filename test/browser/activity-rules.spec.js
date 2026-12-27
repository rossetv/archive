const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.use({ standinFlags: ['-rules', 'change'] });

const TITLES = ['Instructions 3 and 5 clash', 'Instruction 9 can’t work', 'Collection rule 2 can’t work', 'The rule for Team can’t work'];

const activity = async (page) => (await page.request.get('/api/activity')).json();
const lines = (page) => page.locator('.rule-need');
const badge = (page) => page.getByRole('navigation').getByLabel(/waiting$/);

// Answers Activity with what the stand-in says, changed.
async function answer(page, change) {
  await page.route('**/api/activity', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: change(await response.json()) });
  });
}

test.afterEach(({ page }) => page.unrouteAll({ behavior: 'ignoreErrors' }));

test('each instruction or rule that needs a person has a line in Activity, and is counted', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(lines(page).locator('a.t')).toHaveText(TITLES);
  await expect(lines(page).first().locator('div.s')).toHaveText(/\. For now, instruction 3 wins\.$/);
  const { needs_look_total: documents, held } = await activity(page);
  await expect(badge(page)).toHaveAccessibleName(`${documents + held.length + TITLES.length} waiting`);
  await noSidewaysScroll(page);
});

test('the rules still need a look when no document does', async ({ page }) => {
  await answer(page, (json) => ({ ...json, needs_look: [], needs_look_total: 0, held: [] }));
  await page.goto('/#/activity');
  await expect(page.getByRole('heading', { name: 'Needs a look' })).toBeVisible();
  await expect(lines(page)).toHaveCount(TITLES.length);
  await expect(page.getByText('Nothing needs you')).toHaveCount(0);
  await expect(badge(page)).toHaveAccessibleName(`${TITLES.length} waiting`);
});

test('a line’s title and button lead to its rule', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(lines(page)).toHaveCount(TITLES.length);
  const [clash, rule, collection, attribute] = (await activity(page)).rules_need;
  const to = [`#/settings/rules/${clash.id}`, `#/settings/rules/${rule.id}`, `#/settings/collections/2`, `#/settings/attributes/${attribute.id}`];
  expect(collection.numbers).toEqual([2]);
  for (const [i, title] of TITLES.entries()) await expect(page.getByRole('link', { name: title })).toHaveAttribute('href', to[i]);
  await page.getByRole('button', { name: `Settle: ${TITLES[0]}` }).click();
  // The rules page takes the clash out of the address as it opens it, so what is open says where the button led.
  const settle = page.getByRole('button', { name: 'Clashes with instruction 5' });
  await expect(settle).toHaveAttribute('aria-expanded', 'true');
  await expect(settle).toBeInViewport();
  await page.goto('/#/activity');
  await page.getByRole('button', { name: `Fix: ${TITLES[3]}` }).click();
  await expect(page).toHaveURL(new RegExp(`${to[3]}$`));
});

test('a clash that cannot be read says so, and Try again opens it', async ({ page, expectError }) => {
  const [clash] = (await activity(page)).rules_need;
  // The box above the list reads the advice too.
  expectError(500, '/api/rule-advice');
  expectError(500, '/api/rule-advice');
  let down = true;
  await page.route('**/api/rule-advice?*', (route) => (down ? route.fulfill({ status: 500, json: {} }) : route.continue()));
  await page.goto(`/#/settings/rules/${clash.id}`);
  await expect(page.locator('.toast')).toContainText('couldn’t be read');
  await expect(page).toHaveURL(/#\/settings\/rules$/);
  down = false;
  await page.locator('.toast').getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('button', { name: 'Clashes with instruction 5' })).toHaveAttribute('aria-expanded', 'true');
});

for (const [what, id] of [['clash', '998-999'], ['instruction', '999']]) {
  test(`the ${what} of an address that waits no more is said to be settled`, async ({ page }) => {
    await page.goto(`/#/settings/rules/${id}`);
    await expect(page.locator('.toast')).toHaveText(`That ${what} is settled already.`);
  });
}

test('a refresh that settles one line leaves the keyboard on another',async ({ page }) => {
  await page.goto('/#/activity');
  const fix = page.getByRole('button', { name: `Fix: ${TITLES[1]}` });
  await fix.focus();
  await answer(page, (json) => ({ ...json, rules_need: json.rules_need.slice(1) }));
  await page.evaluate(() => { dispatchEvent(new Event('archive:uploaded')); });
  await expect(lines(page)).toHaveCount(TITLES.length - 1);
  await expect(fix).toBeFocused();
});

for (const user of ['sam', 'robin']) {
  test.describe(`${user}, who may not change rules`, () => {
    test.use({ user });

    test('is shown no rule and is not counted as owing one', async ({ page }) => {
      await page.goto('/#/activity');
      await expect(page.getByRole('heading', { name: 'Recently added' })).toBeVisible();
      await expect(lines(page)).toHaveCount(0);
      await expect(page.getByText(/clash|can’t work/)).toHaveCount(0);
      const me = await (await page.request.get('/api/me')).json();
      const { needs_look_total: documents, held } = await activity(page);
      const owed = (user === 'sam' ? documents : 0) + held.length;
      expect(me.activity_count || 0).toBe(owed);
      if (owed) await expect(badge(page)).toHaveAccessibleName(`${owed} waiting`);
      else await expect(badge(page)).toHaveCount(0);
    });
  });
}
