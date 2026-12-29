// A very large window holds the same desk larger, and what opens over it with it.
const { test, expect } = require('./support/fixtures');
const { rows } = require('./support/pile');

test.use({ standinFlags: ['-pages'] });
test.skip(({ viewport }) => viewport.width < 900, 'only a large window grows');

// Some WebKit cannot say how much an element is zoomed, so none may here.
test.beforeEach(({ page }) => page.addInitScript(() => { delete Element.prototype.currentCSSZoom; }));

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
  const zoom = width / el.offsetWidth;
  const [top = 0, right = top, bottom = top, left = right] = (/inset\((.*?)(?: round .*)?\)/.exec(getComputedStyle(el).clipPath)?.[1].split(' ') ?? []).map((n) => parseFloat(n) * zoom);
  return [x + left, y + top, width - left - right, height - top - bottom];
});

test('the desk is as drawn up to 1680 wide, and in a very large window as wide as the header', async ({ page }) => {
  await page.setViewportSize({ width: 1680, height: 940 });
  await page.goto('/#/activity');
  const desk = page.locator('.dk-desk');
  await expect(page.locator('.dk-top')).toBeVisible();
  await expect.poll(async () => (await desk.boundingBox())?.width).toBe(1240);

  await page.setViewportSize(LARGE);
  const head = await page.locator('header.top').boundingBox();
  await expect.poll(async () => (await desk.boundingBox()).width).toBeCloseTo(head.width, 0);
});

test('in a very large window a panel grows from its place on the desk to where it lies', async ({ page }) => {
  await page.setViewportSize(LARGE);
  await page.goto('/#/activity');
  const button = page.getByRole('button', { name: 'Everything lately' });
  await expect(button).toBeVisible();
  const desk = await onScreen(page.locator('.dk-desk'));
  await hold(page);
  const from = await onScreen(page.locator('.dk-came'));
  await button.click();
  const panel = page.locator('.dk-open');
  await expect(panel).toBeVisible();
  near(await shown(panel), from, 'grows from what came in');
  await land(page);
  const [x, y, width, height] = await onScreen(panel);
  near(await shown(panel), [x, y, width, height], 'ends whole');
  // Not the middle of the window, which some browsers tell with the room kept for a scrollbar.
  near([x + width / 2, width, height], [desk[0] + desk[2] / 2, 1240 * MOST, 730 * MOST], 'lies in the middle of the desk, grown');
});

test('in a very large window the pile grows from its paper, and its mark lies on the words', async ({ page, samples }) => {
  await page.setViewportSize(LARGE);
  await rows(page, (docs) => docs.filter((d) => d.id === samples.certificate));
  await page.goto('/#/activity');
  const paper = page.locator('.dk-pile .rv-page[data-big]');
  await expect(paper.locator('.rv-mark.cur').first()).toBeVisible();
  // While anything is routed Chromium keeps no picture, so each copy of the paper would start out empty.
  await page.unrouteAll();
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

test('in a very large window the next and previous page come to the top of the sheet, and the label names them', async ({ page, samples }) => {
  await page.setViewportSize(LARGE);
  await rows(page, (docs) => docs.filter((d) => d.id === samples.certificate));
  // Longer than it is, so that the second page is not where the scrolling ends.
  await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), pages: 4 } });
  });
  await page.route(`**/api/documents/${samples.certificate}/pages/{3,4}*`, async (route) => {
    await route.fulfill({ response: await route.fetch({ url: route.request().url().replace(/pages\/\d/, 'pages/1') }) });
  });
  await page.goto(`/#/review/${samples.certificate}`);
  const sheet = page.locator('.dk-pile .rv-sheet');
  const sheets = sheet.locator('.rv-page');
  const label = page.locator('.rv-pageno span');
  await expect(sheets).toHaveCount(4);
  await expect(label).toHaveText('Page 1 of 4');
  // How far a page's top stands below the sheet's, past the room left above it.
  const off = (n) => async () => {
    const [top, at] = await Promise.all([onScreen(sheet), onScreen(sheets.nth(n))]);
    return Math.abs(at[1] - top[1] - 16 * MOST);
  };

  await page.getByRole('button', { name: 'Next page' }).click();
  await expect.poll(off(1)).toBeLessThan(3);
  await expect(label).toHaveText('Page 2 of 4');
  await page.getByRole('button', { name: 'Next page' }).click();
  await expect.poll(off(2)).toBeLessThan(3);
  await expect(label).toHaveText('Page 3 of 4');
  await page.getByRole('button', { name: 'Previous page' }).click();
  await expect.poll(off(1)).toBeLessThan(3);
  await expect(label).toHaveText('Page 2 of 4');

  // A page that starts just above the middle of the sheet is the one on show.
  await sheet.evaluate((el) => {
    const [box, third] = [el, el.querySelectorAll('.rv-page')[2]].map((n) => n.getBoundingClientRect());
    el.scrollTop += (third.top - box.top - box.height * 0.45) / (box.width / el.offsetWidth);
  });
  await expect(label).toHaveText('Page 3 of 4');
});

test('in a very large window the paper on the desk slides up just clear of the card', async ({ page, samples }) => {
  await page.setViewportSize(LARGE);
  await rows(page, (docs) => docs.filter((d) => d.id === samples.certificate));
  await page.goto('/#/activity');
  const marks = page.locator('.dk-pile .rv-page[data-big] .rv-mark.shown');
  await expect(marks.first()).toBeVisible();
  // Far enough down the page to lie under the card, which is looked at again when the window says it changed.
  await marks.evaluateAll((all) => {
    all.forEach((m) => { m.style.top = '70%'; });
    dispatchEvent(new Event('resize'));
  });
  await expect.poll(async () => {
    const bottoms = await marks.evaluateAll((all) => all.map((m) => m.getBoundingClientRect().bottom));
    const [, card] = await onScreen(page.locator('.dk-pile .rv-bar'));
    const slid = await page.locator('.dk-pile .rv-pages').evaluate((el) => el.style.translate);
    return { slid: slid !== '', room: Math.round((card - Math.max(...bottoms)) / MOST) };
  }).toEqual({ slid: true, room: 28 });
});

test('between a phone and a large window a note keeps its width, and the desk does not scroll when the keyboard enters the pile', async ({ page }) => {
  const change = (id) => ({ id: `c${id}`, at: '2026-01-05T12:00:00Z', what: 'Renamed tag', documents: 0, who: 'Alex', maker: 1, claude: false });
  const line = (id) => ({ changes: [change(id)], total: 1, undone: 0, first: change(id) });
  let held = [{ id: 1, from: 'office@school.example', subject: 'Class photos', files: 1, received_at: '2026-01-05T12:00:00Z', reason: 'unknown', can_allow: true }];
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), held, changed: [1, 2, 3, 4].map(line) } });
  });
  const widths = () => page.locator('.dk-notes .dk-note:visible').evaluateAll((notes) => notes.map((n) => n.offsetWidth));
  // Somebody with envelopes, and somebody without, who has room for more notes.
  for (const letters of [held, []]) {
    held = letters;
    await page.goto('/#/library');
    // Back before the Library shows, a slow page may never have left the desk, with the letters it had.
    await expect(page.locator('.l-card').first()).toBeVisible();
    await page.goto('/#/activity');
    await expect(page.locator('.dk-side .dk-post')).toHaveCount(letters.length);
    for (const [width, height] of [[900, 800], [1180, 900], [1240, 900]]) {
      await page.setViewportSize({ width, height });
      await expect.poll(async () => Math.min(...await widths()), `at ${width} with ${letters.length} letters`).toBeGreaterThanOrEqual(120);
    }
  }
  // A tall window, where the desk holds more than it shows.
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.getByRole('button', { name: /^See .* larger$/ }).focus();
  expect(await page.locator('.dk-top').evaluate((desk) => desk.scrollTop)).toBe(0);
});
