// An answer about an account shows where the sender prints it: what the card says of the papers that files, what its Undo
// does to them, and that later ones ask nothing.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { filed } = require('./support/documents');
const { openDetails, ready } = require('./support/helpers');
const { bar, rows } = require('./support/pile');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true, standinFlags: ['-attributes', 'library'] });
test.describe.configure({ mode: 'parallel' });

const ASKED = 'Which account is it for?';

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const toast = (page) => page.locator('.toasts');
const onShow = (page, id) => expect(page).toHaveURL(new RegExp(`#/review/${id}$`));

// How papers stand: whether each waits, and on what account.
const stand = (page, ids) => Promise.all(ids.map(async (id) => {
  const d = await read(page, id);
  return `${d.status} ${d.attributes?.find((v) => v.key === 'account')?.account.id ?? ''}`.trim();
}));

async function press(page, control) {
  await expect(control).toBeVisible();
  await ready(page);
  await control.click();
}

async function add(page, standin, name) {
  const file = { name, mimeType: 'application/pdf', buffer: fs.readFileSync(path.join(standin.info.samples, name)) };
  const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: file } });
  const [{ document_id: id }] = (await added.json()).results;
  await filed(page, id);
  return id;
}

async function plan(page) {
  const { documents } = await (await page.request.get('/api/documents?status=needs&limit=50')).json();
  return documents.find((d) => d.title === 'Your service plan').id;
}

test('an answer files the sender’s other papers, each on its own account, and one Undo takes all back', async ({ page, standin }) => {
  const ids = [await plan(page), await add(page, standin, 'stark-tyres.pdf'), await add(page, standin, 'stark-battery.pdf')];
  expect(await stand(page, ids)).toEqual(['needs', 'needs', 'needs']);
  await page.goto(`/#/review/${ids[0]}`);
  await expect(bar(page)).toContainText(ASKED);
  await press(page, button(bar(page), '5530 1188'));
  await expect(toast(page)).toContainText('Filed as “Your service plan”. 2 other papers from Stark Motors filed too.');
  await button(toast(page), 'Undo').focus(); // which keeps the message on show
  expect(await stand(page, ids)).toEqual(['ready 5530 1188', 'ready 5530 7742', 'ready 5530 1188']);

  await press(page, button(toast(page), 'Undo'));
  await onShow(page, ids[0]);
  await expect(bar(page)).toContainText('2 other papers wait again too.');
  expect(await stand(page, ids)).toEqual(['needs', 'needs', 'needs']);
});

test('a later paper of the sender is not asked about', async ({ page, standin }) => {
  const first = await plan(page);
  await page.goto(`/#/review/${first}`);
  await press(page, button(bar(page), 'SM-44019'));
  await expect.poll(() => stand(page, [first])).toEqual(['ready SM-44019']);
  const later = await add(page, standin, 'stark-tyres.pdf');
  expect(await stand(page, [later])).toEqual(['ready SM-81336']);
});

test('an account put right on the document’s own page offers to take back what the first answer filed', async ({ page, standin }) => {
  const ids = [await plan(page), await add(page, standin, 'stark-tyres.pdf')];
  await page.goto(`/#/review/${ids[0]}`);
  await press(page, button(bar(page), 'SM-44019'));
  await expect(toast(page)).toContainText('1 other paper from Stark Motors filed too.');
  await page.goto(`/#/doc/${ids[0]}`);
  const panel = await openDetails(page);
  await panel.getByRole('button', { name: /^Account:/ }).click();
  const box = panel.getByRole('combobox', { name: 'Account' });
  await box.fill('5530 1188');
  await box.press('Enter');
  await expect(toast(page)).toContainText('1 other paper was filed by the earlier answer.');
  await button(toast(page), 'Take them back').click();
  await expect(toast(page)).toContainText('1 other paper waits again.');
  expect(await stand(page, ids)).toEqual(['ready 5530 1188', 'needs']);
});

test('a question that another answer changed says nothing of a change to the paper', async ({ page, standin }) => {
  const [next, first] = [await plan(page), await add(page, standin, 'stark-battery.pdf')];
  await rows(page, (docs) => docs.filter((d) => [first, next].includes(d.id)));
  let why = 'Two numbers are printed on it.';
  await page.route(`**/api/documents/${next}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'The AI was not sure',
    doubts: [{ field: 'account', why, guess: { id: '5530 1188', name: '5530 1188' }, others: [{ id: 'SM-44019', name: 'SM-44019' }] }] } }));
  const ahead = page.waitForResponse(`**/api/documents/${next}/review`);
  await page.goto(`/#/review/${first}`);
  await expect(bar(page)).toContainText(ASKED);
  await ahead;
  why = 'This account usually comes from someone else.';
  await press(page, button(bar(page), 'Skip'));
  await onShow(page, next);
  await expect(bar(page)).toContainText(why);
  await expect(toast(page)).not.toContainText('changed meanwhile');
});
