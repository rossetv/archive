// A very large window holds the same desk larger, and what opens over it with it.
const { test, expect } = require('./support/fixtures');
const { rows } = require('./support/pile');

test.use({ standinFlags: ['-pages'] });
test.skip(({ viewport }) => viewport.width < 900, 'only a large window grows');

const LARGE = { width: 2560, height: 1440 };
// The most the desk grows: its column is then as wide as the header.
const MOST = 1640 / 1240;

const onScreen = (locator) => locator.evaluate((el) => {
  const { x, y, width, height } = el.getBoundingClientRect();
  return [x, y, width, height];
});
const near = (got, want, what) => got.forEach((v, i) => expect(Math.abs(v - want[i]), `${what}: ${got} for ${want}`).toBeLessThan(3));

// Every animation is held where it starts, until landed.
const hold = (page) => page.evaluate(() => {
  const animate = Element.prototype.animate;
  window.flights = [];
  Element.prototype.animate = function held(...args) {
    const flight = animate.apply(this, args);
    flight.pause();
    window.flights.push(flight);
    return flight;
  };
});
const land = (page) => page.evaluate(() => window.flights.splice(0).forEach((flight) => flight.finish()));

// What of box is shown, on screen, whatever its clip cuts off.
const shown = (locator) => locator.evaluate((el) => {
  const { x, y, width, height } = el.getBoundingClientRect();
  const zoom = el.currentCSSZoom;
  const [top = 0, right = top, bottom = top, left = right] = (/inset\((.*?)(?: round .*)?\)/.exec(getComputedStyle(el).clipPath)?.[1].split(' ') ?? []).map((n) => parseFloat(n) * zoom);
  return [x + left, y + top, width - left - right, height - top - bottom];
});

test('the desk is as drawn up to 1680 wide, and in a very large window as wide as the header', async ({ page }) => {
  await page.setViewportSize({ width: 1680, height: 940 });
  await page.goto('/#/activity');
  const desk = page.locator('.dk-desk');
  await expect(page.locator('.dk-top')).toBeVisible();
  expect((await desk.boundingBox()).width).toBe(1240);

  await page.setViewportSize(LARGE);
  const head = await page.locator('header.top').boundingBox();
  await expect.poll(async () => (await desk.boundingBox()).width).toBeCloseTo(head.width, 0);
});

test('in a very large window a panel grows from its place on the desk to where it lies', async ({ page }) => {
  await page.setViewportSize(LARGE);
  await page.goto('/#/activity');
  const button = page.getByRole('button', { name: 'Everything lately' });
  await expect(button).toBeVisible();
  await hold(page);
  const from = await onScreen(page.locator('.dk-came'));
  await button.click();
  const panel = page.locator('.dk-open');
  await expect(panel).toBeVisible();
  near(await shown(panel), from, 'grows from what came in');
  await land(page);
  const [x, y, width, height] = await onScreen(panel);
  near(await shown(panel), [x, y, width, height], 'ends whole');
  near([x + width / 2, width, height], [LARGE.width / 2, 1240 * MOST, 730 * MOST], 'lies in the middle, grown');
});

test('in a very large window the pile grows from its paper, and its mark lies on the words', async ({ page, samples }) => {
  await page.setViewportSize(LARGE);
  await rows(page, (docs) => docs.filter((d) => d.id === samples.certificate));
  await page.goto('/#/activity');
  const paper = page.locator('.dk-pile .rv-page[data-big]');
  await expect(paper.locator('.rv-mark.cur').first()).toBeVisible();
  const small = await onScreen(paper);
  await hold(page);
  await page.locator('.rv-look').click();
  await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toBeVisible();
  // The pages settle a few pixels once grown, so the height they start at is only near.
  const start = await onScreen(paper);
  near([start[0], start[2]], [small[0], small[2]], 'the paper starts where it lay');
  expect(Math.abs(start[1] - small[1]), `starts at ${start} for ${small}`).toBeLessThan(10);
  await land(page);
  await expect.poll(async () => (await onScreen(paper))[2]).toBeCloseTo(640 * MOST, 0);
  await expect.poll(() => paper.evaluate((el) => {
    const picture = el.querySelector('img:not(.page-soft)').getBoundingClientRect();
    return [...el.querySelectorAll('.rv-mark.cur')].every((mark) => {
      const r = mark.getBoundingClientRect();
      const { left, top, width } = mark.style;
      return picture.width > 0 && [(r.x - picture.x) / picture.width - parseFloat(left) / 100, (r.y - picture.y) / picture.height - parseFloat(top) / 100,
        r.width / picture.width - parseFloat(width) / 100].every((off) => Math.abs(off) < 0.004);
    });
  })).toBe(true);

  // Closing, a picture of what was open goes back.
  const panel = page.locator('.dk-pile.dk-grown');
  const open = await onScreen(panel);
  await hold(page);
  await page.keyboard.press('Escape');
  near(await onScreen(page.locator('.dk-pile.leaving')), open, 'the picture starts where the pile lay');
  await land(page);
  await expect(panel).toHaveCount(0);

  // A picture that leaves the desk for the window.
  const was = await onScreen(paper);
  await hold(page);
  // Its flight is held, so it is not waited for.
  await paper.evaluate(async (el) => { (await window.appModule('activity/motion.js')).away(el); });
  // The paper lies at a slight angle, which a picture of it does not.
  const flying = await onScreen(page.locator('.dk-fly'));
  flying.forEach((v, i) => expect(Math.abs(v - was[i]), `${flying} for ${was}`).toBeLessThan(20));
});
