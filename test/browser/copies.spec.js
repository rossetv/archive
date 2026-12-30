// Which of two scans to keep: the question in the pile and larger, and what each answer does.
const { request } = require('@playwright/test');
const { test, expect } = require('./support/fixtures');
const { bar } = require('./support/pile');
const { pastMoment, ready } = require('./support/helpers');
const { answerPath, answers, asking, asks, button, open, pair, scan, toast, waiting, writes } = require('./support/copies');

test.use({ standinFlags: ['-copies'] });
test.describe.configure({ mode: 'parallel' });

// A paper being read again may have a message of its own right after another, so every one said from here on is noted.
async function noting(page) {
  await page.evaluate(() => {
    window.told = [];
    new MutationObserver(() => window.told.push(document.querySelector('.toasts').textContent))
      .observe(document.querySelector('.toasts'), { subtree: true, childList: true, characterData: true });
  });
  return () => page.evaluate(() => window.told);
}

// What a test answers is gone for the next, so it has an Archive of its own.
test.describe('answering', () => {
  test.use({ ownStandin: true });

  const CASES = [
    { answer: 'new', name: 'Keep the new scan', said: /^New scan kept\. The old one is in the Trash until \d+ \w+/ },
    { answer: 'old', name: 'Keep the old scan', said: /^Old scan kept\. The new one is in the Trash until \d+ \w+/ },
    { answer: 'both', name: 'Keep both', said: /^Both scans kept\. Archive won’t ask about these two again/ },
  ];

  for (const { name, said } of CASES) {
    test(`"${name}" is told, and its Undo brings the same question back with the same suggestion`, async ({ page }) => {
      await page.goto('/#/activity');
      await open(page, 'window');
      const sent = writes(page);
      await button(bar(page), name).click();
      await expect(toast(page)).toContainText(said);
      await expect.poll(async () => (await waiting(page)).some((d) => d.file === 'window-scan.pdf' && d.cause === 'copy')).toBe(false);

      const told = await noting(page);
      await toast(page).getByRole('button', { name: 'Undo' }).click();
      await asks(page);
      await expect(bar(page)).toContainText(`Taken back, so it waits again. You had answered “${name}”.`);
      await expect(answers(page).first()).toHaveAttribute('data-answer', 'new');
      await expect(answers(page).first()).toHaveAttribute('data-main', 'true');
      await expect.poll(async () => (await told()).some((t) => t.includes('Undone'))).toBe(true);
      // One press each way: the answer, then the one Undo that takes all of it back.
      expect(sent.filter((s) => s.includes('/undo'))).toHaveLength(1);
      expect(sent.filter((s) => s.includes('/answer'))).toHaveLength(1);
    });
  }

  test('on a phone the message after an answer lies over neither the switch nor the answers', async ({ page, isMobile }) => {
    test.skip(!isMobile, 'a laptop shows both scans, and no switch');
    await page.goto('/#/activity');
    await open(page, 'window');
    await button(bar(page), 'Keep the new scan').click();
    await expect(toast(page)).toContainText('New scan kept');
    await asks(page);
    // Pointed at, the message stays while the rest is tried.
    await page.locator('.toast').hover();
    const under = page.getByRole('group', { name: 'Which scan is on show' }).getByRole('button').or(answers(page));
    await expect(under).toHaveCount(5);
    // Each takes a tap as it lies there: nothing is over its middle.
    for (const one of await under.all()) await one.click({ trial: true, timeout: 2000 });
  });

  test('an answered paper looked back at says what was done, and undoes it', async ({ page }) => {
    await page.goto('/#/activity');
    await open(page, 'window');
    await button(bar(page), 'Keep the new scan').click();
    await expect(toast(page)).toContainText('New scan kept');
    await page.locator('.rv-pip', { has: page.locator('.tick') }).click();
    await expect(bar(page).getByRole('heading')).toHaveText('New scan kept');
    await expect(bar(page)).toContainText(/The old one is in the Trash until \d+ \w+\./);
    await expect(bar(page)).not.toContainText('What was typed');

    await button(bar(page), 'Undo').click();
    await asks(page);
  });

  test('what was typed and could not go over is told of, in the message and looked back at', async ({ page }) => {
    await page.route('**/api/copies/*/answer', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), left: true } });
    });
    await page.goto('/#/activity');
    await open(page, 'window');
    await button(bar(page), 'Keep the old scan').click();
    await expect(toast(page)).toContainText(/until \d+ \w+\. What was typed or chosen on it went with it\./);
    await page.locator('.rv-pip', { has: page.locator('.tick') }).click();
    await expect(bar(page)).toContainText('What was typed or chosen on it went with it.');
  });

  test('an answer whose reply is lost is found to have arrived', async ({ page, expectError }) => {
    await page.route('**/api/copies/*/answer', async (route) => {
      await route.fetch();
      await route.abort();
    });
    await page.goto('/#/activity');
    expectError(0, await answerPath(page, await open(page, 'window')));
    await button(bar(page), 'Keep the new scan').click();
    await expect(toast(page)).toContainText('New scan kept');
    await expect.poll(async () => (await waiting(page)).some((d) => d.file === 'window-scan.pdf' && d.cause === 'copy')).toBe(false);
  });

  test('where the question has gone meanwhile, the answer is not saved and the pile moves on', async ({ page, standin, expectError }) => {
    await page.goto('/#/activity');
    const id = await open(page, 'window');
    expectError(409, await answerPath(page, id));
    // A paper in the Trash has no review to read.
    expectError(404, `/api/documents/${id}/review`);
    const trashed = await page.request.post(`/api/documents/${id}/trash`, { headers: { 'X-Archive': '1', Origin: standin.url } });
    expect(trashed.ok()).toBe(true);
    await button(bar(page), 'Keep the new scan').click();
    await expect(bar(page).getByRole('heading')).toHaveText('This one is already sorted out');
  });
});

test('a paper with only the old scan signed is warned of, and the old one comes first', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'back-door');
  await expect(bar(page)).toContainText('Only the old scan is signed');
  await expect(bar(page)).toContainText('You already have this paper. The new scan is sharper, but Archive suggests the old one.');
  await expect(answers(page)).toHaveText(['Keep the old scan', 'Keep the new scan', 'Keep both']);
  await expect(answers(page).first()).toHaveAttribute('data-main', 'true');
  await expect(scan(page, 'old')).toContainText('Suggested');
  await expect(scan(page, 'new')).not.toContainText('Suggested');
});

test('each scan having something the other lacks suggests keeping both', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'conservatory');
  await expect(bar(page)).toContainText('Each scan has something the other lacks, so Archive suggests both.');
  await expect(bar(page)).toContainText('Only the old scan is signed');
  await expect(bar(page)).toContainText('Only the new scan is stamped.');
  await expect(answers(page).first()).toHaveText('Keep both');
  for (const side of ['new', 'old']) await expect(scan(page, side)).toContainText('Suggested');
});

test('a number that differs suggests keeping both, with no warning', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'skylight');
  await expect(bar(page)).toContainText('The two look alike, but Archive can’t tell whether a number differs, so it suggests both.');
  await expect(answers(page).first()).toHaveText('Keep both');
  await expect(bar(page).locator('.callout')).toHaveCount(0);
});

test('where a number may differ, a signature on one scan only is still warned of', async ({ page }) => {
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    if (json.copy) Object.assign(json.copy.look, { numbers: 'real', suggest: 'both' });
    await route.fulfill({ response, json });
  });
  await page.goto('/#/activity');
  await open(page, 'back-door');
  await expect(bar(page)).toContainText('so it suggests both.');
  await expect(bar(page)).toContainText('Only the old scan is signed');
});

test('two scans that were both filed already are said to be had twice', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'gutter');
  await expect(bar(page)).toContainText('You have this paper twice.');
});

test('without a suggestion nothing is marked as one, and Enter answers nothing', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'porch');
  await expect(bar(page)).toContainText('The AI isn’t available, so there is no suggestion.');
  await expect(bar(page).locator('[data-main], .btn.primary')).toHaveCount(0);
  await expect(pair(page).locator('.rv-best, .rv-mark')).toHaveCount(0);
  const sent = writes(page);
  await page.keyboard.press('Enter');
  // A press that comes after it: by then the Enter has been taken.
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).not.toContainText('there is no suggestion');
  expect(sent).toEqual([]);
});

test('skipping and closing leave the question waiting', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'window');
  const sent = writes(page);
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('Back door guarantee');
  await button(page.getByRole('dialog', { name: 'Papers that need you' }), 'Close').click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(sent).toEqual([]);
  await page.reload();
  await asks(page);
  await expect(bar(page)).toContainText('Window guarantee');
});

test('on the desk both papers lie above the card, which asks without the table', async ({ page }) => {
  await page.goto('/#/activity');
  await asks(page);
  await ready(page);
  await expect(page.getByRole('button', { name: 'See both larger' })).toBeVisible();
  for (const side of ['new', 'old']) await expect(scan(page, side).getByRole('img')).toBeVisible();
  await expect(page.locator('.rv-versus')).toBeHidden();
  await expect(bar(page).getByText('Either way your title')).toBeHidden();
});

test('the next question comes up from its top, however far the one before was scrolled', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a laptop keeps the answers in sight');
  await page.setViewportSize({ width: 390, height: 664 });
  await page.goto('/#/activity');
  await open(page, 'window');
  await button(bar(page), 'Details').click();
  await bar(page).locator('.rv-versus').scrollIntoViewIfNeeded();
  await expect(bar(page).getByRole('heading')).not.toBeInViewport();
  await button(bar(page), 'Skip').click();
  await expect(bar(page)).toContainText('Only the old scan is signed');
  await expect(bar(page).getByRole('heading')).toBeInViewport();
});

test('both pages start at the same height, however long their captions', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone shows one scan');
  // Both as if filed on the same day, so that each caption carries its time.
  await page.route('**/api/documents/*/review', async (route) => {
    const response = await route.fetch();
    const json = await response.json();
    if (json.copy) for (const [side, time] of [['new', '18:21'], ['old', '18:20']]) Object.assign(json.copy[side], { added_at: `2024-03-16T${time}:00Z`, filed: true });
    await route.fulfill({ response, json });
  });
  await page.goto('/#/activity');
  // The old scan is the suggested one here, so its caption is the longest.
  await open(page, 'back-door');
  await expect(scan(page, 'old')).toContainText('Here since 16 March 2024, ');
  const heights = async () => new Set(await page.locator('.rv-view').evaluateAll((views) => views.map((v) => Math.round(v.getBoundingClientRect().y)))).size;
  await expect.poll(heights).toBe(1);
  await page.setViewportSize({ width: 1366, height: 657 });
  await expect.poll(heights).toBe(1);
});

test('in a narrow window a keyboard can still look closer', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a finger taps');
  await page.setViewportSize({ width: 800, height: 800 });
  await page.goto('/#/activity');
  await open(page, 'window');
  await button(page, 'Larger').press('Enter');
  await expect(pair(page)).toHaveClass(/closer/);
});

test('several pages turn together, and the scan that has no more says so', async ({ page }) => {
  await page.goto('/#/activity');
  await open(page, 'lessons');
  const label = page.locator('.rv-turn span');
  await expect(label).toHaveText('Page 1 of 3');
  await expect(button(page, 'Previous page')).toBeDisabled();
  await button(page, 'Next page').click();
  await button(page, 'Next page').click();
  await expect(label).toHaveText('Page 3 of 3');
  await expect(scan(page, 'old')).toContainText('The old scan ends at page 2');
  await expect(button(page, 'Next page')).toBeDisabled();
});

// Where on the page the middle of each scan's view is, as a share of the page.
const places = (page) => page.locator('.rv-view').evaluateAll((views) => views.map((view) => {
  const [v, p] = [view, view.firstElementChild].map((el) => el.getBoundingClientRect());
  return [(v.left + v.width / 2 - p.left) / p.width, (v.top + v.height / 2 - p.top) / p.height].map((n) => Math.round(n * 20) / 20);
}));

test('a press on a page looks closer at the same place on both, and a drag moves both', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a finger taps and switches');
  await page.goto('/#/activity');
  await open(page, 'window');
  const view = scan(page, 'new').locator('.rv-view');
  // Until its picture is there a page has the paper's usual shape, and then takes the picture's own.
  await expect(view.locator('.rv-page')).not.toHaveClass(/loading/);
  const box = await view.boundingBox();
  await page.mouse.click(box.x + box.width * 0.3, box.y + box.height * 0.4);
  await expect(page.locator('.rv-zoom > span')).toHaveText('300%');
  const sheet = view.locator('.rv-page');
  const from = await sheet.boundingBox();
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2 - 200, box.y + box.height / 2 - 40, { steps: 8 });
  await page.mouse.up();
  // The page goes all the way the mouse went: the browser starts no drag of the picture's own.
  const to = await sheet.boundingBox();
  expect(to.x - from.x).toBeCloseTo(-200, -1);
  expect(to.y - from.y).toBeCloseTo(-40, -1);
  const [a, b] = await places(page);
  expect(a).toEqual(b);
  await view.click();
  await expect(page.locator('.rv-zoom > span')).toHaveText('Whole page');
  await expect(button(page, 'Smaller')).toBeDisabled();
});

test('on a phone one scan shows at a time, and switching keeps how close and where', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'a laptop shows both');
  await page.goto('/#/activity');
  await open(page, 'back-door');
  await expect(scan(page, 'old')).toBeVisible();
  await expect(scan(page, 'new')).toBeHidden();
  const view = scan(page, 'old').locator('.rv-view');
  await view.tap({ position: { x: 100, y: 120 } });
  await expect(pair(page)).toHaveClass(/closer/);
  const [, was] = await places(page);
  await page.getByRole('group', { name: 'Which scan is on show' }).getByRole('button', { name: /^New scan/ }).tap();
  await expect(scan(page, 'new')).toBeVisible();
  await expect(scan(page, 'old')).toBeHidden();
  await expect(pair(page)).toHaveClass(/closer/);
  const [now] = await places(page);
  expect(now).toEqual(was);
});

// Sends an answer outside the page: as somebody else would, or as the server does once a gateway has given up on it.
async function elsewhere(standin, who, path, answer) {
  const context = await request.newContext({ baseURL: standin.url, ignoreHTTPSErrors: true, extraHTTPHeaders: { Cookie: `__Host-archive=${standin.info[who].session}`, 'X-Archive': '1', Origin: standin.url } });
  expect((await context.post(path, { data: { answer } })).ok()).toBe(true);
  await context.dispose();
}

test.describe('another answer than the one pressed', () => {
  test.use({ ownStandin: true });

  test('an answer found to have arrived late is told as the one that was given, not the one pressed since', async ({ page, standin, expectError }) => {
    let lost = true;
    await page.route('**/api/copies/*/answer', (route) => {
      if (!lost) return route.continue();
      lost = false;
      return route.fulfill({ status: 504, json: { error: 'Gateway timeout' } });
    });
    await page.goto('/#/activity');
    const path = await answerPath(page, await open(page, 'window'));
    expectError(504, path);
    expectError(409, path);
    await button(bar(page), 'Keep the new scan').click();
    await expect(bar(page).locator('.rv-wrong')).not.toBeEmpty();
    await elsewhere(standin, 'alex', path, 'new');
    await button(bar(page), 'Keep the old scan').click();
    await expect(toast(page)).toContainText('New scan kept. The old one is in the Trash');
  });

  test('where somebody else kept the old scan first, the new one is said to be in the Trash', async ({ page, standin, expectError }) => {
    await page.goto('/#/activity');
    const id = await open(page, 'window');
    const path = await answerPath(page, id);
    expectError(409, path);
    // A paper in the Trash has no review to read.
    expectError(404, `/api/documents/${id}/review`);
    await elsewhere(standin, 'sam', path, 'old');
    await button(bar(page), 'Keep the new scan').click();
    await expect(bar(page).getByRole('heading')).toHaveText('Sam Okafor settled this one');
    await expect(bar(page)).toContainText(/In the Trash, .*Your answer was not needed\./);
    await expect(bar(page)).not.toContainText('Filed in');
  });

  test('who kept both is named, though the new scan has been filed since', async ({ page, standin, expectError }) => {
    await page.goto('/#/activity');
    const id = await open(page, 'window');
    const path = await answerPath(page, id);
    expectError(409, path);
    await elsewhere(standin, 'sam', path, 'both');
    // The AI files the new scan before this screen reads it.
    await page.route(`**/api/documents/${id}`, async (route) => {
      const json = await (await route.fetch()).json();
      const filing = { id: 900000, kind: 'edit', field: 'sender', what: '', who: 'Archive', by_claude: false, at: new Date().toISOString(), undone: false, can_undo: false };
      await route.fulfill({ json: { ...json, status: 'ready', history: [filing, ...json.history] } });
    });
    await button(bar(page), 'Keep the new scan').click();
    await expect(bar(page).getByRole('heading')).toHaveText('Sam Okafor settled this one');
  });
});

test.describe('an answer that leads to one more question', () => {
  test.use({ ownStandin: true });

  // The stand-in has no paper with a second question, so the kept one is shown as asking about another pair.
  async function keepBothAndBeAskedAgain(page, expectError) {
    await page.goto('/#/activity');
    const behind = await asking(page, 'porch');
    const next = await (await page.request.get(`/api/documents/${behind}/review`)).json();
    // Its own place in the pile may be read once the other answer has dropped its scan.
    for (let n = 0; n < 2; n++) expectError(404, `/api/documents/${behind}/review`);
    const id = await open(page, 'window');
    // Held still: Archive goes on filing the paper once it is answered, which would read as a change made meanwhile.
    const doc = await (await page.request.get(`/api/documents/${id}`)).json();
    await page.route(`**/api/documents/${id}`, (route) => route.fulfill({ json: { ...doc, status: 'needs' } }));
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: next }));
    await button(bar(page), 'Keep both').click();
    await expect(bar(page)).toContainText('there is no suggestion');
    await pastMoment(page);
    return async () => {
      await page.unroute(`**/api/documents/${id}`);
      await page.unroute(`**/api/documents/${id}/review`);
    };
  }

  test('Back takes the answer back before the next question is answered', async ({ page, expectError }) => {
    const asIsAgain = await keepBothAndBeAskedAgain(page, expectError);
    await asIsAgain();
    await button(bar(page), 'Back').click();
    await expect(bar(page)).toContainText('Taken back, so it waits again. You had answered “Keep both”.');
  });

  test('both answers taken back with their replies lost are said to be undone', async ({ page, standin, expectError }) => {
    const asIsAgain = await keepBothAndBeAskedAgain(page, expectError);
    await button(bar(page), 'Keep the old scan').click();
    await expect(toast(page)).toContainText('Old scan kept');
    await asIsAgain();
    await page.route('**/api/history/*/undo', async (route) => {
      await route.fetch();
      await route.abort();
    });
    for (let n = 0; n < 2; n++) expectError(0, `${standin.url}/api/history/`);
    const told = await noting(page);
    await toast(page).getByRole('button', { name: 'Undo' }).click();
    await asks(page);
    await expect.poll(async () => (await told()).some((t) => /Undone|Not undone/.test(t))).toBe(true);
    expect((await told()).filter((t) => t.includes('Not undone'))).toEqual([]);
  });
});

test('a button of the pair that goes off under the keyboard leaves Enter answering nothing', async ({ page, isMobile }) => {
  await page.goto('/#/activity');
  await open(page, 'lessons');
  const sent = writes(page);
  // A phone zooms by tapping and has no buttons for it.
  if (!isMobile) {
    await button(page, 'Larger').focus();
    for (let n = 0; n < 6; n++) await page.keyboard.press('Enter');
    await expect(page.locator('.rv-zoom > span')).toHaveText('200%');
  }
  await button(page, 'Next page').focus();
  for (let n = 0; n < 3; n++) await page.keyboard.press('Enter');
  await expect(page.locator('.rv-turn span')).toHaveText('Page 2 of 3');
  // A window made wide puts the switch away, from under the keyboard.
  if (!isMobile) {
    await page.setViewportSize({ width: 800, height: 800 });
    await page.getByRole('button', { name: /^Old scan/ }).focus();
    await page.setViewportSize({ width: 1440, height: 900 });
    await expect(bar(page).locator('.dk-q').locator('..')).toBeFocused();
    await page.keyboard.press('Enter');
  }
  await asks(page);
  expect(sent).toEqual([]);
});

test('zoomed in, the arrow keys move both pages and turn to no other paper', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone has no keys');
  await page.goto('/#/activity');
  await open(page, 'window');
  await button(page, 'Larger').focus();
  for (let n = 0; n < 3; n++) await page.keyboard.press('Enter');
  const [was] = await places(page);
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('ArrowDown');
  const [now, other] = await places(page);
  expect(now).toEqual(other);
  expect(now[0]).toBeGreaterThan(was[0]);
  expect(now[1]).toBeGreaterThan(was[1]);
  await expect(bar(page)).toContainText('Window guarantee');
  await button(page, 'Smaller').focus();
  for (let n = 0; n < 3; n++) await page.keyboard.press('Enter');
  await page.keyboard.press('ArrowRight');
  await expect(bar(page)).not.toContainText('Window guarantee');
});
