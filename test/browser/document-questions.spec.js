// The open questions about a document, and their possible answers framed on the paper.
const { test, expect } = require('./support/fixtures');

test.use({ standinFlags: ['-pages'] });

const FIRST = 'Tamberline Heating';
const SECOND = 'Fennimore Boiler Register';
const card = (page) => page.locator('.callout.questions');
const button = (page, name) => card(page).getByRole('button', { name, exact: true });
const see = (page, n) => card(page).getByRole('button', { name: `Show it on page ${n}` }).first();
const phone = (page) => page.viewportSize().width < 700;
const leaf = (page, n) => page.locator('.reader').getByRole('group', { name: `Page ${n} of 2`, exact: true });
const boxOf = (page, n, name) => leaf(page, n).getByRole('button', { name: new RegExp(`possible answer: ${name}`) });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const toast = (page) => page.locator('.toasts');

async function open(page, id) {
  await page.goto(`/#/doc/${id}`);
  await expect(button(page, FIRST)).toBeVisible();
  // Past the moment in which a press on a question just shown is ignored.
  await page.waitForTimeout(400);
}

// How far the frame is from where the server's box says, in px of the page as drawn.
async function astray(page, n, name, box) {
  const paper = await leaf(page, n).boundingBox();
  const frame = await boxOf(page, n, name).boundingBox();
  return Math.max(...[frame.x - paper.x - box.x * paper.width, frame.y - paper.y - box.y * paper.height,
    frame.width - box.w * paper.width, frame.height - box.h * paper.height].map(Math.abs));
}

const inView = async (locator) => {
  const r = await locator.boundingBox();
  const { height } = locator.page().viewportSize();
  // With some paper above the words, and not behind the bar at the foot.
  return Boolean(r) && r.y > 90 && r.y + r.height < height - 90;
};

test('each possible answer is framed on its words, on both pages and after a resize', async ({ page, samples }) => {
  const { doubts: [sender] } = await (await page.request.get(`/api/documents/${samples.certificate}/review`)).json();
  const second = sender.others.find((c) => c.value === SECOND);
  const first = [sender.guess, ...sender.others].find((c) => c.value === FIRST);
  await open(page, samples.certificate);
  await expect.poll(() => astray(page, 1, FIRST, first.box)).toBeLessThanOrEqual(1);
  await see(page, 2).click();
  await expect.poll(() => astray(page, 2, SECOND, second.box)).toBeLessThanOrEqual(1);
  const { width, height } = page.viewportSize();
  await page.setViewportSize({ width: width - 70, height });
  await expect.poll(() => astray(page, 2, SECOND, second.box)).toBeLessThanOrEqual(1);
});

test('the page number beside an answer goes to its words, from the text too', async ({ page, samples }) => {
  await open(page, samples.certificate);
  await see(page, 2).click();
  await expect.poll(() => inView(boxOf(page, 2, SECOND))).toBe(true);
  await page.getByRole('button', { name: 'Text', exact: true }).click();
  await expect(page.locator('.reading-words')).toBeAttached();
  await expect(page.locator('.asked-box').first()).toBeHidden();
  await see(page, 2).click();
  await expect.poll(() => inView(boxOf(page, 2, SECOND))).toBe(true);
});

test('a press on a frame brings its answer into view and gives it the keyboard', async ({ page, samples }) => {
  await open(page, samples.certificate);
  await see(page, 2).click();
  await boxOf(page, 2, SECOND).click();
  const answer = button(page, SECOND);
  await expect(answer).toBeFocused();
  await expect(answer).toBeInViewport();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('the page line is told which pages have a question', async ({ page, samples }) => {
  test.skip(page.viewportSize().width < 1060, 'the line stands on a wide window');
  await open(page, samples.certificate);
  await expect(page.getByRole('slider', { name: 'Page' })).toHaveAccessibleDescription('Open questions on pages 1 and 2');
});

test('someone who may not edit is offered nothing and sees no frames', async ({ page, samples }) => {
  await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), actions: [] } });
  });
  await page.goto(`/#/doc/${samples.certificate}`);
  await expect(page.locator('.callout')).toContainText('Needs a look.');
  await expect(page.locator('.callout').getByRole('button')).toHaveCount(0);
  await expect(page.locator('.asked-box')).toHaveCount(0);
});

// A narrow window: the question is read after the reader has gone on to the details below the paper.
test('a question that arrives or goes moves nothing that is being read', async ({ page, samples }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${samples.certificate}/review`, async (route) => { await held; await route.fallback(); });
  await page.goto(`/#/doc/${samples.certificate}`);
  await expect(page.getByRole('img', { name: 'Page 1 of 2' })).toBeVisible();
  const history = page.locator('.doc-side [data-key="history"]');
  const details = page.locator('.doc-side [data-key="details"]');
  // The panel starts just on screen, the pages above it gone past the reading line.
  await page.locator('.doc-side').evaluate((el) => window.scrollBy({ top: el.getBoundingClientRect().top - 100, behavior: 'instant' }));
  await expect(history).toBeAttached();
  await page.waitForTimeout(300);
  const before = (await details.boundingBox()).y;
  release();
  await expect(card(page)).toBeAttached();
  await expect.poll(async () => Math.abs((await details.boundingBox()).y - before)).toBeLessThanOrEqual(1);

  await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'ready' } });
  });
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(card(page)).toHaveCount(0);
  await expect.poll(async () => Math.abs((await details.boundingBox()).y - before)).toBeLessThanOrEqual(1);
});

test.describe('answering', () => {
  test.use({ ownStandin: true });

  const patches = (page) => {
    const sent = [];
    page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(r.postDataJSON()); });
    return sent;
  };

  test('one and then the other saves once, together, and can be undone from the history', async ({ page, samples }) => {
    await open(page, samples.certificate);
    const sent = patches(page);
    if (!phone(page)) await expect(card(page)).toContainText('2 questions');
    await button(page, SECOND).click();
    await expect(card(page)).toContainText(phone(page) ? 'Question 2 of 2' : '1 left');
    expect(sent).toHaveLength(0);
    await page.waitForTimeout(400);
    await button(page, '11 March 2026').click();
    await expect(card(page)).toHaveCount(0);
    await expect(page.locator('.asked-box')).toHaveCount(0);
    expect(sent).toHaveLength(1);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-03-11', sender: { name: SECOND } });
    const history = page.locator('.doc-side [data-key="history"]');
    for (let left = 2; left; left--) {
      await history.getByRole('button', { name: 'Undo' }).first().click();
      await expect(history.getByRole('button', { name: 'Undo' })).toHaveCount(left - 1);
    }
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', date: '2026-11-03', sender: { name: FIRST } });
  });

  test('a phone shows one question at a time, and an answer given can be gone back to and changed', async ({ page, samples }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, samples.certificate);
    const sent = patches(page);
    await expect(card(page).getByRole('group')).toHaveCount(1);
    await button(page, SECOND).click();
    await expect(card(page)).toContainText('Question 2 of 2');
    await button(page, 'Previous question').click();
    await expect(button(page, SECOND)).toHaveAttribute('aria-pressed', 'true');
    await page.waitForTimeout(400);
    await button(page, FIRST).click();
    await expect(card(page)).toContainText('Question 2 of 2');
    expect(sent).toHaveLength(0);
    await page.waitForTimeout(400);
    await button(page, '11 March 2026').click();
    await expect(card(page)).toHaveCount(0);
    expect(sent).toHaveLength(1);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: FIRST } });
  });

  test('a save that fails keeps the answers, says why, and can be sent again', async ({ page, samples, expectError }) => {
    await open(page, samples.certificate);
    let failing = true;
    await page.route(`**/api/documents/${samples.certificate}`, (route) => (failing && route.request().method() === 'PATCH'
      ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
    expectError(500, `/api/documents/${samples.certificate}`);
    await button(page, SECOND).click();
    await page.waitForTimeout(400);
    await button(page, '11 March 2026').click();
    await expect(toast(page)).toContainText('The disk is full');
    await expect(card(page)).toContainText('Your answers are still here');
    await expect(button(page, '11 March 2026')).toHaveAttribute('aria-pressed', 'true');
    failing = false;
    await button(page, 'Save answers').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-03-11', sender: { name: SECOND } });
  });

  test('it can be kept as it is', async ({ page, samples }) => {
    await open(page, samples.certificate);
    await button(page, 'Keep it as it is').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-11-03', sender: { name: FIRST } });
  });
});
