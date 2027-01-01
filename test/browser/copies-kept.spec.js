// Two scans the AI is certain are one paper: Archive keeps the better one itself, says so, and can be taken back.
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { asks, waiting } = require('./support/copies');
const { grow, headers } = require('./support/trash');
const { openDetails, ready } = require('./support/helpers');

test.use({ standinFlags: ['-keeps'], ownStandin: true });

const LINE = 'Kept one of two scans of ‘Window guarantee’';
const DROPPED = 'window-first-scan.pdf';

const line = (page) => page.getByRole('article').filter({ hasText: LINE });
const list = async (page, query) => (await (await page.request.get(`/api/documents?${query}&limit=200`)).json()).documents;

test('the scan Archive dropped is in the Trash in its name, is refused when added again, and Undo asks about both', async ({ page, standin }) => {
  const kept = (await list(page, 'q=Window+guarantee')).find((d) => d.file === 'window-scan.pdf');
  await page.goto('/#/activity');
  await expect(line(page)).toContainText('Archive');

  const trash = async () => (await (await page.request.get('/api/trash')).json()).documents;
  const [dropped, ...others] = (await trash()).sort((a, b) => (b.by_archive ? 1 : 0) - (a.by_archive ? 1 : 0));
  // Papers thrown away on one day stand in a pile, so the others go back first.
  for (const { id } of others) expect((await page.request.post(`/api/documents/${id}/restore`, { headers: headers(standin) })).ok()).toBe(true);
  await page.goto('/#/trash');
  const view = await grow(page, dropped);
  await expect(view.locator('.td-goes')).toContainText('Archive kept another scan');

  await page.goto('/#/activity');
  const chooser = page.waitForEvent('filechooser');
  // Upload at the top, or Add in the bar at the foot of a phone.
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).first().click();
  await (await chooser).setFiles(path.join(standin.info.samples, DROPPED));
  const tray = page.getByRole('region', { name: 'Files being added' });
  await expect(tray).toContainText(`${DROPPED} wasn’t kept, you already have this paper`);
  await expect(tray.getByRole('link', { name: 'Open the scan you have' })).toHaveAttribute('href', `#/doc/${kept.id}`);

  await line(page).getByRole('link', { name: /^See the scan/ }).click();
  await expect(page).toHaveURL(new RegExp(`#/doc/${kept.id}$`));
  await page.goto('/#/activity');
  await ready(page);
  await line(page).getByRole('button', { name: /^Undo/ }).click();
  await expect(page.locator('.toasts').getByText('Both scans are back, and Archive asks which to keep')).toBeVisible();
  await expect.poll(async () => (await waiting(page)).filter((d) => d.cause === 'copy').map((d) => d.file)).toContain('window-scan.pdf');
  expect((await trash()).map((d) => d.id)).not.toContain(dropped.id);
  await page.goto(`/#/review/${kept.id}`);
  await asks(page);
});

test('Undo in the History of the scan kept says that both are back', async ({ page }) => {
  const kept = (await list(page, 'q=Window+guarantee')).find((d) => d.file === 'window-scan.pdf');
  await page.goto(`/#/doc/${kept.id}`);
  await ready(page);
  const details = await openDetails(page);
  await details.getByRole('button', { name: 'History' }).click();
  await details.locator('.history .ev', { hasText: 'Kept' }).getByRole('button', { name: 'Undo' }).click();
  await expect(page.locator('.toasts').getByText('Both scans are back, and Archive asks which to keep')).toBeVisible();
});

const inTrash = { id: 9001, status: 'ready', in_trash: true, trash: { moved_by: 'Archive', by_archive: true } };
for (const [what, paper, kept, told] of [
  ['leads to the scan kept', { json: { ...inTrash, kept: 7 } }, null, true],
  ['leads whoever can’t see the Trash to the scan kept', { status: 404, json: { error: 'not found' } }, { kept: 7 }, true],
  ['goes as any trashed paper where no other scan is named', { json: inTrash }, null, false],
]) {
  test(`a file dropped once it was read ${what}`, async ({ page, expectError }) => {
    await page.clock.install();
    if (paper.status) expectError(paper.status, '/api/documents/9001');
    await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
      ? route.fulfill({ json: { results: [{ name: 'a.pdf', document_id: 9001 }] } }) : route.fallback()));
    let release;
    const read = new Promise((resolve) => { release = resolve; });
    await page.route('**/api/documents/9001', async (route) => {
      await read;
      await route.fulfill(paper);
    });
    await page.route('**/api/documents/9001/kept', (route) => route.fulfill({ json: kept }));
    await page.goto('/#/trash');
    await ready(page);
    await page.evaluate(async () => {
      const { uploadFiles } = await window.appModule('upload.js');
      uploadFiles([new File(['%PDF a'], 'a.pdf', { type: 'application/pdf' })]);
    });
    const tray = page.getByRole('region', { name: 'Files being added' });
    await expect(tray).toContainText('Reading a.pdf…');
    release();
    if (!told) return expect(tray).toHaveCount(0);
    await expect(tray).toContainText('a.pdf wasn’t kept, you already have this paper');
    await expect(tray.getByRole('link', { name: 'Open the scan you have' })).toHaveAttribute('href', '#/doc/7');
    await page.clock.runFor(20_000);
    await expect(tray).toBeVisible();
    await tray.getByRole('link', { name: 'Open the scan you have' }).click();
    await expect(page).toHaveURL(/#\/doc\/7$/);
    await expect(tray).toHaveCount(0);
  });
}
