// From the box to Activity: what somebody asks for in plain words, what happens to the documents already filed, and
// where it is read back and undone.
const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, ready } = require('./support/helpers');

// gpt-6-luna has a known price; -american adds spellings for an instruction to change.
test.use({ standinFlags: ['-attributes', 'settings', '-american', '-model', 'gpt-6-luna'], ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const LONG = 60_000;

const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
const runs = async (page) => (await api(page, 'get', '/api/reprocess')).runs;
const byName = async (page, name) => (await api(page, 'get', '/api/attributes')).attributes.find((a) => a.name === name);
const batches = async (standin) => (await (await fetch(`${standin.info.control}/batches`)).json()).batches;

const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
const box = (page) => page.getByRole('textbox', { name: 'Tell Archive how to file, in your own words' });
const card = (page) => page.getByRole('region', { name: 'What the AI suggests' });
const main = (page) => card(page).locator('.acts .btn.primary');
const filed = (page) => card(page).getByRole('radio', { name: /^Also/ });
// The radios stand unseen: their words are what a person presses.
const chooseFiled = (page) => card(page).getByText(/^Also (the|those)/).click();
const job = (page, text) => page.locator('.job').filter({ hasText: text, visible: true });
const line = (page, n) => panel(page).getByRole('button', { name: new RegExp(`^Change line ${n}:`) });
// The first words of the open line are its own heading, the rest what it says.
const words = (page) => panel(page).locator('li.open textarea').last();
// Changes made close together are one line: each is opened, so that every change is in the page.
async function openGroups(page) {
  await expect(page.locator('.lately-head')).toBeVisible();
  const shut = page.locator('button.chg-line[aria-expanded="false"]');
  while (await shut.count()) await shut.first().click();
}

const row = (page, text) => page.locator('.of-lately [data-change]', { hasText: text });
const said = (page, text) => page.getByRole('status').filter({ hasText: text });

async function home(page) {
  await page.goto('/#/settings/rules');
  await expect(box(page)).toBeVisible();
  await expect(panel(page).locator('.sheet-of ol > li').first()).toBeVisible();
}

async function activity(page) {
  await page.goto('/#/activity/lately');
  await openGroups(page);
}

test('a new attribute is filled in by keyboard alone, leaving a value set by hand, and is read back in Activity', async ({ page, standin, browserName }) => {
  const tab = browserName === 'webkit' && process.platform === 'darwin' ? 'Alt+Tab' : 'Tab';
  await home(page);
  await box(page).focus();
  await page.keyboard.type('I want all documents to have an attribute with their country of issue');
  await page.keyboard.press('Enter');
  await expect(main(page)).toBeFocused();
  await expect(said(page, ': Country of issue. Change it, or press')).toHaveCount(1);

  // The stand-in's documents print no country, so the attribute is named after a number they do print.
  await card(page).getByLabel('Name', { exact: true }).fill('Account number');
  await card(page).getByLabel('What goes in it').selectOption('id');
  await main(page).focus();
  await page.keyboard.press(`Shift+${tab}`);
  await expect(card(page).getByRole('radio', { name: 'New ones' })).toBeFocused();
  await page.keyboard.press('ArrowDown');
  await expect(filed(page)).toBeChecked();
  await expect(main(page)).toHaveText(/^Add and start · (about|less than) \$/);
  await expect(said(page, /This is an estimate/)).toHaveCount(1);
  await standin.control('/ai', { batch: 'hold' });
  await page.keyboard.press(tab);
  await expect(main(page)).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(job(page, 'Filling in Account number')).toBeVisible();
  await expect(box(page)).toBeFocused();

  // A value somebody sets while it runs is theirs.
  const { key } = await byName(page, 'Account number');
  const { documents } = await api(page, 'get', '/api/documents?q=energy');
  await api(page, 'patch', `/api/documents/${documents[0].id}`, { attributes: { [key]: { id: 'BY-HAND-1' } } });
  await standin.control('/ai', { batch: 'go' });
  await expect(job(page, 'Account number is filled in on')).toBeVisible({ timeout: LONG });
  await expect(said(page, /Account number is filled in on \d+ documents?/)).toHaveCount(1);
  const [run] = await runs(page);
  expect(run.changed).toBeGreaterThan(0);
  const { documents: changed } = await api(page, 'get', `/api/reprocess/${run.id}/changes?limit=200`);
  expect(changed.flatMap((d) => d.changes.map((c) => c.detail))).toEqual(changed.map(() => 'Account number'));
  expect(changed.map((d) => d.id)).not.toContain(documents[0].id);
  await noSidewaysScroll(page);

  await activity(page);
  await expect(row(page, 'Filled in Account number')).toContainText(`${run.changed} papers`);
});

test('digital or scanned is turned on from the box for nothing, with no AI called', async ({ page, standin }) => {
  // Every sample document is gone through, which a slow machine needs longer for.
  test.slow();
  await home(page);
  const before = await batches(standin);
  await box(page).fill('I want all documents to be classified whether they’re a digital born document, or scanned document');
  await box(page).press('Enter');
  await expect(card(page).getByText('Costs nothing.')).toBeVisible();
  await expect(filed(page)).toBeChecked();
  await expect(main(page)).toHaveText('Turn on and start');
  await main(page).click();
  await expect(job(page, 'Origin is filled in')).toBeVisible({ timeout: LONG });
  expect(await batches(standin)).toBe(before);
  const [run] = await runs(page);
  const { documents } = await api(page, 'get', `/api/reprocess/${run.id}/changes?limit=200`);
  expect([...new Set(documents.flatMap((d) => d.changes.map((c) => c.after)))].sort()).toEqual(['Digital-born', 'Scanned']);

  await activity(page);
  await expect(row(page, 'Filled in Origin')).toBeVisible();
});

test('a reworded instruction says its cost before anything is sent, and then redoes the filed ones', async ({ page }) => {
  await home(page);
  const starts = [];
  page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname === '/api/reprocess') starts.push(r.url()); });
  await line(page, 4).click();
  await words(page).fill('Always write in British English.');
  await panel(page).locator('li.open').getByRole('button', { name: 'Save', exact: true }).click();
  const offer = page.getByRole('group', { name: /is saved for new documents$/ });
  await offer.getByRole('button', { name: /filed ones? too$/ }).click();
  const asked = panel(page).getByRole('group', { name: /documents already filed\?$/ });
  await expect(asked).toContainText(/(About|Less than) \$\d/);
  await asked.getByRole('button', { name: 'Cancel' }).click();
  await expect(asked).toHaveCount(0);
  expect(starts).toEqual([]);

  await line(page, 4).click();
  await panel(page).getByRole('button', { name: 'Check filed ones too' }).click();
  await asked.getByRole('button', { name: 'Start', exact: true }).click();
  await expect(job(page, 'Checked filed documents: Titles')).toContainText(/\d+ of \d+ changed/, { timeout: LONG });
  const [run] = await runs(page);
  expect(run.changed).toBeGreaterThan(0);

  await activity(page);
  await row(page, 'Filed again by the instruction “Titles”').getByRole('button', { name: 'See what changed' }).click();
  await expect(page.getByRole('dialog').locator('.changes li')).toHaveCount(run.changed);
});

test('a run is stopped part way and undone in Activity, and its instruction stays', async ({ page, standin }) => {
  await home(page);
  await box(page).fill('Keep titles short');
  await box(page).press('Enter');
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/^Add and start · /);
  await main(page).click();
  // The first 25 go first, and what is sent after them is held.
  await expect.poll(async () => (await runs(page))[0]?.done ?? 0, { timeout: LONG, intervals: [50] }).toBeGreaterThan(0);
  await standin.control('/ai', { batch: 'hold' });
  await job(page, 'Checking filed documents').getByRole('button', { name: 'Stop' }).click();
  const stopped = job(page, 'Stopped: Keep titles short');
  await expect(stopped).toContainText('What was done stays.');
  await expect(stopped).toContainText('Work already sent may still be charged.');
  const [run] = await runs(page);
  expect(run.done).toBeLessThan(run.documents);
  expect(run.changed).toBeGreaterThan(0);

  await activity(page);
  const listed = row(page, 'Filed again by the instruction “Keep titles short');
  await ready(page);
  await listed.getByRole('button', { name: 'Undo' }).click();
  await expect(listed).toContainText('Undone');
  await home(page);
  await expect(job(page, 'Undone: Keep titles short')).toContainText('New documents still follow it.');
  await expect(line(page, 1)).toContainText('Keep titles short');
});

test('a start from the box brings the new run’s row into sight, among others that can be carried on', async ({ page, standin }) => {
  await home(page);
  await standin.control('/ai', { batch: 'hold' });
  const on = (await api(page, 'get', '/api/attributes')).attributes.filter((x) => x.on && !x.by_archive);
  for (const a of on.slice(0, 7)) {
    const subjects = [{ key: a.key, way: 'fill' }];
    const { agreed } = await api(page, 'post', '/api/reprocess/estimate', { subjects });
    const { runs: [run] } = await api(page, 'post', '/api/reprocess', { subjects, agreed });
    await api(page, 'post', `/api/reprocess/${run.id}/stop`);
  }
  await home(page);
  await box(page).fill('Always write in British English');
  await box(page).press('Enter');
  await chooseFiled(page);
  await expect(main(page)).toHaveText(/^Add and start · /);
  await main(page).click();
  const started = job(page, 'Checking filed documents: ');
  await expect(started).toBeInViewport({ ratio: 0.99 });
  // Clear of the bars fixed over the page's edges.
  await expect.poll(() => started.evaluate((el) => {
    const { left, top, width, height } = el.getBoundingClientRect();
    return [top + 2, top + height - 2].every((y) => el.contains(document.elementFromPoint(left + width / 2, y)));
  })).toBe(true);
});
