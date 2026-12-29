// A day of the Trash laid out, and Claude's papers: what is on it, where the focus goes, and the keys.
const { test, expect } = require('./support/fixtures');
const { trashAs, tray } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });
test.use({ standinFlags: ['-many', '400', '-trash', '300'] });

const laid = (page) => page.locator('.td-laid');
const laidPapers = (page) => laid(page).locator('.td-p');
const faces = (page) => laidPapers(page).locator('.td-face');
const putAway = (page) => page.getByRole('button', { name: 'Put away' });
const piles = (page) => tray(page).locator('.td-p[data-pile]:not([aria-hidden])');

// The made-up papers have no pictures of their own, and the stand-in with many papers none to lend.
const BLANK = '<svg xmlns="http://www.w3.org/2000/svg" width="21" height="30"/>';
const noPictures = (page) => page.route(/\/api\/documents\/9\d{4}\/(thumb|pages)/, (route) => route.fulfill({ contentType: 'image/svg+xml', body: BLANK }));

async function open(page, state = '', options = { count: 300 }) {
  const made = await trashAs(page, state, options);
  await noPictures(page);
  await page.goto('/#/trash');
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  return made;
}

// A pile of the tray, the first unless told, pressed, with the count its own name says.
async function layOutPile(page, at = 0) {
  const pile = piles(page).nth(at);
  const face = pile.locator('.td-face');
  const count = Number((await face.getAttribute('aria-label')).split(' ')[0]);
  const day = await pile.getAttribute('data-pile');
  await face.press('Enter');
  await expect(laid(page)).toBeVisible();
  return { count, day, face: tray(page).locator(`.td-p[data-pile="${day}"]:not([aria-hidden]) .td-face`) };
}

test.describe('many hundreds of papers', () => {
  test.use({ ownStandin: true });

  test('a pile lays out as many papers as it counts, and putting one back leaves the others', async ({ page }) => {
    await page.goto('/#/trash');
    await expect(piles(page).first()).toBeVisible();
    // The newest day holds only a few papers just after midnight.
    const names = await piles(page).locator('.td-face').evaluateAll((all) => all.map((el) => el.getAttribute('aria-label')));
    const full = names.findIndex((name) => parseInt(name, 10) > 5);
    expect(full, names.join()).toBeGreaterThanOrEqual(0);
    const { count } = await layOutPile(page, full);
    await expect(laidPapers(page)).toHaveCount(count);
    await expect(faces(page).first()).toBeFocused();

    const gone = await laidPapers(page).nth(1).getAttribute('data-id');
    await laidPapers(page).nth(1).hover();
    await laidPapers(page).nth(1).getByRole('button', { name: /^Put back / }).click();
    await expect(laidPapers(page)).toHaveCount(count - 1);
    await expect(laid(page).locator(`.td-p[data-id="${gone}"]`)).toHaveCount(0);
    await expect(page.locator('.toast .msg')).toContainText('is back');
  });
});

for (const [how, leave] of [
  ['Escape', (page) => page.keyboard.press('Escape')],
  ['Put away', (page) => putAway(page).click()],
  ['Back', (page) => page.goBack()],
]) {
  test(`${how} closes a laid-out day and gives the focus back to its pile`, async ({ page }) => {
    await open(page);
    const { face } = await layOutPile(page);
    await expect(faces(page).first()).toBeFocused();
    await leave(page);
    await expect(laid(page)).toHaveCount(0);
    await expect(face).toBeFocused();
  });
}

test('Claude’s papers are laid out from “and more”, with the answers, and give the focus back', async ({ page }) => {
  await open(page, '', { count: 22 });
  const more = page.getByRole('region', { name: 'Claude asks' }).getByRole('button', { name: /^and \d+ more$/ });
  await more.click();
  await expect(page).toHaveURL(/#\/trash\?day=claude$/);
  await expect(page.getByRole('heading', { name: 'Can these go?' })).toBeVisible();
  await expect(laidPapers(page)).toHaveCount(4);
  await expect(laid(page).getByRole('button', { name: 'No, put back' })).toBeVisible();
  await expect(laid(page).getByRole('button', { name: 'Yes, let go' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(laid(page)).toHaveCount(0);
  await expect(more).toBeFocused();
});

test('the papers are one Tab stop, the arrows go round, and a held modifier keeps the keys out of it', async ({ page }) => {
  await open(page);
  const { count } = await layOutPile(page);
  await expect(faces(page).first()).toBeFocused();
  await expect(laid(page).locator('.td-face[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('ArrowLeft');
  await expect(faces(page).nth(count - 1)).toBeFocused();
  await expect(laid(page).locator('.td-face[tabindex="0"]')).toHaveCount(1);
  await page.keyboard.press('ArrowRight');
  await expect(faces(page).first()).toBeFocused();
  for (const chord of ['Alt+ArrowRight', 'Control+ArrowRight', 'Shift+ArrowRight', 'Meta+ArrowRight', 'Shift+Escape', 'Control+x']) {
    await page.keyboard.press(chord);
    await expect(faces(page).first(), chord).toBeFocused();
  }
  await expect(laid(page).locator('.td-p.td-on')).toHaveCount(0);
  await page.keyboard.press('x');
  await expect(laid(page).locator('.td-p.td-on')).toHaveCount(1);
});

test('Select all picks every paper of the day, and is not there for someone who may not put back', async ({ page }) => {
  await open(page);
  const { count } = await layOutPile(page);
  await laid(page).getByRole('button', { name: 'Select all' }).click();
  await expect(laid(page).locator('.td-p.td-on')).toHaveCount(count);
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toContainText(`${count} picked`);
});

test('someone who may only delete sees no Select all and no Put back on a day', async ({ page }) => {
  await open(page, 'only-delete');
  await layOutPile(page);
  await expect(laid(page).getByRole('button', { name: 'Select all' })).toHaveCount(0);
  await expect(laid(page).getByRole('button', { name: /^Put back / })).toHaveCount(0);
});

test('the day stands again after a look at one of its documents', async ({ page }) => {
  await open(page);
  const { count, day } = await layOutPile(page);
  await faces(page).first().press('Enter');
  await page.getByRole('dialog').getByRole('button', { name: 'Open' }).click();
  await expect(page).toHaveURL(/#\/doc\//);
  await page.goBack();
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click();
  await expect(page).toHaveURL(new RegExp(`day=${day}$`));
  await expect(laidPapers(page)).toHaveCount(count);
});

test('the papers keep their pictures once the day has taken the tray’s place', async ({ page }) => {
  await open(page);
  const { count } = await layOutPile(page);
  // Past the next frames, when the tray that has gone is told its new size.
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(resolve, 50)))));
  await expect(laid(page).locator('.td-face > .thumb')).toHaveCount(count);
});

test('Escape in the account menu leaves the day laid out', async ({ page }) => {
  await open(page);
  await layOutPile(page);
  await page.getByRole('button', { name: /^Account:/ }).click();
  await expect(page.getByRole('menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('menu')).toHaveCount(0);
  await expect(laid(page)).toBeVisible();
});

test('saying no to all of them by keyboard from their own day leaves the focus on the heading', async ({ page }) => {
  await open(page, '', { count: 11 });
  await page.goto('/#/trash?day=claude');
  await laid(page).getByRole('button', { name: 'No, put back' }).press('Enter');
  await expect(laid(page)).toHaveCount(0);
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeFocused();
});

test('a day laid out by a pointer has no keyboard ring, and the keys bring it', async ({ page, isMobile }) => {
  await open(page);
  const leaf = piles(page).first();
  const day = await leaf.getAttribute('data-pile');
  await page.locator(`.td-day[data-day="${day}"] .td-leaf`)[isMobile ? 'tap' : 'click']();
  await expect(faces(page).first()).toBeFocused();
  await expect(laid(page).locator('.td-face:focus-visible')).toHaveCount(0);
  await page.keyboard.press('ArrowRight');
  await expect(laid(page).locator('.td-face:focus-visible')).toHaveCount(1);
});

test('the sender and date under a paper of a day are not cut off', async ({ page, isMobile }) => {
  test.skip(isMobile, 'the case is a laptop’s');
  await open(page, '', { count: 300 });
  await layOutPile(page);
  const cut = await laid(page).locator('.td-cap i').evaluateAll((all) => all.filter((i) => i.scrollWidth > i.clientWidth).map((i) => i.textContent));
  expect(cut).toEqual([]);
});
