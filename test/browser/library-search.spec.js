const { test, expect } = require('./support/fixtures');
const { searchBox } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const rows = (page) => page.locator('#results .entry');
const panel = (page) => page.locator('#search-panel');
const chip = (page, name) => page.getByRole('button', { name: `Remove ${name}` });
const QUESTION = 'how much did I pay for water in 2025';

const touch = (page) => page.evaluate(() => !matchMedia('(hover: hover) and (pointer: fine)').matches);

const open = async (page) => {
  await page.goto('/#/library');
  await expect(rows(page).first()).toBeVisible();
  return searchBox(page);
};

test('a question is read as filters, and Enter shuts the panel without moving the list', async ({ page }) => {
  const box = await open(page);
  await box.fill(QUESTION);
  // A phone says the year first, so that a choice cut short keeps it.
  const read = page.viewportSize().width < 700 ? /Year\s*2025\s*Sender\s*Globex Water/ : /Sender\s*Globex Water\s*Year\s*2025/;
  await expect(panel(page).getByRole('option').first()).toContainText(read);
  await expect(chip(page, 'Globex Water')).toBeVisible();
  await expect(chip(page, '2025')).toBeVisible();
  const counted = (n) => new RegExp(`^${n} of `);
  const narrow = (await panel(page).getByRole('option').first().locator('.c').textContent()).split(' ')[0];
  const wide = (await panel(page).getByRole('option').nth(1).locator('.c').textContent()).split(' ')[0];
  await expect(page.locator('#results .sub')).toHaveText(counted(narrow));
  await expect(page.locator('#results')).not.toHaveAttribute('aria-busy');

  const before = await rows(page).first().boundingBox();
  await box.press('Enter');
  await expect(panel(page)).toBeHidden();
  await expect(page.locator('#q')).toHaveValue('');
  if (!await touch(page)) await expect(rows(page).first()).toBeFocused();
  expect(await rows(page).first().boundingBox()).toEqual(before);

  await chip(page, '2025').click();
  await expect(page.locator('#results .sub')).toHaveText(counted(wide));
});

test('a misspelt word is put right and said', async ({ page }) => {
  const box = await open(page);
  await box.fill('insurence');
  await expect(page.locator('.search-note')).toHaveText('No page says “insurence”. Showing “insurance”.');
  await expect(rows(page).first()).toBeVisible();
});

test('a filter picked by hand stays when the search and its filters are cleared', async ({ page }) => {
  await open(page);
  await page.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await expect(chip(page, 'Bill')).toBeVisible();
  const box = await searchBox(page);
  await box.fill('water 2025');
  await expect(chip(page, '2025')).toBeVisible();
  await expect(chip(page, 'Bill')).toBeVisible();
  await page.getByRole('button', { name: 'Clear search' }).first().click();
  await expect(chip(page, '2025')).toHaveCount(0);
  await expect(chip(page, 'Bill')).toBeVisible();
});

test('Escape shuts the panel, and again clears the search', async ({ page }) => {
  const box = await open(page);
  await box.fill('water');
  await expect(panel(page)).toBeVisible();
  await box.press('Escape');
  await expect(panel(page)).toBeHidden();
  await expect(box).toHaveValue('water');
  await box.press('Escape');
  await expect(box).toHaveValue('');
  await expect(page.getByText('With your words')).toHaveCount(0);
});

test('a press on a row shuts the panel and does what it was meant to', async ({ page }) => {
  const box = await open(page);
  await box.fill('water');
  await expect(panel(page)).toBeVisible();
  await expect(page.getByText('With your words')).toBeVisible();
  const row = rows(page).nth(1);
  const id = await row.getAttribute('data-id');
  await row.click();
  if (page.viewportSize().width >= 1400) {
    await expect(panel(page)).toBeHidden();
    await expect(row).toHaveClass(/current/);
  } else await expect(page).toHaveURL(new RegExp(`#/doc/${id}\\b`));
});

test('Enter pressed before the words are read takes what they turn out to say', async ({ page }) => {
  const box = await open(page);
  await box.fill(QUESTION);
  await box.press('Enter');
  await expect(chip(page, 'Globex Water')).toBeVisible();
  await expect(panel(page)).toBeHidden();
  if (await touch(page)) return expect(page.locator('#q')).not.toBeFocused();
  await expect(rows(page).first()).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page).toHaveURL(/#\/doc\//);
});

test('arrows move in the panel, then in the list, and / goes back to the box', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no arrows');
  const box = await open(page);
  await box.fill(QUESTION);
  const options = panel(page).getByRole('option');
  await expect(options.first()).toHaveAttribute('aria-selected', 'true');
  await box.press('ArrowDown');
  await expect(options.nth(1)).toHaveAttribute('aria-selected', 'true');
  await expect(box).toBeFocused();
  await expect(page.getByRole('button', { name: /^Remove / })).toHaveCount(1);
  await box.press('Enter');
  await expect(rows(page).first()).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(rows(page).nth(1)).toBeFocused();
  await page.keyboard.press('/');
  await expect(box).toBeFocused();
});

test('a line that says when to pay is kept beside the sum it names', async ({ page }) => {
  await page.route('**/api/documents?*', async (route) => {
    const answer = await (await route.fetch()).json();
    Object.assign(answer.documents[0], { amount: { figure: '36.10', currency: 'GBP' }, match: { text: 'Amount due by 28 December: £36.10', ranges: [], page: 1 } });
    Object.assign(answer.documents[1], { amount: { figure: '36.10', currency: 'GBP' }, match: { text: 'Amount due: £36.10', ranges: [], page: 1 } });
    await route.fulfill({ json: answer });
  });
  await page.goto('/#/library');
  await expect(rows(page).first().locator('.match')).toHaveText('Amount due by 28 December: £36.10');
  await expect(rows(page).nth(1).locator('.match')).toHaveCount(0);
});

test.describe('for somebody who sees one collection', () => {
  test.use({ user: 'sam' });

  // Chess club fixtures are all in a collection Sam has no access to.
  test('a word only other documents hold is neither offered nor mended to', async ({ page }) => {
    const box = await open(page);
    const read = async (word) => {
      const reply = page.waitForResponse((r) => r.url().includes('/api/search/read?') && r.url().includes(`q=${word}`));
      await box.fill(word);
      return (await reply).json();
    };
    const chess = await read('chess');
    // What may be offered is only to look by meaning, for the word as typed.
    expect(chess.readings.map((r) => [r.kind, r.words])).toEqual([['meaning', 'chess']]);
    expect(chess.documents).toEqual([]);
    await expect(page.getByRole('heading', { name: 'Nothing matches “chess”' })).toBeVisible();
    await expect(panel(page).getByRole('option')).toHaveText(['Close in meaning to “chess”None']);
    await expect(rows(page)).toHaveCount(0);
    expect(JSON.stringify(await read('fixtres'))).not.toContain('fixtures');
    await expect(page.locator('#results')).not.toContainText('fixtures');
    await expect(panel(page)).not.toContainText('fixtures');
  });
});

test('the row lit and previewed while typing is the first, which Enter goes to, also where it needs a look', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no preview pane');
  await page.route('**/api/documents?*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    if (route.request().url().includes('q=')) body.documents[0].status = 'needs';
    await route.fulfill({ response: res, json: body });
  });
  const box = await open(page);
  await box.fill('insurance');
  const first = rows(page).first();
  await expect(first).toContainText('Needs a look');
  await expect(first).toHaveClass(/current/);
  await expect(page.locator('.preview h2')).toHaveText(await first.getAttribute('aria-label'));
  await box.press('Enter');
  await expect(first).toBeFocused();
  await expect(first).toHaveClass(/current/);
});

test('on a phone a long reading wraps, so that what was understood can be read', async ({ page }) => {
  await page.setViewportSize({ width: 360, height: 740 });
  const box = await open(page);
  await box.fill('how much did I pay for water last year');
  const reading = panel(page).getByRole('option').first();
  await expect(reading.locator('.what .chip', { hasText: 'Globex Water' })).toBeInViewport({ ratio: 1 });
});

test('a long sender gives way before the warning on a row', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone’s rows leave the collection out');
  await page.route('**/api/documents?*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    Object.assign(body.documents[0], {
      status: 'needs', sender: { id: 1, name: 'Northwind Mutual Friendly Society '.repeat(3).trim() },
      people: [{ id: 1, name: 'Alex Example' }, { id: 2, name: 'Sam Example' }], collection: { id: 9, name: 'Medical' },
    });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto('/#/library?q=insurance');
  const meta = rows(page).first().locator('.meta');
  await expect(meta.locator('.look .st-l')).toBeInViewport({ ratio: 1 });
});

for (const [screen, width] of [['a phone', 360], ['a laptop', 1440]]) test(`on ${screen} a reading keeps every filter, and a long name stays clear of its label`, async ({ page }) => {
  await page.setViewportSize({ width, height: 844 });
  await page.route('**/api/search/read*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.readings[0].filters = [
      { key: 'year', value: '2025', name: '2025' },
      { key: 'sender', value: '1', name: 'Hampshire County Council Revenues and Benefits' },
      { key: 'type', value: '1', name: 'Notice' },
    ];
    await route.fulfill({ response: res, json: body });
  });
  const box = await open(page);
  await box.fill(QUESTION);
  const what = panel(page).getByRole('option').first().locator('.what');
  await expect(what.locator('.chip', { hasText: 'Notice' })).toBeInViewport({ ratio: 1 });
  const clear = await what.locator('.pair', { hasText: 'Sender' }).evaluate((pair) => {
    const [lead, chip] = [...pair.children].map((el) => el.getBoundingClientRect());
    return chip.left >= lead.right && chip.right <= pair.parentElement.getBoundingClientRect().right;
  });
  expect(clear).toBe(true);
});

test('a card keeps its amount whatever the line under it says', async ({ page }) => {
  await page.route('**/api/documents?*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    const own = { key: 'amount', amount: { figure: '412.00', currency: 'GBP' } };
    const line = (text) => ({ text, ranges: [], page: 1 });
    Object.assign(body.documents[0], { status: 'ready', own, match: line('Please pay by 28 December') });
    Object.assign(body.documents[1], { status: 'ready', own, match: line('Amount due: £412.00') });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto('/#/library?q=insurance&view=grid');
  await expect(rows(page).nth(0).locator('.own-line')).toHaveText('£412.00');
  await expect(rows(page).nth(1).locator('.match')).toBeVisible();
  await expect(rows(page).nth(1).locator('.own-line')).toHaveText('£412.00');
});

test('on a row a long sender gives way, and a short name and a person stay whole', async ({ page, isMobile }) => {
  await page.route('**/api/documents?*', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    ['Northwind Trading Ltd', 'Northwind Mutual Friendly Society of Traders'].forEach((name, i) => Object.assign(body.documents[i], {
      status: 'needs', sender: { id: i + 1, name }, people: [{ id: 1, name: 'Robin' }],
      collection: { id: 9, name: 'A collection with a remarkably long name indeed' },
    }));
    await route.fulfill({ response: res, json: body });
  });
  if (!isMobile) await page.setViewportSize({ width: 700, height: 900 });
  await page.goto('/#/library?q=insurance');
  const whole = (span) => span.evaluate((el) => el.scrollWidth <= el.clientWidth);
  const meta = (i) => rows(page).nth(i).locator('.meta');
  await expect(meta(1)).toBeVisible();
  for (const i of [0, 1]) expect(await whole(meta(i).locator('> .who:not(.sep)')), `person ${i}`).toBe(true);
  const short = meta(0).locator('> span', { hasText: 'Northwind' });
  const long = meta(1).locator('> span', { hasText: 'Northwind' });
  // A phone's line has no room for 21 letters beside the day and the person.
  if (!isMobile) expect(await whole(short)).toBe(true);
  expect(await whole(long)).toBe(false);
  expect((await long.boundingBox()).width).toBeGreaterThan(70);
});

test('after a reload a search’s own filters still go with the next search, and those set by hand stay', async ({ page }) => {
  await open(page);
  await page.getByRole('button', { name: /^Bill\s*\d+$/ }).click();
  await expect(chip(page, 'Bill')).toBeVisible();
  const box = await searchBox(page);
  await box.fill('water 2025');
  await expect(chip(page, '2025')).toBeVisible();
  await box.press('Enter');
  await page.reload();
  await expect(chip(page, '2025')).toBeVisible();
  await (await searchBox(page)).fill('acme energy');
  await expect(page).toHaveURL(/q=acme\+energy/);
  await expect(chip(page, '2025')).toHaveCount(0);
  await expect(chip(page, 'Globex Water')).toHaveCount(0);
  await expect(chip(page, 'Bill')).toBeVisible();
});

test('a link that does not say which filters a search made keeps them all, as set by hand', async ({ page }) => {
  await page.goto('/#/library?year=2025');
  await expect(chip(page, '2025')).toBeVisible();
  await (await searchBox(page)).fill('insurence');
  await expect(page.locator('.search-note')).toContainText('insurance');
  await expect(chip(page, '2025')).toBeVisible();
});

test('after a reload a search keeps its year as words are added to it', async ({ page }) => {
  const box = await open(page);
  await box.fill('boiler 2025');
  await expect(chip(page, '2025')).toBeVisible();
  await box.press('Enter');
  await page.reload();
  await expect(chip(page, '2025')).toBeVisible();
  await (await searchBox(page)).fill('boiler service');
  await expect(page).toHaveURL(/q=boiler\+service/);
  await expect(chip(page, '2025')).toBeVisible();
});

test('on a phone turned on its side a very long reading starts on the screen', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  const box = await open(page);
  await box.fill('what did the letter from the water company say about the new tariff and when it starts '.repeat(3).slice(0, 200));
  const reading = panel(page).getByRole('option').first();
  await expect(reading).toBeVisible();
  expect((await panel(page).boundingBox()).y).toBeGreaterThanOrEqual(0);
  await expect(reading.locator('.what')).toContainText('tariff');
});
