const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// Five ready-made attributes on, with Account, Team and Club: eight in all. gpt-6-luna has a price, so the estimates carry one.
test.use({ standinFlags: ['-attributes', 'settings', '-model', 'gpt-6-luna'] });
test.describe.configure({ mode: 'parallel' });

const PATH = '/#/settings/attributes';

async function open(page) {
  await page.goto(PATH);
  await expect(page.locator('#attributes')).toBeVisible();
}

const listed = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;
const named = async (page, name) => (await listed(page)).find((a) => a.name === name);
const row = (page, name) => page.locator('.attr', { has: page.getByRole('switch', { name: `Use ${name}`, exact: true }) });
const flip = (page, name) => page.getByRole('switch', { name: `Use ${name}`, exact: true });
const make = (page) => page.getByRole('dialog', { name: 'New attribute' });
const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
// Every start of a reprocessing, as it was sent.
const starts = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname === '/api/reprocess') sent.push(r.postDataJSON()); });
  return sent;
};
const older = (page) => page.getByRole('button', { name: 'Fill in older ones' });
const filedRadio = (scope) => scope.getByRole('radio', { name: /already filed/ });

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

  test('a switch works at once and keeps the row, and older documents are filled only after their cost', async ({ page }) => {
    const sent = starts(page);
    await open(page);
    const names = () => page.locator('.attr [role="switch"]').evaluateAll((all) => all.map((b) => b.getAttribute('aria-label')));
    const before = await names();

    await flip(page, 'Type').click();
    await expect(page.getByText('Type is off. Its values are kept').first()).toBeVisible();
    await expect(row(page, 'Type')).toHaveClass(/\boff\b/);
    expect(await names()).toEqual(before);
    expect((await named(page, 'Type')).on).toBe(false);

    await flip(page, 'Due').click();
    await expect(older(page)).toBeVisible();
    expect((await named(page, 'Due')).on).toBe(true);
    await older(page).click();
    const sure = page.getByRole('dialog', { name: 'Fill in Due on older documents?' });
    await expect(sure).toContainText('on your own AI key. This is an estimate');
    await sure.getByRole('button', { name: 'Cancel' }).click();
    expect(sent).toEqual([]);

    await flip(page, 'Due').click();
    // Turning off takes the offer with it.
    await expect(page.getByText('Due is off. Its values are kept').first()).toBeVisible();
    await expect(older(page)).toHaveCount(0);
    await flip(page, 'Due').click();
    await older(page).click();
    await sure.getByRole('button', { name: /^Fill in · (about|less)/ }).click();
    await expect.poll(() => sent.length).toBe(1);
    expect(sent[0].subjects).toEqual([{ key: 'due', way: 'fill' }]);
  });

  test('a new attribute waits for a choice on a rule that could be better, and is added for new ones only', async ({ page }) => {
    const sent = starts(page);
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
    await expect(page.getByText('Trip added for new documents').first()).toBeVisible();
    expect((await named(page, 'Trip')).rule).toBe(suggested);
    expect(sent).toEqual([]);
  });

  test('the form asks for the cost once it has enough, and starts only what was seen', async ({ page }) => {
    const sent = starts(page);
    const estimates = [];
    page.on('request', (r) => { if (r.url().endsWith('/api/reprocess/estimate')) estimates.push(r.postDataJSON()); });
    // Held for good, so that only the cost stands between the press and the attribute.
    await page.route('**/api/attributes/check', () => {});
    await open(page);
    await page.getByRole('button', { name: 'New attribute' }).click();
    await make(page).getByRole('textbox', { name: 'Name' }).fill('Voyage');
    await expect(make(page).getByRole('group', { name: 'Which documents?' })).toHaveCount(0);
    expect(estimates).toEqual([]);

    let free;
    const held = new Promise((resolve) => { free = resolve; });
    await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.continue(); });
    await make(page).getByRole('textbox', { name: /What is it/ }).fill('The voyage.');
    await expect(make(page).getByRole('radio', { name: 'New ones from now on' })).toBeChecked();
    await filedRadio(make(page)).check();
    await make(page).getByRole('button', { name: 'Add and start', exact: true }).click();
    await expect(make(page).getByRole('alert')).toContainText('The cost isn’t shown yet');
    expect(await named(page, 'Voyage')).toBeUndefined();
    free();

    await expect(make(page)).toContainText('on your own AI key. This is an estimate');
    await expect(make(page)).toContainText('Only Voyage is filled in.');
    expect(estimates.at(-1).subjects).toEqual([{ way: 'fill', draft: { name: 'Voyage', kind: 'one', rule: 'The voyage.' } }]);
    await noSidewaysScroll(page);
    expect(sent).toEqual([]);

    await make(page).getByRole('button', { name: /^Add and start · (about|less)/ }).click();
    await make(page).getByRole('button', { name: 'Add without checking' }).click();
    await expect(page).toHaveURL(/#\/settings\/attributes\/a\d+$/);
    expect(sent).toHaveLength(1);
    expect(sent[0].subjects).toEqual([{ key: (await named(page, 'Voyage')).key, way: 'fill' }]);
    expect(sent[0].agreed).toBeTruthy();
    expect((await api(page, 'get', '/api/reprocess')).runs).toHaveLength(1);
  });

  test('Origin costs nothing to fill in, with an AI key or without one', async ({ page }) => {
    await open(page);
    await api(page, 'put', '/api/settings/ai', { openai_key: null });
    const sent = starts(page);
    await expect(flip(page, 'Origin')).toHaveAttribute('aria-checked', 'false');
    await flip(page, 'Origin').click();
    await older(page).click();
    const sure = page.getByRole('dialog', { name: 'Fill in Origin on older documents?' });
    await expect(sure).toContainText('Costs nothing.');
    await sure.getByRole('button', { name: 'Fill in', exact: true }).click();
    await expect.poll(() => sent.length).toBe(1);
    expect(sent[0].subjects).toEqual([{ key: 'origin', way: 'fill' }]);

    // With no key, the other attributes can't be gone through with AI, and the form says why.
    await page.getByRole('button', { name: 'New attribute' }).click();
    await make(page).getByRole('textbox', { name: 'Name' }).fill('Voyage');
    await make(page).getByRole('textbox', { name: /What is it/ }).fill('The voyage.');
    await expect(make(page)).toContainText('Needs a working AI key.');
    await expect(filedRadio(make(page))).toBeDisabled();
  });
});

test('the badges say which rules of those on want a look', async ({ page }) => {
  await page.route('**/api/attributes', async (route) => {
    const reply = await route.fetch();
    const body = await reply.json();
    const advise = (name, verdict, kept = false) => { body.attributes.find((a) => a.name === name).advice = { verdict, kept, reason: 'Words.' }; };
    advise('Sender', 'improve');
    advise('Type', 'broken');
    advise('People', 'broken', true);
    advise('Due', 'broken');
    await route.fulfill({ response: reply, json: body });
  });
  await open(page);
  await expect(row(page, 'Sender')).toContainText('Rule could be better');
  await expect(row(page, 'Type')).toContainText('Rule can’t work');
  await expect(row(page, 'People')).not.toContainText('Rule');
  await expect(row(page, 'Due')).not.toContainText('Rule');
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
  await expect(page.locator('#attributes')).toContainText('12 of up to 12 on. Turn one off to add another.');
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
  await expect(older(page)).toBeVisible();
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
  test.use({ ownStandin: true });
  const HIDDEN = /collections you can’t see/;
  const estimate = { documents: 0, unseen: true, nothing: false, rate: 'half', cost: '$0.40', known: true, tokens: 1000, within: 'day', no_key: false, agreed: 'x' };

  // They see nothing filed, while others hold documents.
  test('is offered the unseen documents, told of them and of the whole cost', async ({ page }) => {
    await page.route('**/api/me', async (route) => {
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), all_collections: false } });
    });
    await page.route('**/api/attributes', async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const res = await route.fetch();
      await route.fulfill({ response: res, json: { ...(await res.json()), filed: 0 } });
    });
    await page.route('**/api/reprocess/estimate', (route) => route.fulfill({ json: estimate }));
    const sent = starts(page);
    await open(page);

    await flip(page, 'Due').click();
    await older(page).click();
    const sure = page.getByRole('dialog', { name: 'Fill in Due on older documents?' });
    await expect(sure).toContainText(HIDDEN);
    await expect(sure).toContainText('About $0.40 in all, including any in collections you can’t see.');
    await noSidewaysScroll(page);
    await sure.getByRole('button', { name: 'Cancel' }).click();

    await page.getByRole('button', { name: 'New attribute' }).click();
    await make(page).getByRole('textbox', { name: 'Name' }).fill('Voyage');
    await make(page).getByRole('textbox', { name: /What is it/ }).fill('The voyage.');
    const choice = make(page).getByRole('radio', { name: 'Also those already filed' });
    await expect(make(page)).toContainText('Any in collections you can’t see.');
    await choice.check();
    await expect(make(page).getByRole('button', { name: 'Add and start · about $0.40' })).toBeVisible();
    await noSidewaysScroll(page);
    expect(sent).toEqual([]);
  });
});

test.describe('a new attribute by form', () => {
  test.use({ ownStandin: true });

  test('cancelled while it is being added starts nothing on the filed documents', async ({ page }) => {
    await open(page);
    const sent = starts(page);
    await typed(page, 'Voyage', 'The voyage.');
    await filedRadio(make(page)).check();
    const button = make(page).getByRole('button', { name: /^Add and start/ });
    await expect(button).toBeVisible();
    let free;
    const held = new Promise((resolve) => { free = resolve; });
    await page.route('**/api/attributes', async (route) => {
      if (route.request().method() !== 'POST') return route.fallback();
      await held;
      return route.fallback();
    });
    const made = page.waitForRequest((r) => r.method() === 'POST' && new URL(r.url()).pathname === '/api/attributes');
    await button.click();
    await made;
    await page.keyboard.press('Escape');
    await expect(make(page)).toHaveCount(0);
    free();
    await expect(row(page, 'Voyage')).toBeVisible();
    expect(sent).toEqual([]);
  });

  test('with no AI key the filed documents cannot be chosen', async ({ page }) => {
    await open(page);
    await api(page, 'put', '/api/settings/ai', { openai_key: null });
    await typed(page, 'Voyage', 'The voyage.');
    await expect(make(page)).toContainText('Needs a working AI key.');
    await expect(filedRadio(make(page))).toBeDisabled();
    await expect(filedRadio(make(page))).not.toBeChecked();
  });
});

test.describe('a new attribute with something else unsaved', () => {
  test.use({ ownStandin: true });

  test('is in the list for the person who stays, whose words are kept', async ({ page }) => {
    await open(page);
    await page.getByRole('button', { name: /^Edit instruction 1:/ }).click();
    const words = page.getByRole('textbox', { name: 'Instruction 1', exact: true });
    await words.fill('Words not saved yet');
    await typed(page, 'Vehicle', 'The car it is about.');
    await add(page);
    await page.getByRole('button', { name: 'Keep editing' }).click();
    await expect(row(page, 'Vehicle')).toBeVisible();
    await expect(page.locator('#attributes')).toContainText(`${(await listed(page)).filter((a) => a.on).length} of up to`);
    await expect(words).toHaveValue('Words not saved yet');
  });

  test('takes no longer a name than the server does', async ({ page }) => {
    await open(page);
    await page.getByRole('button', { name: 'New attribute' }).click();
    const name = make(page).getByRole('textbox', { name: 'Name' });
    await name.pressSequentially('n'.repeat(45));
    await expect(name).toHaveValue('n'.repeat(40));
  });
});

test('a manager of every collection who may not view documents is still asked which documents', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const res = await route.fetch();
    const me = await res.json();
    await route.fulfill({ response: res, json: { ...me, perms: me.perms.filter((p) => p !== 'view') } });
  });
  // Without the right to view them, none is counted.
  await page.route('**/api/attributes', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...await res.json(), filed: 0 } });
  });
  await open(page);
  await typed(page, 'Vehicle', 'The car it is about.');
  await expect(filedRadio(make(page))).toBeVisible();
});
