const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, besidePaper, openDetails, closeDetails, openQuestion, ready } = require('./support/helpers');

const DOUBT = 'two different dates';

// The seeded document that waits because of a doubt. Whatever settles it takes the answer back.
async function doubted(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  return documents.find((d) => d.reason.includes(DOUBT));
}

const parts = (page) => ({
  callout: page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout'),
  button: page.getByRole('button', { name: 'Looks right' }),
  badge: page.locator('[aria-label$=" waiting"]').first(),
});

test.describe('settling', () => {
  test('"Looks right" settles the document in place, and Undo brings the question back', async ({ page }) => {
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button, badge } = parts(page);
    await expect(callout).toContainText(`${DOUBT} appear on it. “Looks right” keeps it as it is.`);
    const waiting = Number(await badge.textContent());
    let sent = 0;
    page.on('request', (r) => { if (r.method() === 'PATCH') sent++; });
    // A double click whose answer arrives between the two: what has moved up is then under the second.
    // Mid-screen, clear of the message that the answer puts at the foot of a phone.
    await button.evaluate((el) => el.scrollIntoView({ block: 'center' }));
    const box = await button.boundingBox();
    // Towards its lower right corner, where an edit button comes to lie on a narrow screen too.
    const at = [box.x + box.width - 8, box.y + box.height - 8];
    await page.mouse.move(...at);
    await page.mouse.down();
    await page.mouse.up();
    await expect(callout).toBeHidden();
    await expect(page.locator('#page')).toBeFocused();
    // Where no details stand beside the paper, there is no edit button to come under it.
    if (besidePaper(page)) expect(await page.evaluate(([x, y]) => !!document.elementFromPoint(x, y).closest('.doc-side .edit'), at)).toBe(true);
    await page.mouse.down({ clickCount: 2 });
    await page.mouse.up({ clickCount: 2 });
    await expect(page.locator('.drow :is(input, select)')).toHaveCount(0);
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(badge).toHaveText(String(waiting - 1));
    expect(sent).toBe(1);
    await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
    // A phone's sheet stays shut: the line is back on its tabs.
    await openQuestion(page);
    await expect(callout).toContainText('Needs a look.');
    await expect(badge).toHaveText(String(waiting));
  });

  test('a refusal says why, and the callout stays', async ({ page, expectError }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
      ? route.fulfill({ status: 400, json: { error: 'choose a collection first' } }) : route.fallback()));
    expectError(400, `/api/documents/${id}`);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button } = parts(page);
    // By the keyboard, whose place it is to keep: WebKit on a Mac gives a button pressed with the pointer no focus.
    await button.press('Enter');
    await expect(page.locator('.toast')).toContainText('Choose a collection first');
    await expect(callout).toContainText('Needs a look.');
    await expect(button).toBeFocused();
    await expect(button).not.toHaveAttribute('aria-busy', 'true');
  });

  test('a document with no text says an AI may still read it; one the server would refuse is not offered', async ({ page }) => {
    const { id } = await doubted(page);
    let changed = {};
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), ...changed } });
    });
    await page.route(`**/api/documents/${id}/text*`, (route) => route.fulfill({ json: { page: 1, total_pages: 1, text: '', ranges: [] } }));
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button } = parts(page);
    await expect(callout).toContainText('it is still read once the AI works again');
    for (const refused of [{ waiting: true }, { reason: 'AI provider unavailable, will retry' }]) {
      changed = refused;
      await page.reload();
      await openQuestion(page);
      await expect(callout).toContainText('Needs a look.');
      await expect(button).toBeHidden();
    }
  });

  test('a cut reason ends with one mark', async ({ page }) => {
    const { id } = await doubted(page);
    let doubts = [{ field: 'sender', why: 'The letterhead and the…', others: [{ value: 'Oakridge School' }] }];
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), reason: 'The scan is cut off and…' } });
    });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts } }));
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout } = parts(page);
    await expect(callout).toContainText('the… ');
    await expect(callout).not.toContainText('….');
    doubts = [];
    await page.reload();
    await openQuestion(page);
    await expect(callout).toContainText('cut off and… “Looks right”');
  });

  test('on a phone the button is on screen and nothing runs off the side', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button } = parts(page);
    await expect(button).toBeInViewport();
    await noSidewaysScroll(page);
  });
});

test.describe('with sender, type and people turned off', () => {
  test.use({ ownStandin: true });

  async function off(page, standin) {
    for (const key of ['sender', 'type', 'person']) {
      const res = await page.request.patch(`/api/attributes/${key}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { on: false } });
      expect(res.ok(), await res.text()).toBe(true);
    }
    return doubted(page);
  }
  const status = (page, id) => async () => (await (await page.request.get(`/api/documents/${id}`)).json()).status;

  test('"Looks right" on the document still settles it, and Undo takes it back', async ({ page, standin }) => {
    const { id } = await off(page, standin);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    await parts(page).button.click();
    await expect.poll(status(page, id)).toBe('ready');
    await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
    await expect.poll(status(page, id)).toBe('needs');
  });

  test('"Looks right" works at the next press when they are turned off while the document is open', async ({ page, standin, expectError }) => {
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { button } = parts(page);
    await expect(button).toBeVisible();
    await off(page, standin);
    // The household's attributes are slow to come back.
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/me', async (route) => { await held; await route.fallback(); });
    expectError(400, `/api/documents/${id}`);
    const asked = page.waitForRequest('**/api/me');
    await button.click();
    await asked;
    const answered = page.waitForResponse('**/api/me');
    release();
    await answered;
    await button.click();
    await expect.poll(status(page, id)).toBe('ready');
  });

  test('"Looks right" in Review still settles it', async ({ page, standin }) => {
    const { id } = await off(page, standin);
    await page.goto(`/#/review/${id}`);
    const button = page.getByRole('region', { name: 'What needs a look' }).getByRole('button', { name: 'Looks right' });
    await expect(button).toBeVisible();
    // Past the moment in which a press on a question just shown is ignored.
    await ready(page);
    await button.click();
    await expect.poll(status(page, id)).toBe('ready');
  });
});

test.describe('answering on the document’s page', () => {
  test.use({ ownStandin: true });

  async function asked(page, doubts) {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts } }));
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    await expect(page.locator('.answers button').first()).toBeVisible();
    // Past the moment in which a press on a question just shown is ignored.
    await page.waitForTimeout(400);
    return { id, callout: page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout'), read: async () => (await page.request.get(`/api/documents/${id}`)).json() };
  }

  test('each question takes one press, a double click answers one only, and one Undo takes all back', async ({ page }) => {
    const { callout, read } = await asked(page, [
      { field: 'sender', why: 'The letterhead and the signature differ', others: [{ value: 'Oakridge School' }] },
      { field: 'title', why: 'The top is cut off', others: [{ value: 'Fair helpers' }] },
    ]);
    const before = await read();
    await callout.getByRole('button', { name: 'Oakridge School' }).dblclick();
    await expect(callout).toContainText('What should it be called?');
    expect((await read()).status).toBe('needs');
    await page.waitForTimeout(400);
    await callout.getByRole('button', { name: 'Fair helpers' }).click();
    await expect(callout).toBeHidden();
    expect(await read()).toMatchObject({ status: 'ready', title: 'Fair helpers', sender: { name: 'Oakridge School' } });
    await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
    await expect.poll(async () => (await read()).status).toBe('needs');
    expect((await read()).title).toBe(before.title);
  });

  test('a half-typed answer is asked about before leaving, and not once given up', async ({ page }) => {
    const { id, callout } = await asked(page, [{ field: 'title', why: 'The top is cut off', others: [] }]);
    await callout.getByRole('button', { name: 'Something else…' }).click();
    const box = callout.getByRole('textbox', { name: 'What should it be called?' });
    await box.fill('Half a ti');
    await page.evaluate(() => { location.hash = '#/library'; });
    const question = page.getByRole('dialog', { name: 'Leave without saving?' });
    await expect(question).toContainText('What you typed is not saved');
    await question.getByRole('button', { name: 'Keep editing' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
    // The question to stay or go took the place of a phone's sheet, which opens again on what was typed.
    await openQuestion(page);
    await expect(box).toHaveValue('Half a ti');
    await callout.getByRole('button', { name: 'Cancel' }).click();
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
    await expect(question).toHaveCount(0);
  });

  const TITLE = [{ field: 'title', why: 'The top is cut off', others: [] }];

  // Types an answer and sends it to a server that refuses it, after release() when held.
  async function refused(page, expectError, held) {
    const { id, callout } = await asked(page, TITLE);
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      await held;
      return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
    });
    expectError(500, `/api/documents/${id}`);
    await callout.getByRole('button', { name: 'Something else…' }).click();
    const box = callout.getByRole('textbox');
    await box.fill('Typed answer');
    await box.press('Enter');
    return { id, callout, box };
  }

  test('a typed answer still being sent is not left behind, and is kept when it fails', async ({ page, expectError }) => {
    let release;
    const { id, box } = await refused(page, expectError, new Promise((resolve) => { release = resolve; }));
    await page.evaluate(() => { location.hash = '#/library'; });
    const question = page.getByRole('dialog', { name: 'Leave without saving?' });
    await expect(question).toContainText('still being saved');
    release();
    await expect(question).toContainText('What you typed is not saved');
    await question.getByRole('button', { name: 'Keep editing' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
    await openQuestion(page);
    await expect(box).toHaveValue('Typed answer');
  });

  test('a refused answer that is given up is not asked about on leaving', async ({ page, expectError }) => {
    const { callout } = await refused(page, expectError);
    await expect(page.locator('.toast')).toContainText('The disk is full');
    await callout.getByRole('button', { name: 'Cancel' }).click();
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
    await expect(page.getByRole('dialog')).toHaveCount(0);
  });

  test('a press the moment the question appears answers nothing', async ({ page }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'sender', why: 'Hard to read', others: [{ value: 'Oakridge School' }] }] } }));
    await page.addInitScript(() => new MutationObserver((_, watch) => {
      const button = document.querySelector('.answers .chip');
      if (!button) return;
      watch.disconnect();
      button.click();
      window.pressed = true;
    }).observe(document, { childList: true, subtree: true }));
    let sent = 0;
    page.on('request', (r) => { if (r.method() === 'PATCH') sent++; });
    await page.goto(`/#/doc/${id}`);
    if (page.viewportSize().width < 700) await page.locator('.nav button.ask-line').click();
    await page.waitForFunction(() => window.pressed);
    await page.waitForTimeout(300);
    expect(sent).toBe(0);
  });

  test('a long name is no wider than the notice that offers it', async ({ page }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), sender: { id: 1, name: 'The Mutual Friendly Society of Homeowners, Tenants and Allotment Holders of Example Valley' } } });
    });
    await asked(page, [{ field: 'sender', why: 'Hard to read', others: [] }]);
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      // A phone has the notice in a sheet behind a line on its tabs; a wide window has it beside the paper.
      if (width < 700 && !await page.locator('.ask-sheet').isVisible()) await openQuestion(page);
      const callout = page.locator(width < 700 ? '.ask-sheet .callout' : '.doc-side .callout');
      // Crossing between narrow and wide moves the notice a moment after the window has its new size.
      await expect(async () => {
        const edge = await callout.evaluate((el) => el.getBoundingClientRect().right);
        expect(edge).toBeGreaterThan(0);
        expect(edge).toBeLessThanOrEqual(width);
        for (const button of await callout.getByRole('button').all()) expect(await button.evaluate((el) => el.getBoundingClientRect().right)).toBeLessThanOrEqual(edge);
      }).toPass();
    }
  });

  test('Enter held down answers one question only', async ({ page }) => {
    const { callout, read } = await asked(page, [
      { field: 'sender', why: 'Hard to read', others: [{ value: 'Oakridge School' }] },
      { field: 'title', why: 'The top is cut off', others: [{ value: 'Fair helpers' }] },
    ]);
    await callout.getByRole('button', { name: 'Oakridge School' }).focus();
    await page.keyboard.down('Enter');
    await expect(callout).toContainText('What should it be called?');
    await page.waitForTimeout(400);
    // A second keydown with no keyup is what a held key sends.
    await page.keyboard.down('Enter');
    await page.keyboard.up('Enter');
    await page.waitForTimeout(300);
    expect((await read()).status).toBe('needs');
  });
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('sees why it waits and is offered nothing', async ({ page }) => {
    // They see none of the seeded ones, so one of theirs is shown as waiting; what they may do to it is the server's.
    const { documents: [{ id }] } = await (await page.request.get('/api/documents?status=ready&limit=1')).json();
    await page.route(`**/api/documents/${id}`, async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...await res.json(), status: 'needs', fix: 'retry', reason: DOUBT } });
    });
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout } = parts(page);
    await expect(callout).toContainText(DOUBT);
    await expect(callout).not.toContainText('Looks right');
    await expect(callout.getByRole('button')).toHaveCount(0);
  });
});

test.describe('a value corrected by someone else', () => {
  test.use({ ownStandin: true });

  test('is shown, and "Looks right" confirms nothing', async ({ page, standin, expectError }) => {
    const { id } = await doubted(page);
    expectError(409, `/api/documents/${id}`);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button } = parts(page);
    await expect(button).toBeVisible();
    const corrected = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { people: [{ name: 'Jordan Poole' }], seen: { people: (await (await page.request.get(`/api/documents/${id}`)).json()).people.map((p) => p.name) } } });
    expect(corrected.ok(), await corrected.text()).toBe(true);
    const before = await (await page.request.get(`/api/documents/${id}`)).json();
    // The correction must not have settled it, or there is nothing left to confirm.
    expect(before.status).toBe('needs');
    await button.click();
    await expect(page.locator('.toast')).toContainText('changed meanwhile');
    // A phone's question is in a sheet, which stands over the line of details.
    const narrow = page.viewportSize().width < 700;
    if (narrow) await page.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(await openDetails(page)).toContainText('Jordan Poole');
    if (narrow) {
      await closeDetails(page);
      await openQuestion(page);
    }
    await expect(callout).toContainText('Needs a look.');
    expect((await (await page.request.get(`/api/documents/${id}`)).json()).status).toBe('needs');
  });
});

test.describe('a document settled by someone else', () => {
  test.use({ ownStandin: true });

  test('says so to "Looks right", with no Undo of their answer', async ({ page, standin, expectError }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() === 'PATCH') await page.request.post(`/api/documents/${id}/confirm`, { headers: { 'X-Archive': '1', Origin: standin.url } });
      await route.fallback();
    });
    expectError(409, `/api/documents/${id}`);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const { callout, button } = parts(page);
    await button.click();
    await expect(page.locator('.toast')).toContainText('was already sorted out');
    await expect(callout).toBeHidden();
    expect(await page.locator('.toast').getByRole('button', { name: 'Undo' }).count()).toBe(0);
  });
});
