const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

// The server's counts, with extra senders and whatever else a test needs.
async function facets(page, change) {
  await page.route(/\/api\/facets\b/, async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    change(json);
    await route.fulfill({ response, json });
  });
}

// The rail on a wide window, the sheet on a phone.
async function openFilters(page, { dates = true } = {}) {
  await page.goto('/#/library');
  await expect(page.locator('#results .entry').first()).toBeVisible();
  let filters = page.getByRole('complementary', { name: 'Filters' });
  if (page.viewportSize().width < 1100) {
    await page.getByRole('button', { name: /^Filters/ }).click();
    filters = page.getByRole('dialog', { name: 'Filters' });
    // While it slides in, two boxes read one after the other can be of different moments.
    await filters.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
  }
  // The two date boxes stay shut until asked for.
  if (dates) await filters.getByRole('button', { name: 'Between dates…' }).click();
  return filters;
}

const listRequest = (page, part) => page.waitForRequest((r) => r.url().includes('/api/documents?') && r.url().includes(part));

test('a date can be typed, and is applied once it is complete', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  const filters = await openFilters(page);
  const asked = [];
  page.on('request', (r) => {
    const from = new URL(r.url()).searchParams.get('from');
    if (from) asked.push(from);
  });
  const from = filters.getByLabel('From date');
  await from.focus();
  await page.keyboard.type('01012025');
  const applied = listRequest(page, 'from=2025-01-01');
  await page.keyboard.press('Enter');
  await applied;
  await expect(page.getByRole('button', { name: 'Remove From 1 Jan 2025' })).toBeAttached();
  await expect(from).toBeFocused();
  await expect(from).toHaveValue('2025-01-01');
  expect(asked.filter((d) => d !== '2025-01-01')).toEqual([]);
});

test('a date chosen without typing is applied at once', async ({ page }) => {
  const filters = await openFilters(page);
  const applied = listRequest(page, 'to=2025-03-01');
  await filters.getByLabel('To date').fill('2025-03-01');
  await applied;
});

test('a filter picked from the keyboard keeps the focus and the place', async ({ page, isMobile }) => {
  // Short on a phone, so that the choice is some way down the sheet, with others above it to go.
  if (isMobile) await page.setViewportSize({ width: 390, height: 500 });
  // Date boxes opened and left empty close once the focus leaves them, moving every choice below.
  const filters = await openFilters(page, { dates: false });
  const bill = filters.getByRole('button', { name: /^Bill\s*\d+$/ });
  await bill.focus();
  // WebKit scrolls to what has the focus a frame later.
  await expect(bill).toBeInViewport({ ratio: 1 });
  // The place is where the choice stands: in the sheet, under its top edge; in the rail, how far that is scrolled.
  const place = () => bill.evaluate((el) => {
    const body = el.closest('.panel-body');
    if (body) return Math.round(el.getBoundingClientRect().top - body.getBoundingClientRect().top);
    let box = el;
    while (box && !box.scrollTop) box = box.parentElement;
    return box ? box.scrollTop : 0;
  });
  const before = await place();
  await page.keyboard.press('Enter');
  await expect(bill).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: 'Remove Bill' })).toBeAttached();
  await expect(bill).toBeFocused();
  expect(await place()).toBe(before);
});

test('a filter picked near the top leaves no blank space above the first choice', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const filters = await openFilters(page, { dates: false });
  const bill = filters.getByRole('button', { name: /^Bill\s*\d+$/ });
  const body = filters.locator('.panel-body');
  // How far under the sheet's top edge the first choice starts.
  const blank = () => body.evaluate((el) => {
    const first = [...el.children].find((c) => c.offsetHeight);
    return Math.round(first.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop);
  });
  await bill.focus();
  // With more going from above the choice than there is to scroll back over.
  await body.evaluate((el) => { el.scrollTop = 20; });
  const before = await blank();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Remove Bill' })).toBeAttached();
  await expect(bill).toBeFocused();
  expect(await blank()).toBe(before);
});

test('a filter pressed by key while out of sight does not pull the sheet to it', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 500 });
  const filters = await openFilters(page, { dates: false });
  const bill = filters.getByRole('button', { name: /^Bill\s*\d+$/ });
  const body = filters.locator('.panel-body');
  await bill.focus();
  // WebKit scrolls to what has the focus a frame later.
  await expect(bill).toBeInViewport({ ratio: 1 });
  // Far down, the choice gone off the top.
  await body.evaluate((el) => { el.scrollTop = 700; });
  await page.keyboard.press('Enter');
  await expect(page.getByRole('button', { name: 'Remove Bill' })).toBeAttached();
  await expect(bill).toBeFocused();
  expect(await body.evaluate((el) => el.scrollTop)).toBe(700);
});

test('a sender is found without its accents, and none found is said', async ({ page }) => {
  await facets(page, (f) => f.sender.push({ value: '999', name: 'Müller Énergie', count: 1 }));
  const filters = await openFilters(page);
  const find = filters.getByRole('searchbox', { name: 'Find a sender' });
  await find.fill('muller ene');
  await expect(filters.getByRole('button', { name: /^Müller Énergie/ })).toBeVisible();
  await find.fill('zzz');
  await expect(filters.getByText('No sender matches')).toBeVisible();
});

test('a sender is found with plain letters for ones that carry a stroke', async ({ page }) => {
  await facets(page, (f) => f.sender.push({ value: '999', name: 'Søren Łukasz', count: 1 }));
  const filters = await openFilters(page);
  await filters.getByRole('searchbox', { name: 'Find a sender' }).fill('soren luk');
  await expect(filters.getByRole('button', { name: /^Søren Łukasz/ })).toBeVisible();
});

test('documents added this week are offered once the server counts them', async ({ page }) => {
  let counted = false;
  await facets(page, (f) => {
    if (counted) f.added_week = 3;
    else delete f.added_week;
  });
  const filters = await openFilters(page);
  await expect(filters.getByRole('button', { name: /^Bill\s*\d+$/ })).toBeVisible();
  await expect(filters.getByRole('button', { name: /^Added this week/ })).toHaveCount(0);

  // The next change of filters asks for the counts again.
  counted = true;
  await filters.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  const added = filters.getByRole('button', { name: /^Added this week\s*3$/ });
  const asked = listRequest(page, 'added=7d');
  await added.click();
  await asked;
  await expect(added).toHaveAttribute('aria-pressed', 'true');
  await expect(page.getByRole('button', { name: 'Remove Added this week' })).toBeAttached();
});

test('a filter taken off after its search failed no longer looks pressed', async ({ page, expectError }) => {
  const filters = await openFilters(page);
  await page.route(/\/api\/documents\?.*type=/, (route) => route.fulfill({ status: 500, json: { error: 'internal error' } }));
  expectError(500, '/api/documents');
  const bill = filters.getByRole('button', { name: /^Bill\s*\d+$/ });
  await bill.click();
  await expect(page.getByText('The search didn’t go through.').first()).toBeVisible();
  await bill.click();
  await expect(page.getByRole('button', { name: 'Remove Bill' })).toHaveCount(0);
  await expect(bill).toHaveAttribute('aria-pressed', 'false');
});

test('the filter sheet says a filter failed, and counts nothing', async ({ page, expectError }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const filters = await openFilters(page);
  await page.route(/\/api\/documents\?.*type=/, (route) => route.fulfill({ status: 500, json: { error: 'internal error' } }));
  expectError(500, '/api/documents');
  await filters.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await expect(filters.getByRole('alert')).toContainText('The search didn’t go through.');
  await expect(filters.getByRole('button', { name: 'Show documents', exact: true })).toBeVisible();
});

test('a filter that matches nothing is still named on its chip', async ({ page }) => {
  const [sender] = (await (await page.request.get('/api/facets')).json()).sender;
  await page.goto(`/#/library?q=zzzzzz&sender=${sender.value}`);
  await expect(page.getByRole('button', { name: `Remove ${sender.name}` })).toBeVisible();
});

test('a long name chosen as a filter fits a phone, whole for whoever asks', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const long = { tag: 'warranty'.repeat(8), sender: 'Northwind'.repeat(7), collection: 'Household'.repeat(7) };
  await facets(page, (f) => {
    for (const [kind, name] of Object.entries(long)) f[kind].push({ value: '999', name, count: 1 });
  });
  await page.goto('/#/library?tag=999&sender=999&collection=999');
  for (const name of Object.values(long)) {
    await expect(page.getByRole('button', { name: `Remove ${name}` })).toBeInViewport();
    await expect(page.locator('#results .active-chips').getByTitle(name, { exact: true })).toHaveText(name);
  }
  await noSidewaysScroll(page);
});

test('a date that is not one is said and kept, and a two-digit year is this century', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  const filters = await openFilters(page);
  const from = filters.getByLabel('From date');
  // The order of the parts is the machine's: 2 and 3 show which comes first.
  await from.focus();
  await page.keyboard.type('02032026');
  const dayFirst = (await from.inputValue()) === '2026-03-02';
  await from.fill('');
  await filters.getByLabel('To date').focus();
  await from.focus();
  await page.keyboard.type(dayFirst ? '31022026' : '02312026');
  await page.keyboard.press('Enter');
  await filters.getByLabel('To date').focus();
  await expect(filters.getByRole('alert')).toContainText('There is no such date.');
  expect(await from.evaluate((el) => el.validity.badInput)).toBe(true);

  await from.fill('');
  await from.focus();
  await page.keyboard.type('050526');
  const applied = listRequest(page, 'from=2026-05-05');
  await page.keyboard.press('Enter');
  await applied;
  await expect(filters.getByRole('alert')).toHaveCount(0);
});

test('a sender is found whichever apostrophe is typed', async ({ page }) => {
  await facets(page, (f) => f.sender.push({ value: '998', name: 'O’Brien', count: 1 }, { value: '999', name: "D'Arcy", count: 1 }));
  const filters = await openFilters(page);
  const find = filters.getByRole('searchbox', { name: 'Find a sender' });
  await find.fill("o'bri");
  await expect(filters.getByRole('button', { name: /^O’Brien/ })).toBeVisible();
  await find.fill('d’arc');
  await expect(filters.getByRole('button', { name: /^D'Arcy/ })).toBeVisible();
});

test('dates the wrong way round are said in the filter sheet, which counts nothing', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const filters = await openFilters(page);
  await filters.getByLabel('From date').fill('2025-02-01');
  await filters.getByLabel('To date').fill('2024-01-01');
  await expect(filters.getByRole('alert')).toContainText('The From date is after the To date.');
  await expect(filters.getByRole('button', { name: 'Show documents', exact: true })).toBeVisible();
});

// The sheet of a narrow window, over a list the address has already filtered.
async function sheetOver(page, query) {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto('/#/library?' + query);
  await expect(page.locator('#results > *').first()).toBeVisible();
  await page.getByRole('button', { name: /^Filters/ }).click();
  return page.getByRole('dialog', { name: 'Filters' });
}

for (const [key, label] of [['from', 'From'], ['to', 'To']]) {
  test(`opening and tabbing through the filter sheet keeps the ${label} date`, async ({ page }) => {
    const filters = await sheetOver(page, `${key}=2025-06-01`);
    const date = filters.getByLabel(`${label} date`);
    await expect(date).toHaveValue('2025-06-01');
    await date.focus();
    for (let i = 0; i < 8; i++) await page.keyboard.press('Tab');
    await page.keyboard.press('Escape');
    await expect(filters).toHaveCount(0);
    await expect(page).toHaveURL(new RegExp(`${key}=2025-06-01`));
    await expect(page.getByRole('button', { name: `Remove ${label} 1 Jun 2025` })).toBeAttached();
  });
}

test('Clear all takes a refused date and its message away too', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'the headless WebKit ignores typing in a date field');
  const filters = await openFilters(page, { dates: false });
  await filters.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await filters.getByRole('button', { name: 'Between dates…' }).click();
  const from = filters.getByLabel('From date');
  await from.focus();
  // A date left half typed is none, however the field orders its parts.
  await page.keyboard.type('12');
  await page.keyboard.press('Enter');
  await filters.getByLabel('To date').focus();
  await expect(filters.getByRole('alert')).toContainText('There is no such date.');
  // In the sheet where there is one: the page behind it has a button of the same name.
  await (page.viewportSize().width < 1100 ? filters : page).getByRole('button', { name: 'Clear all' }).click();
  await expect(filters.getByRole('alert')).toHaveCount(0);
  expect(await from.evaluate((el) => el.validity.badInput)).toBe(false);
});

test('dates the wrong way round are said beside them in the sheet', async ({ page }) => {
  const filters = await sheetOver(page, 'from=2025-02-01&to=2024-01-01');
  const message = filters.locator('.range').getByRole('alert');
  await expect(message).toContainText('The From date is after the To date.');
  await expect(message).toBeInViewport();
  await expect(filters.getByRole('alert')).toHaveCount(1);
});

test('the filter sheet opens at its top, and the sender finder is tabbed to above its buttons', async ({ page, browserName }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const filters = await openFilters(page, { dates: false });
  await expect(filters.getByRole('button', { name: /^Show \d+/ })).toBeFocused();
  expect(await filters.evaluate((el) => el.scrollTop)).toBe(0);
  const find = filters.getByRole('searchbox', { name: 'Find a sender' });
  await filters.getByRole('button', { name: 'Between dates…' }).click();
  // WebKit tabs past buttons unless Option is held.
  const tab = browserName === 'webkit' ? 'Alt+Tab' : 'Tab';
  for (let i = 0; i < 60 && !(await find.evaluate((el) => el === document.activeElement)); i++) await page.keyboard.press(tab);
  await expect(find).toBeFocused();
  const foot = await filters.locator('.panel-foot').boundingBox();
  const box = await find.boundingBox();
  expect(box.y + box.height).toBeLessThanOrEqual(foot.y);

  // A tablet's centred dialog has its buttons pinned too, over the chips.
  await page.setViewportSize({ width: 820, height: 1180 });
  await filters.evaluate((el) => { el.scrollTop = 0; el.focus(); });
  const covered = [];
  for (let i = 0; i < 80; i++) {
    await page.keyboard.press(tab);
    covered.push(...await filters.evaluate((panel) => {
      const el = document.activeElement;
      return el.matches('.panel-body .chip') && el.getBoundingClientRect().bottom > panel.querySelector('.panel-foot').getBoundingClientRect().top ? [el.textContent] : [];
    }));
  }
  expect(covered).toEqual([]);
});
