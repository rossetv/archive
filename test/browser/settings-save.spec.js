const { test, expect } = require('./support/fixtures');

test.use({ ownStandin: true });

// Both are found wanting by the stand-in's AI, so their advice opens by itself.
const FIRST = 'Bills: Remind me a week before a bill is due.';
const SECOND = 'Identifier: Add the policy number as an identifier.';
const THIRD = 'Documents I scanned last week';

const bar = (page) => page.getByRole('region', { name: 'Unsaved changes' });
const scrolled = (page) => page.evaluate(() => Math.round(scrollY));

// Browsers differ in where they scroll to a new rule's field.
const toFirst = (page) => page.locator('.rules-list .rule').first().evaluate((row) => row.scrollIntoView({ block: 'center', behavior: 'instant' }));

// Saves, and waits for the advice the page drawn anew reads.
async function save(page) {
  const read = page.waitForResponse((r) => r.url().includes('/api/rule-advice?'));
  await bar(page).getByRole('button', { name: 'Save' }).click();
  await read;
  await expect(bar(page)).toHaveCount(0);
}

// Holds every check until the function returned is called.
async function holdChecks(page) {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/rule-advice/check', async (route) => { await held; await route.continue(); });
  return release;
}

const shownWithVerdict = async (row) => {
  await expect(row.locator('.adv p').first()).toBeInViewport();
  await expect(row.getByRole('button', { name: 'Keep mine' })).toBeInViewport();
};

async function open(page, at, title) {
  // A scroll still gliding would not show where it ends.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.setViewportSize({ width: page.viewportSize().width, height: 600 });
  await page.goto(`/#/settings/${at}`);
  await expect(page.getByRole('heading', { level: 1, name: title })).toBeVisible();
}

test('saving classification rules keeps the place, shows the new rule with its verdict, and leaves alone someone who moved on', async ({ page }) => {
  const rows = page.locator('.rules-list .rule');
  const add = async (text) => {
    await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
    const field = page.getByRole('textbox', { name: 'Instruction 1', exact: true });
    await field.fill(text);
    await field.press('Enter');
    await save(page);
    return rows.first();
  };
  await open(page, 'rules', 'Classification rules');
  await shownWithVerdict(await add(FIRST));

  // No rule's words change.
  await page.getByRole('button', { name: /^Edit instruction 2: / }).click();
  await page.getByRole('button', { name: 'Delete instruction 2', exact: true }).click();
  await page.evaluate(() => scrollTo(0, 150));
  await save(page);
  await expect(rows.first().locator('.adv-line')).toBeAttached();
  await expect.poll(() => scrolled(page)).toBe(150);

  const release = await holdChecks(page);
  const row = await add(SECOND);
  await expect(row.getByText('Checking this instruction…')).toBeInViewport();
  await page.keyboard.press('Home');
  await expect.poll(() => scrolled(page)).toBe(0);
  release();
  await expect(row.getByRole('button', { name: 'Keep mine' })).toBeAttached();
  await expect(row).toHaveClass(/has-warn/);
  expect(await scrolled(page)).toBe(0);
});

test('saving collection rules shows the new rule with its verdict, and leaves alone someone who moved on', async ({ page, standin }) => {
  const { version } = await (await page.request.get('/api/collection-rules')).json();
  const { default_id: id } = await (await page.request.get('/api/collections')).json();
  const put = await page.request.put('/api/collection-rules', {
    headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin },
    data: { version, rules: Array.from({ length: 12 }, (_, i) => ({ kind: 'sender', value: `*@club${i}.example`, collection_id: id })) },
  });
  expect(put.ok()).toBe(true);
  const rows = page.locator('.rule:not(.otherwise)');
  const add = async (text) => {
    await page.getByRole('button', { name: 'Add rule' }).click();
    const dialog = page.getByRole('dialog', { name: 'Add rule' });
    await dialog.getByRole('combobox', { name: 'Kind' }).selectOption('ai');
    await dialog.getByRole('textbox', { name: 'Value' }).fill(text);
    await dialog.getByRole('button', { name: 'Save rule' }).click();
    await save(page);
    return rows.last();
  };
  await open(page, 'collections', 'Collections');
  await shownWithVerdict(await add(THIRD));

  const release = await holdChecks(page);
  const row = await add(FIRST);
  await expect(row.getByText('Checking this rule…')).toBeInViewport();
  await page.keyboard.press('Home');
  await expect.poll(() => scrolled(page)).toBe(0);
  release();
  await expect(row.getByRole('button', { name: 'Keep mine' })).toBeAttached();
  expect(await scrolled(page)).toBe(0);
});

// Enough more rules that the first and the last cannot both be in the window. They go above, so that the last is
// one the page has no check of its own to make.
async function lengthen(page, standin) {
  const { rules, version } = await (await page.request.get('/api/rules')).json();
  const more = Array.from({ length: 8 }, (_, i) => ({ text: `Made-up rule ${i + 1}.` }));
  const put = await page.request.put('/api/rules', { headers: { 'X-Archive': '1', Origin: new URL(standin.url).origin }, data: { version, rules: [...more, ...rules] } });
  expect(put.ok()).toBe(true);
}

// The page checks the new rules as it opens. A check still to come for one that a save replaces would be answered 404.
async function allChecked(page) {
  const due = async () => (await (await page.request.get('/api/rule-advice?list=filing')).json()).advice.filter((a) => a.due).length;
  await expect.poll(due).toBe(0);
}

test("after saving several rules the first that can't work is shown, unless the person has moved on", async ({ page, standin }) => {
  const rows = page.locator('.rules-list .rule');
  const field = (n) => page.getByRole('textbox', { name: `Instruction ${n}`, exact: true });
  // Edits the last and the first instruction, and saves from there.
  const change = async (last, added) => {
    const n = await rows.count();
    await page.getByRole('button', { name: new RegExp(`^Edit instruction ${n}: `) }).click();
    await field(n).fill(last);
    await field(n).press('Enter');
    await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
    await field(1).fill(added);
    await field(1).press('Enter');
    await toFirst(page);
    await save(page);
  };
  await lengthen(page, standin);
  await open(page, 'rules', 'Classification rules');
  await allChecked(page);
  let release = await holdChecks(page);
  await change(FIRST, THIRD.replace('I scanned', 'we scanned'));
  await expect(rows.first().getByText('Checking this instruction…')).toBeInViewport();
  await expect(rows.last()).not.toBeInViewport();
  release();
  await expect(rows.last().getByRole('button', { name: 'Can’t work' })).toBeInViewport();

  await page.unroute('**/api/rule-advice/check');
  release = await holdChecks(page);
  await change('Bills: Remind me when a bill is due.', 'Boat: Tag boat papers.');
  await expect(rows.first().getByText('Checking this instruction…')).toBeInViewport();
  await page.keyboard.press('Shift');
  release();
  await expect(rows.last().getByRole('button', { name: 'Can’t work' })).toBeAttached();
  await expect(rows.first().getByText('This instruction looks good')).toBeAttached();
  await expect(rows.first()).toBeInViewport();
  await expect(rows.last()).not.toBeInViewport();
});

test('a rule that ends with nothing to say does not stop the one that can’t work being shown', async ({ page, standin, expectError }) => {
  const rows = page.locator('.rules-list .rule');
  const field = (n) => page.getByRole('textbox', { name: `Instruction ${n}`, exact: true });
  const GONE = 'Boat: Tag boat papers.';
  await page.route('**/api/rule-advice/check', (route) => (route.request().postDataJSON().text === GONE
    ? route.fulfill({ status: 404, json: {} })
    : route.continue()));
  expectError(404, '/api/rule-advice/check');
  await lengthen(page, standin);
  await open(page, 'rules', 'Classification rules');
  await allChecked(page);
  const n = await rows.count();
  await page.getByRole('button', { name: new RegExp(`^Edit instruction ${n}: `) }).click();
  await field(n).fill(FIRST);
  await field(n).press('Enter');
  await page.getByRole('button', { name: /^Edit instruction 1: / }).click();
  await field(1).fill(GONE);
  await field(1).press('Enter');
  await toFirst(page);
  // Saved from the head of the list, with the rule that can't work far below.
  await expect(rows.last()).not.toBeInViewport();
  await save(page);
  await expect(rows.last().getByRole('button', { name: 'Can’t work' })).toBeInViewport();
});
