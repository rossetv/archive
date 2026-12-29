const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

test.use({ standinFlags: ['-rules', 'change'] });

const TITLES = ['Instructions 3 and 5 clash', 'Instruction 9 can’t work', 'Collection rule 2 can’t work', 'The rule for Team can’t work'];

const activity = async (page) => (await page.request.get('/api/activity')).json();
const lines = (page) => page.locator('.rule-need');
const badge = (page) => page.getByRole('navigation').getByLabel(/waiting$/);

// Answers Activity with what the stand-in says, changed.
async function answer(page, change) {
  await page.route('**/api/activity**', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: change(await response.json()) });
  });
}

test('the first instruction or rule that needs a person is a note, with how many more, and all are counted', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(lines(page)).toContainText(TITLES[0]);
  await expect(lines(page)).toContainText('For now, instruction 3 wins.');
  await expect(lines(page)).toContainText(`and ${TITLES.length - 1} more`);
  await expect(page.locator('.dk-state')).toContainText(`${TITLES.length} instructions`);
  const { needs_look_total: documents, held } = await activity(page);
  await expect(badge(page)).toHaveAccessibleName(`${documents + held.length + TITLES.length} waiting`);
  await noSidewaysScroll(page);
});

test('the note stands in the pile\u2019s place when no document and no letter waits', async ({ page }) => {
  await page.route('**/api/documents?status=needs*', (route) => route.fulfill({ json: { documents: [], total: 0, next_cursor: '' } }));
  await answer(page, (json) => ({ ...json, needs_look: [], needs_look_total: 0, held: [] }));
  await page.goto('/#/activity');
  await expect(page.locator('.dk-alone')).toContainText(TITLES[0]);
  await expect(page.getByRole('heading', { name: 'Nothing needs you' })).toHaveCount(0);
  await expect(badge(page)).toHaveAccessibleName(`${TITLES.length} waiting`);
});

test('each note\u2019s button leads to its rule', async ({ page }) => {
  const [clash, rule, collection, attribute] = (await activity(page)).rules_need;
  const to = [`#/settings/rules/${clash.id}`, `#/settings/rules/${rule.id}`, `#/settings/collections/2`, `#/settings/attributes/${attribute.id}`];
  expect(collection.numbers).toEqual([2]);
  let first = 0;
  await answer(page, (json) => ({ ...json, rules_need: json.rules_need.slice(first) }));
  for (const [i, title] of TITLES.entries()) {
    first = i;
    await page.goto('/#/settings/account');
    // Back on Activity before it was left, the page would read nothing anew.
    await expect(lines(page)).toHaveCount(0);
    await page.goto('/#/activity');
    await expect(lines(page).getByRole('link', { name: `${i ? 'Fix' : 'Settle'}: ${title}` })).toHaveAttribute('href', to[i]);
  }
  // A press this soon after the note came is meant for what lay there before.
  await ready(page);
  await page.getByRole('link', { name: `Fix: ${TITLES[3]}` }).click();
  await expect(page).toHaveURL(new RegExp(`${to[3]}$`));
  await expect(lines(page)).toHaveCount(0);
  first = 0;
  await page.goto('/#/activity');
  const clashed = page.getByRole('link', { name: `Settle: ${TITLES[0]}` });
  await expect(clashed).toBeVisible();
  await ready(page);
  await clashed.click();
  // The rules page takes the clash out of the address as it opens it, so what is open says where the button led.
  const settle = page.getByRole('button', { name: 'Clashes with line 5' });
  await expect(settle).toHaveAttribute('aria-expanded', 'true');
  await expect(settle).toBeInViewport();
});

test.describe('a collection rule that can’t work', () => {
  test.use({ ownStandin: true });

  test('opens from Activity with what is wrong, and its suggestion is saved on that rule', async ({ page }) => {
    const rules = async () => (await (await page.request.get('/api/collection-rules')).json()).rules.map((r) => [r.value, r.collection.name]);
    // One note is shown at a time.
    await answer(page, (json) => ({ ...json, rules_need: json.rules_need.slice(2) }));
    await page.goto('/#/activity');
    const before = await rules();
    const { advice } = await (await page.request.get('/api/rule-advice?list=collection')).json();
    const { reason, rewrite } = advice.find((a) => a.text === before[1][0]);
    const fix = page.getByRole('link', { name: `Fix: ${TITLES[2]}` });
    await expect(fix).toBeVisible();
    // A press this soon after the note came is meant for what lay there before.
    await ready(page);
    await fix.click();
    const rule = page.getByRole('dialog', { name: 'Collections', exact: true }).locator('.routes > li').nth(1);
    await expect(rule.getByRole('textbox', { name: 'What it is' })).toHaveValue(before[1][0]);
    await expect(rule).toContainText('Can’t work');
    await expect(rule).toContainText(reason);
    await expect(rule.getByRole('button', { name: 'Keep mine' })).toBeInViewport();
    await rule.getByRole('button', { name: 'Use this' }).click();
    await expect(rule.getByRole('button', { name: `Change: ${rewrite}` })).toBeVisible();
    expect(await rules()).toEqual(before.map((r, i) => (i === 1 ? [rewrite, r[1]] : r)));
  });
});

test('a clash that cannot be read says so, and Try again opens it', async ({ page, expectError }) => {
  const [clash] = (await activity(page)).rules_need;
  // The line on top, the sheet and the tile behind them read the advice.
  for (let read = 0; read < 3; read += 1) expectError(500, '/api/rule-advice');
  let down = true;
  await page.route('**/api/rule-advice?*', (route) => (down ? route.fulfill({ status: 500, json: {} }) : route.continue()));
  await page.goto(`/#/settings/rules/${clash.id}`);
  await expect(page.locator('.toast')).toContainText('couldn’t be read');
  down = false;
  await page.locator('.toast').getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByRole('button', { name: 'Clashes with line 5' })).toHaveAttribute('aria-expanded', 'true');
});

for (const [what, id, said] of [['clash', '998-999', 'That clash is settled already.'], ['line', '999', 'That line is gone.']]) {
  test(`the ${what} of an address that waits no more is said to be gone`, async ({ page }) => {
    await page.goto(`/#/settings/rules/${id}`);
    await expect(page.locator('.toast')).toHaveText(said);
  });
}

// Answers who is signed in with the count the test sets.
async function counting(page) {
  const count = { waiting: 1 };
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), activity_count: count.waiting } });
  });
  return count;
}

// Filing with one instruction that could not work, whose check is to be tried again.
async function oneBroken(page) {
  const { rules: [{ text }] } = await (await page.request.get('/api/rules')).json();
  await page.route('**/api/rule-advice?*', (route) => route.fulfill({
    json: { ready: true, advice: [{ text, verdict: 'broken', reason: 'An old reason.', failed: true }], pairs: [] },
  }));
  await page.goto('/#/settings/rules');
  await page.locator('.sheet-of li.sb-line').first().getByRole('button', { name: /^Can’t work/ }).click();
  await expect(tryAgain(page)).toBeVisible();
}
const tryAgain = (page) => page.locator('.sheet-of li.sb-line').first().getByRole('button', { name: 'Try again' });

const works = (route) => route.fulfill({ json: { text: route.request().postDataJSON().text, verdict: 'works', pairs: [] } });

test('an instruction that works again lowers the number', async ({ page }) => {
  const count = await counting(page);
  await page.route('**/api/rule-advice/check', (route) => {
    count.waiting = 0;
    return works(route);
  });
  await oneBroken(page);
  await expect(badge(page)).toHaveAccessibleName('1 waiting');
  await tryAgain(page).click();
  await expect(badge(page)).toHaveCount(0);
});

test('a check that ends after its page was left lowers the number', async ({ page }) => {
  const count = await counting(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/rule-advice/check', async (route) => {
    await held;
    count.waiting = 0;
    await works(route);
  });
  await oneBroken(page);
  const asked = page.waitForRequest((r) => r.url().endsWith('/api/rule-advice/check'));
  await tryAgain(page).click();
  await asked;
  await page.evaluate(() => { location.hash = '#/settings/account'; });
  await expect(page.getByRole('dialog', { name: 'Filing' })).toHaveCount(0);
  await expect(badge(page)).toHaveAccessibleName('1 waiting');
  release();
  await expect(badge(page)).toHaveCount(0);
});

test('the number is read again when the window comes back into view', async ({ page }) => {
  const count = await counting(page);
  await page.goto('/#/settings/account');
  await expect(badge(page)).toHaveAccessibleName('1 waiting');
  count.waiting = 4;
  await page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')); });
  await expect(badge(page)).toHaveAccessibleName('4 waiting');
});

test('a refresh that settles one brings the next, though the keyboard was on it', async ({ page }) => {
  await page.goto('/#/activity');
  await lines(page).getByRole('link').focus();
  await answer(page, (json) => ({ ...json, rules_need: json.rules_need.slice(1) }));
  await page.evaluate(() => { dispatchEvent(new Event('archive:uploaded')); });
  await expect(lines(page)).toContainText(TITLES[1]);
  await expect(lines(page)).toContainText(`and ${TITLES.length - 2} more`);
});

test('"and 2 more" turns the note to each instruction in turn, by key, and a refresh keeps the one on show', async ({ page }) => {
  let from = 0;
  await answer(page, (json) => ({ ...json, rules_need: json.rules_need.slice(from, 3) }));
  const [, second, third] = (await activity(page)).rules_need;
  await page.goto('/#/activity');
  const more = lines(page).getByRole('button', { name: 'and 2 more' });
  await more.focus();
  for (const [title, act, href] of [[TITLES[1], 'Fix', `#/settings/rules/${second.id}`], [TITLES[2], 'Fix', '#/settings/collections/2']]) {
    await page.keyboard.press('Enter');
    await expect(lines(page)).toContainText(title);
    await expect(more).toBeFocused();
    await expect(lines(page).getByRole('link', { name: `${act}: ${title}` })).toHaveAttribute('href', href);
  }
  await page.keyboard.press('Enter');
  await expect(lines(page).getByRole('link', { name: `Settle: ${TITLES[0]}` })).toBeVisible();
  await page.keyboard.press('Enter');
  await page.keyboard.press('Enter');
  await expect(lines(page)).toContainText(TITLES[2]);
  // The first is settled elsewhere: the third stays.
  from = 1;
  await page.evaluate(() => { dispatchEvent(new Event('archive:uploaded')); });
  await expect(lines(page).getByRole('button', { name: 'and 1 more' })).toBeVisible();
  await expect(lines(page)).toContainText(TITLES[2]);
  // A press this soon after the note came is meant for what lay there before.
  await ready(page);
  await lines(page).getByRole('link', { name: `Fix: ${TITLES[2]}` }).click();
  await expect(page).toHaveURL(/#\/settings\/collections\/2$/);
  expect(third.numbers).toEqual([2]);
});

for (const user of ['sam', 'robin']) {
  test.describe(`${user}, who may not change rules`, () => {
    test.use({ user });

    test('is shown no rule and is not counted as owing one', async ({ page }) => {
      await page.goto('/#/activity');
      await expect(page.getByRole('heading', { name: 'Came in' })).toBeVisible();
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
