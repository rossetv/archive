// An answer about a date printed in figures files the sender's other papers that wait only for the same: what the card
// says of them, and what its Undo and Back do to them.
const fs = require('node:fs');
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { openDetails, openQuestion, pastMoment, ready } = require('./support/helpers');
const { bar, rows, leave } = require('./support/pile');

// Every test settles documents, so each has an Archive of its own.
test.use({ ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const FILES = { permit: 'parking-permit.pdf', card: 'library-card.pdf', garden: 'garden-waste.pdf' };
const DATE = 'What date should it be filed under?';
const ANSWER = '12 April 2022';
const FILED = `Filed as ${ANSWER}. 2 other papers from Example Parish Council filed too, day first.`;
const TAKEN = 'Taken back, so it waits again.';

const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });
const read = async (page, id) => (await page.request.get(`/api/documents/${id}`)).json();
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const toast = (page) => page.locator('.toasts');
const asks = (page) => bar(page).getByRole('heading');
const onShow = (page, id) => expect(page).toHaveURL(new RegExp(`#/review/${id}$`));

// How papers stand: whether each waits, and under what date.
const stand = (page, ids) => Promise.all(ids.map(async (id) => { const d = await read(page, id); return `${d.status} ${d.date}`; }));
const WAITS = 'needs 2022-12-04';
const FILED_SO = 'ready 2022-04-12';

// The named papers wait, the first on top of the pile, and under them one of another sender; nothing else does.
async function waiting(page, standin, names) {
  const add = async (file) => {
    const added = await page.request.post('/api/documents', { headers: headers(standin), multipart: { files: file } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    return id;
  };
  await standin.control('/ai', { mode: 'doubt' });
  const other = await add(newPDF(standin));
  await standin.control('/ai', { mode: 'ok' });
  const ids = {};
  for (const name of [...names].reverse()) {
    ids[name] = await add({ name: FILES[name], mimeType: 'application/pdf', buffer: fs.readFileSync(path.join(standin.info.samples, FILES[name])) });
  }
  await rows(page, (docs) => docs.filter((d) => d.id === other || Object.values(ids).includes(d.id)));
  return { ...ids, other };
}

async function press(page, control) {
  await expect(control).toBeVisible();
  await ready(page);
  await control.click();
}

// Keeps a message until its button is pressed, as the keyboard does: by itself it goes after 7 seconds, however slow the machine.
const hold = (page, name) => button(toast(page), name).focus();

// All three wait, and the first is answered.
async function answered(page, standin) {
  const ids = await waiting(page, standin, ['permit', 'card', 'garden']);
  await page.goto(`/#/review/${ids.permit}`);
  await expect(asks(page)).toHaveText(DATE);
  await expect(bar(page).locator('.rv-left')).toHaveText('4 left');
  await press(page, button(bar(page), ANSWER));
  return ids;
}

test('an answer about a date says which others it filed, and they leave the pile without coming up', async ({ page, standin }) => {
  const seen = [];
  page.on('framenavigated', () => seen.push(new URL(page.url()).hash));
  const { permit, card, garden, other } = await answered(page, standin);
  await expect(toast(page)).toContainText(FILED);
  await hold(page, 'Undo');
  await onShow(page, other);
  await expect(bar(page).locator('.rv-left')).toHaveText('1 left');
  expect(await stand(page, [permit, card, garden])).toEqual([FILED_SO, FILED_SO, FILED_SO]);
  expect(seen).not.toContain(`#/review/${card}`);
  expect(seen).not.toContain(`#/review/${garden}`);

  await press(page, button(toast(page), 'Undo'));
  await onShow(page, permit);
  await expect(bar(page)).toContainText(`${TAKEN} 2 other papers wait again too. You had answered “${ANSWER}”.`);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
  await expect(bar(page).locator('.rv-left')).toHaveText('4 left');
});

test('Back after it takes back the others too and says so, and the answer can be given again', async ({ page, standin }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  await press(page, button(bar(page), 'Back'));
  await onShow(page, permit);
  await expect(bar(page)).toContainText(`${TAKEN} 2 other papers wait again too.`);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
  await expect(bar(page).locator('.rv-left')).toHaveText('4 left');

  await press(page, button(bar(page), ANSWER));
  await expect(toast(page)).toContainText(FILED);
  expect(await stand(page, [permit, card, garden])).toEqual([FILED_SO, FILED_SO, FILED_SO]);
});

test('Back takes the others back after Activity was left and come back to', async ({ page, standin }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  await leave(page);
  await expect(bar(page)).toHaveCount(0);
  await page.evaluate(() => { location.hash = '#/activity'; });
  await press(page, button(bar(page), 'Back'));
  await expect(bar(page)).toContainText(`${TAKEN} 2 other papers wait again too.`);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
});

test('one of the others changed since stays as it is, and is told of', async ({ page, standin }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  const changed = await page.request.patch(`/api/documents/${card}`, { headers: headers(standin), data: { date: '2022-04-13' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await press(page, button(bar(page), 'Back'));
  await expect(bar(page)).toContainText(`${TAKEN} 1 other paper waits again too. 1 was changed since, so it stays as it is.`);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, 'ready 2022-04-13', WAITS]);
});

test('where the paper answered on was changed since, Back says so and that the others wait again', async ({ page, standin, expectError }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  await page.request.patch(`/api/documents/${permit}`, { headers: headers(standin), data: { date: '2022-04-13' } });
  const { history } = await read(page, permit);
  for (const { id } of history) expectError(400, `/api/history/${id}/undo`);
  await press(page, button(bar(page), 'Back'));
  await expect(bar(page)).toContainText('your answer can’t be taken back. This is how it stands now. 2 other papers wait again.');
  expect(await stand(page, [permit, card, garden])).toEqual(['ready 2022-04-13', WAITS, WAITS]);
});

test('an Undo whose reply is lost still tells of the others', async ({ page, standin, expectError }) => {
  const { permit, card, garden } = await answered(page, standin);
  await expect(toast(page)).toContainText(FILED);
  await hold(page, 'Undo');
  // The server does it, and the line drops before it can say so.
  await page.route('**/api/bulk/*/undo', async (route) => {
    expectError(0, new URL(route.request().url()).pathname);
    await route.fetch();
    await route.abort();
  }, { times: 1 });
  await press(page, button(toast(page), 'Undo'));
  await onShow(page, permit);
  await expect(bar(page)).toContainText(`${TAKEN} The papers filed with it wait again too, but for any changed since.`);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
});

test('a paper with one more thing to ask tells at once what its date filed, and Undo asks for the date again', async ({ page, standin }) => {
  const ids = await waiting(page, standin, ['permit', 'card', 'garden']);
  // Until it is undone, the answer leaves its paper waiting for a collection, as where a rule may claim it.
  let more = false;
  await page.route(`**/api/documents/${ids.permit}`, async (route) => {
    more ||= route.request().method() === 'PATCH';
    const response = await route.fetch();
    const json = await response.json();
    await route.fulfill({ response, json: more ? { ...json, status: 'needs', fix: 'collection' } : json });
  });
  await page.route('**/api/bulk/*/undo', (route) => { more = false; return route.fallback(); });
  await page.goto(`/#/review/${ids.permit}`);
  await press(page, button(bar(page), ANSWER));
  await expect(asks(page)).toHaveText('Where does it belong?');
  await expect(toast(page)).toContainText('2 other papers from Example Parish Council filed, day first.');
  await hold(page, 'Undo');
  await expect(bar(page).locator('.rv-left')).toHaveText('2 left');
  await press(page, button(toast(page), 'Undo'));
  await expect(asks(page)).toHaveText(DATE);
  await expect(bar(page)).toContainText(`${TAKEN} 2 other papers wait again too.`);
  expect(await stand(page, [ids.permit, ids.card, ids.garden])).toEqual([WAITS, WAITS, WAITS]);
});

test('with no other paper filed, the message is the usual one', async ({ page, standin }) => {
  const { permit, other } = await waiting(page, standin, ['permit']);
  await page.goto(`/#/review/${permit}`);
  await press(page, button(bar(page), ANSWER));
  await onShow(page, other);
  await expect(toast(page)).toContainText(`Filed under ${ANSWER}`);
  await expect(toast(page)).not.toContainText('other paper');
});

test('answered anew, it tells nothing of what an earlier answer filed', async ({ page, standin }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  // This one alone is undone, by its History, and waits again; the others stay filed.
  const { history } = await read(page, permit);
  const { id } = history.find((e) => e.can_undo && e.field === 'date');
  expect((await page.request.post(`/api/history/${id}/undo`, { headers: headers(standin) })).ok()).toBe(true);
  await page.goto('about:blank');
  await page.goto(`/#/review/${permit}`);
  await press(page, button(bar(page), ANSWER));
  await onShow(page, other);
  await expect(toast(page)).toContainText(`Filed under ${ANSWER}`);
  await expect(toast(page)).not.toContainText('other paper');
  expect(await stand(page, [card, garden])).toEqual([FILED_SO, FILED_SO]);
});

test('answered on its own page, the date says which others it filed, and Undo takes back all but one changed since', async ({ page, standin }) => {
  const { permit, card, garden } = await waiting(page, standin, ['permit', 'card', 'garden']);
  await page.goto(`/#/doc/${permit}`);
  await openQuestion(page);
  const answer = page.locator('.callout').getByRole('button', { name: ANSWER, exact: true });
  await expect(answer).toBeVisible();
  await pastMoment(page);
  await answer.click();
  await expect(toast(page)).toContainText(FILED);
  await hold(page, 'Undo');
  expect(await stand(page, [permit, card, garden])).toEqual([FILED_SO, FILED_SO, FILED_SO]);
  const changed = await page.request.patch(`/api/documents/${card}`, { headers: headers(standin), data: { date: '2022-04-13' } });
  expect(changed.ok(), await changed.text()).toBe(true);
  await button(toast(page), 'Undo').click();
  await expect(toast(page)).toContainText('Undone. 1 other paper waits again too. 1 was changed since, so it stays as it is.');
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, 'ready 2022-04-13', WAITS]);
});

test('on the Library’s desk, the note says what Undo did with the others', async ({ page, standin }) => {
  const { permit, card, garden } = await waiting(page, standin, ['permit', 'card', 'garden']);
  await page.goto('/#/library');
  const note = page.locator('.l-note-paper');
  await press(page, button(note, ANSWER));
  await expect(toast(page)).toContainText('2 other papers from Example Parish Council filed too, day first.');
  await hold(page, 'Undo');
  expect(await stand(page, [permit, card, garden])).toEqual([FILED_SO, FILED_SO, FILED_SO]);
  await button(toast(page), 'Undo').click();
  await expect(note.locator('.l-note-why')).toHaveText('2 other papers wait again too.');
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
});

test('put right later on its own page, the date offers to take back those it filed the other way', async ({ page, standin }) => {
  const { permit, card, garden } = await waiting(page, standin, ['permit', 'card', 'garden']);
  const answer = await page.request.patch(`/api/documents/${permit}`, { headers: headers(standin), data: { title: 'Permit for the green', date: '2022-04-12', confirm: true } });
  expect(answer.ok(), await answer.text()).toBe(true);
  expect(await stand(page, [permit, card, garden])).toEqual([FILED_SO, FILED_SO, FILED_SO]);
  await page.goto(`/#/doc/${permit}`);
  await openDetails(page);
  await page.getByRole('button', { name: /^Date:/ }).click();
  // As picked from the calendar, which saves at once.
  await page.getByLabel('Date', { exact: true }).fill('2022-12-04');
  await expect(toast(page)).toContainText('Date saved');
  await hold(page, 'Take them back');
  await expect(toast(page)).toContainText('2 other papers were filed the other way, day first.');
  await button(toast(page), 'Take them back').click();
  await expect(toast(page)).toContainText('2 other papers wait again.');
  expect(await stand(page, [permit, card, garden])).toEqual(['ready 2022-12-04', WAITS, WAITS]);
  // Answered with the date, and nothing to do with how it reads.
  expect((await read(page, permit)).title).toBe('Permit for the green');
});

test('answered anew the other way, it offers to take back those an earlier answer filed', async ({ page, standin }) => {
  const { permit, card, garden, other } = await answered(page, standin);
  await onShow(page, other);
  // This one alone is undone, by its History, and waits again.
  const { id } = (await read(page, permit)).history.find((e) => e.can_undo && e.field === 'date');
  expect((await page.request.post(`/api/history/${id}/undo`, { headers: headers(standin) })).ok()).toBe(true);
  await page.goto('about:blank');
  await page.goto(`/#/review/${permit}`);
  await press(page, button(bar(page), '4 December 2022'));
  // Activity shows one message at a time, the one with Undo first.
  await hold(page, 'Undo');
  await onShow(page, other);
  await press(page, button(toast(page), 'Undo'));
  await hold(page, 'Take them back');
  await onShow(page, permit);
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, FILED_SO, FILED_SO]);
  await expect(toast(page)).toContainText('2 other papers were filed the other way, day first.');
  await button(toast(page), 'Take them back').click();
  await expect(toast(page)).toContainText('2 other papers wait again.');
  expect(await stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
  await expect(bar(page).locator('.rv-left')).toHaveText('4 left');
});

test('on the Library’s desk too, both messages stand', async ({ page, standin }) => {
  const { permit, card, garden } = await waiting(page, standin, ['permit', 'card', 'garden']);
  const answer = await page.request.patch(`/api/documents/${permit}`, { headers: headers(standin), data: { date: '2022-04-12', confirm: true } });
  expect(answer.ok(), await answer.text()).toBe(true);
  const { id } = (await read(page, permit)).history.find((e) => e.can_undo && e.field === 'date');
  expect((await page.request.post(`/api/history/${id}/undo`, { headers: headers(standin) })).ok()).toBe(true);
  await page.goto('/#/library');
  await press(page, button(page.locator('.l-note-paper'), '4 December 2022'));
  await button(toast(page), 'Take them back').click();
  await hold(page, 'Undo');
  await expect(toast(page)).toContainText('2 other papers wait again.');
  expect(await stand(page, [permit, card, garden])).toEqual(['ready 2022-12-04', WAITS, WAITS]);
  await press(page, button(toast(page), 'Undo'));
  await expect.poll(() => stand(page, [permit, card, garden])).toEqual([WAITS, WAITS, WAITS]);
});
