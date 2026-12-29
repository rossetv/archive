// Answering Claude: yes, let go; Undo; and Ask again.
const { test, expect } = require('./support/fixtures');
const { trashAs, addAsked, paper, tray, grow, holdMessage, sheet, startPicking } = require('./support/trash');

test.describe.configure({ mode: 'parallel' });

const said = (page, text) => page.locator('.toast .msg', { hasText: text });
const asks = (page) => page.getByRole('region', { name: 'Claude asks' });
const yes = (page) => page.getByRole('button', { name: 'Yes, let go' });
const name = (page, id) => paper(page, id).locator('[data-role="name"]');
// Claude's two papers among the drawn eleven.
const CAR = { id: 90003, title: 'Car insurance quote Nov 2026' };
const MOBILE = { id: 90004, title: 'Mobile invoice Nov 2026' };

async function open(page, state = '') {
  const made = await trashAs(page, state);
  await page.goto('/#/trash');
  await expect(tray(page).locator('.td-p').first()).toBeVisible();
  return made;
}

test('a yes moves the papers into the tray, and Undo asks again', async ({ page }) => {
  await open(page);
  await expect(page.locator('.td-state')).toHaveText('2 wait for you');
  await yes(page).click();
  await holdMessage(page);
  await expect(said(page, /^2 papers go on \d+ \w+$/)).toBeVisible();
  await expect(asks(page)).toHaveCount(0);
  await expect(tray(page).locator(`.td-p[data-id="${CAR.id}"]`)).toBeVisible();
  await expect(name(page, CAR.id)).toBeFocused();
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, 'Claude’s question is back')).toBeVisible();
  await expect(asks(page).locator(`.td-p[data-id="${CAR.id}"]`)).toBeVisible();
  await expect(name(page, CAR.id)).toBeFocused();
});

test('Undo by the keys takes a yes back', async ({ page }) => {
  await open(page);
  await yes(page).focus();
  await page.keyboard.press('Enter');
  await expect(name(page, CAR.id)).toBeFocused();
  await page.keyboard.press('ControlOrMeta+z');
  await expect(said(page, 'Claude’s question is back')).toBeVisible();
  await expect(name(page, CAR.id)).toBeFocused();
  await expect(page.locator('.td-state')).toHaveText('2 wait for you');
});

test('a second press on the yes sends nothing more', async ({ page }) => {
  await open(page);
  let sent = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/trash/agree', async (route) => {
    sent++;
    await held;
    await route.fallback();
  });
  await yes(page).click();
  await expect(yes(page)).toHaveAttribute('aria-busy', 'true');
  await yes(page).click({ force: true });
  release();
  await expect(asks(page)).toHaveCount(0);
  expect(sent).toBe(1);
});

test('a yes that another has already given in part says how much was still to say', async ({ page }) => {
  await open(page);
  await page.route('**/api/trash/agree', (route) => route.fulfill({ json: { ids: [CAR.id], goes_at: '2027-01-27T12:00:00Z' } }));
  await yes(page).click();
  await expect(said(page, '1 paper goes on 27 January. 1 was already decided on.')).toBeVisible();
});

test('a yes that is refused leaves the question, in red', async ({ page, expectError }) => {
  await open(page);
  await page.route('**/api/trash/agree', (route) => route.fulfill({ status: 403, json: { error: 'your groups do not let you' } }));
  expectError(403, '/api/trash/agree');
  await yes(page).click();
  await expect(page.locator('.toast.bad')).toContainText('Your groups do not let you');
  await expect(asks(page)).toBeVisible();
});

test('a yes whose answer was lost says what the list then shows', async ({ page, expectError }) => {
  const made = await open(page);
  await page.route('**/api/trash/agree', (route) => route.abort());
  expectError(0, '/api/trash/agree');
  await yes(page).click();
  await expect(said(page, 'No answer came back. Claude’s question still stands.')).toBeVisible();

  await page.unroute('**/api/trash/agree');
  await page.route('**/api/trash/agree', (route) => {
    for (const d of made.papers()) if (d.id === CAR.id) Object.assign(d, { agreed_at: new Date().toISOString(), goes_at: '2027-01-27T12:00:00Z' });
    return route.abort();
  });
  expectError(0, '/api/trash/agree');
  await yes(page).click();
  await expect(said(page, `“${CAR.title}” goes on 27 January`)).toBeVisible();
});

test('an Undo that comes after the paper was deleted says it is gone', async ({ page }) => {
  const made = await open(page);
  await yes(page).click();
  await holdMessage(page);
  await expect(asks(page)).toHaveCount(0);
  const list = made.papers();
  for (const id of [CAR.id, MOBILE.id]) list.splice(list.findIndex((d) => d.id === id), 1);
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(said(page, '2 were no longer in the Trash')).toBeVisible();
  await expect(page.locator('.toast .msg', { hasText: 'question is back' })).toHaveCount(0);
});

test('an agreed paper says who said yes, and Ask again brings the question back', async ({ page }) => {
  await open(page, 'agreed');
  const view = await grow(page, CAR);
  await expect(view).toContainText('Claude moved it, for Sam. Alex said yes on');
  await view.getByRole('button', { name: 'Ask again whether this paper can go' }).click();
  await expect(said(page, 'Claude’s question is back')).toBeVisible();
  await expect(view.getByRole('group', { name: 'Can this one go?' })).toBeVisible();
  await expect(page).toHaveURL(new RegExp(`#/trash\\?paper=${CAR.id}$`));
});

for (const [state, gives, lacks, line] of [
  ['only-restore', 'No, put back', 'Yes, let go', 'Someone who may throw papers away can say yes.'],
  ['only-delete', 'Delete for good…', 'No, put back', null],
]) {
  test(`with ${state} the question offers what may be answered`, async ({ page }) => {
    await open(page, state);
    await expect(page.getByRole('button', { name: lacks })).toHaveCount(0);
    if (line) {
      await expect(asks(page).getByRole('button', { name: gives })).toBeVisible();
      await expect(asks(page)).toContainText(line);
      return;
    }
    // Emptying is not answering: nobody may say yes or no, and the note says who has to.
    await expect(asks(page).locator('.td-note').getByRole('button')).toHaveCount(0);
    await expect(asks(page)).toContainText('Someone who may put papers back or throw them away has to answer.');
    await expect(page.locator('.td-state')).toHaveText('2 wait for an answer');
    await expect((await grow(page, CAR)).getByRole('button', { name: gives })).toBeVisible();
  });
}

test('the sheet for emptying says how many Claude asks about', async ({ page }) => {
  await open(page);
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await expect(sheet(page).getByRole('heading')).toHaveText('Delete 11 papers for good?');
  await expect(sheet(page)).toContainText('This empties the Trash, the 2 Claude asks about too. It can’t be undone.');
  await expect(sheet(page)).not.toContainText('Claude can’t do it for you');
});

test('a refused passkey says that nothing was deleted', async ({ page, expectError }) => {
  await open(page, 'passkey-fails');
  expectError(403, '/api/stepup/finish');
  await page.getByRole('button', { name: 'Empty Trash…' }).click();
  await page.getByRole('button', { name: 'Confirm with passkey' }).click();
  await expect(sheet(page).getByRole('heading')).toHaveText('Delete 11 papers for good?');
  await expect(sheet(page).getByRole('alert')).toContainText('Your passkey wasn’t accepted');
  await expect(sheet(page).getByRole('alert')).toContainText('Nothing was deleted.');
});

test('what Claude moved is agreed to, taken back and put back on the server', async ({ page, standin }) => {
  const [doc] = await addAsked(page, standin);
  const agreed = async () => (await (await page.request.get('/api/trash')).json()).documents.find((d) => d.id === doc.id)?.agreed_at;
  await page.goto('/#/trash');
  await expect(asks(page).locator(`.td-p[data-id="${doc.id}"]`)).toBeVisible();
  await asks(page).getByRole('button', { name: 'Yes, let go' }).click();
  await holdMessage(page);
  await expect(tray(page).locator(`.td-p[data-id="${doc.id}"]`)).toBeVisible();
  expect(await agreed()).toBeTruthy();
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(asks(page).locator(`.td-p[data-id="${doc.id}"]`)).toBeVisible();
  expect(await agreed()).toBeFalsy();
  await asks(page).getByRole('button', { name: 'No, put back' }).click();
  await expect(paper(page, doc.id)).toHaveCount(0);
});

// From here on the list cannot be read again either: once for the message, once for the page.
async function listAway(page, expectError) {
  await page.route('**/api/trash', (route) => route.abort());
  expectError(0, '/api/trash');
  expectError(0, '/api/trash');
}

test('a yes with Archive out of reach claims nothing about the papers', async ({ page, expectError }) => {
  await open(page);
  await page.route('**/api/trash/agree', (route) => route.abort());
  await listAway(page, expectError);
  expectError(0, '/api/trash/agree');
  await yes(page).click();
  await expect(page.locator('.toast.bad .msg')).toHaveText('No answer came back, so your yes may or may not have counted.');
});

test('an Undo with Archive out of reach warns that the papers may still go', async ({ page, expectError }) => {
  await open(page);
  await yes(page).click();
  await holdMessage(page);
  await expect(asks(page)).toHaveCount(0);
  await page.route('**/api/trash/ask-again', (route) => route.abort());
  await listAway(page, expectError);
  expectError(0, '/api/trash/ask-again');
  await page.locator('.toast').getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toast.bad .msg')).toHaveText('No answer came back, so the papers may still go.');
  await expect(said(page, 'question is back')).toHaveCount(0);
});

test('a Put back while the yes is on its way sends nothing', async ({ page }) => {
  await open(page);
  let restores = 0;
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/trash/agree', async (route) => {
    await held;
    await route.fallback();
  });
  await page.route('**/api/documents/*/restore', (route) => {
    restores++;
    return route.fallback();
  });
  // Claude's papers laid out have a Put back of their own each.
  await page.goto('/#/trash?day=claude');
  await yes(page).click();
  await expect(paper(page, CAR.id).first()).toHaveAttribute('aria-busy', 'true');
  // On its way it takes no pointer, so the press is made from inside the page.
  await page.getByRole('button', { name: `Put back ${CAR.title}` }).dispatchEvent('click');
  release();
  await expect(asks(page)).toHaveCount(0);
  expect(restores).toBe(0);
});

test('putting back papers that are not picked leaves the picked ones picked', async ({ page }) => {
  await open(page);
  await startPicking(page);
  await page.getByRole('checkbox', { name: 'Select Boiler service record Mar 2023' }).click();
  await asks(page).getByRole('button', { name: 'No, put back' }).click();
  await expect(asks(page)).toHaveCount(0);
  await expect(page.getByRole('toolbar', { name: 'Picked papers' })).toContainText('1 picked');
});
