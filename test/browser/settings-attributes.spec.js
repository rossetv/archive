const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// Five ready-made attributes on, with Account, Team and Club: eight in all.
test.use({ standinFlags: ['-docs', '12', '-attributes', 'settings'] });

const PATH = '/#/settings/attributes';

async function open(page) {
  await page.goto(PATH);
  await expect(page.getByRole('heading', { level: 1, name: 'Attributes' })).toBeVisible();
}

const listed = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const named = async (page, name) => (await listed(page)).find((a) => a.name === name);
const row = (page, name) => page.locator('.attr', { has: page.getByRole('switch', { name: `Use ${name}`, exact: true }) });
const flip = (page, name) => page.getByRole('switch', { name: `Use ${name}`, exact: true });
const make = (page) => page.getByRole('dialog', { name: 'New attribute' });
const fills = (page) => {
  const asked = [];
  // A GET only counts the documents.
  page.on('request', (r) => { if (r.method() === 'POST' && r.url().endsWith('/fill')) asked.push(r.url()); });
  return asked;
};

async function typed(page, name, rule) {
  await page.getByRole('button', { name: 'New attribute' }).click();
  await make(page).getByRole('textbox', { name: 'Name' }).fill(name);
  await make(page).getByRole('textbox', { name: /What is it/ }).fill(rule);
}
const add = (page) => make(page).getByRole('button', { name: 'Add attribute' }).click();

test('one list shows every attribute, and a name leads to its page', async ({ page }) => {
  await open(page);
  await expect(page.locator('.attr')).toHaveCount((await listed(page)).length);
  await expect(row(page, 'Team')).toContainText('Your own');
  await expect(row(page, 'Team')).toContainText('Only in Sam’s school');
  await expect(row(page, 'Sender')).not.toContainText('Your own');
  await noSidewaysScroll(page);
  await row(page, 'Sender').getByRole('link', { name: /^Sender/ }).click();
  await expect(page).toHaveURL(/#\/settings\/attributes\/sender$/);
});

test('the bin only opens the warning, which shows what is lost', async ({ page }) => {
  const deletes = [];
  page.on('request', (r) => { if (r.method() === 'DELETE') deletes.push(r.url()); });
  await open(page);
  await page.getByRole('button', { name: 'Delete Sender' }).click();
  const warning = page.getByRole('dialog', { name: 'Delete “Sender”?' });
  await expect(warning).toContainText('will lose their sender');
  await warning.getByRole('button', { name: 'Cancel' }).click();
  await expect(row(page, 'Sender')).toBeVisible();
  expect(deletes).toEqual([]);
});

test.describe('changing attributes', () => {
  test.use({ ownStandin: true });

  test('switching keeps the row in its place, and older documents are filled only when asked', async ({ page }) => {
    const asked = fills(page);
    await open(page);
    const names = () => page.locator('.attr [role="switch"]').evaluateAll((all) => all.map((b) => b.getAttribute('aria-label')));
    const before = await names();

    await flip(page, 'Type').click();
    await expect(page.getByText('Type is off. Its values are kept').first()).toBeVisible();
    await expect(flip(page, 'Type')).toHaveAttribute('aria-checked', 'false');
    await expect(row(page, 'Type')).toHaveClass(/\boff\b/);
    expect(await names()).toEqual(before);
    expect((await named(page, 'Type')).on).toBe(false);

    await flip(page, 'Due').click();
    const offer = page.getByRole('button', { name: 'Fill in older ones' });
    await expect(offer).toBeVisible();
    expect(asked).toEqual([]);
    await offer.click();
    const sure = page.getByRole('dialog', { name: 'Fill in Due on older documents?' });
    await sure.getByRole('button', { name: 'Cancel' }).click();
    await expect(sure).toHaveCount(0);
    expect(asked).toEqual([]);

    await flip(page, 'Due').click();
    // Said once the change is saved; a press before then is not taken.
    await expect(page.getByText('Due is off. Its values are kept').first()).toBeVisible();
    await flip(page, 'Due').click();
    await offer.click();
    await sure.getByRole('button', { name: 'Fill in' }).click();
    await expect(page.getByText(/^Filling in Due on \d+ documents?$/).first()).toBeVisible();
    expect(asked).toHaveLength(1);
  });

  test('a new attribute waits for a choice on a rule that could be better, then opens its page', async ({ page }) => {
    const asked = fills(page);
    await open(page);
    await page.getByRole('button', { name: 'New attribute' }).click();
    await add(page);
    await expect(make(page).getByRole('alert')).toHaveText('Enter a name.');
    await make(page).getByRole('textbox', { name: 'Name' }).fill('team');
    await add(page);
    await expect(make(page).getByRole('alert')).toHaveText('There is already an attribute with this name.');
    await make(page).getByRole('textbox', { name: 'Name' }).fill('Trip');
    await add(page);
    await expect(make(page).getByRole('alert')).toContainText('Say what it is');

    await make(page).getByRole('textbox', { name: /What is it/ }).fill('The trip.');
    await add(page);
    await expect(make(page).getByRole('button', { name: 'Use this rule' })).toBeVisible();
    expect(await named(page, 'Trip')).toBeUndefined();

    await make(page).getByRole('button', { name: 'Use this rule' }).click();
    await expect(make(page).getByText('This rule looks good')).toBeVisible();
    const suggested = await make(page).getByRole('textbox', { name: /What is it/ }).inputValue();
    expect(suggested).not.toBe('The trip.');
    await add(page);
    await expect(page).toHaveURL(/#\/settings\/attributes\/a\d+$/);
    await expect(page.getByText('Trip added').first()).toBeVisible();
    expect((await named(page, 'Trip')).rule).toBe(suggested);
    expect(asked).toEqual([]);
  });

  test('a rule that cannot work can be kept, and the ticked box fills the attribute in', async ({ page }) => {
    const rule = 'All the teams and clubs the document names.';
    await open(page);
    await typed(page, 'Teams', rule);
    await make(page).getByRole('checkbox').click();
    await add(page);
    await expect(make(page).getByText('Can’t work')).toBeVisible();
    const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/attributes'));
    await make(page).getByRole('button', { name: 'Keep mine' }).click();
    expect((await sent).postDataJSON()).toMatchObject({ name: 'Teams', kind: 'one', rule, fill: true });
    await expect(page.getByText(/^Filling in Teams on \d+ documents?$/).first()).toBeVisible();
  });
});

test('with twelve on, nothing further is turned on or made', async ({ page }) => {
  await page.route('**/api/attributes', async (route) => {
    const reply = await route.fetch();
    await route.fulfill({ response: reply, json: { ...await reply.json(), on: 12 } });
  });
  await open(page);
  await expect(page.getByRole('button', { name: 'New attribute' })).toBeDisabled();
  await expect(flip(page, 'Due')).toBeDisabled();
  await expect(flip(page, 'Type')).toBeEnabled();
  await expect(page.getByText('Turn one off to add another')).toBeVisible();
});

test('a deleted ready-made one is put back from the menu, and unseen or missing collections are not named', async ({ page }) => {
  await page.route('**/api/attributes', async (route) => {
    const reply = await route.fetch();
    const body = await reply.json();
    const of = (name) => body.attributes.find((a) => a.name === name);
    of('Team').collections = [];
    of('Club').other_collections = 2;
    await route.fulfill({ response: reply, json: { ...body, put_back: [{ builtin: 'due', name: 'Due' }] } });
  });
  let sent;
  await page.route('**/api/attributes/put-back', async (route) => {
    sent = route.request().postDataJSON();
    await route.fulfill({ json: { key: 'due', builtin: 'due', name: 'Due', on: true } });
  });
  await open(page);
  await expect(row(page, 'Team')).toContainText('In no collection');
  await expect(row(page, 'Club')).toContainText('Only in Sam’s school, another collection');
  await page.getByRole('button', { name: 'Put back a default' }).click();
  await page.getByRole('menuitem', { name: /^Due/ }).click();
  await expect(page.getByRole('button', { name: 'Fill in older ones' })).toBeVisible();
  expect(sent).toEqual({ builtin: 'due' });
});

test('a name of Archive’s own is refused before the AI is asked about the rule', async ({ page }) => {
  const checks = [];
  page.on('request', (r) => { if (r.url().endsWith('/api/attributes/check')) checks.push(r); });
  await open(page);
  await typed(page, 'title', 'The title.');
  await add(page);
  await expect(make(page).getByRole('alert')).toContainText('one of Archive’s own');
  expect(checks).toEqual([]);
});

test('an attribute can be added while the AI has not answered about its rule', async ({ page }) => {
  // Held for good.
  await page.route('**/api/attributes/check', () => {});
  await open(page);
  await typed(page, 'Voyage', 'The voyage.');
  await add(page);
  await make(page).getByRole('button', { name: 'Add without checking' }).click();
  await expect(page).toHaveURL(/#\/settings\/attributes\/a\d+$/);
  expect((await named(page, 'Voyage')).rule).toBe('The voyage.');
});

test.describe('somebody who does not see every collection', () => {
  const HIDDEN = /collections you can’t see/;

  // They see `waiting` of the documents a fill would read, and as many filed ones.
  async function limited(page, waiting) {
    await page.route('**/api/me', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), all_collections: false } });
    });
    await page.route('**/api/attributes', async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), filed: waiting } });
    });
    await page.route('**/api/attributes/*/fill', (route) => route.fulfill({ json: { documents: waiting } }));
  }

  for (const [waiting, said] of [[0, 'no document'], [12, '12 documents']]) {
    test(`is asked about a fill, and told of the unseen ones, when they see ${waiting} waiting`, async ({ page }) => {
      const asked = fills(page);
      await limited(page, waiting);
      const team = await named(page, 'Team');
      await page.goto(`${PATH}/${team.key}`);
      await page.getByRole('button', { name: 'Actions for Team', exact: true }).click();
      await page.getByRole('menuitem', { name: 'Fill in older documents' }).click();
      const sure = page.getByRole('dialog', { name: 'Fill in Team on older documents?' });
      await expect(sure).toContainText(said);
      await expect(sure).toContainText(HIDDEN);
      await noSidewaysScroll(page);
      expect(asked).toEqual([]);
      await sure.getByRole('button', { name: 'Fill in' }).click();
      await expect(page.getByText(/^Filling in Team on .*collections you can’t see/).first()).toBeVisible();
      expect(asked).toHaveLength(1);
    });
  }

  test.describe('adding an attribute', () => {
    test.use({ ownStandin: true });

    test('can fill it in though they see nothing filed, and is told of the unseen ones', async ({ page }) => {
      await limited(page, 0);
      await page.route('**/api/attributes/check', () => {});
      await open(page);
      await typed(page, 'Voyage', 'The voyage.');
      await make(page).getByRole('checkbox', { name: HIDDEN }).click();
      const sent = page.waitForRequest((r) => r.method() === 'POST' && r.url().endsWith('/api/attributes'));
      await add(page);
      await make(page).getByRole('button', { name: 'Add without checking' }).click();
      expect((await sent).postDataJSON()).toMatchObject({ name: 'Voyage', fill: true });
      await expect(page.getByText(/^Filling in Voyage on .*collections you can’t see/).first()).toBeVisible();
    });
  });
});
