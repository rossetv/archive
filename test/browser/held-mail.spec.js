const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { noSidewaysScroll, ready, SOON } = require('./support/helpers');

const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const radio = (scope, name) => scope.getByRole('radio', { name: new RegExp(`^${name}`) });
const post = (page) => page.locator('.dk-post, .dk-post-large');
const panel = (page) => page.getByRole('dialog', { name: 'Held mail' });
const envelope = (page, subject) => page.getByRole('button', { name: `Open “${subject}”` });
const toast = (page) => page.locator('.toast');

const press = async (page, target, key) => {
  await expect(target).toBeVisible();
  await ready(page);
  if (key) await target.press(key);
  else await target.click();
};

// Stands in for fields the server may send with held mail. words and files answer for every message, and also
// changes what else the answer says.
async function holds(page, rows, { words = { text: '' }, files = [], also = () => ({}) } = {}) {
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    const response = await route.fetch();
    const held = rows().map((m, i) => ({ id: 9000 + i, from: 'sam@example.net', subject: `Letter ${i}`, files: 1, reason: 'unknown', can_allow: true, received_at: '2026-03-04T12:00:00Z', ...m }));
    const json = await response.json();
    await route.fulfill({ response, json: { ...json, held, ...also(json) } });
  });
  await page.route('**/api/held/*/text', (route) => route.fulfill({ json: words }));
  await page.route('**/api/held/*/files', (route) => route.fulfill({ json: { files } }));
}

// Whether papers lie on the pile, and so whether the envelopes are the small stack or stand in its place.
async function papersLie(page, lie) {
  const stub = 'export const mount = () => {}, feed = () => {}, grow = () => {}, shrink = () => {}, move = () => {}, unmount = () => {}, mayLeave = () => true, keepClear = () => {}, putOn = (el) => el.focus({ preventScroll: true }), canGoBack = () => false, goBack = () => {};'
    + 'export const lies = () => (window.papers ? "mine" : "");';
  await page.route('**/js/activity/pile.js', (route) => route.fulfill({ contentType: 'text/javascript', body: stub }));
  await page.addInitScript((papers) => { window.papers = papers; }, lie);
}

const arrives = async (page, standin, subject) => {
  await standin.control('/mail', { from: 'robin@example.net', subject });
  let mail;
  await expect.poll(async () => (mail = (await (await page.request.get('/api/activity')).json()).held.find((m) => m.subject === subject))).toBeTruthy();
  return mail;
};

test('a stranger’s mail is plain text on its envelope and opened, and Discard is sent once', async ({ page, standin }) => {
  const subject = `<img src=x onerror=alert(1)> ${Date.now()}`;
  await arrives(page, standin, subject);
  let release;
  const released = new Promise((resolve) => { release = resolve; });
  let drops = 0;
  let filed = 0;
  await page.route('**/api/held/*/accept', (route) => { filed++; return route.fulfill({ json: {} }); });
  await page.route('**/api/held/*/drop', async (route) => {
    drops++;
    await released;
    await route.continue();
  });
  await page.goto('/#/activity');
  await expect(post(page)).toContainText('robin@example.net');
  await expect(post(page).locator('img')).toHaveCount(0);
  await press(page, envelope(page, subject));
  await expect(panel(page).getByRole('heading', { name: subject })).toBeVisible();
  await expect(panel(page).getByRole('article')).toContainText('robin@example.net');
  await expect(panel(page).locator('.dk-letter a, .dk-letter img')).toHaveCount(0);
  await press(page, button(panel(page), 'Discard'));
  await expect(button(panel(page), 'Discard')).toHaveAttribute('aria-busy', 'true');
  await button(panel(page), 'Discard').click({ force: true });
  await button(panel(page), 'File once').click({ force: true });
  release();
  await expect(toast(page)).toContainText('Message discarded');
  await expect(button(toast(page), 'Undo')).toBeVisible();
  await expect(envelope(page, subject)).toHaveCount(0);
  expect([drops, filed]).toEqual([1, 0]);
});

test('allowing the sender is offered only when it may be trusted, and each reason is said in full', async ({ page }) => {
  const rows = [
    { subject: 'Forged', reason: 'auth', from: `${'x'.repeat(200)}@example.net` },
    { subject: 'Stranger' },
    { subject: 'Refused', reason: 'no_upload', can_allow: false },
    { subject: 'Nobody', from: '' },
    { subject: 'Domain', from: '*@example.net' },
    { subject: 'Empty', reason: 'no_document', files: 0, can_allow: false },
    { subject: 'Halfway', reason: 'failed', filed: 1 },
    { subject: 'Crowded', reason: 'in_part', filed: 50 },
  ];
  await holds(page, () => rows);
  await page.goto('/#/activity/9000');
  const open = panel(page);
  const main = open.locator('.btn.primary');
  const next = open.getByRole('radiogroup', { name: 'Next time' });
  const says = async (i, heading, why, allow, mainButton) => {
    await page.evaluate((id) => { location.hash = `#/activity/${id}`; }, 9000 + i);
    await expect(open.getByRole('heading', { name: heading })).toBeVisible();
    await expect(open.locator('.dk-why')).toHaveText(why);
    await expect(next).toHaveCount(allow ? 1 : 0);
    await expect(button(open, 'Allow and file')).toHaveCount(0);
    await expect(main).toHaveText(mainButton);
  };
  await says(0, 'File this email?', /could not be checked.*forged/, false, 'Discard');
  await says(1, 'File this email?', 'You haven’t said this sender may send things in. The AI has not read it.', true, 'File once');
  await says(2, 'File this email?', /may not upload documents/, false, 'File once');
  await says(3, 'File this email?', /has not read it/, false, 'File once');
  await says(4, 'File this email?', /has not read it/, false, 'File once');
  await says(5, 'Nothing here to file', 'It has nothing Archive can file.', false, 'Discard');
  await says(6, 'File the rest?', 'Filing it failed. Partly filed: 1 paper is in the archive. File it once more for the next files it holds.', true, 'File once');
  await says(7, 'File the rest?', /^Partly filed: 50 papers .*ask for what is missing in another message\.$/, true, 'File once');
  await noSidewaysScroll(page);
});

// Whether a paper waits decides which of the two the envelopes are.
for (const [where, lie] of [['the small stack', 'mine'], ['the large envelopes', '']]) {
  test(`mail with a virus can only be discarded, and nothing of it is opened, on ${where}`, async ({ page }) => {
    await papersLie(page, lie);
    await holds(page, () => [{ subject: 'Infected', reason: 'virus', can_allow: false }], { files: [{ name: 'invoice.pdf', size: 1024 }] });
    const opened = [];
    page.on('request', (r) => { if (/\/api\/held\/\d+\/(text|files\/)/.test(r.url())) opened.push(r.url()); });
    await page.goto('/#/activity');
    await expect(post(page)).toContainText(/virus/i);
    await expect(button(post(page), 'File…')).toHaveCount(0);
    await expect(post(page).locator('.btn')).toHaveText(['Discard']);
    await page.evaluate(() => { location.hash = '#/activity/9000'; });
    const open = panel(page);
    await expect(open.getByRole('heading', { name: 'This one holds a virus' })).toBeVisible();
    await expect(open.locator('.dk-why')).toHaveText('Amazon’s virus check found a virus in it, so it can’t be filed.');
    await expect(open).toContainText('Archive doesn’t open a message with a virus.');
    await expect(open).toContainText('invoice.pdf');
    await expect(open.locator('.dk-mailacts button')).toHaveText(['Discard']);
    await expect(open.getByRole('radiogroup')).toHaveCount(0);
    await expect(open.locator('.dk-will')).toHaveCount(0);
    expect(opened).toEqual([]);
    await noSidewaysScroll(page);
  });
}

test('a drop the server can take back offers Undo', async ({ page }) => {
  let dropped = false;
  await holds(page, () => (dropped ? [] : [{ subject: 'Come back' }]));
  await page.route('**/api/held/9000/drop', (route) => { dropped = true; return route.fulfill({ json: { undo: true } }); });
  await page.route('**/api/held/9000/undrop', (route) => { dropped = false; return route.fulfill({ status: 204 }); });
  await page.goto('/#/activity');
  await press(page, button(post(page), 'Discard'));
  await expect(envelope(page, 'Come back')).toHaveCount(0);
  await button(toast(page), 'Undo').click();
  await expect(envelope(page, 'Come back')).toBeVisible();
});

test('Enter held on Discard on the desk discards one letter', async ({ page }) => {
  const gone = new Set();
  await holds(page, () => [{ id: 9000, subject: 'First' }, { id: 9001, subject: 'Second' }, { id: 9002, subject: 'Third' }].filter((m) => !gone.has(m.id)));
  await page.route('**/api/held/*/drop', (route) => {
    gone.add(Number(route.request().url().split('/').at(-2)));
    return route.fulfill({ json: { undo: true } });
  });
  await page.goto('/#/activity');
  await expect(post(page)).toBeVisible();
  await ready(page);
  await button(post(page), 'Discard').focus();
  await page.keyboard.down('Enter');
  await expect(envelope(page, 'First')).toHaveCount(0);
  await expect(button(post(page), 'Discard')).toBeFocused();
  // The key repeats once the next letter's button is old enough to take a press.
  await ready(page);
  await page.keyboard.down('Enter');
  await page.keyboard.up('Enter');
  await ready(page);
  expect([...gone]).toEqual([9000]);
});

test('a discard answered after Activity was left and opened again shows no error', async ({ page }) => {
  const gone = new Set();
  await holds(page, () => [{ subject: 'Slow' }].filter(() => !gone.has(9000)));
  let release;
  const released = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/held/9000/drop', async (route) => { await released; gone.add(9000); await route.fulfill({ json: { undo: true } }); });
  await page.goto('/#/activity');
  await press(page, button(post(page), 'Discard'));
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.dk')).toHaveCount(0);
  // The desk's first read is still on its way as the answer arrives.
  let read;
  const reading = new Promise((resolve) => { read = resolve; });
  let asked = false;
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    if (!asked) { asked = true; await reading; }
    await route.fallback();
  });
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect.poll(() => asked).toBe(true);
  release();
  await expect(toast(page)).toContainText('Message discarded');
  read();
  await expect(page.getByRole('heading', { level: 1, name: 'Activity' })).toBeVisible();
  await expect(envelope(page, 'Slow')).toHaveCount(0);
  await expect(toast(page)).toHaveCount(1);
});

test('a discarded letter that is brought back lies on top again', async ({ page }) => {
  const gone = new Set();
  await holds(page, () => [{ id: 9000, subject: 'First' }, { id: 9001, subject: 'Second' }].filter((m) => !gone.has(m.id)));
  await page.route(/\/api\/held\/\d+\/(un)?drop$/, (route) => {
    const [id, op] = route.request().url().split('/').slice(-2);
    if (op === 'drop') gone.add(Number(id));
    else gone.delete(Number(id));
    return route.fulfill(op === 'drop' ? { json: { undo: true } } : { status: 204 });
  });
  await page.goto('/#/activity');
  const top = post(page).locator('.dk-envs button').first();
  await press(page, button(post(page), 'Discard'));
  await expect(top).toHaveAccessibleName(/Second/);
  await button(toast(page), 'Undo').click();
  await expect(top).toHaveAccessibleName(/First/);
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
    await press(page, button(post(page), 'Discard'), 'Enter');
    await expect(envelope(page, subject)).toHaveCount(0);
  }
  await expect(toast(page)).toContainText('2 messages discarded');
  await page.keyboard.press('Control+z');
  await expect(envelope(page, 'First')).toBeVisible();
  await expect(envelope(page, 'Second')).toBeAttached();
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
    await press(page, button(post(page), 'Discard'));
    await expect(envelope(page, subject)).toHaveCount(0);
  }
  await button(toast(page), 'Undo').click();
  await expect(envelope(page, 'Second')).toBeVisible();
  await expect(page.locator('.toast', { hasText: 'Brought back' })).toHaveText('Brought back 1 of 2 messages. The rest were no longer discarded.', SOON);
});

test('mail someone else has dealt with is said to be gone and leaves the desk', async ({ page, expectError }) => {
  let gone = false;
  await holds(page, () => (gone ? [] : [{ subject: 'Taken' }]));
  await page.route('**/api/held/9000/drop', (route) => { gone = true; return route.fulfill({ status: 404, json: { error: 'not found' } }); });
  expectError(404, '/api/held/9000/drop');
  await page.goto('/#/activity');
  await press(page, button(post(page), 'Discard'));
  await expect(toast(page)).toContainText('already gone');
  await expect(envelope(page, 'Taken')).toHaveCount(0);
});

test('an email handled by someone else while it is open gives way to the next one', async ({ page }) => {
  let gone = false;
  await holds(page, () => [{ id: 9000, subject: 'Taken' }, { id: 9001, subject: 'Still here' }].slice(gone ? 1 : 0));
  await page.goto('/#/activity/9000');
  await expect(panel(page).getByRole('heading', { name: 'Taken' })).toBeVisible();
  gone = true;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(page).toHaveURL(/#\/activity\/9001$/);
  await expect(panel(page).getByRole('heading', { name: 'Still here' })).toBeVisible();
  await expect(toast(page)).toContainText('already gone');
});

test('discarding an opened email shows the next, and after the last the desk', async ({ page }) => {
  const gone = new Set();
  await holds(page, () => [{ id: 9000, subject: 'One' }, { id: 9001, subject: 'Two' }].filter((m) => !gone.has(m.id)));
  await page.route('**/api/held/*/drop', (route) => { gone.add(Number(route.request().url().split('/').at(-2))); return route.fulfill({ json: { undo: true } }); });
  await page.goto('/#/activity');
  await press(page, envelope(page, 'One'));
  await press(page, button(panel(page), 'Discard'));
  await expect(panel(page).getByRole('heading', { name: 'Two' })).toBeVisible();
  await expect(panel(page).getByRole('navigation', { name: 'Letters waiting' }).getByRole('button')).toHaveCount(1);
  await press(page, button(panel(page), 'Discard'));
  await expect(panel(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/activity$/);
});

test('a link to held mail tells someone who may not see it just that, and shows no envelope', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), all_collections: false } });
  });
  await holds(page, () => [{ subject: 'Not yours' }]);
  await page.goto('/#/activity/9000');
  await expect(toast(page)).toContainText('Held mail isn’t available to you. Only an admin who sees every collection can open it.');
  await expect(page).toHaveURL(/#\/activity$/);
  await expect(panel(page)).toHaveCount(0);
  await expect(post(page)).toHaveCount(0);
});

test('an opened email shows its words as text and its attachments as pictures', async ({ page, expectError }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  // A name cut short could hide what kind of file it is.
  const long = 'Statement_of_account_for_December_2026_final_copy.pdf.exe';
  const words = `<img src=x onerror=alert(1)>\nhttps://evil.example/${'x'.repeat(300)}`;
  await holds(page, () => [{ subject: 'Two files', files: 2 }], { words: { text: words, cut: true } });
  let asked = 0;
  await page.route('**/api/held/9000/files', (route) => (asked++
    ? route.fulfill({ json: { files: [{ name: long, size: 2048 }, { name: '<b>odd</b>.zip', size: 10 }] } })
    : route.fulfill({ status: 500, json: { error: 'Could not list the files' } })));
  // A 1x1 picture.
  const picture = Buffer.from('R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==', 'base64');
  await page.route('**/api/held/9000/files/0/preview', (route) => route.fulfill({ contentType: 'image/gif', body: picture }));
  await page.route('**/api/held/9000/files/1/preview', (route) => route.fulfill({ status: 404, json: { error: 'no preview' } }));
  expectError(500, '/api/held/9000/files');
  expectError(404, '/api/held/9000/files/1/preview');

  await page.goto('/#/activity/9000');
  const email = panel(page).getByRole('article', { name: 'The email' });
  await expect(email.getByRole('group', { name: 'Words of the email' })).toHaveText(words, { useInnerText: true });
  await expect(email.locator('a, img')).toHaveCount(0);
  await expect(email).toContainText('Only the beginning of the email is shown.');
  await noSidewaysScroll(page);
  const files = panel(page).getByRole('region', { name: 'Attachments' });
  await expect(files).toContainText('Could not list the files');
  await button(files, 'Try again').click();
  await expect(files).toBeFocused();
  await expect(files.locator('figcaption')).toHaveText([`${long} · 2 KB`, '<b>odd</b>.zip · 1 KB']);
  const cut = await files.locator('figcaption').first().evaluate((el) => [el, ...el.querySelectorAll('*')].some((x) => x.clientWidth > 0 && x.scrollWidth > x.clientWidth));
  expect(cut).toBe(false);
  await expect(files.getByRole('img', { name: `First page of ${long}` })).toBeVisible();
  // A lazy picture is asked for only once it is near the screen.
  await files.locator('figure').nth(1).scrollIntoViewIfNeeded();
  await expect(files).toContainText('No preview of this file');
});

test('on a phone the bar says as whom an email will be filed and for how long, and leads to the choices', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await holds(page, () => [{ subject: 'Hello' }], { words: { text: 'A line of the email.\n'.repeat(30) } });
  await page.goto('/#/activity/9000');
  const who = panel(page).getByRole('radiogroup', { name: 'File as' });
  const name = (await who.getByRole('radio').first().locator('bdi').textContent()).trim();
  const will = panel(page).getByRole('button', { name: /^Will be filed/ });
  await expect(will).toHaveText(`Will be filed as ${name}, only this email`);
  await expect(who).not.toBeInViewport();
  await ready(page);
  await will.click();
  await expect(who).toBeInViewport({ ratio: 0.99 });
  const choices = await who.boundingBox();
  expect(choices.y + choices.height).toBeLessThanOrEqual((await will.boundingBox()).y);
  await radio(panel(page), 'This sender from now on').click();
  await expect(will).toHaveText(`Will be filed as ${name}, and this sender from now on`);
});

test('an email with no words and nothing with it says both', async ({ page }) => {
  await holds(page, () => [{ subject: 'Bare', files: 0 }]);
  await page.goto('/#/activity/9000');
  await expect(panel(page)).toContainText('This email has no words.');
  await expect(panel(page)).toContainText('Nothing came with this email.');
});

test('what is chosen once a filing is answered stays chosen, though the desk is still being read again', async ({ page }) => {
  await holds(page, () => [{ subject: 'Hello' }]);
  await page.route('**/api/held/9000/accept', (route) => route.fulfill({ json: { documents_filed: 0 } }));
  await page.goto('/#/activity/9000');
  const open = panel(page);
  await expect(button(open, 'File once')).toBeEnabled();
  let release;
  const held = new Promise((done) => { release = done; });
  await page.route(/\/api\/activity(\?|$)/, async (route) => {
    await held;
    await route.fallback();
  });
  const always = radio(open, 'This sender from now on');
  await press(page, button(open, 'File once'));
  await expect(toast(page)).toContainText('so it stays held');
  await always.click();
  await expect(always).toBeChecked();
  const read = page.waitForResponse(/\/api\/activity(\?|$)/);
  release();
  await read;
  await expect(button(open, 'Allow and file')).not.toHaveAttribute('aria-busy');
  await expect(always).toBeChecked();
});

test('filing once and allowing a sender send the chosen person and say only what happens', async ({ page }) => {
  await holds(page, () => [{ subject: 'Hello' }]);
  const sent = [];
  await page.route('**/api/held/9000/allow', (route) => {
    sent.push(['allow', route.request().postDataJSON()]);
    return route.fulfill({ json: { mails_filed: 2, documents_filed: 3, held_unverified: 1, held_kept: 1 } });
  });
  let documents = 0;
  await page.route('**/api/held/9000/accept', (route) => {
    sent.push(['accept', route.request().postDataJSON()]);
    return route.fulfill({ json: { documents_filed: documents, kept: documents++ !== 1 } });
  });
  const { users } = await (await page.request.get('/api/users')).json();
  const robin = users.find((u) => u.name.startsWith('Robin'));
  const sam = users.find((u) => u.name.startsWith('Sam'));
  await page.goto('/#/activity/9000');
  const open = panel(page);
  const whom = open.getByRole('radiogroup', { name: 'File as' });
  await expect(radio(whom, sam.name)).toBeVisible();
  await expect(radio(whom, robin.name)).toHaveCount(0);
  await press(page, button(open, 'File once'));
  await expect(toast(page)).toContainText('The message gave no document to file, so it stays held');
  await radio(whom, sam.name).click();
  await press(page, button(open, 'File once'));
  await expect(toast(page)).toContainText('1 document sent for filing');
  await press(page, button(open, 'File once'));
  await expect(toast(page)).toContainText('2 documents sent for filing. Not all of the message was filed, so it stays held');
  expect(sent.map(([what, body]) => [what, body.user_id])).toEqual([['accept', users.find((u) => u.may_upload).id], ['accept', sam.id], ['accept', sam.id]]);

  await radio(open, 'Only this email').focus();
  await page.keyboard.press('ArrowDown');
  await expect(radio(open, 'This sender from now on')).toBeChecked();
  await expect(radio(open, 'This sender from now on')).toBeFocused();
  await press(page, button(open, 'Allow and file'));
  await expect(toast(page)).toContainText('sam@example.net allowed. 3 documents sent for filing from 2 messages. 1 message stays held, not verified. 1 message stays held; its envelope says why.');
  expect(sent.at(-1)).toEqual(['allow', { user_id: sam.id }]);
});

test('a refusal to file or discard is said over the buttons, and the form stays', async ({ page, expectError }) => {
  await holds(page, () => [{ subject: 'Stays' }]);
  await page.route('**/api/held/9000/accept', (route) => route.fulfill({ status: 403, json: { error: 'this person may not add documents, so choose someone else' } }));
  await page.route('**/api/held/9000/drop', (route) => route.fulfill({ status: 500, json: { error: 'The disk is full' } }));
  expectError(403, '/api/held/9000/accept');
  expectError(500, '/api/held/9000/drop');
  await page.goto('/#/activity/9000');
  const alert = panel(page).getByRole('alert');
  await press(page, button(panel(page), 'File once'));
  await expect(alert).toContainText('may not add documents, so choose someone else');
  await press(page, button(panel(page), 'Discard'));
  await expect(alert).toHaveText('The disk is full');
  await expect(panel(page).getByRole('heading', { name: 'Stays' })).toBeVisible();
});

test('the keyboard stays on a held message’s button on the desk when it is drawn anew', async ({ page, expectError }) => {
  let filed = 0;
  await holds(page, () => [{ subject: 'Letter', filed }]);
  await page.route('**/api/held/9000/drop', (route) => {
    filed = 1;
    return route.fulfill({ status: 500, json: { error: 'The disk is full' } });
  });
  expectError(500, '/api/held/9000/drop');
  await page.goto('/#/activity');
  const discard = button(post(page), 'Discard');
  await press(page, discard, 'Enter');
  await expect(toast(page)).toContainText('The disk is full');
  await expect(discard).toBeFocused();
});

test('more people than fit as faces are chosen from a list', async ({ page }) => {
  await holds(page, () => [{ subject: 'Crowd' }]);
  const users = ['Alex', 'Sam', 'Kim', 'Lee', 'Pat'].map((name, i) => ({ id: i + 1, name, may_upload: true }));
  await page.route('**/api/users', (route) => route.fulfill({ json: { users } }));
  await page.goto('/#/activity/9000');
  await expect(panel(page).getByRole('combobox', { name: 'File as' }).locator('option')).toHaveText(users.map((u) => u.name));
});

test('on a phone the person chosen from the list is the one the bar names and the email is filed as', async ({ page, expectError }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  let held = [{ id: 9000, subject: 'One' }, { id: 9001, subject: 'Two' }];
  await holds(page, () => held, { words: { text: 'A line of the email.\n'.repeat(30) } });
  const users = ['Alex Rivera', 'Sam Rivera', 'Kim Lee', 'Lee Park', 'Pat Moss', 'Jo Marsh'].map((name, i) => ({ id: i + 1, name, may_upload: true }));
  await page.route('**/api/users', (route) => route.fulfill({ json: { users } }));
  const sent = [];
  let answer;
  await page.route('**/api/held/9000/accept', async (route) => {
    sent.push(users.find((u) => u.id === route.request().postDataJSON().user_id).name);
    await new Promise((resolve) => { answer = resolve; });
    await route.fulfill({ status: 403, json: { error: 'this person may not add documents, so choose someone else' } });
  });
  expectError(403, '/api/held/9000/accept');
  await page.goto('/#/activity/9000');
  const open = panel(page);
  const list = open.getByRole('combobox', { name: 'File as' });
  const will = open.getByRole('button', { name: /^Will be filed/ });
  const scrolled = () => page.locator('.of-mail .dk-body').evaluate((el) => el.scrollTop);
  await expect(will).toHaveText('Will be filed as Alex Rivera, only this email');
  await ready(page);
  await will.click();
  await expect(list).toBeFocused();
  const at = await scrolled();
  expect(at).toBeGreaterThan(0);
  await list.selectOption('Jo Marsh');
  await expect(will).toHaveText('Will be filed as Jo Marsh, only this email');
  await expect(list).toBeFocused();
  expect(await scrolled()).toBe(at);

  // The desk is read again, and what it says of this email has changed.
  held = [{ ...held[0], filed: 1 }, held[1]];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(open.getByRole('heading', { name: 'File the rest?' })).toBeVisible();
  await expect(will).toHaveText('Will be filed as Jo Marsh, only this email');
  await expect(list).toHaveValue('6');
  await expect(list).toBeFocused();
  expect(await scrolled()).toBe(at);

  // A choice made while it is being filed cannot change as whom, so it is not shown as if it did.
  await press(page, button(open, 'File once'));
  await expect.poll(() => sent).toEqual(['Jo Marsh']);
  await list.selectOption('Sam Rivera');
  await expect(list).toHaveValue('6');
  await expect(will).toHaveText('Will be filed as Jo Marsh, only this email');
  for (const [id, heading] of [[9001, 'File this email?'], [9000, 'File the rest?']]) {
    await page.evaluate((to) => { location.hash = `#/activity/${to}`; }, id);
    await expect(open.getByRole('heading', { name: heading })).toBeVisible();
  }
  await expect(will).toHaveText('Will be filed as Jo Marsh, only this email');
  held = [{ ...held[0], filed: 2 }, held[1]];
  answer();
  await expect(open.getByRole('alert')).toContainText('choose someone else');
  await expect(open.locator('.dk-why')).toContainText('2 papers are in the archive');
  // The refusal was about the person before.
  await list.selectOption('Sam Rivera');
  await expect(will).toHaveText('Will be filed as Sam Rivera, only this email');
  await expect(open.getByRole('alert')).toHaveCount(0);

  await page.evaluate(() => { location.hash = '#/activity/9001'; });
  await expect(open.getByRole('heading', { name: 'Two' })).toBeVisible();
  await expect(list).toHaveValue('1');
  await expect(will).toHaveText('Will be filed as Alex Rivera, only this email');
});

test('with nobody who may add documents, filing is off', async ({ page }) => {
  await holds(page, () => [{ subject: 'Alone' }]);
  await page.route('**/api/users', (route) => route.fulfill({ json: { users: [] } }));
  await page.goto('/#/activity/9000');
  await expect(panel(page)).toContainText('Nobody you can choose may add documents.');
  await expect(button(panel(page), 'File once')).toBeDisabled();
});

test('a list of people that fails is said rather than read as nobody, and can be asked for again', async ({ page, expectError }) => {
  await holds(page, () => [{ subject: 'Waiting' }]);
  let calls = 0;
  await page.route('**/api/users', (route) => (calls++
    ? route.fulfill({ json: { users: [{ id: 1, name: 'Alex', may_upload: true }] } })
    : route.fulfill({ status: 500, json: { error: 'Something went wrong' } })));
  expectError(500, '/api/users');
  await page.goto('/#/activity/9000');
  await expect(panel(page)).toContainText('The list of people could not be loaded. Something went wrong');
  await expect(panel(page)).not.toContainText('Nobody you can choose');
  await button(panel(page), 'Try again').click();
  await expect(radio(panel(page), 'Alex')).toBeVisible();
});

test('a press just as the envelopes take the place, or another lies on top, is not taken as theirs', async ({ page }) => {
  let held = [{ id: 9001, subject: 'Next' }];
  await holds(page, () => held);
  await papersLie(page, true);
  let drops = 0;
  await page.route('**/api/held/*/drop', (route) => { drops++; return route.fulfill({ json: { undo: true } }); });
  await page.goto('/#/activity');
  await expect(page.locator('.dk-main')).toHaveClass(/dk-has-pile/);
  await ready(page);
  const at = await page.evaluate(async () => {
    const { load } = await window.appModule('activity.js');
    window.papers = false;
    await load();
    document.querySelector('.dk-post-large [data-f=mdrop]').click();
    return document.querySelector('.dk-main').className;
  });
  expect(at).toContain('dk-has-letters');
  held = [{ id: 9002, subject: 'Another' }];
  await ready(page);
  await page.evaluate(async () => {
    const { load } = await window.appModule('activity.js');
    await load();
    document.querySelector('.dk-post-large [data-f=mdrop]').click();
  });
  await expect(envelope(page, 'Another')).toBeVisible();
  expect(drops).toBe(0);
});

for (const [where, papers, box] of [['small stack', true, '.dk-post'], ['large envelopes', false, '.dk-post-large']]) {
  test(`an email that arrives lies beneath the one being read on the ${where}, and Discard and File… act on that one`, async ({ page }) => {
    let held = [{ id: 9000, subject: 'Being read' }];
    await holds(page, () => held);
    await papersLie(page, papers);
    const drops = [];
    await page.route('**/api/held/*/drop', (route) => {
      const id = Number(route.request().url().split('/').at(-2));
      drops.push(id);
      held = held.filter((m) => m.id !== id);
      return route.fulfill({ json: { undo: true } });
    });
    await page.goto('/#/activity');
    const letters = page.locator(box);
    const top = letters.locator('.dk-envs button').first();
    await expect(top).toHaveAccessibleName(/Being read/);
    held = [{ id: 9001, subject: 'Newcomer' }, ...held];
    await page.evaluate(() => dispatchEvent(new Event('focus')));
    await expect(letters.locator('.dk-waiting-n')).toContainText('2');
    await expect(top).toHaveAccessibleName(/Being read/);

    await press(page, button(letters, 'File…'));
    await expect(panel(page).getByRole('heading', { name: 'Being read' })).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(panel(page)).toHaveCount(0);
    await press(page, button(letters, 'Discard'));
    await expect(top).toHaveAccessibleName(/Newcomer/);
    expect(drops).toEqual([9000]);
  });
}

test('an email that arrived beneath another lies on top once Activity is left and opened again', async ({ page }) => {
  let held = [{ id: 9000, subject: 'Being read' }];
  await holds(page, () => held);
  await page.goto('/#/activity');
  const top = post(page).locator('.dk-envs button').first();
  await expect(top).toHaveAccessibleName(/Being read/);
  held = [{ id: 9001, subject: 'Newcomer' }, ...held];
  await page.evaluate(() => { location.hash = '#/library'; });
  await expect(page.locator('.dk')).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(top).toHaveAccessibleName(/Newcomer/);
});

test('the next email starts at the first person, whoever the one before was filed as', async ({ page }) => {
  let held = [{ id: 9000, subject: 'One' }, { id: 9001, subject: 'Two' }];
  await holds(page, () => held);
  await page.route('**/api/users', (route) => route.fulfill({ json: { users: ['Alex', 'Sam'].map((name, i) => ({ id: i + 1, name, may_upload: true })) } }));
  let as;
  await page.route('**/api/held/9000/accept', (route) => {
    as = route.request().postDataJSON().user_id;
    held = held.slice(1);
    return route.fulfill({ json: { documents_filed: 1 } });
  });
  await page.goto('/#/activity/9000');
  await press(page, radio(panel(page), 'Sam'));
  await press(page, button(panel(page), 'File once'));
  await expect(panel(page).getByRole('heading', { name: 'Two' })).toBeVisible();
  expect(as).toBe(2);
  await expect(radio(panel(page), 'Alex')).toBeChecked();
});

test('an email still being filed says as whom, though another has been sent off since', async ({ page }) => {
  await holds(page, () => [{ id: 9000, subject: 'One' }, { id: 9001, subject: 'Two' }]);
  await page.route('**/api/users', (route) => route.fulfill({ json: { users: ['Alex', 'Sam'].map((name, i) => ({ id: i + 1, name, may_upload: true })) } }));
  const sent = [];
  let release;
  const held = new Promise((done) => { release = done; });
  await page.route('**/api/held/*/accept', async (route) => {
    sent.push(route.request().postDataJSON().user_id);
    await held;
    await route.fulfill({ json: { documents_filed: 0 } });
  });
  const open = async (id) => {
    await page.evaluate((to) => { location.hash = `#/activity/${to}`; }, id);
    await expect(panel(page).getByRole('heading', { name: id === 9000 ? 'One' : 'Two' })).toBeVisible();
  };
  await page.goto('/#/activity');
  await open(9000);
  await press(page, radio(panel(page), 'Sam'));
  await press(page, button(panel(page), 'File once'));
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await open(9001);
  await press(page, button(panel(page), 'File once'));
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await open(9000);
  await expect(radio(panel(page), 'Sam')).toBeChecked();
  expect(sent).toEqual([2, 1]);
  release();
});

test('a press on a face just as the next email takes the place does not choose as whom that one is filed', async ({ page }) => {
  let gone = false;
  await holds(page, () => [{ id: 9000, subject: 'Taken' }, { id: 9001, subject: 'Still here' }].slice(gone ? 1 : 0));
  await page.route('**/api/users', (route) => route.fulfill({ json: { users: ['Alex', 'Sam'].map((name, i) => ({ id: i + 1, name, may_upload: true })) } }));
  await page.goto('/#/activity/9000');
  await expect(radio(panel(page), 'Sam')).toBeVisible();
  gone = true;
  // Presses as soon as the next email is drawn, before it can have been seen.
  await page.evaluate(() => new Promise((resolve) => {
    const look = new MutationObserver(() => {
      if (document.querySelector('.dk-letter h3')?.textContent !== 'Still here') return;
      look.disconnect();
      document.querySelector('.dk-who [data-f="as-2"]').click();
      resolve();
    });
    look.observe(document.body, { subtree: true, childList: true });
    dispatchEvent(new Event('focus'));
  }));
  await expect(radio(panel(page), 'Alex')).toBeChecked();
});

test('a choice from the list of an email that has left does not choose for the next one', async ({ page }) => {
  let gone = false;
  await holds(page, () => [{ id: 9000, subject: 'Taken' }, { id: 9001, subject: 'Still here' }].slice(gone ? 1 : 0));
  const users = ['Alex', 'Sam', 'Kim', 'Lee', 'Pat'].map((name, i) => ({ id: i + 1, name, may_upload: true }));
  await page.route('**/api/users', (route) => route.fulfill({ json: { users } }));
  await page.goto('/#/activity/9000');
  const list = panel(page).getByRole('combobox', { name: 'File as' });
  const old = await list.elementHandle();
  gone = true;
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect(panel(page).getByRole('heading', { name: 'Still here' })).toBeVisible();
  // As a list still open when its email left would.
  expect(await old.evaluate((el) => {
    el.value = '2';
    el.dispatchEvent(new Event('change'));
    return el.isConnected;
  })).toBe(false);
  await expect(list).toHaveValue('1');
});

test('a choice from the list still counts when another letter has drawn it anew', async ({ page }) => {
  let held = [{ id: 9000, subject: 'Open one' }];
  await holds(page, () => held);
  const users = ['Alex', 'Sam', 'Kim', 'Lee', 'Pat'].map((name, i) => ({ id: i + 1, name, may_upload: true }));
  await page.route('**/api/users', (route) => route.fulfill({ json: { users } }));
  await page.goto('/#/activity/9000');
  const list = panel(page).getByRole('combobox', { name: 'File as' });
  const old = await list.elementHandle();
  held = [{ id: 9001, subject: 'Another' }, ...held];
  await page.evaluate(() => dispatchEvent(new Event('focus')));
  await expect.poll(() => old.evaluate((el) => el.isConnected)).toBe(false);
  await old.evaluate((el) => {
    el.value = '2';
    el.dispatchEvent(new Event('change'));
  });
  await expect(list).toHaveValue('2');
});

test('a long subject with no spaces is not cut off on the desk or opened', async ({ page }) => {
  const subject = `Re:${'abcdefghij'.repeat(12)}`;
  await holds(page, () => [{ subject, from: `${'a'.repeat(100)}@example.net` }], { files: [{ name: `${'n'.repeat(120)}.pdf`, size: 1 }] });
  await page.route('**/api/held/9000/files/0/preview', (route) => route.fulfill({ contentType: 'image/gif', body: Buffer.from('R0lGODlhAQABAIAAAP///wAAACH5BAEAAAAALAAAAAABAAEAAAICRAEAOw==', 'base64') }));
  for (const width of [320, 390]) {
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/#/activity');
    await expect(post(page)).toBeVisible();
    await noSidewaysScroll(page);
    await page.goto('/#/activity/9000');
    const heading = panel(page).getByRole('heading', { name: subject });
    await expect(heading).toBeVisible();
    const over = await panel(page).evaluate((box) => [...box.querySelectorAll('h2, .dk-letter, .dk-with, .dk-col')].filter((el) => el.scrollWidth > el.clientWidth + 1).map((el) => el.className || el.tagName));
    expect(over).toEqual([]);
  }
});

test.describe('where a paper takes the envelope’s place', () => {
  // The paper is one of this test's own, since it ends up answered.
  test.use({ ownStandin: true });
  // In one column the paper's answers lie a row above where the envelope's buttons were.
  test.skip(({ isMobile }) => isMobile, 'no answer lies where a press on the envelope would be repeated');

  test('a second press on Discard does not answer the paper that now lies there', async ({ page, standin }) => {
    await standin.control('/ai', { mode: 'error400' });
    const added = await page.request.post('/api/documents', { headers: { 'X-Archive': '1', Origin: standin.url }, multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    await standin.control('/ai', { mode: 'ok' });
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({
      json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts: [{ field: 'title', why: 'The top is cut off', guess: null, others: [] }] },
    }));
    let dropped = false;
    await holds(page, () => (dropped ? [] : [{ subject: 'Letter' }]), {
      // The only one, so that its card has no row with "Skip" under the answers, where the press would fall on nothing.
      also: (json) => (dropped ? { needs_look: json.needs_look.filter((d) => d.id === id), needs_look_total: 1 } : { needs_look: [], needs_look_total: 0 }),
    });
    await page.route('**/api/held/9000/drop', (route) => { dropped = true; return route.fulfill({ json: { undo: true } }); });
    let changes = 0;
    page.on('request', (r) => { if (r.method() === 'PATCH') changes++; });
    await page.goto('/#/activity');
    const discard = button(post(page), 'Discard');
    await expect(discard).toBeVisible();
    const { x, y, width, height } = await discard.boundingBox();
    const at = { x: x + width / 2, y: y + height / 2 };
    // Presses again in the very moment an answer comes to lie there.
    const again = page.evaluate(({ x, y }) => new Promise((resolve) => {
      const look = new MutationObserver(() => {
        const answer = document.elementFromPoint(x, y)?.closest('.rv-answers button');
        if (!answer) return;
        look.disconnect();
        answer.click();
        resolve();
      });
      look.observe(document.body, { subtree: true, childList: true, attributes: true });
    }), at);
    await press(page, discard);
    await again;
    // Read, the same answer in the same place is taken, and only then.
    await ready(page);
    expect(changes).toBe(0);
    await page.mouse.click(at.x, at.y);
    await expect.poll(() => changes).toBe(1);
  });
});
