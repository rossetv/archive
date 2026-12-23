const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const DOUBT = 'two different dates';

// The seeded document that waits because of a doubt. Whatever settles it takes the answer back.
async function doubted(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  return documents.find((d) => d.reason.includes(DOUBT));
}

const parts = (page) => ({
  callout: page.locator('.doc-side .callout'),
  button: page.getByRole('button', { name: 'Looks right' }),
  badge: page.locator('[aria-label$=" waiting"]').first(),
});

test.describe('settling', () => {
  test('"Looks right" settles the document in place, and Undo brings the question back', async ({ page }) => {
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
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
    expect(await page.evaluate(([x, y]) => !!document.elementFromPoint(x, y).closest('.doc-side .edit'), at)).toBe(true);
    await page.mouse.down({ clickCount: 2 });
    await page.mouse.up({ clickCount: 2 });
    await expect(page.locator('.doc-side .drow :is(input, select)')).toHaveCount(0);
    await expect(badge).toHaveText(String(waiting - 1));
    expect(sent).toBe(1);
    await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
    await expect(callout).toContainText('Needs a look.');
    await expect(badge).toHaveText(String(waiting));
  });

  test('a refusal says why, and the callout stays', async ({ page, expectError }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
      ? route.fulfill({ status: 400, json: { error: 'choose a collection first' } }) : route.fallback()));
    expectError(400, `/api/documents/${id}`);
    await page.goto(`/#/doc/${id}`);
    const { callout, button } = parts(page);
    await button.click();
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
    const { callout, button } = parts(page);
    await expect(callout).toContainText('it is still read once the AI works again');
    for (const refused of [{ waiting: true }, { reason: 'AI provider unavailable, will retry' }]) {
      changed = refused;
      await page.reload();
      await expect(callout).toContainText('Needs a look.');
      await expect(button).toBeHidden();
    }
  });

  test('on a phone the button is on screen and nothing runs off the side', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    const { callout, button } = parts(page);
    await expect(button).toBeInViewport();
    await noSidewaysScroll(page);
  });
});

test.describe('answering on the document’s page', () => {
  test.use({ ownStandin: true });

  async function asked(page, doubts) {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts } }));
    await page.goto(`/#/doc/${id}`);
    return { id, callout: page.locator('.doc-side .callout'), read: async () => (await page.request.get(`/api/documents/${id}`)).json() };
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
    const box = callout.getByRole('combobox', { name: 'What should it be called?' });
    await box.fill('Half a ti');
    await page.evaluate(() => { location.hash = '#/library'; });
    const question = page.getByRole('dialog', { name: 'Leave without saving?' });
    await expect(question).toContainText('What you typed is not saved');
    await question.getByRole('button', { name: 'Keep editing' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${id}$`));
    await expect(box).toHaveValue('Half a ti');
    await callout.getByRole('button', { name: 'Cancel' }).click();
    await page.evaluate(() => { location.hash = '#/library'; });
    await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible();
    await expect(question).toHaveCount(0);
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
    const { callout, button } = parts(page);
    await expect(button).toBeVisible();
    const corrected = await page.request.patch(`/api/documents/${id}`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { person: { name: 'Jordan Poole' } } });
    expect(corrected.ok(), await corrected.text()).toBe(true);
    const before = await (await page.request.get(`/api/documents/${id}`)).json();
    // The correction must not have settled it, or there is nothing left to confirm.
    expect(before.status).toBe('needs');
    await button.click();
    await expect(page.locator('.toast')).toContainText('changed meanwhile');
    await expect(page.locator('.doc-side')).toContainText('Jordan Poole');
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
    const { callout, button } = parts(page);
    await button.click();
    await expect(page.locator('.toast')).toContainText('was already sorted out');
    await expect(callout).toBeHidden();
    expect(await page.locator('.toast').getByRole('button', { name: 'Undo' }).count()).toBe(0);
  });
});
