// The open questions about a document, and their possible answers framed on the paper.
const { test, expect } = require('./support/fixtures');
const { openDetails, pastMoment, SOON } = require('./support/helpers');

test.use({ standinFlags: ['-pages'] });
test.describe.configure({ mode: 'parallel' });

const FIRST = 'Tamberline Heating';
const SECOND = 'Fennimore Boiler Register';
// Not the one in a sheet on its way out.
const card = (page) => page.locator('.callout.questions:not(.leaving .callout)');
const button = (page, name) => card(page).getByRole('button', { name, exact: true });
const phone = (page) => page.viewportSize().width < 700;
// A phone has the question behind a line on its tabs, and the arrows between questions in the sheet's heading.
const line = (page) => page.locator('.nav button.ask-line');
const sheet = (page) => page.locator('[role="dialog"] .ask-sheet');
const turn = (page, name) => page.getByRole('button', { name, exact: true });
const openSheet = async (page) => {
  if (!phone(page) || await sheet(page).isVisible()) return;
  await line(page).click();
  await expect(card(page)).toBeVisible();
  // Past the moment in which a press on a question just shown is ignored.
  await pastMoment(page);
};
const closeSheet = async (page) => {
  if (!phone(page) || !await sheet(page).isVisible()) return;
  await sheet(page).getByRole('button', { name: 'Close' }).click();
  await expect(sheet(page)).toHaveCount(0);
};
const see = async (page, n) => {
  await openSheet(page);
  await page.getByRole('button', { name: `Show it on page ${n}` }).first().click();
};
const leaf = (page, n) => page.locator('.reader').getByRole('group', { name: `Page ${n} of 2`, exact: true });
const boxOf = (page, n, name) => leaf(page, n).getByRole('button', { name: new RegExp(`possible answer: ${name}`) });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const toast = (page) => page.locator('.toasts');

async function open(page, id) {
  await page.goto(`/#/doc/${id}`);
  await openSheet(page);
  await expect(button(page, FIRST)).toBeVisible();
  // Past the moment in which a press on a question just shown is ignored.
  await pastMoment(page);
}

// Does act, then presses the answer holding text the moment it is in the page, on a machine so busy that nothing is
// painted for a while.
const pressUnseen = (page, text, act) => page.evaluate(([text, act]) => new Promise((done) => {
  const answer = () => [...document.querySelectorAll('.callout.questions .answers button')].find((b) => b.textContent.includes(text));
  new MutationObserver((_, seen) => {
    const button = answer();
    if (!button) return;
    seen.disconnect();
    for (const until = performance.now() + 400; performance.now() < until;);
    button.click();
    done();
  }).observe(document.body, { childList: true, subtree: true });
  if (act.hash) location.hash = act.hash;
  else if (act.line) document.querySelector('.nav button.ask-line').click();
  else [...document.querySelectorAll('.callout.questions .answers button')].find((b) => b.textContent.includes(act.answer)).click();
}), [text, act]);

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
  await see(page, 2);
  await expect.poll(() => astray(page, 2, SECOND, second.box)).toBeLessThanOrEqual(1);
  const { width, height } = page.viewportSize();
  await page.setViewportSize({ width: width - 70, height });
  await expect.poll(() => astray(page, 2, SECOND, second.box)).toBeLessThanOrEqual(1);
});

test('the page number beside an answer goes to its words, from the text too', async ({ page, samples }) => {
  await open(page, samples.certificate);
  await see(page, 2);
  await expect.poll(() => inView(boxOf(page, 2, SECOND))).toBe(true);
  await page.getByRole('button', { name: 'Text', exact: true }).click();
  await expect(page.locator('.reading-words')).toBeAttached();
  await expect(page.locator('.reader .asked-box').first()).toBeHidden();
  await see(page, 2);
  await expect.poll(() => inView(boxOf(page, 2, SECOND))).toBe(true);
});

test('a press on a frame brings its answer into view and gives it the keyboard', async ({ page, samples }) => {
  await open(page, samples.certificate);
  await see(page, 2);
  await boxOf(page, 2, SECOND).click();
  const answer = button(page, SECOND);
  await expect(answer).toBeFocused();
  await expect(answer).toBeInViewport();
  await expect(page.getByRole('dialog')).toHaveCount(phone(page) ? 1 : 0);
});

test('the number that ties a question to its frame can be read on its badge', async ({ page, samples }) => {
  await open(page, samples.certificate);
  const ratio = await page.locator('.c-ask > .asked-n').first().evaluate((el) => {
    const light = (colour) => colour.match(/[\d.]+/g).slice(0, 3).map((v) => v / 255)
      .map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
      .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
    const { color, backgroundColor } = getComputedStyle(el);
    const [high, low] = [light(color), light(backgroundColor)].sort((a, b) => b - a);
    return (high + 0.05) / (low + 0.05);
  });
  expect(ratio).toBeGreaterThanOrEqual(4.5);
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
  const reviews = [];
  page.on('request', (r) => { if (r.url().endsWith('/review')) reviews.push(r.url()); });
  await page.goto(`/#/doc/${samples.certificate}`);
  if (phone(page)) await line(page).click();
  await expect(page.locator('.callout')).toContainText('Needs a look.');
  await expect(page.locator('.callout').getByRole('button')).toHaveCount(0);
  await expect(page.locator('.asked-box')).toHaveCount(0);
  expect(reviews).toEqual([]);
});

// A narrow window: the question, which stands above the paper, is read after the reader has gone on down it.
test('a question that arrives or goes moves nothing that is being read', async ({ page, samples }) => {
  await page.setViewportSize({ width: 390, height: 700 });
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route(`**/api/documents/${samples.certificate}/review`, async (route) => { await held; await route.fallback(); });
  await page.goto(`/#/doc/${samples.certificate}`);
  const second = page.getByRole('group', { name: 'Page 2 of 2' });
  await expect(page.getByRole('img', { name: 'Page 1 of 2' })).toBeVisible();
  await second.evaluate((el) => window.scrollBy({ top: el.getBoundingClientRect().top - 100, behavior: 'instant' }));
  await page.waitForTimeout(300);
  const before = (await second.boundingBox()).y;
  release();
  await expect(line(page)).toBeVisible();
  await expect.poll(async () => Math.abs((await second.boundingBox()).y - before)).toBeLessThanOrEqual(1);

  await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), status: 'ready' } });
  });
  await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
  await expect(line(page)).toHaveCount(0);
  await expect.poll(async () => Math.abs((await second.boundingBox()).y - before)).toBeLessThanOrEqual(1);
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
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await expect(card(page)).toHaveCount(0);
    await expect(page.locator('.asked-box')).toHaveCount(0);
    expect(sent).toHaveLength(1);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-03-11', sender: { name: SECOND } });
    const history = (await openDetails(page)).locator('[data-key="history"]');
    await history.getByRole('button', { name: 'History' }).click();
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
    await turn(page, 'Previous question').click();
    await expect(button(page, SECOND)).toHaveAttribute('aria-pressed', 'true');
    await pastMoment(page);
    await button(page, FIRST).click();
    await expect(card(page)).toContainText('Question 2 of 2');
    expect(sent).toHaveLength(0);
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await expect(card(page)).toHaveCount(0);
    expect(sent).toHaveLength(1);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: FIRST } });
  });

  test('a press on the next question before it is painted answers nothing', async ({ page, samples }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, samples.certificate);
    const sent = patches(page);
    await pressUnseen(page, '11 March 2026', { answer: SECOND });
    await expect(card(page)).toContainText('Question 2 of 2');
    await expect(button(page, '11 March 2026')).toHaveAttribute('aria-pressed', 'false');
    expect(sent).toHaveLength(0);
  });

  test('a press on the question of a sheet before it is painted answers nothing', async ({ page, samples }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/#/doc/${samples.certificate}`);
    await expect(line(page)).toBeVisible();
    await pressUnseen(page, SECOND, { line: true });
    await expect(button(page, SECOND)).toHaveAttribute('aria-pressed', 'false');
    await expect(card(page)).toContainText('Question 1 of 2');
  });

  test('a press on a question that arrives, before it is painted, answers nothing', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.goto('/#/library');
    await pressUnseen(page, SECOND, { hash: `#/doc/${samples.certificate}` });
    await expect(button(page, SECOND)).toHaveAttribute('aria-pressed', 'false');
  });

  test('a save that fails keeps the answers, says why, and can be sent again', async ({ page, samples, expectError }) => {
    await open(page, samples.certificate);
    let failing = true;
    await page.route(`**/api/documents/${samples.certificate}`, (route) => (failing && route.request().method() === 'PATCH'
      ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
    expectError(500, `/api/documents/${samples.certificate}`);
    await button(page, SECOND).click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await expect(toast(page)).toContainText('The disk is full');
    await expect(card(page)).toContainText('Your answers are still here');
    await expect(button(page, '11 March 2026')).toHaveAttribute('aria-pressed', 'true');
    failing = false;
    await button(page, 'Save answers').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-03-11', sender: { name: SECOND } });
  });

  test('a picked answer whose save fails on a filed document is sent once', async ({ page, samples, expectError }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    expectError(500, `/api/documents/${samples.certificate}`);
    const sent = patches(page);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    let saves = 0;
    await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      if (++saves > 1) return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
      await held;
      return route.fallback();
    });
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    await button(page, SECOND).click();
    release();
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    await expect(button(page, 'Save answers')).toBeVisible();
    // A second send would have left by now.
    await page.waitForTimeout(500);
    expect(sent.filter((body) => body.sender)).toHaveLength(1);
  });

  test('a save that lands after the questions can no longer be asked is still saved', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    await page.route(`**/api/documents/${samples.certificate}/review`, (route) => route.fulfill({ json: { reason: 'Unreadable', doubts: [] } }));
    const releases = [];
    await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
      if (route.request().method() === 'PATCH') await new Promise((resolve) => { releases.push(resolve); });
      await route.fallback();
    });
    await page.getByRole('button', { name: 'Add person' }).click();
    const person = page.getByRole('combobox', { name: 'Find or add a person' });
    await person.fill('Robin Sample');
    await person.press('Enter');
    const note = page.getByRole('textbox', { name: 'Note' });
    await note.fill('In the hall drawer');
    await note.blur();
    await expect.poll(() => releases.length).toBe(1);
    releases[0]();
    await expect(card(page)).toHaveCount(0);
    await expect.poll(() => releases.length).toBe(2);
    releases[1]();
    await expect(page.locator('#savepill')).toContainText('Saved');
    await expect(toast(page)).not.toContainText('null', SOON);
  });

  test('answers that a save before them carried still show as Saved', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const release = await holdSave(page, samples.certificate);
    const note = page.getByRole('textbox', { name: 'Note' });
    await note.fill('In the hall drawer');
    await note.blur();
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    await button(page, SECOND).click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    release();
    await expect(card(page)).toHaveCount(0);
    await expect(page.locator('#savepill')).toContainText('Saved');
  });

  test('leaving while picked answers are on their way asks first', async ({ page, samples }) => {
    await open(page, samples.certificate);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route(`**/api/documents/${samples.certificate}`, async (route) => {
      if (route.request().method() === 'PATCH') await held;
      await route.fallback();
    });
    await button(page, SECOND).click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(page.getByRole('dialog')).toContainText('Your answer is still being saved. If that fails, it is lost.');
    release();
    await expect.poll(async () => (await read(page, samples.certificate)).status).toBe('ready');
  });

  test('it can be kept as it is', async ({ page, samples }) => {
    await open(page, samples.certificate);
    await button(page, 'Keep it as it is').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-11-03', sender: { name: FIRST } });
  });

  // Holds the next save on its way until it is let go.
  async function holdSave(page, id) {
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    let first = true;
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (first && route.request().method() === 'PATCH') { first = false; await held; }
      await route.fallback();
    });
    return release;
  }

  const someoneElse = async (page, id, data) => {
    const { origin } = new URL(page.url());
    expect((await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: origin }, data })).ok()).toBe(true);
  };

  // Names the people on a document from outside the page, which may not be open yet.
  const someoneElseAt = async (page, standin, id, names) => {
    const seen = { people: (await read(page, id)).people.map((p) => p.name) };
    const saved = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { people: names.map((name) => ({ name })), seen } });
    expect(saved.ok(), await saved.text()).toBe(true);
  };

  const typeAnswer = async (page, at, value) => {
    const asked = card(page).locator(`[data-q="${at}"]`);
    await asked.getByRole('button', { name: 'Someone else…' }).click();
    await asked.locator('input').fill(value);
  };

  test('the name lit by the arrow keys in an empty answer is what Enter files', async ({ page, samples }) => {
    await open(page, samples.certificate);
    await typeAnswer(page, 0, '');
    const box = card(page).locator('[data-q="0"] input');
    await expect(page.locator('#answers-sender [role=option]').first()).toBeAttached();
    await box.press('ArrowDown');
    const name = await page.getByRole('option', { selected: true }).textContent();
    await box.press('Enter');
    await expect(box).toHaveCount(0);
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await expect.poll(async () => (await read(page, samples.certificate)).sender.name).toBe(name);
  });

  test('names offered for an answer stay when the page is drawn again', async ({ page, samples }) => {
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    const box = card(page).locator('[data-q="0"] input');
    const offered = page.locator('#answers-sender [role=option]');
    await expect(offered.first()).toBeVisible();
    const names = await offered.allTextContents();
    await page.evaluate(async () => { (await window.appModule('document.js')).draw(); });
    await expect(offered.first()).toBeVisible();
    expect(await offered.allTextContents()).toEqual(names);
    await box.press('ArrowDown');
    await expect(page.getByRole('option', { selected: true })).toHaveText(names[0]);
  });

  test('part of a name typed as an answer is not filed until it is said which is meant', async ({ page, samples }) => {
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    // With the names under it, which stand above the button.
    await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toBeVisible();
    await button(page, 'File it').click();
    await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
    await pastMoment(page);
    await page.getByRole('option', { name: 'Globex Water', exact: true }).click();
    await expect(card(page).locator('input')).toHaveCount(0);
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await expect.poll(async () => (await read(page, samples.certificate)).sender.name).toBe('Globex Water');
  });

  test('the name chosen from the list for the last question is what is filed, not the part that was typed', async ({ page, samples }) => {
    await open(page, samples.certificate);
    if (phone(page)) await turn(page, 'Next question').click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await pastMoment(page);
    await typeAnswer(page, 0, 'Globex');
    await page.getByRole('option', { name: 'Globex Water', exact: true }).click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: 'Globex Water' }, date: '2026-03-11' });
  });

  test('part of a name typed for a question no longer on show is asked about before all is kept as it is', async ({ page, samples }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    await turn(page, 'Next question').click();
    await pastMoment(page);
    await button(page, 'Keep it as it is').click();
    await expect(card(page).getByRole('alert')).toContainText('“Globex” is part of “Globex Water”');
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
  });

  const namesUnanswered = async (page, standin, expectError) => {
    await page.route('**/api/values/**', (route) => route.abort());
    // One look-up for each time the box is drawn, and for each letter settled.
    for (let n = 0; n < 8; n++) expectError(0, `${standin.url}/api/values/`);
  };

  test('a name that could not be looked up is said not to be saved when the title files the document', async ({ page, standin, samples, expectError }) => {
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    await closeSheet(page);
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    await expect.poll(async () => (await read(page, samples.certificate)).title).toBe('Boiler papers');
    await openSheet(page);
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: FIRST } });
    // Asked again once names can be looked up.
    await page.unroute('**/api/values/**');
    await card(page).getByRole('button', { name: 'File it' }).click();
    await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
  });

  test('“Keep it as it is” says that a name it could not look up is not saved, and looks it up at the next press', async ({ page, standin, samples, expectError }) => {
    // A phone puts Keep away while a box is open.
    await page.setViewportSize({ width: 1280, height: 800 });
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    await button(page, 'Keep it as it is').click();
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
    await page.unroute('**/api/values/**');
    await pastMoment(page);
    await button(page, 'Keep it as it is').click();
    await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
    await expect(card(page).getByRole('alert')).toHaveCount(0);
  });

  for (const [how, press] of [['“File it”', (page) => card(page).getByRole('button', { name: 'File it' }).click()], ['Enter', (page) => card(page).locator('[data-q="0"] input').press('Enter')]]) {
    test(`${how} says that a name it could not look up is not saved, and adds none at the next press`, async ({ page, standin, samples, expectError }) => {
      await namesUnanswered(page, standin, expectError);
      // Names can be looked up again the moment it is said that they could not.
      await page.route('**/api/values/**', async (route) => (await card(page).getByRole('alert').count() ? route.continue() : route.abort()));
      await open(page, samples.certificate);
      await typeAnswer(page, 0, 'Globex');
      await press(page);
      await expect(card(page).getByRole('alert')).toContainText('Not saved');
      await pastMoment(page);
      await press(page);
      await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
      await expect(card(page).getByRole('alert')).toHaveCount(0);
      expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
    });
  }

  test('words typed on while a name is looked up again are not answered by a press made before them', async ({ page, standin, samples, expectError }) => {
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    if (phone(page)) await turn(page, 'Next question').click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await pastMoment(page);
    await typeAnswer(page, 0, 'Globex');
    const box = card(page).locator('[data-q="0"] input');
    await box.press('Enter');
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    await page.unroute('**/api/values/**');
    let answer;
    const slow = new Promise((resolve) => { answer = resolve; });
    await page.route('**/api/values/sender?q=Globex', async (route) => {
      await slow;
      await route.continue();
    });
    const again = page.waitForRequest('**/api/values/sender?q=Globex');
    await pastMoment(page);
    await box.press('Enter');
    await again;
    await box.pressSequentially(' W');
    await expect(page.getByRole('option', { name: 'Add “Globex W”', exact: true })).toBeVisible();
    answer();
    await expect(card(page).getByRole('alert')).toHaveCount(0);
    await expect(page.getByRole('option', { selected: true })).toHaveCount(0);
    await box.press('Enter');
    await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toHaveAttribute('aria-selected', 'true');
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
  });

  // Both presses in the page itself, where nothing comes between them. Each tells of itself as a first one, as
  // WebKit has it of a double tap.
  const pressTwice = (page, first, second) => page.evaluate(async (presses) => {
    for (const [what, name] of presses) {
      if (what === 'Enter') document.querySelector('.callout [data-q="0"] input').dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }));
      else [...document.querySelectorAll('.callout button')].find((b) => b.textContent === name).dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1 }));
      await new Promise((next) => setTimeout(next));
    }
  }, [first, second]);
  for (const [how, first, second] of [
    ['“File it” pressed twice at once', ['click', 'File it'], ['click', 'File it']],
    ['Enter pressed twice at once', ['Enter'], ['Enter']],
    // Which gives the keyboard to the box.
    ['Enter pressed twice at once on “Keep it as it is”', ['click', 'Keep it as it is'], ['Enter']],
  ]) {
    test(`${how} asks which name is meant and takes none, until it is pressed again`, async ({ page, samples }) => {
      // A phone puts Keep away while a box is open.
      if (how.includes('Keep')) await page.setViewportSize({ width: 1280, height: 800 });
      await open(page, samples.certificate);
      if (phone(page)) await turn(page, 'Next question').click();
      await pastMoment(page);
      await button(page, '11 March 2026').click();
      await pastMoment(page);
      await typeAnswer(page, 0, 'Globex');
      const name = page.getByRole('option', { name: 'Globex Water', exact: true });
      await expect(name).toBeVisible();
      await pressTwice(page, first, second);
      await expect(name).toHaveAttribute('aria-selected', 'true');
      await pastMoment(page);
      expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
      await page.keyboard.press('Enter');
      await expect.poll(async () => (await read(page, samples.certificate)).sender.name).toBe('Globex Water');
    });
  }

  test('an answer cancelled while “Keep it as it is” looks its name up again is not said to be unsaved', async ({ page, standin, samples, expectError }) => {
    // A phone puts Keep away while a box is open.
    await page.setViewportSize({ width: 1280, height: 800 });
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    await typeAnswer(page, 0, 'Globex');
    await button(page, 'Keep it as it is').click();
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    // Held in the page itself, which can then tell when the end of the look-up has been dealt with.
    await page.evaluate(() => {
      const ask = window.fetch;
      window.fetch = (url, ...rest) => (String(url).includes('/api/values/')
        ? new Promise((_, fail) => { window.failLookUp ??= () => fail(new TypeError('Failed to fetch')); })
        : ask(url, ...rest));
    });
    await pastMoment(page);
    await button(page, 'Keep it as it is').click();
    await page.waitForFunction(() => window.failLookUp);
    await button(page, 'Cancel').click();
    await expect(card(page).locator('input')).toHaveCount(0);
    await page.evaluate(() => new Promise((dealtWith) => { window.failLookUp(); setTimeout(dealtWith); }));
    await expect(card(page).getByRole('alert')).toHaveCount(0);
  });

  const middle = async (what) => {
    const { x, y, width, height } = await what.boundingBox();
    return [x + width / 2, y + height / 2];
  };
  // What opens does not count as seen until the page is painted, which waits here for the second press.
  const holdPaint = (page) => page.evaluate(() => {
    const { requestAnimationFrame: paint } = window;
    const held = [];
    window.requestAnimationFrame = (fn) => held.push(fn);
    window.paintAgain = () => {
      window.requestAnimationFrame = paint;
      held.forEach((fn) => paint(fn));
    };
  });
  for (const looked of ['found', 'not looked up']) {
    test(`a second press at once takes no name from the list that opens under it: the name ${looked}`, async ({ page, standin, samples, expectError, hasTouch }) => {
      if (looked !== 'found') await namesUnanswered(page, standin, expectError);
      await open(page, samples.certificate);
      if (phone(page)) await turn(page, 'Next question').click();
      await pastMoment(page);
      await button(page, '11 March 2026').click();
      await pastMoment(page);
      await typeAnswer(page, 0, 'Globex');
      const offered = page.getByRole('option', { name: looked === 'found' ? 'Globex Water' : 'Add “Globex”', exact: true });
      await expect(offered).toBeVisible();
      // As when a phone's keyboard is put away.
      await card(page).locator('[data-q="0"] input').blur();
      await expect(offered).toBeHidden();
      const at = await middle(button(page, 'File it'));
      const press = () => (hasTouch ? page.touchscreen.tap(...at) : page.mouse.click(...at));
      await holdPaint(page);
      await press();
      await expect(offered).toHaveAttribute('aria-selected', 'true');
      expect(await page.evaluate(([left, top]) => document.elementFromPoint(left, top).closest('[role=option]')?.textContent, at)).toBe(await offered.textContent());
      await press();
      await page.evaluate(() => window.paintAgain());
      await pastMoment(page);
      await expect(offered).toHaveAttribute('aria-selected', 'true');
      expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
    });
  }

  test('a second press at once on “Keep it as it is” changes no other answer that has moved under it', async ({ page, standin, samples, expectError }) => {
    // A phone puts Keep away while a box is open.
    await page.setViewportSize({ width: 1440, height: 900 });
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await pastMoment(page);
    await typeAnswer(page, 0, 'Globex');
    const offered = page.getByRole('option', { name: 'Add “Globex”', exact: true });
    await expect(offered).toBeVisible();
    await card(page).locator('[data-q="0"] input').blur();
    await expect(offered).toBeHidden();
    const at = await middle(button(page, 'Keep it as it is'));
    await holdPaint(page);
    await page.mouse.click(...at);
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    expect(await page.evaluate(([left, top]) => document.elementFromPoint(left, top).closest('.callout button')?.textContent, at)).toBe('No date');
    await page.mouse.click(...at);
    await page.evaluate(() => window.paintAgain());
    await pastMoment(page);
    await expect(button(page, '11 March 2026')).toHaveAttribute('aria-pressed', 'true');
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', sender: { name: FIRST } });
  });

  test('Cancel takes back that a name could not be looked up, with another question answered', async ({ page, standin, samples, expectError }) => {
    await namesUnanswered(page, standin, expectError);
    await open(page, samples.certificate);
    if (phone(page)) await turn(page, 'Next question').click();
    await pastMoment(page);
    await button(page, '11 March 2026').click();
    await pastMoment(page);
    await typeAnswer(page, 0, 'Globex');
    await button(page, 'File it').click();
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    await button(page, 'Cancel').click();
    await expect(card(page).locator('input')).toHaveCount(0);
    await expect(card(page).getByRole('alert')).toHaveCount(0);
  });

  for (const [how, ask] of [['a click', (box) => box.click()], ['an arrow key', (box) => box.press('ArrowDown')]]) {
    test(`${how} brings the names back to an answer box the page was drawn again under`, async ({ page, samples }) => {
      await open(page, samples.certificate);
      await typeAnswer(page, 0, 'Globex');
      const box = card(page).locator('[data-q="0"] input');
      await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toBeVisible();
      await box.blur();
      await page.evaluate(async () => (await window.appModule('document.js')).draw());
      await ask(box);
      await expect(page.getByRole('option', { name: 'Globex Water', exact: true })).toBeVisible();
    });
  }

  for (const [said, name] of [['Globex Water', 'Globex Water'], ['Add “Globex”', 'Globex']]) {
    test(`part of a name typed as an answer stays there, asked about, when the title files the document: ${said}`, async ({ page, samples }) => {
      await open(page, samples.certificate);
      await typeAnswer(page, 0, 'Globex');
      await closeSheet(page);
      const title = page.getByRole('textbox', { name: 'Title' });
      await title.fill('Boiler papers');
      await title.press('Enter');
      await expect.poll(async () => (await read(page, samples.certificate)).title).toBe('Boiler papers');
      expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: FIRST } });
      await openSheet(page);
      await expect(card(page).getByRole('alert')).toHaveText(/^Not saved: “Globex” is part of “Globex Water”\. Which is it\?/);
      await expect(card(page).locator('[data-q="0"] input')).toHaveValue('Globex');
      await card(page).getByRole('alert').getByRole('button', { name: said, exact: true }).click();
      await expect.poll(async () => (await read(page, samples.certificate)).sender.name).toBe(name);
      await expect(card(page)).toHaveCount(0);
    });
  }

  for (const when of ['before', 'after']) {
    test(`an answer pressed out of the title’s box is saved where the title files the document ${when} the press ends`, async ({ page, samples }) => {
      // Low enough that the details beside the paper scroll.
      if (!phone(page)) await page.setViewportSize({ width: 1280, height: 680 });
      await open(page, samples.certificate);
      const release = await holdSave(page, samples.certificate);
      await button(page, SECOND).click();
      await pastMoment(page);
      await page.getByRole('textbox', { name: 'Title' }).fill('Boiler papers');
      const box = await button(page, '11 March 2026').boundingBox();
      await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
      if (when === 'before') release();
      await page.mouse.down();
      if (when === 'before') {
        await expect(page.locator('#savepill')).toContainText('Saved');
        expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-11-03' });
      }
      await page.mouse.up();
      release();
      await expect(card(page)).toHaveCount(0);
      await expect(toast(page)).toContainText('Filed under 11 March 2026');
      expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', title: 'Boiler papers', date: '2026-03-11', sender: { name: SECOND } });
    });
  }

  test('a save in the details takes a picked person along', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.route(`**/api/documents/${samples.certificate}/review`, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const who = { field: 'person', why: 'It may be about someone else', guess: null, people: [], others: [{ value: 'Sam Example' }] };
      await route.fulfill({ response, json: { ...json, doubts: [who, ...json.doubts] } });
    });
    await page.goto(`/#/doc/${samples.certificate}`);
    await expect(button(page, 'Sam Example')).toBeVisible();
    await pastMoment(page);
    await button(page, 'Sam Example').click();
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    await expect.poll(async () => (await read(page, samples.certificate)).title).toBe('Boiler papers');
    expect((await read(page, samples.certificate)).people.map((p) => p.name)).toEqual(['Sam Example']);
  });

  test('a save in the details takes along an answer naming who is already there', async ({ page, standin, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const id = samples.certificate;
    await someoneElseAt(page, standin, id, ['Alex Example']);
    await page.route(`**/api/documents/${id}/review`, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const who = { field: 'person', why: 'It may be about someone else', guess: null, people: [{ value: 'Alex Example' }], others: [] };
      await route.fulfill({ response, json: { ...json, doubts: [who, ...json.doubts] } });
    });
    await page.goto(`/#/doc/${id}`);
    await expect(button(page, 'Alex Example')).toBeVisible();
    await pastMoment(page);
    await button(page, 'Alex Example').click();
    const sent = page.waitForRequest((r) => r.method() === 'PATCH');
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    expect((await sent).postDataJSON()).toMatchObject({ people: [{ name: 'Alex Example' }], seen: { people: ['Alex Example'] } });
  });

  test('a person added in the details is not replaced by the one picked before', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await page.route(`**/api/documents/${samples.certificate}/review`, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const who = { field: 'person', why: 'It may be about someone else', guess: null, people: [], others: [{ value: 'Sam Example' }] };
      await route.fulfill({ response, json: { ...json, doubts: [who, ...json.doubts] } });
    });
    await page.goto(`/#/doc/${samples.certificate}`);
    await expect(button(page, 'Sam Example')).toBeVisible();
    await pastMoment(page);
    await button(page, 'Sam Example').click();
    await page.getByRole('button', { name: 'Add person' }).click();
    const box = page.getByRole('combobox', { name: 'Find or add a person' });
    await box.fill('Robin Sample');
    await box.press('Enter');
    await expect(page.getByRole('button', { name: 'Remove person Robin Sample' })).toBeVisible();
    await button(page, 'Keep it as it is').click();
    await expect(card(page)).toHaveCount(0);
    expect((await read(page, samples.certificate)).people.map((p) => p.name)).toContain('Robin Sample');
  });

  test('keeping it as it is waits for a save of the details before it, and takes the picked answer along', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const release = await holdSave(page, samples.certificate);
    await button(page, SECOND).click();
    await pastMoment(page);
    await page.getByRole('button', { name: 'Add person' }).click();
    await page.getByRole('combobox', { name: 'Find or add a person' }).fill('Robin Sample');
    await button(page, 'Keep it as it is').click();
    release();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', people: expect.arrayContaining([expect.objectContaining({ name: 'Robin Sample' })]), sender: { name: SECOND }, date: '2026-11-03' });
  });

  test('keeping it as it is files the answer still in its box, over the one picked before', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const release = await holdSave(page, samples.certificate);
    await button(page, SECOND).click();
    await typeAnswer(page, 0, 'Somebody New');
    await button(page, 'Keep it as it is').click();
    release();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: 'Somebody New' }, date: '2026-11-03' });
  });

  test('a typed answer that is refused stays in its box with the reason, and nothing is filed', async ({ page, samples, expectError }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    expectError(400, `/api/documents/${samples.certificate}`);
    const asked = card(page).locator('[data-q="1"]');
    await asked.getByRole('button', { name: 'Another date…' }).click();
    await asked.locator('input').fill('2090-01-01');
    await button(page, 'Keep it as it is').click();
    await expect(card(page).getByRole('alert')).toContainText('Not saved');
    await expect(asked.locator('input')).toHaveValue('2090-01-01');
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'needs', date: '2026-11-03' });
  });

  test('a title saved while an answer is in its box files that answer with it', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const release = await holdSave(page, samples.certificate);
    await typeAnswer(page, 0, 'Somebody New');
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    release();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', title: 'Boiler papers', sender: { name: 'Somebody New' } });
  });

  test('an answer typed while the title files the document can still be given', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const release = await holdSave(page, samples.certificate);
    const title = page.getByRole('textbox', { name: 'Title' });
    await title.fill('Boiler papers');
    await title.press('Enter');
    await typeAnswer(page, 0, 'Somebody New');
    release();
    await expect.poll(async () => (await read(page, samples.certificate)).status).toBe('ready');
    await expect(page.locator('#savepill')).toContainText('Saved');
    await button(page, 'File it').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: 'Somebody New' } });
  });

  test('an answer to what someone else has changed meanwhile is not saved over it, and stays to be given again', async ({ page, samples, expectError }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    expectError(409, `/api/documents/${samples.certificate}`);
    await button(page, SECOND).click();
    await pastMoment(page);
    await someoneElse(page, samples.certificate, { sender: { name: 'Third Party' } });
    await button(page, '11 March 2026').click();
    await expect(card(page).getByRole('alert')).toContainText('changed meanwhile');
    await expect(card(page).locator('[data-q="0"] input')).toHaveValue(SECOND);
    expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: 'Third Party' }, date: '2026-11-03' });
    await button(page, 'File it').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: SECOND } });
  });

  // The answer "Alex Example and Sam Example" is two names, which a box of one line would run into one.
  for (const [how, change, now] of [
    ['another person added', (ids) => ({ people: [...ids, 'Robin Sample'] }), 'Alex Example, Robin Sample and Sam Example'],
    ['one of them renamed', null, 'Alex Example and Toni Sample'],
  ]) {
    test(`an answer naming several people, refused over ${how}, is told of and not put in a box`, async ({ page, standin, samples, expectError }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      const id = samples.certificate;
      await someoneElseAt(page, standin, id, ['Alex Example', 'Sam Example']);
      await page.route(`**/api/documents/${id}/review`, async (route) => {
        const response = await route.fetch();
        const who = { field: 'person', why: 'Two owners sign it', guess: null, people: [{ value: 'Alex Example' }, { value: 'Sam Example' }], others: [] };
        await route.fulfill({ response, json: { ...await response.json(), doubts: [who] } });
      });
      await page.goto(`/#/doc/${id}`);
      await expect(button(page, 'Alex Example and Sam Example')).toBeVisible();
      await pastMoment(page);
      expectError(409, `/api/documents/${id}`);
      const { people } = await read(page, id);
      if (change) await someoneElseAt(page, standin, id, change(people.map((p) => p.name)).people);
      else {
        const sam = people.find((p) => p.name === 'Sam Example');
        const renamed = await page.request.post(`/api/taxonomy/person/${sam.id}/rename`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { name: 'Toni Sample' } });
        expect(renamed.ok(), await renamed.text()).toBe(true);
      }
      await button(page, 'Alex Example and Sam Example').click();
      await expect(toast(page)).toContainText('Your answer was “Alex Example and Sam Example”.');
      await expect(button(page, now)).toBeVisible();
      await expect(card(page).locator('input')).toHaveCount(0);
      await expect(card(page).getByRole('alert')).toHaveCount(0);
      expect((await read(page, id)).status).toBe('needs');
    });
  }

  test('an answer refused over someone else’s change turns a phone to its question', async ({ page, samples, expectError }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await open(page, samples.certificate);
    expectError(409, `/api/documents/${samples.certificate}`);
    await typeAnswer(page, 0, 'Somebody New');
    await button(page, 'File it').click();
    await expect(card(page)).toContainText('Question 2 of 2');
    await pastMoment(page);
    await someoneElse(page, samples.certificate, { sender: { name: 'Third Party' } });
    await button(page, '11 March 2026').click();
    await expect(card(page).getByRole('alert')).toContainText('changed meanwhile');
    await expect(card(page).locator('[data-q="0"] input')).toHaveValue('Somebody New');
  });

  for (const [how, picked] of [['an answer', true], ['keeping it as it is', false]]) {
    test(`${how} that is refused over someone else’s change does not say Saved`, async ({ page, samples, expectError }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      await open(page, samples.certificate);
      expectError(409, `/api/documents/${samples.certificate}`);
      if (picked) await button(page, SECOND).click();
      await pastMoment(page);
      await someoneElse(page, samples.certificate, { sender: { name: 'Third Party' } });
      await button(page, picked ? '11 March 2026' : 'Keep it as it is').click();
      await expect(picked ? card(page).getByRole('alert') : toast(page)).toContainText(picked ? 'changed meanwhile' : 'already sorted out');
      await expect(page.locator('#savepill')).toBeEmpty();
    });
  }

  test('an answer dropped on a document someone else has filed leaves no card behind', async ({ page, standin, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    const id = samples.certificate;
    await someoneElseAt(page, standin, id, ['Alex Example', 'Sam Example']);
    await page.route(`**/api/documents/${id}/review`, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const who = { field: 'person', why: 'Two owners sign it', guess: null, people: [{ value: 'Alex Example' }, { value: 'Sam Example' }], others: [] };
      await route.fulfill({ response, json: { ...json, doubts: [who, ...json.doubts] } });
    });
    await page.goto(`/#/doc/${id}`);
    await expect(button(page, 'Alex Example and Sam Example')).toBeVisible();
    await pastMoment(page);
    await button(page, 'Alex Example and Sam Example').click();
    await someoneElseAt(page, standin, id, ['Robin Sample']);
    await someoneElse(page, id, { confirm: true });
    await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
    await expect(toast(page)).toContainText('Your answer was “Alex Example and Sam Example”.');
    await expect(card(page)).toHaveCount(0);
  });

  // Put back in its box and filed, a name that has left the document would be made anew.
  for (const [how, field, name] of [['a person taken off', 'person', 'Sam Example'], ['a sender renamed', 'sender', FIRST]]) {
    test(`an answer naming ${how} meanwhile is dropped and said, and its question stays`, async ({ page, standin, samples }) => {
      await page.setViewportSize({ width: 1280, height: 800 });
      const id = samples.certificate;
      await someoneElseAt(page, standin, id, ['Alex Example', 'Sam Example']);
      await page.route(`**/api/documents/${id}/review`, async (route) => {
        const response = await route.fetch();
        const json = await response.json();
        const who = { field: 'person', why: 'It may be about one of them', guess: null, people: [], others: [{ value: 'Sam Example' }] };
        await route.fulfill({ response, json: { ...json, doubts: [...json.doubts, who] } });
      });
      await open(page, id);
      const sent = patches(page);
      await button(page, name).click();
      if (field === 'person') await someoneElseAt(page, standin, id, ['Alex Example']);
      else {
        const { sender } = await read(page, id);
        const renamed = await page.request.post(`/api/taxonomy/sender/${sender.id}/rename`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { name: 'Toni Sample' } });
        expect(renamed.ok(), await renamed.text()).toBe(true);
      }
      await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
      await expect(toast(page)).toContainText(`“${name}” is no longer on this document, so your answer was dropped.`);
      await expect(card(page).getByRole('group')).toHaveCount(3);
      await expect(card(page).locator('input')).toHaveCount(0);
      await expect(card(page).locator('[aria-pressed="true"]')).toHaveCount(0);
      await expect(card(page).getByRole('alert')).toHaveCount(0);
      expect(sent).toEqual([]);
    });
  }

  test('an answer picked on a document someone else has filed waits to be saved or discarded', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const sent = patches(page);
    await button(page, SECOND).click();
    await someoneElse(page, samples.certificate, { confirm: true });
    await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
    await expect(card(page).getByRole('alert')).toContainText('changed meanwhile');
    await expect(button(page, SECOND)).toHaveAttribute('aria-pressed', 'true');
    expect(sent).toEqual([]);
    await button(page, 'Discard').click();
    await expect(card(page)).toHaveCount(0);
    expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', sender: { name: FIRST } });
  });

  test('no letter typed as the box for another answer opens is lost', async ({ page, samples }) => {
    await open(page, samples.certificate);
    // From the first moment on, and with the browser free to finish the box after each: no key press comes so soon.
    const typed = await button(page, 'Someone else…').evaluate(async (press) => {
      press.click();
      for (const letter of 'Somebody') {
        document.execCommand('insertText', false, letter);
        await new Promise((done) => setTimeout(done));
      }
      return document.activeElement.value;
    });
    expect(typed).toBe('Somebody');
  });

  test('an answer still being typed does not go out with a save of the title that waited its turn', async ({ page, samples }) => {
    await page.setViewportSize({ width: 1280, height: 800 });
    await open(page, samples.certificate);
    const sent = patches(page);
    const release = await holdSave(page, samples.certificate);
    const note = page.getByRole('textbox', { name: 'Note' });
    await note.fill('In the hall drawer');
    await note.blur();
    await page.getByRole('textbox', { name: 'Title' }).fill('Boiler papers');
    await button(page, 'Someone else…').click();
    const input = card(page).locator('[data-q="0"] input');
    await input.pressSequentially('Somebo');
    release();
    await expect.poll(async () => (await read(page, samples.certificate)).title).toBe('Boiler papers');
    await expect(page.locator('#savepill')).toContainText('Saved');
    await input.pressSequentially('dy New');
    await button(page, 'File it').click();
    await expect(card(page)).toHaveCount(0);
    expect(sent.map((body) => body.sender?.name).filter(Boolean)).toEqual(['Somebody New']);
    expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: 'Somebody New' } });
  });

  for (const [where, size] of [['a narrow window', { width: 390, height: 844 }], ['a wide window', { width: 1280, height: 800 }]]) {
    test.describe(`on ${where}`, () => {
      const next = async (page) => {
        if (!phone(page)) return;
        await turn(page, 'Next question').click();
        await pastMoment(page);
      };
      const settle = async (page, id) => {
        await page.setViewportSize(size);
        await open(page, id);
        return patches(page);
      };
      const byHand = async (page, row, name) => {
        await closeSheet(page);
        const panel = await openDetails(page);
        await panel.getByRole('button', { name: row }).click();
        const input = panel.getByRole('combobox');
        await input.fill(name);
        await input.press('Enter');
      };

      test('keeping it as it is sends the answers already picked with it', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await pastMoment(page);
        await button(page, 'Keep it as it is').click();
        await expect(card(page)).toHaveCount(0);
        expect(sent).toEqual([expect.objectContaining({ confirm: true, sender: { name: SECOND }, seen: expect.objectContaining({ sender: FIRST, date: '2026-11-03' }) })]);
        expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-11-03', sender: { name: SECOND } });
      });

      test('a save in the details that settles the document takes the picked answers with it', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await closeSheet(page);
        const panel = await openDetails(page);
        const note = panel.getByRole('textbox', { name: 'Note' });
        await note.fill('In the hall drawer');
        await note.blur();
        await expect.poll(async () => (await read(page, samples.certificate)).note).toBe('In the hall drawer');
        expect(sent).toEqual([{ note: 'In the hall drawer' }]);
        await byHand(page, /^Type:/, 'Boiler record');
        await expect.poll(async () => (await read(page, samples.certificate)).status).toBe('ready');
        expect(sent).toHaveLength(2);
        expect(sent[1]).toMatchObject({ type: { name: 'Boiler record' }, sender: { name: SECOND }, seen: { sender: FIRST } });
        expect(await read(page, samples.certificate)).toMatchObject({ type: { name: 'Boiler record' }, sender: { name: SECOND }, date: '2026-11-03' });
      });

      test('a value set by hand in the details wins over the answer picked for it', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await byHand(page, /^Sender:/, 'Written By Hand');
        await expect.poll(async () => (await read(page, samples.certificate)).status).toBe('ready');
        expect(sent).toEqual([{ sender: { name: 'Written By Hand' } }]);
        expect(await read(page, samples.certificate)).toMatchObject({ sender: { name: 'Written By Hand' } });
      });

      test('a title corrected only in its capitals files the document with the picked answer too', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await closeSheet(page);
        const title = page.getByRole('textbox', { name: 'Title' });
        const loud = (await title.inputValue()).toUpperCase();
        await title.fill(loud);
        await title.press('Enter');
        await expect.poll(async () => (await read(page, samples.certificate)).status).toBe('ready');
        expect(sent).toEqual([expect.objectContaining({ title: loud, sender: { name: SECOND } })]);
      });

      test('a box opened out of the title’s box is still there to type in once the title has filed the document', async ({ page, samples }) => {
        await settle(page, samples.certificate);
        const release = await holdSave(page, samples.certificate);
        await closeSheet(page);
        await page.getByRole('textbox', { name: 'Title' }).fill('Boiler papers');
        await openSheet(page);
        await button(page, 'Someone else…').click();
        release();
        await expect(page.locator('#savepill')).toContainText('Saved');
        const input = card(page).locator('[data-q="0"] input');
        await input.pressSequentially('Somebody New');
        await expect(input).toHaveValue('Somebody New');
        await button(page, 'File it').click();
        await expect(card(page)).toHaveCount(0);
        expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', title: 'Boiler papers', sender: { name: 'Somebody New' } });
      });

      test('leaving with an answer picked asks first', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await page.evaluate(() => { location.hash = '#/library'; });
        const asked = page.getByRole('dialog');
        await expect(asked).toContainText('What you typed is not saved. If you leave, it is lost.');
        await asked.getByRole('button', { name: 'Keep editing' }).click();
        await expect(phone(page) ? line(page) : card(page)).toBeAttached();
        expect(sent).toEqual([]);
      });

      test('once a cancelled correction leaves nothing to answer, the answers can be saved', async ({ page, samples }) => {
        const sent = await settle(page, samples.certificate);
        await button(page, SECOND).click();
        await pastMoment(page);
        if (phone(page)) {
          await turn(page, 'Previous question').click();
          await pastMoment(page);
        }
        await card(page).locator('[data-q="0"]').getByRole('button', { name: 'Someone else…' }).click();
        await card(page).getByRole('textbox').or(card(page).getByRole('combobox')).fill('Somebody New');
        await next(page);
        await button(page, '11 March 2026').click();
        if (phone(page)) {
          await turn(page, 'Previous question').click();
          await pastMoment(page);
        }
        expect(sent).toEqual([]);
        await button(page, 'Cancel').click();
        await button(page, 'Save answers').click();
        await expect(card(page)).toHaveCount(0);
        expect(sent).toEqual([expect.objectContaining({ confirm: true, sender: { name: SECOND }, date: '2026-03-11' })]);
        expect(await read(page, samples.certificate)).toMatchObject({ status: 'ready', date: '2026-03-11', sender: { name: SECOND } });
      });
    });
  }
});
