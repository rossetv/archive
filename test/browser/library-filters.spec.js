const { test, expect } = require('./support/fixtures');

test.describe.configure({ mode: 'parallel' });

const get = async (page, path) => (await page.request.get(path)).json();
const total = async (page, query) => (await get(page, `/api/facets?${query}`)).total;
const papers = (n) => `Show ${n} ${n === 1 ? 'paper' : 'papers'}`;

// The server's counts, changed by whatever a test needs.
async function facets(page, change) {
  await page.route(/\/api\/facets\b/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    change(json);
    await route.fulfill({ response, json });
  });
}

// The panel over the field, opened over whatever the address shows.
async function openPanel(page) {
  await page.evaluate(async () => (await window.appModule('library/more.js')).openMore(document.getElementById('q')));
  const panel = page.getByRole('dialog', { name: 'Choose papers' });
  await expect(panel.getByRole('heading', { name: 'Date on the paper' })).toBeVisible();
  // While it slides in, two boxes read one after the other can be of different moments.
  await panel.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  return panel;
}

// The same over an address, gone to first: all papers, newest first, unless told otherwise.
async function choose(page, query = '?sort=newest') {
  const counted = page.waitForResponse((r) => r.url().includes('/api/facets'));
  await page.goto(`/#/library${query}`);
  await counted;
  return openPanel(page);
}

const part = (panel, key) => panel.locator(`[data-group="${key}"]`);
const show = (panel) => panel.locator('[data-key="show"]');
const param = (page, key) => new URLSearchParams(page.url().split('?')[1]).getAll(key);

test('nothing behind the panel changes until the papers are asked for, and the button counts as the server does', async ({ page }) => {
  const [type] = (await get(page, '/api/facets')).type;
  const panel = await choose(page);
  const chip = part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) });
  await chip.click();
  await expect(chip).toHaveAttribute('aria-pressed', 'true');
  await expect(show(panel)).toHaveText(papers(await total(page, `type=${type.value}`)));
  await expect(page).toHaveURL(/#\/library\?sort=newest$/);
  await show(panel).click();
  await expect(panel).toHaveCount(0);
  await expect(page).toHaveURL(new RegExp(`type=${type.value}`));
});

test('two senders are wanted together, and either one of them will do', async ({ page }) => {
  const [one, two] = (await get(page, '/api/facets')).sender;
  const panel = await choose(page);
  for (const s of [one, two]) await part(panel, 'sender').getByRole('button', { name: new RegExp(`^${s.name}`) }).click();
  await expect(show(panel)).toHaveText(papers(one.count + two.count));
  await show(panel).click();
  await expect.poll(() => param(page, 'sender')).toEqual([one.value, two.value]);
});

test('two tags are both needed, and a tag that would leave nothing is switched off', async ({ page }) => {
  const [one, two] = (await get(page, '/api/facets')).tag;
  const both = `tag=${one.value}&tag=${two.value}`;
  const panel = await choose(page);
  for (const t of [one, two]) {
    const chip = part(panel, 'tag').getByRole('button', { name: new RegExp(`^${t.name}`) });
    if (await chip.isEnabled()) await chip.click();
  }
  await expect.poll(async () => (await part(panel, 'tag').locator('[aria-pressed="true"]').count())).toBeGreaterThan(0);
  const pressed = await part(panel, 'tag').locator('[aria-pressed="true"]').count();
  const expected = await total(page, pressed === 2 ? both : `tag=${one.value}`);
  await expect(show(panel)).toHaveText(papers(expected));
  const none = (await get(page, `/api/facets?${pressed === 2 ? both : `tag=${one.value}`}`)).tag.map((t) => t.value);
  const all = (await get(page, '/api/facets')).tag.filter((t) => !none.includes(t.value));
  if (all.length) await expect(part(panel, 'tag').getByRole('button', { name: new RegExp(`^${all[0].name}`) })).toBeDisabled();
});

test('a chosen value that now finds nothing can still be taken off', async ({ page }) => {
  const [sender] = (await get(page, '/api/facets')).sender;
  const panel = await choose(page, `?sender=${sender.value}&from=2099-01-01`);
  const chip = part(panel, 'sender').getByRole('button', { name: new RegExp(`^${sender.name}`) });
  await expect(chip).toHaveAttribute('aria-pressed', 'true');
  await expect(chip).toBeEnabled();
  await expect(show(panel)).toHaveText('No papers match');
  await expect(show(panel)).toBeDisabled();
  await chip.click();
  await expect(chip).toHaveAttribute('aria-pressed', 'false');
  await expect(chip).toBeDisabled();
});

test('a From after an Until is said under the pair and keeps the button off', async ({ page }) => {
  const panel = await choose(page);
  await panel.getByLabel('Date from').fill('2025-02-01');
  await panel.getByLabel('Date until').fill('2024-01-01');
  await expect(part(panel, 'date').getByRole('alert').filter({ hasText: 'From is after until' })).toBeVisible();
  await expect(show(panel)).toBeDisabled();
  await panel.getByLabel('Date until').fill('2026-01-01');
  await expect(show(panel)).toBeEnabled();
});

test('a date that is not one is said and kept, and a two-digit year is this century', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  const panel = await choose(page);
  const from = panel.getByLabel('Date from');
  // The order of the parts is the machine's: 2 and 3 show which comes first.
  await from.focus();
  await page.keyboard.type('02032026');
  const dayFirst = (await from.inputValue()) === '2026-03-02';
  await from.fill('');
  await panel.getByLabel('Date until').focus();
  await from.focus();
  await page.keyboard.type(dayFirst ? '31022026' : '02312026');
  await page.keyboard.press('Enter');
  await panel.getByLabel('Date until').focus();
  await expect(part(panel, 'date').getByRole('alert').filter({ hasText: 'There is no such date.' })).toBeVisible();
  await expect(show(panel)).toBeDisabled();
  expect(await from.evaluate((el) => el.validity.badInput)).toBe(true);

  await from.fill('');
  await from.focus();
  await page.keyboard.type('050510');
  // Pressed straight out of the box: the date is taken as the box is left, and the press still counts.
  await show(panel).click();
  await expect(panel).toHaveCount(0);
  await expect(page).toHaveURL(/from=2010-05-05/);
});

test('years add up, unlike the tabs', async ({ page }) => {
  const years = (await get(page, '/api/facets')).year.slice(0, 2);
  test.skip(years.length < 2, 'needs two years');
  const panel = await choose(page);
  for (const y of years) await part(panel, 'date').getByRole('button', { name: new RegExp(`^${y.value}`) }).click();
  await expect(show(panel)).toHaveText(papers(years[0].count + years[1].count));
  await show(panel).click();
  await expect.poll(() => param(page, 'year')).toEqual(years.map((y) => y.value));
});

test('everything is taken off at once, and the papers then shown are all of them', async ({ page }) => {
  const [sender] = (await get(page, '/api/facets')).sender;
  const panel = await choose(page);
  await part(panel, 'sender').getByRole('button', { name: new RegExp(`^${sender.name}`) }).click();
  await panel.getByLabel('Date from').fill('2000-01-01');
  await panel.getByRole('button', { name: 'Take everything off' }).click();
  await expect(panel.getByRole('button', { pressed: true })).toHaveCount(0);
  await expect(panel.getByLabel('Date from')).toHaveValue('');
  await expect(show(panel)).toHaveText(papers(await total(page, '')));
  await show(panel).click();
  await expect(page).toHaveURL(/#\/library\?sort=newest$/);
});

test('from the desk, nothing chosen shows all the papers, and what is chosen is a step of its own', async ({ page }) => {
  let panel = await choose(page, '');
  await show(panel).click();
  await expect(page).toHaveURL(/#\/library\?sort=newest$/);
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
  // The address changes before the page follows it, which would close a panel opened in between.
  await expect(page.locator('.l-open')).toBeHidden();
  // Going to the address already shown would load the page anew in WebKit.
  panel = await openPanel(page);
  const [type] = (await get(page, '/api/facets')).type;
  await part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) }).click();
  await show(panel).click();
  await expect(page).toHaveURL(new RegExp(`type=${type.value}`));
  await page.goBack();
  await expect(page).toHaveURL(/#\/library$/);
});

test('leaving the panel changes nothing', async ({ page }) => {
  const [type] = (await get(page, '/api/facets')).type;
  const panel = await choose(page);
  await part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) }).click();
  await page.keyboard.press('Escape');
  await expect(panel).toHaveCount(0);
  await expect(page).toHaveURL(/#\/library\?sort=newest$/);
});

test('a filter picked from the keyboard keeps the focus and the place', async ({ page, isMobile }) => {
  if (isMobile) await page.setViewportSize({ width: 390, height: 500 });
  const panel = await choose(page);
  const [type] = (await get(page, '/api/facets')).type;
  const chip = part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) });
  await chip.focus();
  const body = panel.locator('.l-more-body');
  const before = await body.evaluate((el) => el.scrollTop);
  await page.keyboard.press('Enter');
  await expect(chip).toHaveAttribute('aria-pressed', 'true');
  await expect(show(panel)).toHaveText(papers(await total(page, `type=${type.value}`)));
  await expect(chip).toBeFocused();
  expect(await body.evaluate((el) => el.scrollTop)).toBe(before);
});

test('a sender is found without its accents, strokes or apostrophes, and none found is said', async ({ page }) => {
  await facets(page, (f) => f.sender.push({ value: '997', name: 'Müller Énergie', count: 1 }, { value: '998', name: 'Søren Łukasz', count: 1 }, { value: '999', name: 'O’Brien', count: 1 }));
  const panel = await choose(page);
  const find = panel.getByRole('searchbox', { name: 'Find a sender' });
  for (const [typed, name] of [['muller ene', 'Müller Énergie'], ['soren luk', 'Søren Łukasz'], ["o'bri", 'O’Brien']]) {
    await find.fill(typed);
    await expect(panel.getByRole('button', { name: new RegExp(`^${name}`) })).toBeVisible();
  }
  await find.fill('zzz');
  await expect(panel.getByText('No sender matches')).toBeVisible();
});

test('Enter takes the one sender left, and does not take it off again', async ({ page }) => {
  await facets(page, (f) => f.sender.push({ value: '997', name: 'Umbrella North', count: 1 }, { value: '998', name: 'Umbrella South', count: 1 }));
  const panel = await choose(page);
  const find = panel.getByRole('searchbox', { name: 'Find a sender' });
  const chip = (name) => part(panel, 'sender').getByRole('button', { name: new RegExp(`^${name}`) });
  await find.fill('umbrella');
  await expect(chip('Umbrella North')).toBeVisible();
  await find.press('Enter');
  for (const name of ['Umbrella North', 'Umbrella South']) await expect(chip(name)).toHaveAttribute('aria-pressed', 'false');
  await find.fill('umbrella s');
  await expect(chip('Umbrella North')).toHaveCount(0);
  await find.press('Enter');
  await expect(chip('Umbrella South')).toHaveAttribute('aria-pressed', 'true');
  await find.press('Enter');
  await expect(chip('Umbrella South')).toHaveAttribute('aria-pressed', 'true');
});

test('only the commonest senders stand at first, and the rest are a press away', async ({ page }) => {
  await facets(page, (f) => f.sender.push(...Array.from({ length: 12 }, (_, i) => ({ value: `9${i}`, name: `Extra sender ${i}`, count: 1 }))));
  const panel = await choose(page);
  const senders = part(panel, 'sender');
  await expect(senders.getByRole('button', { name: /^Extra sender 11/ })).toHaveCount(0);
  await senders.getByRole('button', { name: /^All \d+$/ }).click();
  await expect(senders.getByRole('button', { name: /^Extra sender 11/ })).toBeVisible();
  await senders.getByRole('button', { name: 'Fewer' }).click();
  await expect(senders.getByRole('button', { name: /^All \d+$/ })).toBeVisible();
  await expect(senders.getByRole('button', { name: /^Extra sender 11/ })).toHaveCount(0);
});

test('a list that cannot be counted says so, and promises no number', async ({ page, expectError }) => {
  const [type] = (await get(page, '/api/facets')).type;
  const panel = await choose(page);
  await page.route(/\/api\/facets\?.*type=/, (route) => route.fulfill({ status: 500, json: { error: 'internal error' } }));
  expectError(500, '/api/facets');
  await part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) }).click();
  await expect(panel.getByRole('alert')).toHaveText('Something went wrong.');
  await expect(show(panel)).toHaveText('Show papers');
});

test('a long name fits the sheet of a phone', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await facets(page, (f) => {
    f.tag.unshift({ value: '999', name: 'warranty'.repeat(8), count: 1 });
    f.sender.unshift({ value: '999', name: 'Northwind'.repeat(7), count: 1 });
  });
  const panel = await choose(page);
  await expect(part(panel, 'sender').getByRole('button', { name: /^Northwind/ })).toBeVisible();
  expect(await panel.locator('.l-more-body').evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('the count on the button is of the papers that then show, with their chips, and one is taken off', async ({ page }) => {
  const [type] = (await get(page, '/api/facets')).type;
  await page.goto('/#/library');
  await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
  // The key reaches the field on a phone too, where it is not on the page until it is asked for.
  await page.keyboard.press('/');
  await page.getByRole('button', { name: 'More ways to choose' }).click();
  const panel = page.getByRole('dialog', { name: 'Choose papers' });
  await part(panel, 'type').getByRole('button', { name: new RegExp(`^${type.name}`) }).click();
  await panel.getByLabel('Date from').fill('2000-01-01');
  const n = await total(page, `type=${type.value}&from=2000-01-01`);
  await expect(show(panel)).toHaveText(papers(n));
  await show(panel).click();
  await expect(page.getByText(`${n} ${n === 1 ? 'paper' : 'papers'}`, { exact: true })).toBeVisible();
  await expect(page.getByRole('button', { name: `Take off ${type.name}` })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Clear all' })).toBeVisible();
  await page.getByRole('button', { name: 'Take off From 1 Jan 2000' }).click();
  await expect(page).not.toHaveURL(/from=/);
  await expect(page.getByRole('button', { name: 'Clear all' })).toHaveCount(0);
  await page.getByRole('button', { name: `Take off ${type.name}` }).click();
  await expect(page).toHaveURL(/sort=newest/);
});

test('a year has its cross on its tab, and on a chip where the list never came and there are no tabs', async ({ page, expectError }) => {
  const [year] = (await get(page, '/api/facets')).year;
  await page.goto(`/#/library?year=${year.value}`);
  await expect(page.getByRole('group', { name: 'Year' })).toBeVisible();
  await expect(page.getByRole('button', { name: `Take off ${year.value}` })).toHaveCount(0);
  await page.route(/\/api\/documents\?/, (route) => route.fulfill({ status: 500, json: { error: 'internal error' } }));
  expectError(500, '/api/documents');
  await page.reload();
  const chip = page.getByRole('button', { name: `Take off ${year.value}` });
  await expect(chip).toBeVisible();
  await page.unroute(/\/api\/documents\?/);
  await chip.click();
  await expect(page).not.toHaveURL(/year=/);
});
