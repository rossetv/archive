// A change whose answer was lost, on a document's page and in Review.
const { test, expect } = require('./support/fixtures');
const { addDocument, newPDF, filed } = require('./support/documents');
const { bar, rows, leaving, leave } = require('./support/pile');
const { openDetails, saveSaid, openQuestion, ready, SOON } = require('./support/helpers');

// Every test changes documents, so each has an Archive of its own.
test.use({ ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const toast = (page) => page.locator('.toasts');
// The answer that keeps the value the document has.
const keep = (page) => bar(page).locator('[data-main]');
const question = (page) => page.getByRole('dialog', { name: 'Leave without saving?' });
const DOUBT = 'may or may not have been saved';
const MAYBE = 'What you changed on this page may not have been saved.';

// Loses the answer of each change to url, after the server has made it unless made is false. While the line
// is down nothing can be read either. Returns the line, with the changes sent.
async function losing(page, standin, expectError, url, { down = false, made = true, method = 'PATCH' } = {}) {
  const line = { down, sent: 0 };
  for (let i = 0; i < 20; i++) expectError(0, standin.url);
  await page.route(url, async (route) => {
    if (route.request().method() === method && !line.sent++) {
      if (made) await route.fetch();
      return route.abort();
    }
    if (line.down) return route.abort();
    await route.fallback();
  });
  line.back = async () => {
    line.down = false;
    await page.evaluate(() => dispatchEvent(new Event('online')));
  };
  return line;
}

// Waited for, so that a line taken down does not take the page's first read with it.
async function show(page, id) {
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toBeVisible();
}

// The second click of a double click, as the browser reports it.
async function secondClick(page, target) {
  const at = await target.boundingBox();
  await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2);
  await page.mouse.down({ clickCount: 2 });
  await page.mouse.up({ clickCount: 2 });
}

// The second click of a double click whose first, on first, brought second in its place, 600 ms on by the event's own
// time: on a slow machine a real one could come so late that it is a press of its own.
async function secondOnNext(first, second) {
  await first.evaluate((el) => {
    el.click();
    window.pressed = performance.now();
  });
  await second.evaluate(async (el) => {
    await new Promise((seen) => requestAnimationFrame(() => setTimeout(seen)));
    const click = new MouseEvent('click', { bubbles: true, cancelable: true, detail: 2 });
    Object.defineProperty(click, 'timeStamp', { value: window.pressed + 600 });
    el.dispatchEvent(click);
  });
}

async function retitle(page, title) {
  const field = page.getByRole('textbox', { name: 'Title' });
  await field.fill(title);
  await field.press('Enter');
  return field;
}

async function doubted(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
  return documents.find((d) => d.reason.includes('two different dates'));
}

test.describe('on the document page', () => {
  test('a save that had gone through is shown as saved', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    await show(page, id);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`);
    const field = await retitle(page, 'Kept all the same');
    await expect(page.getByText('Saved', { exact: true })).toBeVisible();
    await expect(field).toHaveValue('Kept all the same');
    await expect(page.locator('.unsaved')).toHaveCount(0);
    await expect(toast(page)).not.toContainText('reach the archive', SOON);
    expect(line.sent).toBe(1);
  });

  test('with the line down it is in doubt, and settles once the line is back', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    await show(page, id);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`, { down: true });
    const field = await retitle(page, 'Kept all the same');
    await expect(page.locator('.unsaved')).toContainText(DOUBT);
    await expect(page.locator('.unsaved')).not.toContainText('Not saved');
    await page.locator('.along').getByRole('link', { name: 'Library' }).click();
    await expect(question(page)).toContainText(MAYBE);
    await button(question(page), 'Keep editing').click();
    await line.back();
    await expect(page.locator('.unsaved')).toHaveCount(0);
    await expect(field).toHaveValue('Kept all the same');
    expect(line.sent).toBe(1);
    expect((await read(page, id)).history.filter((e) => e.what.includes('to Kept all the same'))).toHaveLength(1);
  });

  test('one that never arrived is called unsaved once that is known, and can be retried', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    await show(page, id);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`, { down: true, made: false });
    const field = await retitle(page, 'Typed with the line down');
    await expect(page.locator('.unsaved')).toContainText(DOUBT);
    await line.back();
    await expect(page.locator('.unsaved')).toContainText('Not saved');
    await expect(field).toHaveValue('Typed with the line down');
    await button(page.locator('.unsaved'), 'Retry').click();
    await expect.poll(async () => (await read(page, id)).title).toBe('Typed with the line down');
  });

  test('going back to the old value while in doubt is sent', async ({ page, standin, expectError }) => {
    const { id, title } = await addDocument(page, standin);
    await show(page, id);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`, { down: true });
    await retitle(page, 'Kept all the same');
    await expect(page.locator('.unsaved')).toContainText(DOUBT);
    line.down = false;
    await retitle(page, title);
    await expect(page.locator('.unsaved')).toHaveCount(0);
    await expect.poll(async () => (await read(page, id)).title).toBe(title);
  });

  test('a gateway that gave up before the save landed leaves it in doubt', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    await show(page, id);
    await page.route(`**/api/documents/${id}`, (route) => (route.request().method() === 'PATCH'
      ? route.fulfill({ status: 504, body: 'Gateway Timeout' }) : route.fallback()));
    expectError(504, `/api/documents/${id}`);
    await retitle(page, 'Landed late');
    await expect(page.locator('.unsaved')).toContainText(DOUBT);
    const read = page.waitForResponse((r) => r.url().endsWith(`/api/documents/${id}`) && r.request().method() === 'GET');
    await page.evaluate(() => dispatchEvent(new Event('online')));
    await read;
    await expect(page.locator('.unsaved')).toContainText(DOUBT);
    expect((await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { title: 'Landed late' } })).ok()).toBe(true);
    await page.evaluate(() => dispatchEvent(new Event('online')));
    await expect(page.locator('.unsaved')).toHaveCount(0);
  });

  test('an answer to its question that had gone through is not put on someone else', async ({ page, standin, expectError }) => {
    const { id } = await doubted(page);
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'title', why: 'The top is cut off', others: [{ value: 'Fair helpers' }] }] },
    }));
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const pick = page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout').getByRole('button', { name: 'Fair helpers' });
    await expect(pick).toBeVisible();
    await page.waitForTimeout(400);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`);
    page.on('request', (r) => { if (r.method() === 'PATCH') line.down = true; });
    await pick.click();
    await expect(toast(page)).toContainText(DOUBT);
    line.down = false;
    await page.waitForTimeout(400);
    // The line coming back may have read it first, which takes the question away.
    await pick.click({ timeout: 2000 }).catch(() => {});
    await expect(page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout')).toBeHidden();
    await expect(toast(page)).toContainText('Filed as “Fair helpers”');
    await expect(toast(page)).not.toContainText('sorted out', SOON);
    expect(line.sent).toBe(1);
  });

  test('"Looks right" pressed again does not send it twice or blame someone else', async ({ page, standin, expectError }) => {
    const { id } = await doubted(page);
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const look = page.getByRole('button', { name: 'Looks right' });
    await expect(look).toBeVisible();
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`, { down: true });
    await look.click();
    await expect(toast(page)).toContainText(DOUBT);
    line.down = false;
    await look.click();
    await expect(page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout')).toBeHidden();
    await expect(toast(page)).toContainText('Marked as looking right');
    await expect(toast(page)).not.toContainText(/changed|sorted out/, SOON);
    expect(line.sent).toBe(1);
  });

  test('an Undo that had gone through is shown as done', async ({ page, standin, expectError }) => {
    const { id, title } = await addDocument(page, standin);
    await page.goto(`/#/doc/${id}`);
    await losing(page, standin, expectError, '**/api/history/*/undo', { method: 'POST' });
    await openDetails(page);
    await page.getByRole('button', { name: 'History' }).click();
    await page.locator('.history').getByRole('button', { name: 'Undo' }).first().click();
    await expect(page.getByRole('textbox', { name: 'Title' })).not.toHaveValue(title);
    await expect(await saveSaid(page, 'Saved')).toBeVisible();
    await expect(toast(page)).not.toContainText(/reach the archive|changed elsewhere/, SOON);
  });

  test('a "Try again" that had run and ended says so', async ({ page, standin, expectError }) => {
    await standin.control('/ai', { mode: 'error400' });
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    await standin.control('/ai', { mode: 'ok' });
    await page.goto(`/#/doc/${id}`);
    await openQuestion(page);
    const again = page.locator(':is(.doc-side, .doc-top, .ask-sheet) .callout').getByRole('button', { name: 'Try again' });
    await expect(again).toBeVisible();
    expectError(0, standin.url);
    await page.route(`**/api/documents/${id}/rerun`, async (route) => {
      await route.fetch();
      await filed(page, id);
      await route.abort();
    });
    await again.click();
    await expect(toast(page)).toContainText('Trying again');
    await expect(toast(page)).not.toContainText('reach the archive', SOON);
  });

  test('a move to Trash that had gone through leaves the document', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    await page.goto(`/#/doc/${id}`);
    await losing(page, standin, expectError, `**/api/documents/${id}/trash`, { method: 'POST' });
    await openDetails(page);
    await button(page, 'Move to Trash').click();
    await expect(page).toHaveURL(/#\/library/);
    await expect(toast(page)).toContainText('is in the Trash until');
  });

  test('a put back that had gone through says so', async ({ page, standin, expectError }) => {
    const { id } = await addDocument(page, standin);
    expect((await page.request.post(`/api/documents/${id}/trash`, { headers: headers(standin) })).ok()).toBe(true);
    await page.goto(`/#/doc/${id}`);
    await losing(page, standin, expectError, `**/api/documents/${id}/restore`, { method: 'POST' });
    // A phone has it on its tabs.
    const notice = page.locator(page.viewportSize().width < 700 ? '.nav-line' : ':is(.doc-side, .doc-top) .td-kept');
    await notice.getByRole('button', { name: 'Put it back' }).click();
    await expect(toast(page)).toContainText('is back in');
    await expect(notice.getByRole('button', { name: 'Put it back' })).toHaveCount(0);
  });
});

test.describe('in Review', () => {
  async function waiting(page, standin, count) {
    await standin.control('/ai', { mode: 'error400' });
    const ids = [];
    for (let i = 0; i < count; i++) {
      const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
      const [{ document_id: id }] = (await added.json()).results;
      await filed(page, id);
      ids.unshift(id);
      await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
        json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'title', why: 'The top is cut off', others: [] }] },
      }));
    }
    await standin.control('/ai', { mode: 'ok' });
    await rows(page);
    return ids;
  }

  // Past the moment in which a press counts for the question before.
  const settle = async (page) => {
    await expect(bar(page)).toBeVisible();
    await ready(page);
  };

  async function answer(page, title) {
    await settle(page);
    await button(bar(page), 'Something else…').click();
    const field = bar(page).getByRole('textbox', { name: 'Title' });
    await field.fill(title);
    await field.press('Enter');
    return field;
  }

  test('an answer that had gone through moves on, with its Undo', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const line = await losing(page, standin, expectError, `**/api/documents/${first}`);
    await answer(page, 'Filed all the same');
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    await expect(toast(page)).toContainText('Filed as “Filed all the same”');
    await expect(button(toast(page), 'Undo')).toBeVisible();
    expect(line.sent).toBe(1);
  });

  test('with the line down it is in doubt, keeps what was typed, and moves on once the line is back', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const line = await losing(page, standin, expectError, `**/api/documents/${first}`);
    // Set as the change is lost, after what the save reads first.
    page.on('request', (r) => { if (r.method() === 'PATCH') line.down = true; });
    const field = await answer(page, 'Filed all the same');
    await expect(bar(page)).toContainText(DOUBT);
    await expect(bar(page)).not.toContainText('Not saved', SOON);
    await expect(field).toHaveValue('Filed all the same');
    await leave(page);
    await expect(leaving(page)).toContainText(MAYBE);
    await button(leaving(page), 'Keep editing').click();
    // Until the address is back, the answer found would move the pile on, and the address bring it back here.
    await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
    await line.back();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    await expect(toast(page)).toContainText('Filed as “Filed all the same”');
    expect(line.sent).toBe(1);
  });

  test('a double click however slow never answers the next question', async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    await page.unroute(`**/api/documents/${id}/review`);
    await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-12' } });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'date', why: 'Two dates appear on it', others: [] }, { field: 'title', why: 'The top is cut off', others: [] }] },
    }));
    await page.goto(`/#/review/${id}`);
    await settle(page);
    await secondOnNext(keep(page), keep(page));
    await expect(bar(page)).toContainText('The top is cut off');
    await page.waitForTimeout(300);
    expect((await read(page, id)).status).toBe('needs');
    // A system may count as double two presses a person meant, each on its own question.
    await page.waitForTimeout(1000);
    await secondClick(page, keep(page));
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  });

  test('a press made before the next question could be seen never answers it', async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    await page.unroute(`**/api/documents/${id}/review`);
    await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-12' } });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'date', why: 'Two dates appear on it', others: [] }, { field: 'title', why: 'The top is cut off', others: [] }] },
    }));
    await page.goto(`/#/review/${id}`);
    await settle(page);
    // Drawing the next question takes this machine a while, and the person, who still sees the first one, presses again.
    await keep(page).evaluate((el) => {
      const main = () => document.querySelector('.rv-bar [data-main]');
      el.click();
      const until = performance.now() + 600;
      while (performance.now() < until);
      main().dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }));
    });
    await expect(bar(page)).toContainText('The top is cut off');
    // Long enough for a second answer to have been saved.
    await page.waitForTimeout(500);
    await ready(page);
    expect((await read(page, id)).status).toBe('needs');
    await keep(page).click();
    await expect.poll(async () => (await read(page, id)).status).toBe('ready');
  });

  test('a double click never opens the next question to type in', async ({ page, standin }) => {
    const [id] = await waiting(page, standin, 1);
    await page.unroute(`**/api/documents/${id}/review`);
    await page.request.patch(`/api/documents/${id}`, { headers: headers(standin), data: { date: '2025-06-12' } });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'date', why: 'Two dates appear on it', others: [] }, { field: 'title', why: 'The top is cut off', others: [] }] },
    }));
    await page.goto(`/#/review/${id}`);
    await settle(page);
    await secondOnNext(button(bar(page), '12 June 2025'), button(bar(page), 'Something else…'));
    await expect(bar(page)).toContainText('The top is cut off');
    await expect(bar(page).getByRole('textbox')).toHaveCount(0);
  });

  test('a correction typed after a lost answer is kept, and sent by Enter', async ({ page, standin, expectError }) => {
    const [first] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const line = await losing(page, standin, expectError, `**/api/documents/${first}`);
    page.on('request', (r) => { if (r.method() === 'PATCH' && !line.sent) line.down = true; });
    const field = await answer(page, 'First try');
    await expect(bar(page)).toContainText(DOUBT);
    await field.fill('Corrected');
    await line.back();
    await expect(toast(page)).toContainText('was not sent');
    await expect(field).toHaveValue('Corrected');
    await field.press('Enter');
    await expect.poll(async () => (await read(page, first)).title).toBe('Corrected');
    await expect(toast(page)).toContainText('Filed as “Corrected”');
    await expect(toast(page)).not.toContainText('sorted out', SOON);
  });

  test('coming back to one whose answer was lost shows it filed, with its Undo', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const line = await losing(page, standin, expectError, `**/api/documents/${first}`);
    page.on('request', (r) => { if (r.method() === 'PATCH') line.down = true; });
    await settle(page);
    await keep(page).click();
    await expect(bar(page)).toContainText(DOUBT);
    await button(bar(page), 'Skip').click();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    line.down = false;
    await settle(page);
    await settle(page);
    await page.keyboard.press('ArrowLeft');
    await expect(button(bar(page), 'Undo')).toBeVisible();
    await expect(toast(page)).not.toContainText('sorted out', SOON);
  });

  // A first answer that goes through and is lost, with the line down from then on.
  async function lostWithLineDown(page, standin, expectError, id) {
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`);
    page.on('request', (r) => { if (r.method() === 'PATCH' && !line.sent) line.down = true; });
    return line;
  }

  test('Undo after a correction of a lost answer brings the first value back', async ({ page, standin, expectError }) => {
    const [first] = await waiting(page, standin, 2);
    const { title } = await read(page, first);
    await page.goto(`/#/review/${first}`);
    const line = await lostWithLineDown(page, standin, expectError, first);
    const field = await answer(page, 'Frist name');
    await expect(bar(page)).toContainText(DOUBT);
    line.down = false;
    await field.fill('First name');
    await field.press('Enter');
    await expect(toast(page)).toContainText('Filed as “First name”');
    await button(toast(page), 'Undo').click();
    await expect.poll(async () => (await read(page, first)).title).toBe(title);
  });

  test('a field emptied to be typed again keeps the screen as the line returns', async ({ page, standin, expectError }) => {
    const [first] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const line = await lostWithLineDown(page, standin, expectError, first);
    const field = await answer(page, 'First try');
    await expect(bar(page)).toContainText(DOUBT);
    await field.fill('');
    await line.back();
    await expect(toast(page)).toContainText('was not sent');
    await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
    await expect(field).toHaveValue('');
  });

  test('another choice made with the line down is not sent by itself', async ({ page, standin, expectError }) => {
    const [first] = await waiting(page, standin, 2);
    await page.unroute(`**/api/documents/${first}/review`);
    await page.request.patch(`/api/documents/${first}`, { headers: headers(standin), data: { date: '2025-06-12' } });
    await page.route(`**/api/documents/${first}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'date', why: 'Two dates appear on it', others: [{ value: '2025-06-03' }] }] },
    }));
    await page.goto(`/#/review/${first}`);
    const line = await lostWithLineDown(page, standin, expectError, first);
    await settle(page);
    await keep(page).click();
    await expect(bar(page)).toContainText(DOUBT);
    await button(bar(page), '3 June 2025').click();
    await expect(bar(page)).toContainText(DOUBT);
    await line.back();
    await expect(toast(page)).toContainText('was not sent');
    await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
    expect(line.sent).toBe(1);
    expect((await read(page, first)).date).toBe('2025-06-12');
    await button(bar(page), '3 June 2025').click();
    await expect.poll(async () => (await read(page, first)).date).toBe('2025-06-03');
  });

  // A sender the archive knows, picked from what is suggested for part of its name.
  async function pickSender(page, standin, ids) {
    const [first, other] = ids;
    expect((await page.request.patch(`/api/documents/${other}`, { headers: headers(standin), data: { sender: { name: 'Robin Example Ltd' } } })).ok()).toBe(true);
    await page.unroute(`**/api/documents/${first}/review`);
    await page.route(`**/api/documents/${first}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'sender', why: 'Someone else signed it', others: [] }] },
    }));
    await page.goto(`/#/review/${first}`);
    await settle(page);
    await button(bar(page), 'Type a name…').click();
    const field = bar(page).getByRole('textbox', { name: 'Sender' });
    await field.fill('Robin');
    await expect(button(bar(page), 'Robin Example Ltd')).toBeVisible();
    return field;
  }

  test('a suggestion picked is what was sent, and a lost answer to it moves on', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    const field = await pickSender(page, standin, [first, second]);
    const line = await lostWithLineDown(page, standin, expectError, first);
    await button(bar(page), 'Robin Example Ltd').click();
    await expect(bar(page)).toContainText(DOUBT);
    await expect(field).toHaveValue('Robin Example Ltd');
    await line.back();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    await expect(toast(page)).toContainText('Filed from Robin Example Ltd');
    expect((await read(page, first)).sender.name).toBe('Robin Example Ltd');
    expect(line.sent).toBe(1);
  });

  test('a suggestion whose save failed stays in the field, to be filed again', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    const field = await pickSender(page, standin, [first, second]);
    let refused = 0;
    await page.route(`**/api/documents/${first}`, (route) => (route.request().method() === 'PATCH' && !refused++
      ? route.fulfill({ status: 500, json: { error: 'The disk is full' } }) : route.fallback()));
    expectError(500, `/api/documents/${first}`);
    await button(bar(page), 'Robin Example Ltd').click();
    await expect(bar(page)).toContainText('Not saved: The disk is full');
    await expect(field).toHaveValue('Robin Example Ltd');
    await button(bar(page), 'File it').click();
    await expect.poll(async () => (await read(page, first)).sender?.name).toBe('Robin Example Ltd');
  });

  // Documents whose reading failed, which "Try again" reads again.
  async function failed(page, standin, count) {
    const ids = await waiting(page, standin, count);
    for (const id of ids) {
      await page.unroute(`**/api/documents/${id}/review`);
      await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'failed', can_retry: true, reason: 'Filing it failed', doubts: [] } }));
    }
    return ids;
  }

  for (const down of [false, true]) {
    test(`a lost "Try again" whose reading has ended is known to have run${down ? ', once the line is back' : ''}`, async ({ page, standin, expectError }) => {
      const [first, second] = await failed(page, standin, 2);
      await page.goto(`/#/review/${first}`);
      const line = await losing(page, standin, expectError, `**/api/documents/${first}`);
      expectError(0, standin.url);
      await page.route(`**/api/documents/${first}/rerun`, async (route) => {
        await route.fetch();
        await filed(page, first);
        line.down = down;
        await route.abort();
      });
      await settle(page);
      await button(bar(page), 'Try again').click();
      if (down) {
        await expect(bar(page)).toContainText(DOUBT);
        await line.back();
      }
      await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
      await expect(toast(page)).toContainText('Reading it again');
    });
  }

  test('a lost Undo from the next document is read again, and nothing is sent without a press', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    await page.goto(`/#/review/${first}`);
    const left = page.locator('.rv-left');
    await expect(left).toHaveText(/left$/);
    const before = await left.textContent();
    await answer(page, 'First filed');
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    await expect(left).not.toHaveText(before);
    const line = await losing(page, standin, expectError, '**/api/history/*/undo', { method: 'POST' });
    await page.route(`**/api/documents/${first}`, (route) => (line.down ? route.abort() : route.fallback()));
    page.on('request', (r) => { if (r.url().endsWith('/undo') && !line.sent) line.down = true; });
    await settle(page);
    await button(toast(page), 'Undo').click();
    await expect(toast(page)).toContainText('“First filed” may or may not have been undone');
    await line.back();
    await expect(toast(page)).toContainText('“First filed”: 1 of 2 changes undone, 1 left');
    await expect(toast(page)).not.toContainText('may or may not', SOON);
    // Waiting again, so counted again.
    await expect(left).toHaveText(before);
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    expect(line.sent).toBe(1);
    await button(toast(page), 'Undo').click();
    await expect.poll(async () => (await read(page, first)).title).not.toBe('First filed');
  });

  test('an Undo that fails while the next document loads leaves the old field locked', async ({ page, standin, expectError }) => {
    const [first, second] = await waiting(page, standin, 2);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route(`**/api/documents/${second}`, async (route) => { await held; await route.fallback(); });
    await page.goto(`/#/review/${first}`);
    await page.route('**/api/history/*/undo', (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }));
    expectError(0, `${standin.url}/api/history/`);
    const field = await answer(page, 'First filed');
    await button(toast(page), 'Undo').click();
    await expect(toast(page)).toContainText('Not undone');
    await expect(field).not.toBeEditable();
    release();
  });

  test('a key save whose answer was lost says so', async ({ page, standin, expectError }) => {
    const [id] = await waiting(page, standin, 1);
    await rows(page, (docs) => docs.filter((d) => d.id === id).map((d) => ({ ...d, cause: 'no_key' })));
    await page.goto('/#/review');
    await losing(page, standin, expectError, '**/api/settings/ai', { method: 'PUT' });
    await settle(page);
    await button(bar(page), 'Add the key').click();
    const sheet = bar(page).getByRole('group', { name: /key$/ });
    await sheet.getByLabel('Key').fill('made-up');
    await button(sheet, 'Save and test').click();
    await expect(sheet).toContainText(DOUBT);
  });

  for (const [went, ways] of [['went to the Trash', ['trash']], ['went to the Trash and came back', ['trash', 'restore']]]) test(`an answer that never arrived is not said to be saved because its paper ${went}`, async ({ page, standin, expectError }) => {
    const [id] = await waiting(page, standin, 1);
    // The title it has already is what is picked, so that only the history can tell whether it was saved.
    const { title, file } = await read(page, id);
    const line = await losing(page, standin, expectError, `**/api/documents/${id}`, { made: false });
    page.on('request', (r) => { if (r.method() === 'PATCH') line.down = true; });
    await page.goto(`/#/review/${id}`);
    await settle(page);
    await keep(page).click();
    await expect(bar(page)).toContainText(DOUBT);
    for (const way of ways) {
      const moved = await page.request.post(`/api/documents/${id}/${way}`, { headers: headers(standin) });
      expect(moved.ok(), await moved.text()).toBe(true);
    }
    await line.back();
    await expect(bar(page)).toContainText(`Not saved: “${title || file}”`);
    await expect(bar(page)).not.toContainText('Your answer was saved.');
  });
});

test.describe('in Review, an answer that had gone through and leaves more to ask', () => {
  // The server has the title, and still asks about the document.
  async function half(page, standin, expectError, more) {
    await standin.control('/ai', { mode: 'error400' });
    const ids = [];
    for (let i = 0; i < 2; i++) {
      const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
      const [{ document_id: id }] = (await added.json()).results;
      await filed(page, id);
      ids.unshift(id);
      await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
        json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'title', why: 'Two titles fit it', others: [{ value: 'Mine' }] }] },
      }));
    }
    await rows(page);
    let saved = false;
    await page.route(`**/api/documents/${ids[0]}`, async (route) => {
      if (route.request().method() !== 'GET' || !saved) return route.fallback();
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), status: 'needs', ...more } });
    });
    const line = await losing(page, standin, expectError, `**/api/documents/${ids[0]}`);
    page.on('request', (r) => { if (r.method() === 'PATCH') { saved = true; line.down = true; } });
    await page.goto(`/#/review/${ids[0]}`);
    await expect(bar(page)).toBeVisible();
    await ready(page);
    await button(bar(page), 'Mine').click();
    await expect(bar(page)).toContainText(DOUBT);
    return { ids, line };
  }

  test('is said to be saved, not filed, once the line is back', async ({ page, standin, expectError }) => {
    const { line } = await half(page, standin, expectError);
    await line.back();
    await expect(toast(page)).toContainText('was saved');
    await expect(toast(page)).not.toContainText('Filed', SOON);
    await expect(bar(page)).toContainText('Two titles fit it');
  });

  test('and is in the Trash once the line is back, stays on show and is said to be sorted out', async ({ page, standin, expectError }) => {
    const { ids: [first], line } = await half(page, standin, expectError, { in_trash: true });
    await line.back();
    await expect(bar(page)).toContainText('already sorted out');
    await expect(bar(page)).toContainText('Your answer was saved.');
    await expect(page).toHaveURL(new RegExp(`#/review/${first}$`));
    await expect(toast(page)).not.toContainText('Filed', SOON);
  });

  test('and is in the Trash on coming back to it, is not said to be filed', async ({ page, standin, expectError }) => {
    const { ids: [, second], line } = await half(page, standin, expectError, { in_trash: true });
    await ready(page);
    await button(bar(page), 'Skip').click();
    await expect(page).toHaveURL(new RegExp(`#/review/${second}$`));
    // Back only now, or the paper is found in the Trash before it is left.
    line.down = false;
    await ready(page);
    await page.keyboard.press('ArrowLeft');
    await expect(bar(page)).toContainText('already sorted out');
    await expect(bar(page)).toContainText('Your answer was saved.');
    await expect(toast(page)).not.toContainText('Filed', SOON);
  });
});

for (const twin of [true, false]) {
  test(`in Review, a change of apostrophe that never arrived ${twin ? 'is not called saved where both spellings are stored' : 'reads as saved where the name has one spelling'}`, async ({ page, standin, expectError }) => {
    await standin.control('/ai', { mode: 'error400' });
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    await standin.control('/ai', { mode: 'ok' });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure', doubts: [{ field: 'sender', why: 'Hard to read', others: [{ value: 'Lee’s' }] }] },
    }));
    const values = [{ id: 9001, name: 'Lee’s' }, ...(twin ? [{ id: 9002, name: "Lee's" }] : [])];
    await page.route('**/api/values/sender**', (route) => route.fulfill({ json: { values } }));
    // The first answer is made and its reply lost, with the line down; the second never arrives.
    let changes = 0;
    let down = false;
    for (let i = 0; i < 20; i++) expectError(0, standin.url);
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() === 'PATCH') {
        if (!changes++) { await route.fetch(); down = true; }
        return route.abort();
      }
      if (down) return route.abort();
      await route.fallback();
    });
    await page.goto(`/#/review/${id}`);
    await expect(bar(page)).toBeVisible();
    await ready(page);
    await button(bar(page), 'Lee’s').click();
    await expect(bar(page)).toContainText(DOUBT);
    down = false;
    await ready(page);
    await button(bar(page), 'Someone else…').click();
    const field = bar(page).getByRole('textbox', { name: 'Sender' });
    await field.fill("Lee's");
    await field.press('Enter');
    await expect.poll(() => changes).toBe(2);
    if (twin) await expect(bar(page)).toContainText('Not saved');
    else await expect(toast(page)).toContainText('Filed from Lee');
    expect((await read(page, id)).sender.name).toBe('Lee’s');
  });
}
