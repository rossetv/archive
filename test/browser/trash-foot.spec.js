// The bar at the foot of the Trash: its search, and what is picked.
const { test, expect } = require('./support/fixtures');
const { addTrashed, trashAs, paper, tray, startPicking } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const CAR = { id: 90000, title: 'Car service receipt Jan 2023' };
const BOILER = { id: 90001, title: 'Boiler service record Mar 2023' };
const TAX = { id: 90002, title: 'Notice of tax code Feb 2023' };
const QUOTE = { id: 90003, title: 'Car insurance quote Nov 2026' };
const LETTER = { id: 90005, title: 'Appointment letter Nov 2022' };

const search = (page) => page.getByRole('searchbox', { name: 'Search the Trash' });
const bar = (page) => page.getByRole('toolbar', { name: 'Picked papers' });
const tick = (page, { title }) => page.getByRole('checkbox', { name: `Select ${title}` });
const select = (page) => page.getByRole('button', { name: 'Select', exact: true });
const face = (page, { id }) => paper(page, id).locator('[data-role="name"]');
const dayIn = (page, left) => page.evaluate(async (n) => (await import('/js/trash/words.js')).dayOf(new Date(Date.now() + n * 86_400_000).toISOString()), left);

async function open(page, state = '') {
  const made = await trashAs(page, state);
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  await expect(paper(page, CAR.id)).toBeVisible();
  return made;
}

test('the search says what it goes by, by the names the household gave', async ({ page, standin }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    const me = await response.json();
    const attributes = me.attributes.flatMap((a) => (a.key === 'sender' ? [{ ...a, name: 'From' }] : a.key === 'type' ? [] : [a]));
    await route.fulfill({ response, json: { ...me, attributes } });
  });
  await addTrashed(page, standin);
  await page.goto('/#/trash');
  await expect(search(page)).toHaveAttribute('title', 'Search by title, From, date, folder or who threw it away');
});

test('the usual names for sender and type read as common words', async ({ page }) => {
  await open(page);
  await expect(search(page)).toHaveAttribute('title', 'Search by title, sender, type, date, folder or who threw it away');
});

test('"/" goes to the search, Enter grows the first find and Escape clears the words', async ({ page }) => {
  await open(page);
  await page.keyboard.press('/');
  await expect(search(page)).toBeFocused();
  await page.keyboard.type('boiler');
  await page.keyboard.press('Escape');
  await expect(search(page)).toHaveValue('');
  await expect(search(page)).not.toBeFocused();
  await page.keyboard.press('/');
  await page.keyboard.type('boiler');
  await page.keyboard.press('Enter');
  await expect(page.getByRole('dialog', { name: BOILER.title })).toBeVisible();
});

test('All takes what is shown, None lets it go, and the cross stops picking', async ({ page }) => {
  await open(page);
  await search(page).fill('service');
  await select(page).click();
  await expect(bar(page)).toContainText('Press the papers you want');
  await expect(bar(page).getByRole('button', { name: 'Put back', exact: true })).toBeDisabled();
  await bar(page).getByRole('button', { name: 'All 2' }).click();
  await expect(bar(page)).toContainText('2 picked');
  await expect(tick(page, CAR)).toBeChecked();
  await bar(page).getByRole('button', { name: 'None' }).click();
  await expect(tick(page, CAR)).not.toBeChecked();
  await bar(page).getByRole('button', { name: 'Stop picking' }).click();
  await expect(bar(page)).toHaveCount(0);
  await expect(select(page)).toBeFocused();
});

test('papers a search hides are counted and go back with the rest', async ({ page }) => {
  const made = await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, TAX).click();
  await expect(bar(page)).toContainText('2 picked');
  await page.keyboard.press('/');
  await search(page).fill('boiler');
  await expect(bar(page)).toContainText('2 not shown');
  await bar(page).getByRole('button', { name: 'Put 2 back' }).click();
  await expect(page.locator('.toast .msg')).toContainText('2 papers are back');
  expect(made.papers().map((d) => d.id)).not.toContain(CAR.id);
  expect(made.papers().map((d) => d.id)).not.toContain(TAX.id);
});

test('the bar holds a ring until the last is back, and a second press sends nothing more', async ({ page }) => {
  await open(page);
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  const sent = [];
  await page.route('**/api/documents/9000*/restore', async (route) => {
    sent.push(route.request().url());
    await held;
    await route.fallback();
  });
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, TAX).click();
  const put = bar(page).getByRole('button', { name: 'Put 2 back' });
  await put.click();
  await expect(put).toHaveAttribute('aria-busy', 'true');
  await put.click({ force: true });
  release();
  await expect(bar(page)).toHaveCount(0);
  expect(sent).toHaveLength(2);
});

test('Escape leaves picking, and there is no bar once the Trash is empty', async ({ page }) => {
  const made = await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await expect(bar(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(bar(page)).toHaveCount(0);
  await expect(tick(page, CAR)).not.toBeChecked();
  made.papers().length = 0;
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(search(page)).toHaveCount(0);
  await page.route('**/api/trash', (route) => route.fulfill({ json: { documents: [] } }));
  await page.evaluate(() => { location.hash = '#/trash'; });
  await expect(page.getByRole('heading', { name: 'Nothing in the Trash' })).toBeVisible();
  await expect(search(page)).toHaveCount(0);
});

test('a message does not cover the bar', async ({ page, expectError }) => {
  await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, TAX).click();
  await page.route('**/api/documents/90002/restore', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  expectError(404, '/api/documents/90002/restore');
  // Held as by a pointer over it: a slow machine takes longer to look than the message stays.
  await page.evaluate(() => new MutationObserver(() => {
    document.querySelector('.toast')?.dispatchEvent(new PointerEvent('pointerenter'));
  }).observe(document.body, { childList: true, subtree: true }));
  await bar(page).getByRole('button', { name: 'Put 2 back' }).click();
  await select(page).click();
  const message = page.locator('.toast').first();
  await expect(message).toBeVisible();
  // Looked for once it has come to rest.
  await expect.poll(async () => {
    const a = await message.boundingBox();
    const b = await bar(page).boundingBox();
    return a && b && (a.x + a.width <= b.x || a.x >= b.x + b.width || a.y + a.height <= b.y);
  }).toBe(true);
});

test('All on a laid-out day picks that day and no other', async ({ page }) => {
  await open(page);
  await page.goto(`/#/trash?day=${await dayIn(page, 30)}`);
  const laid = page.locator('.td-laid');
  await expect(laid.locator('.td-p')).toHaveCount(3);
  // A phone has no bar over a day until something is picked, so the day's own Select all starts it.
  await laid.getByRole('button', { name: 'Select all' }).click();
  await tick(page, BOILER).click();
  await bar(page).getByRole('button', { name: 'All 3' }).click();
  await expect(bar(page)).toContainText('3 picked');
  await expect(bar(page)).not.toContainText('not shown');
});

test('the search stays while the person is in it, however they empty it while picking', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone’s search stands under the heading and is never put away');
  await open(page);
  await search(page).fill('pl');
  await select(page).click();
  await tick(page, BOILER).click();
  await search(page).click();
  await search(page).press('End');
  await page.keyboard.press('Backspace');
  await page.keyboard.press('Backspace');
  await expect(search(page)).toBeFocused();
  await page.keyboard.type('boiler');
  await page.getByRole('button', { name: 'Clear search' }).click();
  await expect(search(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(search(page)).toBeHidden();
  await expect(bar(page)).toContainText('1 picked');
});

test('while picking the bar opens the search, and the picks stay', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone’s search stands under the heading and is never put away');
  await open(page);
  await select(page).click();
  await tick(page, CAR).click();
  await expect(search(page)).toBeHidden();
  await bar(page).getByRole('button', { name: 'Search the Trash' }).click();
  await expect(search(page)).toBeFocused();
  await expect(bar(page)).toContainText('1 picked');
});

test('a search that finds something says only the newest were searched', async ({ page }) => {
  await open(page, 'over');
  const only = page.getByText('Only the newest 11 were searched.');
  await expect(only).toBeHidden();
  await search(page).fill('boiler');
  await expect(paper(page, BOILER.id)).toBeVisible();
  await expect(only).toBeVisible();
});

test('Escape in the search gives the keyboard a place, the search button while picking', async ({ page, isMobile }) => {
  await open(page);
  await page.keyboard.press('/');
  await page.keyboard.press('Escape');
  await expect(page.locator('.td-p [data-role="name"]:focus')).toHaveCount(1);
  if (isMobile) return;
  await select(page).click();
  await page.keyboard.press('/');
  await page.keyboard.press('Escape');
  await expect(bar(page).getByRole('button', { name: 'Search the Trash' })).toBeFocused();
});

test('on a laid-out day Escape leaves the search for that day, and again puts the day away', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone has no search over a day');
  await open(page);
  await page.goto(`/#/trash?day=${await dayIn(page, 24)}`);
  await expect(face(page, LETTER)).toBeFocused();
  await page.keyboard.press('/');
  await expect(search(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(face(page, LETTER)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(page.locator('.td-laid')).toHaveCount(0);
});

test('on a laid-out day Enter in the search grows a paper of that day, and closing it goes back to that paper', async ({ page, isMobile }) => {
  test.skip(isMobile, 'A phone has no search over a day');
  await open(page);
  // A word of the boiler's sender too, which stands further left in the tray.
  await search(page).fill('example');
  await expect(paper(page, BOILER.id)).toBeVisible();
  await expect(paper(page, LETTER.id)).toBeVisible();
  await page.goto(`/#/trash?day=${await dayIn(page, 24)}`);
  await expect(face(page, LETTER)).toBeFocused();
  await search(page).press('Enter');
  const grown = page.getByRole('dialog', { name: LETTER.title });
  await expect(grown).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(grown).toHaveCount(0);
  await expect(page.locator('.td-laid')).toBeVisible();
  await expect(face(page, LETTER)).toBeFocused();
});

test('Escape in the search goes to the paper found, or to the first where nothing was', async ({ page }) => {
  await open(page);
  await search(page).fill('appointment');
  await expect(paper(page, CAR.id)).toHaveCount(0);
  await search(page).press('Escape');
  await expect(face(page, LETTER)).toBeFocused();
  await search(page).fill('no such paper');
  await expect(paper(page, LETTER.id)).toHaveCount(0);
  await search(page).press('Escape');
  await expect(face(page, CAR)).toBeFocused();
});

test('Escape in the search goes to the pile that hides the paper found', async ({ page }) => {
  await trashAs(page, '', { count: 240 });
  await page.goto('/#/trash');
  await search(page).fill('(13)');
  await expect(paper(page, 90013)).toBeVisible();
  await search(page).press('Escape');
  await expect(page.locator(`.td-p[data-pile="${await dayIn(page, 29)}"]:not([aria-hidden]) [data-role="name"]`)).toBeFocused();
  await expect(paper(page, 90013)).toHaveCount(0);
});

test('the picked bar stays, busy, while the papers fly to their folders', async ({ page }) => {
  await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, TAX).click();
  await page.evaluate(() => {
    new MutationObserver((_, watch) => {
      if (!document.querySelector('.td-flyer')) return;
      window.atTakeOff = Boolean(document.querySelector('.td-pick [aria-busy="true"]'));
      watch.disconnect();
    }).observe(document.body, { subtree: true, childList: true });
  });
  await bar(page).getByRole('button', { name: 'Put 2 back' }).click();
  await expect(bar(page)).toHaveCount(0);
  expect(await page.evaluate(() => window.atTakeOff)).toBe(true);
});

test('putting back papers that a search hides leaves the keyboard a place', async ({ page }) => {
  await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, TAX).click();
  await page.keyboard.press('/');
  await search(page).fill('boiler');
  await bar(page).getByRole('button', { name: 'Put 2 back' }).focus();
  await page.keyboard.press('Enter');
  await expect(bar(page)).toHaveCount(0);
  await expect(face(page, BOILER)).toBeFocused();
});

test('a picked paper that had already left is not where the keyboard goes', async ({ page, expectError }) => {
  const made = await open(page);
  await startPicking(page);
  await tick(page, CAR).click();
  await tick(page, BOILER).click();
  await page.route('**/api/documents/90001/restore', (route) => {
    made.papers().splice(made.papers().findIndex((d) => d.id === BOILER.id), 1);
    return route.fulfill({ status: 404, json: { error: 'not found' } });
  });
  expectError(404, '/api/documents/90001/restore');
  await bar(page).getByRole('button', { name: 'Put 2 back' }).focus();
  await page.keyboard.press('Enter');
  await expect(paper(page, BOILER.id)).toHaveCount(0);
  await expect(face(page, TAX)).toBeFocused();
});

test('closing the picked bar over a laid-out day on a phone goes to its Select all', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'Elsewhere Select stands there');
  await open(page);
  await page.goto(`/#/trash?day=${await dayIn(page, 30)}`);
  const all = page.locator('.td-laid').getByRole('button', { name: 'Select all' });
  await all.click();
  await bar(page).getByRole('button', { name: 'Stop picking' }).focus();
  await page.keyboard.press('Enter');
  await expect(bar(page)).toHaveCount(0);
  await expect(all).toBeFocused();
});

test('putting a picked paper back that was swept out of sight leaves the tray where it stands', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await trashAs(page, '', { count: 20 });
  await page.goto('/#/trash');
  await page.getByRole('button', { name: 'Select', exact: true }).click();
  await tray(page).getByRole('checkbox').first().click();
  const run = page.locator('.td-run');
  await run.evaluate((el) => { el.scrollLeft = 700; });
  const papers = await tray(page).locator('.td-p').count();
  await bar(page).getByRole('button', { name: 'Put 1 back' }).click();
  await expect(tray(page).locator('.td-p')).toHaveCount(papers - 1);
  await expect(page.locator('.td-p [data-role="name"]:focus')).toHaveCount(1);
  expect(await run.evaluate((el) => el.scrollLeft)).toBe(700);
});
