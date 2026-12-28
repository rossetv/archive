const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, settled } = require('./support/helpers');

// Five ready-made details on, with Account, Team and Club: eight in all.
test.use({ standinFlags: ['-attributes', 'settings', '-model', 'gpt-6-luna'] });
test.describe.configure({ mode: 'parallel' });

const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
const row = (page, name) => page.locator('.index-card > div', { has: page.getByRole('button', { name: `Open ${name}`, exact: true }) });
const note = (page, name) => page.getByRole('button', { name: `Note the ${name}`, exact: true });
const own = (page) => page.getByRole('button', { name: 'Something of your own' });
const posts = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname.startsWith('/api/attributes')) sent.push(r.postDataJSON()); });
  return sent;
};
const listed = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;

async function open(page) {
  await page.goto('/#/settings/attributes');
  await expect(row(page, 'Sender')).toBeVisible();
}

// Changes what the list answers, for this page only.
const listing = (page, change) => page.route('**/api/attributes', async (route) => {
  if (route.request().method() !== 'GET') return route.fallback();
  const reply = await route.fetch();
  const body = await reply.json();
  change(body);
  await route.fulfill({ response: reply, json: body });
});

test('each detail that is on has the example the server gave, and those off stand below', async ({ page }) => {
  await page.route('**/api/attributes/examples', (route) => route.fulfill({ json: { examples: { sender: { key: 'sender', kind: 'one', refs: [{ id: 1, name: 'Acme Energy' }] } } } }));
  await listing(page, (body) => {
    body.attributes.find((a) => a.name === 'Sender').advice = { verdict: 'improve', reason: 'Words.' };
    body.attributes.find((a) => a.name === 'People').advice = { verdict: 'broken', kept: true, reason: 'Words.' };
  });
  await open(page);
  await expect(row(page, 'Sender')).toContainText('Acme Energy');
  await expect(row(page, 'Sender').getByRole('img', { name: 'its rule could be better' })).toBeVisible();
  await expect(row(page, 'People').getByRole('img')).toHaveCount(0);
  await expect(row(page, 'Type')).toContainText('Nothing yet');
  await expect(note(page, 'Due')).toBeVisible();
  await expect(row(page, 'Due')).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('the list does not wait for the examples, says nothing of them until they come, and stays put', async ({ page }) => {
  let come;
  const held = new Promise((resolve) => { come = resolve; });
  await page.route('**/api/attributes/examples', async (route) => {
    await held;
    await route.fulfill({ json: { examples: { type: { key: 'type', kind: 'one', refs: [{ id: 1, name: 'Bill' }] } } } });
  });
  await open(page);
  await expect(panel(page).getByText('Nothing yet')).toHaveCount(0);
  // The panel has grown to its place.
  await settled(page);
  const before = await row(page, 'Club').boundingBox();
  come();
  await expect(row(page, 'Type')).toContainText('Bill');
  expect(await row(page, 'Club').boundingBox()).toEqual(before);
});

test('with twelve on, nothing further is turned on or made', async ({ page }) => {
  await listing(page, (body) => { body.on = 12; });
  await open(page);
  await expect(note(page, 'Due')).toBeDisabled();
  await expect(own(page)).toBeDisabled();
  await expect(panel(page)).toContainText('Turn one off to add another.');
});

test('a deleted ready-made one is put back', async ({ page }) => {
  await listing(page, (body) => { body.put_back = [{ builtin: 'due', name: 'Due' }]; });
  let sent;
  await page.route('**/api/attributes/put-back', async (route) => {
    sent = route.request().postDataJSON();
    await route.fulfill({ json: { key: 'due', builtin: 'due', name: 'Due', on: true } });
  });
  await open(page);
  await page.getByRole('button', { name: 'Put back Due' }).click();
  await expect.poll(() => sent).toEqual({ builtin: 'due' });
  await expect(page.getByRole('button', { name: /Fill in/ }).first()).toBeVisible();
});

test.describe('changing what is noted', () => {
  test.use({ ownStandin: true });

  test('a detail is turned on by one press, and the filed documents are only offered', async ({ page }) => {
    const starts = [];
    page.on('request', (r) => { if (new URL(r.url()).pathname === '/api/reprocess' && r.method() === 'POST') starts.push(r); });
    await open(page);
    await note(page, 'Due').click();
    await expect(row(page, 'Due')).toBeVisible();
    await expect(page.getByRole('button', { name: /Fill in/ }).first()).toBeVisible();
    expect((await listed(page)).find((a) => a.name === 'Due').on).toBe(true);
    expect(starts).toEqual([]);
  });

  test('what goes through filed documents stands on the card under the list, once, also after a detail’s page', async ({ page, standin }) => {
    await open(page);
    const { key } = (await listed(page)).find((x) => x.name === 'Team');
    await standin.control('/ai', { batch: 'hold' });
    await page.evaluate(async (subjects) => {
      const { api } = await window.appModule('api.js');
      const { agreed } = await api.post('/api/reprocess/estimate', { subjects });
      await api.post('/api/reprocess', { subjects, agreed });
    }, [{ key, way: 'fill' }]);
    await page.reload();
    const stop = panel(page).getByRole('button', { name: 'Stop' });
    const onCard = page.locator('.side.details .card-of').getByRole('button', { name: 'Stop' });
    const under = () => onCard.evaluate((el) => {
      const after = (a, b) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
      const card = el.closest('.card-of');
      return [after(card.querySelector('.index-card'), el), after(el, card.querySelector('h4'))];
    });
    await expect(onCard).toBeVisible();
    await expect(stop).toHaveCount(1);
    expect(await under()).toEqual([true, true]);

    await page.getByRole('button', { name: 'Open Club' }).click();
    await expect(page.getByRole('textbox', { name: 'Name of the detail' })).toHaveValue('Club');
    await expect(stop).toBeHidden();
    await page.getByRole('button', { name: 'All details' }).click();
    await expect(onCard).toBeVisible();
    await expect(stop).toHaveCount(1);
  });

  test('something of your own is not sent under a name of Archive’s or a taken one, and is added under another', async ({ page }) => {
    const sent = posts(page);
    await open(page);
    await own(page).click();
    const name = page.getByRole('textbox', { name: 'What is it called?' });
    const rule = page.getByRole('textbox', { name: 'What should Archive look for?' });
    const add = page.getByRole('button', { name: 'Add it' });
    await name.pressSequentially('n'.repeat(45));
    await expect(name).toHaveValue('n'.repeat(40));
    await rule.fill('The voyage.');
    for (const [typed, said] of [['title', 'one of Archive’s own'], ['team', 'a detail with that name already']]) {
      await name.fill(typed);
      await add.click();
      await expect(panel(page).getByRole('alert')).toContainText(said);
    }
    expect(sent).toEqual([]);
    await name.fill('Voyage');
    await add.click();
    await expect(row(page, 'Voyage')).toBeVisible();
    expect(sent).toEqual([{ name: 'Voyage', kind: 'text', rule: 'The voyage.' }]);
  });
});
