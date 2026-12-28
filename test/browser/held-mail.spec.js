const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');

const row = (page, subject) => page.locator('.held-row', { hasText: subject });
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const choice = (scope, name) => scope.getByRole('radio', { name: new RegExp(`^${name}`) });

// Stands in for fields the server may send with held mail.
async function holds(page, rows) {
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    const response = await route.fetch();
    const held = rows().map((m, i) => ({ id: 9000 + i, from: 'sam@example.net', subject: `Letter ${i}`, files: 1, received_at: '2026-03-04T12:00:00Z', ...m }));
    await route.fulfill({ response, json: { ...await response.json(), held } });
  });
}

test('a stranger’s mail is shown as plain text and Discard is sent once', async ({ page, standin }) => {
  const subject = `<img src=x onerror=alert(1)> ${Date.now()}`;
  await standin.control('/mail', { from: 'robin@example.net', subject });
  await expect.poll(async () => (await (await page.request.get('/api/activity')).json()).held.map((m) => m.subject)).toContain(subject);

  let release;
  const released = new Promise((resolve) => { release = resolve; });
  let drops = 0;
  await page.route('**/api/held/*/drop', async (route) => {
    drops++;
    await released;
    await route.continue();
  });
  await page.goto('/#/activity');
  const mail = row(page, subject);
  await expect(mail).toContainText('robin@example.net');
  await expect(mail.locator('img')).toHaveCount(0);
  await button(mail, 'Discard').click();
  await expect(button(mail, 'Discard')).toBeDisabled();
  await expect(button(mail, 'File…')).toBeDisabled();
  release();
  await expect(page.locator('.toast')).toContainText('Message discarded');
  await expect(button(page.locator('.toast'), 'Undo')).toBeVisible();
  // The row goes once the list has been read again, which can be slow.
  await expect(mail).toHaveCount(0, { timeout: 20_000 });
  expect(drops).toBe(1);
});

test('allowing the sender is offered only when it may be trusted', async ({ page }) => {
  const long = 'x'.repeat(200);
  await holds(page, () => [
    { subject: 'Forged', reason: 'auth', can_allow: true, from: `${long}@example.net` },
    { subject: 'Stranger', reason: 'unknown', can_allow: true },
    { subject: 'Refused', reason: 'no_upload', can_allow: false },
    { subject: 'Nobody', from: '' },
    { subject: 'Whole domain', from: '*@example.net' },
    { subject: long, reason: '' },
    { subject: 'Empty', reason: 'no_document', can_allow: true },
    { subject: 'Halfway', reason: 'failed', can_allow: true, filed: 1 },
    { subject: 'Crowded', reason: 'in_part', can_allow: true, filed: 50 },
  ]);
  await page.goto('/#/activity');
  await expect(row(page, 'Crowded')).toContainText('Not all of it was filed');
  await expect(row(page, 'Forged')).toContainText('May be forged');
  await expect(row(page, 'Empty')).toContainText('Nothing in it can be filed');
  await expect(row(page, 'Halfway')).toContainText('Partly filed: 1 document is in the archive.');
  const dialog = page.getByRole('dialog');
  await button(row(page, 'Stranger'), 'File…').click();
  await expect(dialog.getByRole('radio')).toHaveCount(2);
  await expect(choice(dialog, 'Only this email')).toBeChecked();
  await expect(choice(dialog, 'Only this email')).toBeFocused();
  await button(dialog, 'Close').click();
  await expect(dialog).toHaveCount(0);
  for (const subject of ['Refused', 'Nobody', 'Whole domain', 'Forged']) {
    await button(row(page, subject), 'File…').click();
    await expect(button(dialog, 'File once')).toBeVisible();
    await expect(dialog.getByRole('radio')).toHaveCount(0);
    await expect(button(dialog, 'Allow and file')).toHaveCount(0);
    if (subject !== 'Forged') {
      await button(dialog, 'Close').click();
      await expect(dialog).toHaveCount(0);
    }
  }
  await expect(dialog).toContainText(`${long}@example.net. It could not be checked that this sender really sent it, so it may be forged.`);
  await expect(dialog.getByRole('combobox', { name: 'File as' })).toHaveAccessibleDescription('It is filed with this person’s permissions. The sender is not added to Who can send things in.');
  await noSidewaysScroll(page);
});

test('a drop the server can take back offers Undo', async ({ page }) => {
  let dropped = false;
  await holds(page, () => (dropped ? [] : [{ subject: 'Come back' }]));
  await page.route('**/api/held/9000/drop', (route) => { dropped = true; return route.fulfill({ json: { undo: true } }); });
  await page.route('**/api/held/9000/undrop', (route) => { dropped = false; return route.fulfill({ status: 204 }); });
  await page.goto('/#/activity');
  await button(row(page, 'Come back'), 'Discard').click();
  await expect(row(page, 'Come back')).toHaveCount(0);
  await button(page.locator('.toast'), 'Undo').click();
  await expect(row(page, 'Come back')).toBeVisible();
});

test('a held email opens as a page with its words as text, and its attachments as pictures', async ({ page, expectError }) => {
  await holds(page, () => [{ subject: 'Two files', files: 2, can_allow: true }]);
  let asked = 0;
  await page.route('**/api/held/9000/files', (route) => (asked++
    ? route.fulfill({ json: { files: [{ name: 'scan.pdf', size: 2048 }, { name: '<b>odd</b>.zip', size: 10 }] } })
    : route.fulfill({ status: 500, json: { error: 'Could not list the files' } })));
  const words = `<img src=x onerror=alert(1)>\nhttps://evil.example/${'x'.repeat(300)}`;
  await page.route('**/api/held/9000/text', (route) => route.fulfill({ json: { text: words, cut: true } }));
  // A 1x1 picture.
  const picture = Buffer.from('R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==', 'base64');
  await page.route('**/api/held/9000/files/0/preview', (route) => route.fulfill({ contentType: 'image/gif', body: picture }));
  await page.route('**/api/held/9000/files/1/preview', (route) => route.fulfill({ status: 404, json: { error: 'no preview' } }));
  expectError(500, '/api/held/9000/files');
  expectError(404, '/api/held/9000/files/1/preview');

  await page.goto('/#/activity');
  // Anywhere on the row, not only its subject.
  await row(page, 'Two files').click({ position: { x: 8, y: 8 } });
  await expect(page).toHaveURL(/#\/activity\/9000$/);
  await expect(page.locator('#page')).toBeFocused();
  const email = page.getByRole('region', { name: 'The email' });
  await expect(email.getByRole('group')).toHaveText(words, { useInnerText: true });
  await expect(email.locator('a, img')).toHaveCount(0);
  await expect(email).toContainText('Only the beginning of the email is shown.');
  await noSidewaysScroll(page);
  const files = page.getByRole('region', { name: 'Attachments' });
  await expect(files).toContainText('Could not list the files');
  await button(files, 'Try again').click();
  await expect(files).toBeFocused();
  await expect(files).toContainText('<b>odd</b>.zip');
  await expect(files.getByRole('img', { name: 'First page of scan.pdf' })).toBeVisible();
  // A lazy picture is asked for only once it is near the screen.
  await files.locator('figure').nth(1).scrollIntoViewIfNeeded();
  await expect(files).toContainText('No preview of this file');
  await page.getByRole('link', { name: 'Activity' }).and(page.locator('.letter-back')).click();
  await expect(row(page, 'Two files')).toBeVisible();
});

test('a held email with no words says so, and discarding it goes back to the list', async ({ page, standin }) => {
  const subject = `Opened ${Date.now()}`;
  await standin.control('/mail', { from: 'robin@example.net', subject });
  let mail;
  await expect.poll(async () => (mail = (await (await page.request.get('/api/activity')).json()).held.find((m) => m.subject === subject))).toBeTruthy();
  await page.goto(`/#/activity/${mail.id}`);
  await expect(page.getByRole('heading', { name: subject })).toBeVisible();
  await expect(page.getByRole('region', { name: 'The email' })).toHaveText('This email has no words.');
  await button(page.locator('.letter'), 'Discard').click();
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(row(page, subject)).toHaveCount(0);
  await expect(button(page.locator('.toast'), 'Undo')).toBeVisible();

  await page.goto(`/#/activity/${mail.id}`);
  await expect(page.getByRole('heading', { name: 'That message is no longer held' })).toBeVisible();
});

test('an email handled by someone else while its page is open is said to be gone', async ({ page }) => {
  let gone = false;
  await holds(page, () => (gone ? [] : [{ subject: 'Taken', files: 0 }]));
  await page.route('**/api/held/9000/files', (route) => route.fulfill({ json: { files: [] } }));
  await page.route('**/api/held/9000/text', (route) => route.fulfill({ json: { text: 'Hello' } }));
  await page.goto('/#/activity/9000');
  await expect(page.getByRole('heading', { name: 'Taken' })).toBeVisible();
  gone = true;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(page.locator('.toast')).toContainText('already gone');
});

test('a link to held mail tells someone who may not see it just that', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), all_collections: false } });
  });
  await holds(page, () => []);
  await page.goto('/#/activity/9000');
  await expect(page.getByRole('heading', { name: 'Held mail isn’t available to you' })).toBeVisible();
});

test('a second drop keeps the first one’s Undo, by keyboard too', async ({ page }) => {
  const gone = new Set();
  await holds(page, () => [{ id: 9000, subject: 'First' }, { id: 9001, subject: 'Second' }].filter((m) => !gone.has(m.id)));
  await page.route(/\/api\/held\/\d+\/(un)?drop$/, (route) => {
    const [id, op] = route.request().url().split('/').slice(-2);
    if (op === 'drop') gone.add(Number(id));
    else gone.delete(Number(id));
    return route.fulfill(op === 'drop' ? { json: { undo: true } } : { status: 204 });
  });
  await page.goto('/#/activity');
  for (const subject of ['First', 'Second']) {
    await button(row(page, subject), 'Discard').press('Enter');
    await expect(row(page, subject)).toHaveCount(0);
  }
  await expect(page.locator('.toast')).toContainText('2 messages discarded');
  await page.keyboard.press('Control+z');
  await expect(row(page, 'First')).toBeVisible();
  await expect(row(page, 'Second')).toBeVisible();
});

test('Undo brings back what it can and says how much that was', async ({ page, expectError }) => {
  const gone = new Set();
  await holds(page, () => [{ id: 9000, subject: 'First' }, { id: 9001, subject: 'Second' }].filter((m) => !gone.has(m.id)));
  await page.route('**/api/held/*/drop', (route) => { gone.add(Number(route.request().url().split('/').at(-2))); return route.fulfill({ json: { undo: true } }); });
  await page.route('**/api/held/9000/undrop', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await page.route('**/api/held/9001/undrop', (route) => { gone.delete(9001); return route.fulfill({ status: 204 }); });
  expectError(404, '/api/held/9000/undrop');
  await page.goto('/#/activity');
  for (const subject of ['First', 'Second']) {
    await button(row(page, subject), 'Discard').click();
    await expect(row(page, subject)).toHaveCount(0);
  }
  await button(page.locator('.toast'), 'Undo').click();
  await expect(row(page, 'Second')).toBeVisible();
  await expect(page.locator('.toast', { hasText: 'Brought back' })).toBeVisible();
  await expect(page.locator('.toast')).toHaveText(['Brought back 1 of 2 messages. The rest were no longer discarded.'], SOON);
});

test('mail someone else has dealt with is said to be gone and leaves the list', async ({ page, expectError }) => {
  let gone = false;
  await holds(page, () => (gone ? [] : [{ subject: 'Taken' }]));
  await page.route('**/api/held/9000/drop', (route) => { gone = true; return route.fulfill({ status: 404, json: { error: 'not found' } }); });
  expectError(404, '/api/held/9000/drop');
  await page.goto('/#/activity');
  await button(row(page, 'Taken'), 'Discard').click();
  await expect(page.locator('.toast')).toContainText('already gone');
  await expect(row(page, 'Taken')).toHaveCount(0);
});

test('allowing a sender and filing once say only what happens', async ({ page }) => {
  await holds(page, () => [{ subject: 'Hello', reason: 'unknown', can_allow: true }]);
  await page.route('**/api/held/9000/allow', (route) => route.fulfill({ json: { mails_filed: 2, documents_filed: 3, held_unverified: 1, held_kept: 1 } }));
  let documents = 0;
  await page.route('**/api/held/9000/accept', (route) => route.fulfill({ json: { documents_filed: documents, kept: documents++ !== 1 } }));
  await page.goto('/#/activity');
  const dialog = page.getByRole('dialog');
  const toast = page.locator('.toast');

  await button(row(page, 'Hello'), 'File…').click();
  // Pressing a button of the row does not open the email.
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(dialog).toContainText('sam@example.net. The sender is not listed under Who can send things in.');
  await expect(dialog).toContainText('It is filed with this person’s permissions.');
  await button(dialog, 'File once').click();
  await expect(toast).toContainText('The message gave no document to file, so it stays held');
  await button(row(page, 'Hello'), 'File…').click();
  await button(dialog, 'File once').click();
  await expect(toast).toContainText('1 document sent for filing');
  await button(row(page, 'Hello'), 'File…').click();
  await button(dialog, 'File once').click();
  await expect(toast).toContainText('2 documents sent for filing. Not all of the message was filed, so it stays held');

  await button(row(page, 'Hello'), 'File…').click();
  await expect(choice(dialog, 'Only this email')).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(choice(dialog, 'This sender from now on')).toBeChecked();
  await expect(button(dialog, 'File once')).toHaveCount(0);
  await expect(dialog).toContainText('Their mail is filed with this person’s permissions.');
  await choice(dialog, 'Only this email').click();
  await expect(button(dialog, 'File once')).toBeVisible();
  await expect(dialog).toContainText('It is filed with this person’s permissions.');
  await choice(dialog, 'This sender from now on').click();
  await expect(choice(dialog, 'This sender from now on')).toContainText('Also files their other held mail and what they send later. Mail that fails the sender check, or cannot be filed whole, stays held.');
  await button(dialog, 'Allow and file').click();
  await expect(toast).toContainText('sam@example.net allowed. 3 documents sent for filing from 2 messages. 1 message stays held, not verified. 1 message stays held; its row says why.');
});

test('a row’s two buttons share a line, beside the words or under them', async ({ page, isMobile }) => {
  await holds(page, () => [{ subject: 'Hello', reason: 'unknown', can_allow: true }]);
  await page.goto('/#/activity');
  const mail = row(page, 'Hello');
  const [file, discard, words] = await Promise.all([button(mail, 'File…'), button(mail, 'Discard'), mail.locator('.grow')].map((l) => l.boundingBox()));
  expect(discard.y).toBe(file.y);
  if (isMobile) {
    expect(file.y).toBeGreaterThanOrEqual(words.y + words.height);
    expect(Math.abs(discard.width - file.width)).toBeLessThan(1);
  } else {
    expect(file.x).toBeGreaterThanOrEqual(words.x + words.width);
  }
});

test('held mail is offered only to people who may add files, and a refusal says why', async ({ page, standin, expectError }) => {
  const subject = `Who may file ${Date.now()}`;
  await standin.control('/mail', { from: 'robin@example.net', subject });
  let mail;
  await expect.poll(async () => (mail = (await (await page.request.get('/api/activity')).json()).held.find((m) => m.subject === subject))).toBeTruthy();
  const { users } = await (await page.request.get('/api/users')).json();
  const robin = users.find((u) => u.name.startsWith('Robin'));
  await page.goto('/#/activity');
  await button(row(page, subject), 'File…').click();
  const choices = page.getByRole('dialog').getByRole('combobox', { name: 'File as' }).locator('option');
  await expect(choices.filter({ hasText: 'Alex' })).toHaveCount(1);
  await expect(choices.filter({ hasText: robin.name })).toHaveCount(0);
  // Someone's rights may be taken away while the list is open, so the server still says why.
  const refused = await page.request.post(`/api/held/${mail.id}/accept`, { headers: { 'X-Archive': '1', Origin: standin.url }, data: { user_id: robin.id } });
  expect(refused.status()).toBe(403);
  expect((await refused.json()).error).toContain('may not add documents');
});

test('a list of people that is slow shows as being fetched, and one that fails is said rather than read as nobody', async ({ page, expectError }) => {
  await holds(page, () => [{ subject: 'Waiting', can_allow: true }]);
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/users', async (route) => {
    await gate;
    await route.fulfill({ status: 500, json: { error: 'Something went wrong' } });
  });
  expectError(500, '/api/users');
  await page.goto('/#/activity');
  const choose = button(row(page, 'Waiting'), 'File…');
  await choose.click();
  await expect(choose).toHaveAttribute('aria-busy', 'true');
  release();
  await expect(page.locator('.toast.bad')).toContainText('could not be loaded');
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('a long subject with no spaces is not cut off on the email’s own page', async ({ page }) => {
  await holds(page, () => [{ subject: `Re:${'abcdefghij'.repeat(12)}` }]);
  await page.route('**/api/held/9000/files', (route) => route.fulfill({ json: { files: [] } }));
  await page.route('**/api/held/9000/text', (route) => route.fulfill({ json: { text: '' } }));
  const heading = page.getByRole('heading', { level: 1, name: /^Re:/ });
  for (const width of [320, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/#/activity/9000');
    await expect(heading).toBeVisible();
    expect(await heading.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
  }
});
