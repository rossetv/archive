// Looking before answering: where each answer was read, the pages of the paper, and where the keyboard ends up.
// The stand-in's boiler letter has three pages, and an answer read on each of the first two.
const { test, expect } = require('./support/fixtures');
const { bar, rows } = require('./support/pile');
const { ready } = require('./support/helpers');

test.use({ standinFlags: ['-desk'] });

const PAPER = 'Boiler cover renewal';
const ASKED = 'What kind of paper is it?';
const SUGGESTED = 'Letter'; // read on page 1
const OTHER = 'Contract'; // read on page 2

const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const label = (page) => page.locator('.rv-pageno span');
const marked = (page) => page.locator('.rv-sheet .rv-page:has(.rv-mark.cur)');
const asks = (page) => bar(page).getByRole('heading');
const see = (page, answer, n) => button(bar(page), `Show ${answer} on page ${n}`);

// The pile on its paper, on the desk or grown over it. alone: no other paper waits.
async function open(page, { grown = false, alone = false } = {}) {
  if (alone) await rows(page, (docs) => docs.filter((d) => d.title === PAPER));
  await page.goto('/#/activity');
  await expect(asks(page)).toHaveText(ASKED);
  if (grown) {
    // Not by the paper, most of which the card covers on a phone.
    await bar(page).locator('.rv-left').click();
    await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toBeVisible();
  }
  await expect(label(page)).toHaveText('Page 1 of 3');
}

// Turns to the page no answer was read on, so that a look has somewhere else to come back to.
async function toThree(page) {
  for (const n of [2, 3]) {
    await button(page, 'Next page').click();
    await expect(label(page)).toHaveText(`Page ${n} of 3`);
  }
}

// Every request from here on that could change something.
function writes(page) {
  const sent = [];
  page.on('request', (r) => { if (!['GET', 'HEAD'].includes(r.method())) sent.push(`${r.method()} ${r.url()}`); });
  return sent;
}

// The holiday club's form, four pages with a type read on the first and the third, grown over the desk.
async function openClub(page) {
  await open(page, { grown: true });
  await ready(page);
  await button(page, 'Skip').click();
  await expect(asks(page)).toHaveText(ASKED);
  await expect(label(page)).toHaveText('Page 1 of 4');
}

// A finger dragged over the pages, about their middle. Only Chromium can be given one.
async function finger(page) {
  const cdp = await page.context().newCDPSession(page);
  const touch = (type, ...touchPoints) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints });
  return async (dx, dy = 0) => {
    const { x, y, width, height } = await page.locator('.rv-sheet').boundingBox();
    const at = (part) => ({ x: x + width / 2 + dx * (part - 0.5), y: y + height / 3 + dy * (part - 0.5) });
    await touch('touchStart', at(0));
    for (let i = 1; i <= 8; i++) await touch('touchMove', at(i / 8));
    await touch('touchEnd');
  };
}

for (const grown of [false, true]) {
  const size = grown ? 'grown' : 'on the desk';

  test(`${size}, pointing at an answer shows where it was read, and leaving goes back to the page being read`, async ({ page, isMobile }) => {
    test.skip(isMobile, 'a finger has its own part to look with');
    await open(page, { grown });
    const sent = writes(page);
    await toThree(page);

    await button(bar(page), OTHER).hover();
    await expect(button(bar(page), OTHER)).toContainText('p. 2');
    await expect(label(page)).toHaveText('Page 2 of 3');
    await expect(marked(page)).toHaveAttribute('data-page', '2');

    await page.mouse.move(2, 2);
    await expect(label(page)).toHaveText('Page 3 of 3');
    // The suggestion is the one marked again, on a page not on show.
    await expect(marked(page)).toHaveAttribute('data-page', '1');
    await expect(asks(page)).toHaveText(ASKED);
    expect(sent).toEqual([]);
  });

  test(`${size}, the pages turn by their buttons, which say which page it is`, async ({ page }) => {
    await open(page, { grown });
    const [back, on] = [button(page, 'Previous page'), button(page, 'Next page')];
    const sheet = (n) => page.locator(`.rv-page[data-page="${n}"]`);
    await expect(back).toBeDisabled();
    for (const [press, n] of [[on, 2], [on, 3], [back, 2], [back, 1]]) {
      await press.click();
      await expect(label(page)).toHaveText(`Page ${n} of 3`);
      await expect(sheet(n)).toBeInViewport();
      await expect(on).toBeEnabled({ enabled: n < 3 });
      await expect(back).toBeEnabled({ enabled: n > 1 });
    }
  });

  test(`${size}, two quick presses turn two pages and zoom nothing`, async ({ page, isMobile }) => {
    await open(page, { grown });
    const sheet = page.locator('.rv-sheet');
    const zoom = await sheet.getAttribute('class');
    const on = button(page, 'Next page');
    for (let i = 0; i < 2; i++) await (isMobile ? on.tap() : on.click());
    await expect(label(page)).toHaveText('Page 3 of 3');
    await expect(sheet).toHaveAttribute('class', zoom);
    expect(await page.evaluate(() => visualViewport.scale)).toBe(1);
  });
}

test('a page’s picture that comes while the pages glide does not stop them on their way', async ({ page }) => {
  // Taller than the room kept for it by less than a pixel: the pages stop, and where they go to stays the same.
  await page.route('**/api/documents/*/pages/2*', (route) => route.fulfill({ contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="6400" height="9055"/>' }));
  // The page hears of it only once the third page fills the middle of the screen, however fast it came.
  await page.addInitScript(() => {
    let late;
    let told = false;
    document.addEventListener('load', (e) => {
      if (told || !e.target.matches?.('.rv-page[data-page="2"] img')) return;
      late = e.target;
      e.stopImmediatePropagation();
      late.closest('.rv-page').dataset.late = '';
    }, true);
    addEventListener('scroll', ({ target: el }) => {
      if (told || !late?.isConnected || !el.matches?.('.rv-sheet')) return;
      const box = el.getBoundingClientRect();
      if (el.querySelector('[data-page="3"]').getBoundingClientRect().top > box.top + box.height / 2) return;
      told = true;
      late.dispatchEvent(new Event('load'));
    }, true);
  });
  await open(page, { grown: true });
  // Not every browser asks for a page this far down before it is near.
  await page.locator('.rv-page[data-page="2"] img').evaluate((img) => { img.loading = 'eager'; });
  await expect(page.locator('.rv-page[data-late]')).toHaveCount(1);
  await button(page, 'Next page').evaluate((el) => { el.click(); el.click(); });
  await expect(page.locator('.rv-page[data-late]')).not.toHaveClass(/loading/);
  // The third page comes to rest at the top, or as near it as the end of the paper lets it.
  await expect.poll(() => page.locator('.rv-sheet').evaluate((el) => {
    const third = el.querySelector('[data-page="3"]');
    const top = Math.min(third.offsetParent.offsetTop + third.offsetTop - 16, el.scrollHeight - el.clientHeight);
    return Math.abs(el.scrollTop - top) < 2;
  })).toBe(true);
  await expect(label(page)).toHaveText('Page 3 of 3');
});

test('the keyboard on an answer shows where it was read, and gives the page back when it leaves the answers', async ({ page, browserName }) => {
  const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
  await open(page);
  await toThree(page);
  const sent = writes(page);
  await bar(page).locator('.rv-q').focus();
  const reach = async (answer, key) => {
    for (let i = 0; i < 8 && !await answer.evaluate((el) => el === document.activeElement); i++) await page.keyboard.press(key);
    await expect(answer).toBeFocused();
  };
  await reach(button(bar(page), SUGGESTED), tab);
  await expect(label(page)).toHaveText('Page 1 of 3');
  await expect(marked(page)).toHaveAttribute('data-page', '1');
  await reach(button(bar(page), OTHER), tab);
  await expect(label(page)).toHaveText('Page 2 of 3');
  await expect(marked(page)).toHaveAttribute('data-page', '2');
  // Past the last answer.
  await reach(button(bar(page), 'Skip'), tab);
  await expect(label(page)).toHaveText('Page 3 of 3');
  await expect(asks(page)).toHaveText(ASKED);
  expect(sent).toEqual([]);
});

test('a look the mouse began ends as the keyboard leaves the answer both were on', async ({ page, isMobile, browserName }) => {
  test.skip(isMobile, 'for a mouse');
  const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
  await open(page);
  await toThree(page);
  const answer = button(bar(page), OTHER); // the last of them
  await answer.hover();
  await expect(label(page)).toHaveText('Page 2 of 3');
  // From below, past no other answer.
  await button(bar(page), 'Skip').focus();
  for (let i = 0; i < 8 && !await answer.evaluate((el) => el === document.activeElement); i++) await page.keyboard.press(`Shift+${tab}`);
  await expect(answer).toBeFocused();
  await page.mouse.move(0, 0);
  // The page is given back a moment after the mouse has left; here it stays, which nothing says.
  await page.waitForTimeout(400);
  await expect(label(page)).toHaveText('Page 2 of 3');
  for (let i = 0; i < 8 && !await button(bar(page), 'Skip').evaluate((el) => el === document.activeElement); i++) await page.keyboard.press(tab);
  await expect(label(page)).toHaveText('Page 3 of 3');
});

test('a finger looks with the part beside an answer, and pressed again goes back', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'for a finger');
  await open(page);
  const sent = writes(page);
  await toThree(page);

  const look = see(page, OTHER, 2);
  await look.tap();
  await expect(look).toHaveAttribute('aria-pressed', 'true');
  await expect(label(page)).toHaveText('Page 2 of 3');
  await expect(marked(page)).toHaveAttribute('data-page', '2');

  await look.tap();
  await expect(look).toHaveAttribute('aria-pressed', 'false');
  await expect(label(page)).toHaveText('Page 3 of 3');
  await expect(asks(page)).toHaveText(ASKED);
  expect(sent).toEqual([]);
});

test('looked at on the desk, the place an answer was read stays in sight as the paper is opened larger', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a mouse leaves the answer on its way to the paper');
  await open(page);
  await see(page, OTHER, 2).tap();
  await expect(label(page)).toHaveText('Page 2 of 3');
  await page.locator('.rv-look span').tap();
  await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toBeVisible();
  await expect(marked(page)).toHaveAttribute('data-page', '2');
  await expect(page.locator('.rv-mark.cur')).toBeInViewport({ ratio: 1 });
  await expect(label(page)).toHaveText('Page 2 of 3');
  await expect(see(page, OTHER, 2)).toHaveAttribute('aria-pressed', 'true');
  // One tap ends it, wherever the keyboard was.
  await see(page, OTHER, 2).tap();
  await expect(see(page, OTHER, 2)).toHaveAttribute('aria-pressed', 'false');
});

test('opened by its address on a phone, a paper is shown close on what is asked, and no answer is looked at', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a laptop shows the page whole');
  const { documents } = await (await page.request.get('/api/documents?status=needs&limit=100')).json();
  await page.goto(`/#/review/${documents.find((d) => d.title === PAPER).id}`);
  await expect(asks(page)).toHaveText(ASKED);
  await expect(page.locator('.rv-sheet')).toHaveClass(/\bclose\b/);
  await expect(page.locator('.rv-mark.cur')).toBeInViewport({ ratio: 1 });
  await expect(page.locator('.rv-see[aria-pressed="true"]')).toHaveCount(0);
});

test('closed while an answer is pointed at, the paper is on the page being read', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a finger does not point');
  await open(page, { grown: true });
  await button(bar(page), OTHER).hover();
  await expect(label(page)).toHaveText('Page 2 of 3');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toHaveCount(0);
  await expect(label(page)).toHaveCount(1);
  await expect(label(page)).toHaveText('Page 1 of 3');
});

const closings = {
  'the cross': (page) => button(page.getByRole('dialog', { name: 'Papers that need you' }), 'Close').click(),
  Escape: (page) => page.keyboard.press('Escape'),
};
for (const [how, close] of Object.entries(closings)) {
  test(`turned to another page and closed by ${how}, the paper is on that page and can be answered`, async ({ page }) => {
    await open(page, { grown: true });
    await button(page, 'Next page').click();
    await expect(label(page)).toHaveText('Page 2 of 3');
    await close(page);
    await expect(page.locator('.dk-dim, .dk-grown')).toHaveCount(0);
    await expect(label(page)).toHaveCount(1);
    await expect(label(page)).toHaveText('Page 2 of 3');
    await expect(page.locator('.rv-page[data-big]')).toHaveAttribute('data-page', '2');
    await ready(page);
    await button(bar(page), 'Something else…').click();
    await expect(bar(page).locator('#rv-input')).toBeVisible();
  });
}

test('closed while an answer is pointed at, the paper is on the page turned to before', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a finger does not point');
  await open(page, { grown: true });
  await toThree(page);
  await button(bar(page), OTHER).hover();
  await expect(label(page)).toHaveText('Page 2 of 3');
  await page.keyboard.press('Escape');
  await expect(page.locator('.dk-dim, .dk-grown')).toHaveCount(0);
  await expect(label(page)).toHaveCount(1);
  await expect(label(page)).toHaveText('Page 3 of 3');
});

// Where on its page the suggested answer was read, in place of where it was.
const placeAt = (page, box) => page.route('**/api/documents/*/review', async (route) => {
  const response = await route.fetch();
  const json = await response.json();
  Object.assign(json.doubts[0].guess.box, box);
  await route.fulfill({ response, json });
});

test('asked about the foot of a page, the paper opened larger says that page, and closed is still on it', async ({ page }) => {
  await placeAt(page, { y: 0.89 });
  await open(page, { grown: true });
  const mark = page.locator('.rv-page[data-page="1"] .rv-mark.cur');
  await expect(mark).toBeInViewport({ ratio: 1 });
  // Two paints on, what the pages' scrolling changes has been said.
  await page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(done)); }));
  await expect(label(page)).toHaveText('Page 1 of 3');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog', { name: 'Papers that need you' })).toHaveCount(0);
  // While it shrinks there are two.
  await expect(label(page)).toHaveCount(1);
  await expect(label(page)).toHaveText('Page 1 of 3');
  await expect(page.locator('.rv-page[data-big] .rv-mark.cur')).toBeInViewport({ ratio: 1 });
});

test('a place at the top of a page lies clear of what says which page it is', async ({ page }) => {
  await placeAt(page, { x: 0.4, y: 0.005, w: 0.2, h: 0.02 });
  await open(page);
  const mark = page.locator('.rv-page[data-big] .rv-mark.cur');
  await expect(mark).toBeVisible();
  await expect.poll(async () => {
    const [on, pager] = [await mark.boundingBox(), await page.locator('.rv-pageno').boundingBox()];
    return on.y >= pager.y + pager.height;
  }).toBe(true);
});

test('an answer whose place is not known turns to its page and says so', async ({ page, isMobile }) => {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const c of json.doubts[0].others) delete c.box;
    await route.fulfill({ response, json });
  });
  await open(page);
  await expect(button(bar(page), OTHER)).toHaveAccessibleDescription('Read on page 2, the exact place isn’t known.');
  if (isMobile) await see(page, OTHER, 2).tap();
  else await button(bar(page), OTHER).hover();
  await expect(label(page)).toHaveText('Page 2 of 3');
  await expect(page.locator('.rv-unsure')).toHaveText('Read on this page. The exact place isn’t known.');
  await expect(page.locator('.rv-unsure')).toBeVisible();
  await expect(marked(page)).toHaveCount(0);
});

test('an answer read on a scan shows its page and says that its place there is not known', async ({ page, isMobile, browserName }) => {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const c of json.doubts[0].others) {
      delete c.box;
      c.place = 'scan';
    }
    await route.fulfill({ response, json });
  });
  await open(page);
  const answer = button(bar(page), OTHER);
  await expect(answer).toHaveAccessibleDescription('Read on page 2, the exact place isn’t known.');
  await expect(bar(page)).not.toContainText('ot printed on the paper');
  if (isMobile) await see(page, OTHER, 2).tap();
  else {
    await bar(page).locator('.rv-q').focus();
    const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
    for (let i = 0; i < 8 && !await answer.evaluate((el) => el === document.activeElement); i++) await page.keyboard.press(tab);
  }
  await expect(label(page)).toHaveText('Page 2 of 3');
  await expect(page.locator('.rv-unsure')).toBeVisible();
  await expect(marked(page)).toHaveCount(0);
});

const WORKED_OUT = 'Not printed on the paper: worked out from the whole of it.';

// The desk's garage receipt prints "Receipt", and never that it could be an invoice.
test('an answer that is not printed says so, shows no place, and leaves the page alone', async ({ page, isMobile }) => {
  await rows(page, (docs) => docs.filter((d) => d.title.startsWith('Garage receipt')));
  await page.goto('/#/activity');
  await expect(asks(page)).toHaveText(ASKED);
  await ready(page);
  const [printed, worked] = [button(bar(page), 'Receipt'), button(bar(page), 'Invoice')];
  await expect(bar(page)).toContainText('“Invoice” is not printed on the paper: worked out from the whole of it.');
  await expect(worked).toHaveAccessibleDescription(WORKED_OUT);
  await expect(printed).toHaveAccessibleDescription(/^Archive’s suggestion\. Read on page 1\b/);
  await expect(bar(page).getByRole('button', { name: /^Show Invoice/ })).toHaveCount(0);
  if (!isMobile) {
    await worked.hover();
    // The suggestion's mark goes as this one is looked at.
    await expect(marked(page)).toHaveCount(0);
    await expect(page.locator('.rv-unsure')).toBeHidden();
  }
});

test('where no answer has a page to show, why is said once', async ({ page }) => {
  let place = 'not_printed';
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    for (const c of [json.doubts[0].guess, ...json.doubts[0].others]) {
      delete c.page;
      delete c.box;
      delete c.place;
      if (place) c.place = place;
    }
    await route.fulfill({ response, json });
  });
  await rows(page, (docs) => docs.filter((d) => d.title.startsWith('Garage receipt')));
  await page.goto('/#/activity');
  await expect(bar(page).getByText(WORKED_OUT, { exact: true }).and(page.locator('.rv-now'))).toBeVisible();
  place = '';
  await page.reload();
  await expect(asks(page)).toHaveText(ASKED);
  await expect(page.locator('.rv-now')).toHaveText('Archive can’t show where it read this.');
  await expect(bar(page)).not.toContainText('ot printed');
  await expect(button(bar(page), 'Invoice')).toHaveAccessibleDescription('Archive can’t show where it read this.');
});

test('a page shown close on a phone is dragged sideways without turning to another paper', async ({ page, isMobile, browserName }) => {
  test.skip(!isMobile || browserName !== 'chromium', 'only Chromium can be given a dragging finger');
  await open(page, { grown: true });
  const sheet = page.locator('.rv-sheet');
  await expect(sheet).toHaveClass(/\bclose\b/);
  const at = await page.evaluate(() => location.hash);
  const across = () => sheet.evaluate((el) => el.scrollLeft);
  const drag = await finger(page);
  const { width } = await sheet.boundingBox();
  // To one end and past it, then back: whichever way the page lay, both edges are pushed against.
  for (let i = 0; i < 3; i++) await drag(-width * 0.9);
  await drag(width * 0.9);
  const left = await across();
  await drag(-width / 2);
  await expect.poll(across).toBeGreaterThan(left);
  expect(await page.evaluate(() => location.hash)).toBe(at);
  await expect(asks(page)).toHaveText(ASKED);
});

test('pointed from one answer to another while the page is still on its way, the mark ends in sight', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a finger has its own part to look with');
  await openClub(page);
  // Every picture first, so that no page takes its height while the pages move.
  await page.locator('.rv-page img').evaluateAll((all) => all.forEach((img) => { img.loading = 'eager'; }));
  await expect(page.locator('.rv-page.loading')).toHaveCount(0);
  // Slowed, so that each answer is reached with the pages still moving to the one before.
  await page.evaluate(() => {
    const animate = Element.prototype.animate;
    Element.prototype.animate = function slowed(frames, timing) { return animate.call(this, frames, { ...timing, duration: 20_000 }); };
  });
  for (const [kind, n] of [['Form', 3], ['Letter', 1], ['Form', 3]]) {
    await button(bar(page), kind).hover();
    await expect(marked(page)).toHaveAttribute('data-page', String(n));
  }
  await page.evaluate(() => document.getAnimations().forEach((a) => a.finish()));
  await expect(page.locator('.rv-mark.cur')).toBeInViewport({ ratio: 1 });
});

test('after a phone is turned on a page shown close, a swipe still turns to another paper', async ({ page, isMobile, browserName }) => {
  test.skip(!isMobile || browserName !== 'chromium', 'only Chromium can be given a dragging finger');
  await openClub(page);
  const sheet = page.locator('.rv-sheet');
  await expect(sheet).toHaveClass(/\bclose\b/);
  // Read a little further, which is what a turned screen keeps.
  const drag = await finger(page);
  await drag(0, -80);
  // Each way round is drawn before the next, or the two would pass for no turn at all.
  for (const [width, height] of [[844, 390], [390, 844]]) {
    await page.setViewportSize({ width, height });
    await page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestAnimationFrame(done)); }));
  }
  const at = await page.evaluate(() => location.hash);
  await drag(-300);
  await expect.poll(() => page.evaluate(() => location.hash)).not.toBe(at);
});

test.describe('where the keyboard goes', () => {
  // These answer, so each has an Archive of its own.
  test.use({ ownStandin: true });

  // Given by the keyboard, which a click does not leave on a button in every browser.
  async function press(page, control) {
    await ready(page);
    await control.focus();
    await page.keyboard.press('Enter');
  }

  test('after the message’s Undo, on the question it brings back', async ({ page }) => {
    await open(page);
    await press(page, button(bar(page), SUGGESTED));
    const undo = page.locator('.toasts').getByRole('button', { name: 'Undo', exact: true });
    // The next paper asks about its type too; its pages tell them apart.
    await expect(label(page)).toHaveText('Page 1 of 4');
    await press(page, undo);
    await expect(bar(page)).toContainText(`Taken back, so it waits again. You had answered “${SUGGESTED}”.`);
    await expect(asks(page)).toHaveText(ASKED);
    await expect(label(page)).toHaveText('Page 1 of 3');
    await expect(bar(page).locator('.rv-q')).toBeFocused();
  });

  test('after the message’s Undo of the last answer, on the question it brings back', async ({ page }) => {
    await open(page, { alone: true });
    await press(page, button(bar(page), SUGGESTED));
    await expect(bar(page)).toHaveCount(0);
    // The desk is read anew only after the question is back.
    let read;
    const held = new Promise((done) => { read = done; });
    await page.route(/\/api\/activity(\?|$)/, async (route) => { await held; await route.fallback(); });
    await press(page, page.locator('.toasts').getByRole('button', { name: 'Undo', exact: true }));
    await expect(asks(page)).toHaveText(ASKED);
    await expect(bar(page).locator('.rv-q')).toBeFocused();
    read();
  });

  test('after the last answer, on the page’s heading', async ({ page }) => {
    await open(page, { alone: true });
    await press(page, button(bar(page), SUGGESTED));
    await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeFocused();
  });
});
