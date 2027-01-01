// A grown paper: turning, closing, what it says of itself, and what each person may do from it.
const { test, expect } = require('./support/fixtures');
const { settled } = require('./support/helpers');
const { trashAs, paper, tray, grow, sheet } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });
// Pictures still loading are dropped with the page, before the answers made up for them are taken away.
test.afterEach(({ page }) => page.goto('about:blank'));

const CAR = { id: 90000, title: 'Car service receipt Jan 2023' };
const BOILER = { id: 90001, title: 'Boiler service record Mar 2023' };
const TAX = { id: 90002, title: 'Notice of tax code Feb 2023' };
// Claude’s in the drawing.
const QUOTE = { id: 90003, title: 'Car insurance quote Nov 2026' };

const view = (page, { title }) => page.getByRole('dialog', { name: title });
const nameOf = (page, { id }) => paper(page, id).locator('[data-role="name"]');

async function open(page, state, hash = '#/trash') {
  const made = await trashAs(page, state);
  await page.goto(`/${hash}`);
  await expect(page.getByRole('heading', { level: 1, name: 'Trash' })).toBeVisible();
  return made;
}

test('a scan Archive dropped is named Archive, on the tray and grown', async ({ page }) => {
  await open(page, 'archive');
  const scan = { id: 90008, title: 'The plot in June' };
  await expect(nameOf(page, scan)).toHaveAccessibleName(/^The plot in June, Archive, /);
  const line = ({ id }) => tray(page).locator(`.td-cap:has([data-for="${id}"]) i`);
  await expect(line(scan)).toHaveText(/^Archive, \d{1,2} [A-Z][a-z]+$/);
  await expect(line(CAR)).toHaveText('Alex, today');
  await expect((await grow(page, scan)).locator('.td-goes')).toContainText('Archive threw it away');
});

test('turning stops at the ends, and closing gives the focus to the paper shown last', async ({ page }) => {
  await open(page);
  const car = await grow(page, CAR);
  await expect(car.getByText('1 of 11')).toBeVisible();
  await expect(car.getByRole('button', { name: 'Previous paper' })).toBeDisabled();
  await page.keyboard.press('ArrowLeft');
  await expect(car).toBeVisible();
  await car.getByRole('button', { name: 'Next paper' }).click();
  const boiler = view(page, BOILER);
  await expect(boiler.getByRole('status')).toHaveText(`2 of 11, ${BOILER.title}`);
  await expect(boiler.getByRole('button', { name: 'Next paper' })).toBeFocused();
  await boiler.getByRole('button', { name: 'Close' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(nameOf(page, BOILER)).toBeFocused();
});

// What lies on top in the middle of the grown page.
const seen = (page) => page.locator('.td-full').evaluate((el) => {
  const b = el.getBoundingClientRect();
  return document.elementFromPoint(b.x + b.width / 2, b.y + Math.min(b.height, innerHeight - b.y) / 2)?.className;
});

test('a grown paper shows its page, and so does the next, not the small picture', async ({ page }) => {
  await open(page);
  await grow(page, CAR);
  await expect.poll(() => seen(page)).toBe('td-pageimg td-in');
  await page.keyboard.press('ArrowRight');
  await expect(view(page, BOILER)).toBeVisible();
  await expect.poll(() => seen(page)).toBe('td-pageimg td-in');
});

test('in a very large window the page is fetched as large as it is shown', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone is never that large');
  await page.setViewportSize({ width: 2560, height: 1440 });
  await open(page);
  await nameOf(page, CAR).press('Enter');
  await expect(view(page, CAR)).toBeVisible();
  // As large as drawn once it has grown.
  await settled(page);
  expect(await page.locator('.td-full').evaluate((el) => {
    const asked = Number(new URL(el.querySelector('.td-pageimg').src).searchParams.get('w'));
    return asked >= el.getBoundingClientRect().width * devicePixelRatio;
  })).toBe(true);
});

test('a paper pales as its day nears, over its picture, and no more once it has the focus', async ({ page, browserName }) => {
  test.skip(browserName === 'webkit', 'taking a picture there breaks the page’s own policy');
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await open(page);
  // The one with ten days left.
  const near = paper(page, 90008);
  await near.scrollIntoViewIfNeeded();
  await expect(near.locator('.thumb')).toHaveClass(/has-image/);
  // A patch well inside it, since its rounded corners show the paleness wherever that lies.
  const looks = async () => {
    const { x, y } = await near.boundingBox();
    return (await page.screenshot({ clip: { x: x + 50, y: y + 60, width: 20, height: 20 } })).toString('base64');
  };
  const unpaled = async () => {
    const was = await near.evaluate((el) => el.style.getPropertyValue('--td-pale'));
    await near.evaluate((el) => el.style.setProperty('--td-pale', '0'));
    const look = await looks();
    await near.evaluate((el, pale) => el.style.setProperty('--td-pale', pale), was);
    return look;
  };
  expect(await looks()).not.toBe(await unpaled());
  await near.locator('.td-face').press('Shift');
  await expect.poll(async () => await looks() === await unpaled()).toBe(true);
});

test('pressing an arrow again steps on, and at the end does nothing', async ({ page }) => {
  await open(page);
  const car = await grow(page, CAR);
  const sent = [];
  page.on('request', (r) => { if (r.method() !== 'GET') sent.push(r.url()); });
  await car.getByRole('button', { name: 'Next paper' }).focus();
  await page.keyboard.press('Enter');
  await expect(view(page, BOILER)).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(view(page, TAX).getByRole('button', { name: 'Next paper' })).toBeFocused();
  for (let i = 3; i < 12; i++) await page.keyboard.press('Enter');
  const last = page.getByRole('dialog');
  await expect(last.getByText('11 of 11', { exact: true })).toBeVisible();
  await expect(last.getByRole('button', { name: 'Next paper' })).toBeFocused();
  expect(sent).toEqual([]);
});

test('a key held with a modifier is left to the browser', async ({ page }) => {
  await open(page);
  const car = await grow(page, CAR);
  for (const held of ['Alt', 'Control', 'Meta', 'Shift']) {
    await page.keyboard.press(`${held}+ArrowRight`);
    await page.keyboard.press(`${held}+Escape`);
  }
  await page.keyboard.press('ArrowRight');
  await expect(view(page, BOILER).getByText('2 of 11', { exact: true })).toBeVisible();
  await expect(car).toHaveCount(0);
});

test('turning out of a laid-out day stays in that day', async ({ page }) => {
  await open(page);
  await tray(page).locator('.td-day').first().locator('.td-leaf').click();
  await expect(page.getByRole('button', { name: 'Put away' })).toBeVisible();
  await grow(page, TAX);
  await expect(view(page, TAX).getByText('3 of 3')).toBeVisible();
  await expect(view(page, TAX).getByRole('button', { name: 'Next paper' })).toBeDisabled();
});

test('Escape closes the passkey sheet first, and Cancel leaves the paper there', async ({ page }) => {
  await open(page);
  const car = await grow(page, CAR);
  const remove = car.getByRole('button', { name: 'Delete for good…' });
  await remove.click();
  await expect(sheet(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(sheet(page)).toHaveCount(0);
  await expect(car).toBeVisible();
  await remove.click();
  await sheet(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(sheet(page)).toHaveCount(0);
  await expect(car).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('a held Enter that opened a paper does not put it back', async ({ page }) => {
  const made = await open(page);
  await nameOf(page, CAR).focus();
  await page.keyboard.down('Enter');
  await expect(view(page, CAR).getByRole('button', { name: 'Put it back' })).toBeFocused();
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await expect(view(page, CAR)).toBeVisible();
  expect(made.papers().map((d) => d.id)).toContain(CAR.id);
});

test('who may only delete has no Put it back', async ({ page }) => {
  await open(page, 'only-delete');
  const car = await grow(page, CAR);
  await expect(car.getByRole('button', { name: 'Put it back' })).toHaveCount(0);
  await expect(car.getByRole('button', { name: 'Open' })).toBeFocused();
  await expect(car.getByRole('button', { name: 'Delete for good…' })).toBeVisible();
});

test('who may only put back has no Delete for good', async ({ page }) => {
  await open(page, 'only-restore');
  const car = await grow(page, CAR);
  await expect(car.getByRole('button', { name: 'Put it back' })).toBeVisible();
  await expect(car.getByRole('button', { name: 'Delete for good…' })).toHaveCount(0);
});

test('a paper somebody else took meanwhile closes',async ({ page, expectError }) => {
  expectError(404, `/api/documents/${CAR.id}/restore`);
  await open(page, 'gone');
  const car = await grow(page, CAR);
  await car.getByRole('button', { name: 'Put it back' }).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page).toHaveURL(/#\/trash$/);
  await expect(paper(page, CAR.id)).toHaveCount(0);
});

test('a sweep turns to the next paper on a phone', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a sweep turns on a phone only');
  await open(page);
  await grow(page, CAR);
  await view(page, CAR).locator('.td-full').evaluate((el) => {
    // WebKit lets no script make a Touch, so plain events carry the points.
    const touch = (type, points, x) => el.dispatchEvent(Object.assign(new Event(type, { bubbles: true }), { [points]: [{ clientX: x, clientY: 200 }] }));
    touch('touchstart', 'touches', 300);
    touch('touchend', 'changedTouches', 180);
  });
  await expect(view(page, BOILER)).toBeVisible();
});

// Where the shrinking page ends up against its place as that stands when it is aimed: 0 when it lands on it.
const landing = (page, id) => page.evaluate((paperId) => new Promise((resolve) => {
  const layer = document.querySelector('.td-view');
  new MutationObserver((_, watch) => {
    if (!layer.classList.contains('td-closing')) return;
    watch.disconnect();
    const full = layer.querySelector('.td-full');
    const shrink = full.getAnimations().at(-1);
    shrink.pause();
    shrink.currentTime = shrink.effect.getTiming().duration - 0.01;
    const a = full.getBoundingClientRect();
    const place = document.querySelector(`.td-tray .td-p[data-id="${paperId}"]`);
    const b = place.querySelector('.thumb').getBoundingClientRect();
    resolve({ off: Math.round(Math.abs(a.x - b.x) + Math.abs(a.y - b.y)), inside: a.left >= -20 && a.right <= innerWidth + 20 });
  }).observe(layer, { attributes: true, attributeFilter: ['class'] });
  layer.querySelector('[aria-label="Close"]').click();
}), id);

test('a paper turned to far along a swept tray shrinks to its place in sight', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'the tray of this list sweeps on a phone only');
  await open(page);
  await grow(page, CAR);
  for (let i = 0; i < 8; i++) await page.keyboard.press('ArrowRight');
  await expect(page.getByRole('dialog').getByText('9 of 11', { exact: true })).toBeVisible();
  const end = await landing(page, Number(new URL(page.url()).hash.split('paper=')[1]));
  expect(end).toEqual({ off: 0, inside: true });
});

test('on an upright tablet both ways out of a grown paper are on the screen', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has them at its foot');
  await page.setViewportSize({ width: 820, height: 1180 });
  await trashAs(page, 'long');
  // A page as long as a scan of A4, under a title of several lines.
  await page.route(`**/api/documents/${CAR.id}/pages/**`, (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="210" height="297"/>' }));
  await page.goto(`/#/trash?paper=${CAR.id}`);
  const car = page.getByRole('dialog');
  await expect(car.locator('.td-home > *')).toBeVisible();
  await expect(car.locator('.td-home > *')).toBeVisible();
  await expect(car.getByRole('button', { name: 'Put it back' })).toBeInViewport({ ratio: 0.99 });
  await expect(car.getByRole('button', { name: 'Open' })).toBeInViewport({ ratio: 0.99 });
});

test('Tab goes round inside a grown paper', async ({ page, browserName }) => {
  // Safari reaches every button with Option held.
  const tab = browserName === 'webkit' ? 'Alt+Tab' : 'Tab';
  await open(page);
  const car = await grow(page, CAR);
  const last = car.getByRole('button', { name: 'Delete for good…' });
  const first = car.getByRole('button', { name: 'Previous paper' });
  await last.focus();
  await page.keyboard.press(tab);
  await expect(first).toBeFocused();
  await page.keyboard.press(`Shift+${tab}`);
  await expect(last).toBeFocused();
});

const ringed = (page) => page.evaluate(() => document.activeElement.matches(':focus-visible'));

test('a paper pressed with a pointer and put back leaves no keyboard ring', async ({ page }) => {
  await open(page);
  const quote = await grow(page, QUOTE);
  await expect(quote.getByRole('button', { name: 'Put it back' })).toBeFocused();
  expect(await ringed(page)).toBe(false);
  await quote.getByRole('button', { name: 'Put it back' }).click();
  await expect(page.locator('.toast .msg')).toContainText('is back');
  await expect(paper(page, QUOTE.id)).toHaveCount(0);
  await expect(page.getByRole('dialog')).toHaveCount(0);
  await expect(page.locator(':focus-visible')).toHaveCount(0);
});

test('a paper Claude moved says who it did it for and when it goes, and asks nothing', async ({ page }) => {
  await open(page);
  const quote = await grow(page, QUOTE);
  await expect(quote.locator('.td-goes')).toContainText('Claude threw it away for Sam');
  await expect(quote.locator('.td-goes')).toContainText('Goes in 29 days');
  await expect(quote.locator('.td-goes')).toContainText(/(yesterday|today|\d+ \w+) at \d\d:\d\d/);
  await expect(quote.getByRole('button', { name: 'Put it back' })).toBeVisible();
  await expect(quote.getByRole('group')).toHaveCount(0);
});

for (const [who, d, line] of [
  ['a person', { moved_by: 'Alex', moved_by_id: 1 }, 'Alex threw it away'],
  ['a removed user', { moved_by: 'a removed user' }, 'A removed user threw it away'],
  ['Archive, which names the scan it kept', { moved_by: 'Archive', by_archive: true, kept: 4 }, 'Archive kept another scan'],
  ['Archive, which names no other scan', { moved_by: 'Archive', by_archive: true }, 'Archive threw it away'],
  ['Claude for a person', { moved_by: 'Sam', moved_by_id: 2, by_claude: true }, 'Claude threw it away for Sam'],
  ['Claude for a removed user', { moved_by: 'a removed user', by_claude: true }, 'Claude threw it away'],
]) {
  test(`the leaf row of a paper thrown away by ${who}`, async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('h1').first()).toBeVisible();
    await page.evaluate(async (row) => {
      const { goes } = await import('/js/trash/goes.js');
      const box = document.createElement('div');
      box.id = 'held';
      // Above the page's own layers.
      Object.assign(box.style, { position: 'relative', zIndex: 999 });
      const at = (days) => new Date(Date.now() + days * 86_400_000).toISOString();
      box.append(goes({ moved_at: at(-6), goes_at: at(24), ...row }));
      document.body.append(box);
    }, d);
    const held = page.locator('#held');
    await expect(held).toContainText('Goes in 24 days');
    // The whole line, so that nobody is named who should not be.
    await expect(held.locator('p span').first()).toHaveText(line);
  });
}
