// A detail the AI is unsure of, as a household is set up to begin with: the paper is filed with the best guess.
const { test, expect } = require('./support/fixtures');
const { filed, newPDF } = require('./support/documents');
const { bar } = require('./support/pile');
const { openDetails, ready } = require('./support/helpers');

test.use({ standinFlags: ['-guess'], ownStandin: true });

test('a guessed sender entered again counts as the person’s, and one only left sends nothing', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  await standin.control('/ai', { mode: 'doubt' });
  const added = await page.request.post('/api/documents', { headers, multipart: { files: newPDF(standin) } });
  const [{ document_id: id }] = (await added.json()).results;
  const { sender } = await filed(page, id);
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PATCH') sent.push(r.postDataJSON()); });
  await page.goto(`/#/doc/${id}`);
  const details = await openDetails(page);
  const row = details.locator('.drow[data-key="sender"]');
  const open = row.getByRole('button', { name: /^Sender:/ });
  const box = row.getByRole('combobox');

  await open.click();
  await box.press('Escape');
  await open.click();
  await box.blur();
  await expect(open).toBeVisible();
  expect(sent).toEqual([]);

  await open.click();
  const saved = page.waitForResponse((r) => r.request().method() === 'PATCH');
  await box.press('Enter');
  expect((await saved).ok()).toBe(true);
  expect(sent).toEqual([{ sender: { id: sender.id } }]);
  await expect(page.getByRole('button', { name: 'Undo' })).toHaveCount(0);

  // Filed again under the same doubt, it is no longer Archive's guess to report.
  const rerun = await page.request.post(`/api/documents/${id}/rerun`, { headers, data: { what: 'classify' } });
  expect(rerun.ok(), await rerun.text()).toBe(true);
  const { history } = await filed(page, id);
  expect(history.filter((e) => e.what.includes('Wasn’t sure of sender'))).toHaveLength(1);
});

test('a doubted paper is filed and its History says so, while an unreadable one waits, as does one with a detail on Ask me', async ({ page, standin }) => {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  const add = async (mode, file = newPDF(standin)) => {
    await standin.control('/ai', { mode });
    const added = await page.request.post('/api/documents', { headers, multipart: { files: file } });
    const [{ document_id: id }] = (await added.json()).results;
    return { id, ...await filed(page, id) };
  };

  const guessed = await add('doubt');
  expect(guessed.status).toBe('ready');
  await page.goto(`/#/doc/${guessed.id}`);
  const details = await openDetails(page);
  await details.getByRole('button', { name: 'History' }).click();
  // Said without unfolding what Archive filed, and not counted among it.
  await expect(page.getByText('Wasn’t sure of sender, so used its best guess')).toBeVisible();
  const filing = guessed.history.filter((e) => e.who === 'Archive' && e.field !== 'unsure').length;
  await expect(page.getByRole('button', { name: /Filed by Archive/ })).toContainText(`${filing} details`);

  const unread = await add('unreadable');
  expect(unread.status).toBe('needs');
  await page.goto(`/#/review/${unread.id}`);
  await expect(bar(page)).toContainText('Most of the page can’t be read');

  const asked = await page.request.patch('/api/attributes/person', { headers, data: { unsure: 'ask' } });
  expect(asked.ok(), await asked.text()).toBe(true);
  // The stand-in files a paper of this name as about two people, and in this mode doubts which.
  const name = 'brindlewick_2026_q3.pdf';
  const about = await add('doubt', { ...newPDF(standin), name });
  expect(about.status).toBe('needs');
  const review = await (await page.request.get(`/api/documents/${about.id}/review`)).json();
  expect(review.doubts.map((d) => d.field)).toEqual(['person']);
  await page.goto(`/#/review/${about.id}`);
  await ready(page);
  await expect(bar(page)).toContainText('It may be about someone else');
});
