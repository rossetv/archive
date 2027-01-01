// Two scans the AI is certain are one paper: Archive keeps the better one itself, says so, and can be taken back.
const path = require('node:path');
const { test, expect } = require('./support/fixtures');
const { asks, waiting } = require('./support/copies');
const { grow, headers } = require('./support/trash');
const { ready } = require('./support/helpers');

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

  await ready(page);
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
