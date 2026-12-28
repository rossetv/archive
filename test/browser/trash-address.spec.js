// The Trash's addresses: a paper grown and a day laid out, each one step that Back closes.
const { test, expect } = require('./support/fixtures');
const { trashAs, paper, tray, grow, sheet } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const BOILER = { id: 90001, title: 'Boiler service record Mar 2023' };
const TAX = { id: 90002, title: 'Notice of tax code Feb 2023' };
const view = (page, { title }) => page.getByRole('dialog', { name: title });
const grown = (id) => new RegExp(`#/trash\\?paper=${id}$`);
const plain = /#\/trash$/;

async function open(page, hash = '#/trash') {
  const made = await trashAs(page);
  await page.goto(`/${hash}`);
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  return made;
}

// The day the drawn papers with `left` days go, as the address says it.
const dayIn = (page, left) => page.evaluate(async (n) => {
  const { dayOf } = await import('/js/trash/words.js');
  return dayOf(new Date(Date.now() + n * 86_400_000).toISOString());
}, left);

test('Back closes a grown paper, and Close takes the same step', async ({ page }) => {
  await open(page);
  await grow(page, BOILER);
  await expect(page).toHaveURL(grown(BOILER.id));
  await page.goBack();
  await expect(view(page, BOILER)).toHaveCount(0);
  await expect(page).toHaveURL(plain);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Close' }).click();
  await expect(view(page, BOILER)).toHaveCount(0);
  await expect(page).toHaveURL(plain);
  await expect(paper(page, BOILER.id).locator('[data-role="name"]')).toBeFocused();
});

test('turning to the next and previous paper leaves one step', async ({ page }) => {
  await open(page);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Next' }).click();
  await expect(view(page, TAX)).toBeVisible();
  await expect(page).toHaveURL(grown(TAX.id));
  await page.keyboard.press('ArrowLeft');
  await expect(view(page, BOILER)).toBeVisible();
  await page.keyboard.press('ArrowRight');
  await expect(view(page, TAX)).toBeVisible();
  await page.goBack();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page).toHaveURL(plain);
});

test('a paper out of a laid-out day closes into that day', async ({ page }) => {
  await open(page);
  const day = await dayIn(page, 30);
  await tray(page).locator(`.td-day[data-day="${day}"] .td-leaf`).click();
  await expect(page).toHaveURL(new RegExp(`#/trash\\?day=${day}$`));
  await expect(page.getByRole('button', { name: 'Put away' })).toBeVisible();
  await grow(page, BOILER);
  await page.reload();
  await expect(view(page, BOILER)).toBeVisible();
  await view(page, BOILER).getByRole('button', { name: 'Close' }).click();
  await expect(page).toHaveURL(new RegExp(`#/trash\\?day=${day}$`));
  await expect(page.locator(`.td-day[data-day="${day}"]`)).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(plain);
  await expect(page.getByRole('button', { name: 'Put away' })).toHaveCount(0);
});

test('an address opened by itself shows the paper or the day, and closes to the Trash', async ({ page }) => {
  await open(page, `#/trash?paper=${BOILER.id}`);
  await expect(view(page, BOILER)).toBeVisible();
  await page.reload();
  await view(page, BOILER).getByRole('button', { name: 'Close' }).click();
  await expect(page).toHaveURL(plain);
  await page.goto('/#/trash?day=claude');
  await expect(page.getByRole('heading', { name: 'Can these go?' })).toBeVisible();
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(page).toHaveURL(plain);
});

test('a paper or a day that is not there leaves the Trash itself', async ({ page }) => {
  await open(page, '#/trash?paper=12');
  await expect(page).toHaveURL(plain);
  await expect(page.locator('.toast .msg')).toHaveText('That paper is no longer in the Trash');
  await page.goto('/#/trash?day=2001-01-01');
  await expect(page).toHaveURL(plain);
});

test('back from a document, the grown paper stands as it was', async ({ page }) => {
  await open(page);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${BOILER.id}$`));
  await page.goBack();
  await expect(view(page, BOILER)).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(plain);
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('on a phone, Back closes the passkey sheet over a paper, and then the paper', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'Back closes what is open on phones only');
  await open(page);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Delete for good…' }).click();
  await expect(sheet(page)).toBeVisible();
  await page.goBack();
  await expect(sheet(page)).toHaveCount(0);
  await expect(view(page, BOILER)).toBeVisible();
  await page.goBack();
  await expect(view(page, BOILER)).toHaveCount(0);
  await expect(page).toHaveURL(plain);
});

test('Escape closes a grown paper, and a paper put back from it leaves the focus on the next', async ({ page }) => {
  await open(page);
  await grow(page, BOILER);
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL(plain);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Put it back' }).click();
  await expect(paper(page, BOILER.id)).toHaveCount(0);
  await expect(page).toHaveURL(plain);
  await expect(paper(page, TAX.id).locator('[data-role="name"]')).toBeFocused();
});
