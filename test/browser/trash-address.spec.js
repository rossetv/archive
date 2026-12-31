// The Trash's addresses: a paper grown and a day laid out, each one step that Back closes.
const { test, expect } = require('./support/fixtures');
const { trashAs, paper, tray, grow, sheet, pressPutBack } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const said = (page, text) => page.locator('.toast .msg', { hasText: text });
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
  await expect(page.locator(`.td-laid[data-day="${day}"]`)).toBeVisible();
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
  await page.goto(`/#/trash?day=${await dayIn(page, 24)}`);
  await expect(page.getByRole('button', { name: 'Put away' })).toBeVisible();
  await page.getByRole('button', { name: 'Put away' }).click();
  await expect(page).toHaveURL(plain);
});

test('an old address of Claude’s day falls back to the Trash', async ({ page }) => {
  await open(page, '#/trash?day=claude');
  await expect(page).toHaveURL(plain);
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Put away' })).toHaveCount(0);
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

// With a page before the Trash, so that a step too many or too few shows.
async function openAfterLibrary(page) {
  const made = await trashAs(page);
  await page.goto('/');
  await page.goto('/#/trash');
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  return made;
}

async function backLeaves(page) {
  await page.goBack();
  await expect(page).not.toHaveURL(/#\/trash/);
}

test('a day that empties takes its step with it', async ({ page }) => {
  await openAfterLibrary(page);
  await page.goto(`/#/trash?day=${await dayIn(page, 24)}`);
  await expect(page.getByRole('button', { name: 'Put away' })).toBeVisible();
  await pressPutBack(page.getByRole('button', { name: 'Put back Appointment letter Nov 2022' }));
  await expect(page).toHaveURL(plain);
  await expect(page.getByRole('button', { name: 'Put away' })).toHaveCount(0);
  await backLeaves(page);
});

test('a grown paper that has gone takes its step with it', async ({ page }) => {
  const made = await openAfterLibrary(page);
  const car = { id: 90003, title: 'Car insurance quote Nov 2026' };
  await grow(page, car);
  const list = made.papers();
  list.splice(list.findIndex((d) => d.id === car.id), 1);
  // Something changed elsewhere in the app, and the list is read again.
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded', { detail: {} })));
  await expect(said(page, 'That paper is no longer in the Trash')).toBeVisible();
  await expect(page).toHaveURL(plain);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await backLeaves(page);
});

test('two closes in the same instant take one step', async ({ page }) => {
  await openAfterLibrary(page);
  await grow(page, BOILER);
  await view(page, BOILER).getByRole('button', { name: 'Close' }).evaluate((close) => { close.click(); close.click(); });
  await expect(view(page, BOILER)).toHaveCount(0);
  // Long enough for a second step to have landed.
  await page.evaluate(() => new Promise((done) => setTimeout(done, 300)));
  await expect(page).toHaveURL(plain);
  await backLeaves(page);
});

test('a search that leaves nothing of a laid-out day steps back to the Trash', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no search over a day');
  await open(page);
  await page.goto(`/#/trash?day=${await dayIn(page, 24)}`);
  await expect(page.getByRole('button', { name: 'Put away' })).toBeVisible();
  await page.getByRole('searchbox', { name: 'Search the Trash' }).fill('Car insurance');
  await expect(page).toHaveURL(plain);
  await expect(paper(page, 90003)).toBeVisible();
});
