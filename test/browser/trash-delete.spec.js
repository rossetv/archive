// What the passkey sheet says will go, and that nothing is sent until the passkey says so.
const { test, expect } = require('./support/fixtures');
const { trashAs, paper, tray, grow, sheet } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });
// Its own kind of stand-in: other specs add documents, and the made-up papers borrow the newest one's pictures.
test.use({ standinFlags: ['-household', '-trash', '11'] });

const CAR = { id: 90000, title: 'Car service receipt Jan 2023' };
const minis = (page) => sheet(page).locator('.td-minis > *');
const empty = (page) => page.getByRole('button', { name: 'Empty Trash…' }).click();

async function open(page, state = '', options = {}) {
  await trashAs(page, state, options);
  const sent = [];
  page.on('request', (r) => {
    if (r.method() === 'DELETE' || /\/api\/(trash\/empty|stepup\/)/.test(r.url())) sent.push(`${r.method()} ${new URL(r.url()).pathname}`);
  });
  await page.goto('/#/trash');
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  return sent;
}

test('emptying shows the papers and says Claude’s go too, and Cancel sends nothing', async ({ page }) => {
  const sent = await open(page);
  await empty(page);
  await expect(sheet(page).getByRole('heading')).toHaveText('Delete 11 papers for good?');
  await expect(sheet(page)).toContainText('This empties the Trash, the 2 Claude asks about too. It can’t be undone.');
  await expect(minis(page)).toHaveCount(11);
  await sheet(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(sheet(page)).toHaveCount(0);
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  expect(sent).toEqual([]);
});

test('deleting one paper shows that one, and Cancel sends nothing', async ({ page }) => {
  const sent = await open(page);
  const view = await grow(page, CAR);
  await view.getByRole('button', { name: 'Delete for good…' }).click();
  await expect(sheet(page).getByRole('heading')).toHaveText(`Delete “${CAR.title}” for good?`);
  await expect(sheet(page)).toContainText('This can’t be undone.');
  await expect(minis(page)).toHaveCount(1);
  await sheet(page).getByRole('button', { name: 'Cancel' }).click();
  await expect(view).toBeVisible();
  expect(sent).toEqual([]);
});

test('past what is listed, the sheet counts the unlisted and Claude’s', async ({ page }) => {
  await open(page, 'over');
  await empty(page);
  await expect(sheet(page).getByRole('heading')).toHaveText('Delete 251 papers for good?');
  await expect(sheet(page)).toContainText('This empties the Trash, also the 240 papers not listed here and the 2 Claude asks about. It can’t be undone.');
  await expect(minis(page)).toHaveCount(11);
});

test('a Trash that changed is said once, before the question, and nothing more is sent', async ({ page, expectError }) => {
  const sent = await open(page, 'changed');
  expectError(409, '/api/trash/empty');
  await empty(page);
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).locator('.td-going p')).toHaveText('The Trash changed since you were asked, so nothing was deleted. This empties the Trash, the 2 Claude asks about too. It can’t be undone.');
  await sheet(page).getByRole('button', { name: 'Cancel' }).click();
  expect(sent.filter((s) => s.endsWith('/api/trash/empty'))).toHaveLength(1);
});

test('a refused passkey sends no delete', async ({ page, expectError }) => {
  const sent = await open(page, 'passkey-fails');
  expectError(403, '/api/stepup/finish');
  await empty(page);
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).getByRole('alert')).toContainText('Nothing was deleted.');
  await expect(sheet(page).getByRole('button', { name: 'Try again' })).toBeFocused();
  expect(sent.filter((s) => s.includes('/api/trash'))).toEqual([]);
});

test('after the passkey the papers are gone and the Trash stands empty', async ({ page }) => {
  await open(page);
  await empty(page);
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(page.locator('.toast .msg', { hasText: '11 papers deleted for good' })).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Nothing in the Trash' })).toBeVisible();
  await expect(page.locator('.td-p[data-id]')).toHaveCount(0);
});


const confirm = (page) => page.getByRole('button', { name: /^(Confirm with passkey|Try again)$/ }).click();
// Without one the sheet asks for a passkey to be added, whatever went wrong.
const withPasskey = (page) => page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{}] } }));

test('a passkey refused after a delete was sent does not say nothing was deleted', async ({ page, expectError }) => {
  await open(page);
  await withPasskey(page);
  expectError(504, '/api/trash/empty');
  expectError(403, '/api/stepup/finish');
  await page.route('**/api/trash/empty', (route) => route.fulfill({ status: 504 }));
  await empty(page);
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('No answer came back');
  await page.route('**/api/stepup/finish', (route) => route.fulfill({ status: 403, json: { error: 'That passkey is not one of yours' } }));
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('That passkey is not one of yours');
  await expect(sheet(page)).not.toContainText('Nothing was deleted');
});

test('no connection while the passkey is checked is not called a refusal', async ({ page, expectError }) => {
  await open(page);
  await withPasskey(page);
  expectError(503, '/api/stepup/begin');
  await page.route('**/api/stepup/begin', (route) => route.fulfill({ status: 503 }));
  await empty(page);
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('Can’t reach the archive.');
  await expect(sheet(page)).not.toContainText('wasn’t accepted');
});

// Answers a request in Archive's words, or, with no words, as something in front of it would.
const refuse = (path, status, error) => async (page, expectError) => {
  expectError(status, path);
  await page.route(`**${path}`, (route) => route.fulfill(error ? { status, json: { error } } : { status, contentType: 'text/html', body: 'No' }));
};
for (const [what, arrange, says] of [
  ['too many tries before it is asked for', refuse('/api/stepup/begin', 429, 'too many tries'), 'Too many tries'],
  ['too many tries after it', refuse('/api/stepup/finish', 429, 'too many tries'), 'Too many tries'],
  ['a gateway that lets nothing through', refuse('/api/stepup/finish', 403), 'Forbidden'],
  ['a browser without passkeys', (page) => page.addInitScript(() => {
    Object.defineProperty(navigator, 'credentials', { configurable: true, value: undefined });
  }), 'This browser can’t use passkeys on this page.'],
]) {
  test(`${what} is not called a refused passkey`, async ({ page, expectError }) => {
    await trashAs(page);
    await arrange(page, expectError);
    await withPasskey(page);
    await page.goto('/#/trash');
    await empty(page);
    await confirm(page);
    await expect(sheet(page).getByRole('alert')).toContainText(says);
    await expect(sheet(page)).not.toContainText('wasn’t accepted');
    await expect(sheet(page).getByRole('button', { name: 'Try again' })).toBeFocused();
  });
}

test('a passkey made for another address is not called none', async ({ page, expectError }) => {
  await open(page, 'no-passkey');
  await page.route('**/api/passkeys', (route) => route.fulfill({ json: { passkeys: [{ other_address: true }] } }));
  expectError(409, '/api/stepup/begin');
  await empty(page);
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('You have no passkey that works here');
});

test('a lost answer after a changed Trash does not also say nothing was deleted', async ({ page, expectError }) => {
  await open(page, 'changed');
  expectError(409, '/api/trash/empty');
  expectError(504, '/api/trash/empty');
  await empty(page);
  await confirm(page);
  await expect(sheet(page)).toContainText('nothing was deleted');
  await page.route('**/api/trash/empty', (route) => route.fulfill({ status: 504 }));
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('may or may not have been deleted');
  await expect(sheet(page)).not.toContainText('nothing was deleted');
});

test('a lost answer is remembered when the Trash changes twice after it', async ({ page, expectError }) => {
  await open(page, 'changed');
  await page.route('**/api/trash/empty', (route) => route.fulfill({ status: 504 }), { times: 1 });
  expectError(504, '/api/trash/empty');
  expectError(409, '/api/trash/empty');
  expectError(409, '/api/trash/empty');
  await empty(page);
  await confirm(page);
  await expect(sheet(page).getByRole('alert')).toContainText('may or may not have been deleted');
  await confirm(page);
  const said = sheet(page).locator('.td-going p');
  await expect(said).toContainText('nothing more was deleted');
  await expect(said).not.toContainText('nothing was deleted');
  await confirm(page);
  await expect(said).toContainText('nothing more was deleted');
  await expect(said).not.toContainText('nothing was deleted');
});
