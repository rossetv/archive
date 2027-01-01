// A detail the AI is unsure of, as a household is set up to begin with: the paper is filed with the best guess.
const { test, expect } = require('./support/fixtures');
const { filed, newPDF } = require('./support/documents');
const { bar } = require('./support/pile');
const { openDetails, ready } = require('./support/helpers');

test.use({ standinFlags: ['-guess'], ownStandin: true });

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
  await page.getByRole('button', { name: /Filed by Archive/ }).click();
  await expect(page.getByText('Wasn’t sure of sender, so used its best guess')).toBeVisible();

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
