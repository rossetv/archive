// A phone's document page: what asks something is a line on the tabs, with a sheet behind it, and nothing above the page.
const { test, expect } = require('./support/fixtures');
const { openDetails } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings', '-pages'], ownStandin: true });
test.skip(({ viewport }) => viewport.width >= 700, 'from 700px up the question stands on the page');

const line = (page) => page.locator('.nav button.ask-line');
const sheet = (page) => page.locator('[role="dialog"] .ask-sheet');
const button = (page, name) => sheet(page).getByRole('button', { name, exact: true });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const openSheet = async (page) => {
  await line(page).click();
  // Past the moment in which a press on a question just shown is ignored.
  await page.waitForTimeout(400);
};

const plan = async (page) => {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  return documents.find((d) => d.title === 'Your service plan').id;
};
const paper = (page) => page.getByRole('group', { name: 'Page 1 of 1', exact: true });

test('the question is a line on the tabs, answering it moves nothing, and Undo brings it back', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/doc/${id}`);
  await expect(line(page)).toContainText('Which account is it for?');
  await expect(page.locator('.doc-top .callout')).toHaveCount(0);
  await openSheet(page);
  await expect(sheet(page).locator('.cutout .asked-box')).toHaveCount(2);
  const was = [await page.evaluate(() => scrollY), (await paper(page).boundingBox()).y];
  await button(page, '5530 1188').click();
  await expect(sheet(page)).toHaveCount(0);
  await expect(line(page)).toHaveCount(0);
  expect((await read(page, id)).status).toBe('ready');
  expect([await page.evaluate(() => scrollY), (await paper(page).boundingBox()).y]).toEqual(was);
  await page.locator('.toasts').getByRole('button', { name: 'Undo' }).click();
  await expect(line(page)).toBeVisible();
  await expect(sheet(page)).toHaveCount(0);
  expect((await read(page, id)).status).toBe('needs');
});

test('a press on a frame opens the sheet pointed at that answer, and files nothing', async ({ page }) => {
  const id = await plan(page);
  await page.goto(`/#/doc/${id}`);
  await paper(page).getByRole('button', { name: /possible answer: SM-44019/ }).click();
  await expect(button(page, 'SM-44019')).toBeFocused();
  await expect(sheet(page).locator('.ask-c.pointed')).toContainText('SM-44019');
  expect((await read(page, id)).status).toBe('needs');
});

test('a document in the Trash says so on the tabs, is put back from there and has its leaf in Details', async ({ page, standin }) => {
  const id = await plan(page);
  await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } });
  await page.goto(`/#/doc/${id}`);
  await expect(page.locator('.nav .in-trash')).toBeVisible();
  await expect(page.locator('.doc-top .td-kept')).toHaveCount(0);
  const panel = await openDetails(page);
  await expect(panel.locator('.td-kept').getByRole('button', { name: 'Put it back' })).toBeVisible();
  await panel.getByRole('button', { name: 'More actions' }).click();
  await expect(page.getByRole('menuitem', { name: 'Delete for good…' })).toBeVisible();
  await page.keyboard.press('Escape');
  await panel.getByRole('button', { name: 'Close' }).click();
  await page.locator('.nav').getByRole('button', { name: 'Put it back' }).click();
  await expect(page.locator('.nav .in-trash')).toHaveCount(0);
  expect((await read(page, id)).in_trash).toBeFalsy();
});

test('a document with no question has no line', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents?status=ready')).json();
  await page.goto(`/#/doc/${documents[0].id}`);
  await expect(page.locator('.reader img').first()).toBeVisible();
  await expect(page.locator('.nav .nav-line button')).toHaveCount(0);
  await expect(page.locator('.nav')).not.toHaveClass(/has-line/);
});

test('turning back to a shorter question leaves the arrows where they were', async ({ page, samples }) => {
  await page.goto(`/#/doc/${samples.certificate}`);
  await openSheet(page);
  const top = async () => (await button(page, 'Next question').boundingBox()).y;
  await button(page, 'Next question').click();
  await expect(sheet(page).getByRole('heading')).toContainText('What date should it be filed under?');
  const was = await top();
  await button(page, 'Previous question').click();
  await expect(sheet(page).getByRole('heading')).toContainText('Who is it from?');
  expect(await top()).toBe(was);
});

test('a question too tall for the sheet, stepped to from a shorter one, keeps the room under its last buttons', async ({ page, samples }) => {
  await page.setViewportSize({ width: 390, height: 500 });
  await page.goto(`/#/doc/${samples.certificate}`);
  await openSheet(page);
  await button(page, 'Next question').click();
  await expect(sheet(page).getByRole('heading')).toContainText('What date should it be filed under?');
  await page.getByRole('dialog').evaluate((el) => el.scrollTo(0, el.scrollHeight));
  const last = await button(page, 'Review').boundingBox();
  expect(500 - last.y - last.height).toBeGreaterThanOrEqual(16);
});
