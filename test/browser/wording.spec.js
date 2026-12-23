const { test, expect } = require('./support/fixtures');

test('counts leave out what is zero and say one in the singular', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const { arrivalsWords } = await import('/js/library/arrivals.js');
    const { trashSummary, emptyWords } = await import('/js/trash.js');
    return [
      arrivalsWords(0, 11), arrivalsWords(0, 1), arrivalsWords(2, 0), arrivalsWords(1, 3),
      trashSummary(1, 0), trashSummary(2, 0), trashSummary(1, 1), trashSummary(3, 3), trashSummary(2, 1), trashSummary(5, 2),
      emptyWords(1, 1, 0), emptyWords(2, 2, 2), emptyWords(3, 3, 1), emptyWords(1200, 1000, 0),
    ];
  });
  expect(said).toEqual([
    '11 need a look', '1 needs a look', '2 arriving', '1 arriving · 3 need a look',
    '1 document is deleted for good 30 days after it was moved here.',
    '2 documents are deleted for good 30 days after they were moved here.',
    '1 document was moved by Claude and stays until you decide.',
    '3 documents were moved by Claude and stay until you decide.',
    '2 documents. 1 is deleted for good 30 days after moving here; 1 moved by Claude stays until you decide.',
    '5 documents. 3 are deleted for good 30 days after moving here; 2 moved by Claude stay until you decide.',
    '1 you or others moved here. It and its history will be gone.',
    '2 Claude moved here. All 2 and their history will be gone.',
    '2 you or others moved here, and 1 Claude moved here. All 3 and their history will be gone.',
    'All 1200 and their history will be gone.',
  ]);
});

test('a time of day reads the same way everywhere', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const settings = await import('/js/settings/ui.js');
    const common = await import('/js/common.js');
    const earlier = new Date();
    earlier.setHours(0, 0, 0, 0);
    return [settings.when(earlier.toISOString()), settings.when('2020-12-13T12:00:00'), common.when('2020-12-13T12:00:00')];
  });
  expect(said).toEqual(['Today 00:00', '13 Dec 2020, 12:00', '13 Dec 2020, 12:00']);
});

test('a name typed without its end joiner is the stored one in the pickers', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const { sameName, fold } = await import('/js/common.js');
    // Malayalam, as older spelling ends a word: a virama and a zero-width joiner.
    const typed = '\u0d28\u0d4d';
    const stored = `${typed}\u200d`;
    return [sameName(stored, typed), sameName(`${stored} Co`, `${typed} Co`), fold(typed).includes(fold(stored)), sameName('a\u200cb', 'ab'), fold('\u200c')];
  });
  expect(said).toEqual([true, true, true, false, '\u200c']);
});
