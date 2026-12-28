const { test, expect } = require('./support/fixtures');

test('counts leave out what is zero and say one in the singular', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const { arrivalsWords } = await import('/js/library/arrivals.js');
    return [arrivalsWords(0, 11), arrivalsWords(0, 1), arrivalsWords(2, 0), arrivalsWords(1, 3)];
  });
  expect(said).toEqual(['11 need a look', '1 needs a look', '2 arriving', '1 arriving · 3 need a look']);
});

test('what the Trash says', async ({ page }) => {
  await page.goto('/');
  const said = await page.evaluate(async () => {
    const w = await import('/js/trash/words.js');
    const goes = '2027-01-27T14:05:00';
    const car = { title: 'Car receipt', collection: { id: 2, name: 'Car' } };
    const tax = { title: 'Tax code', collection: { id: 1, name: 'Household' } };
    const hidden = { title: 'Own letter', collection: { name: 'another collection' } };
    const long = 'x'.repeat(70);
    return [
      w.papers(1), w.papers(11), w.papers(1240),
      w.backOne(car), w.backOne(hidden), w.backMany([car, car, car]), w.backMany([car, tax]),
      w.failedPutBack('Car receipt', ''), w.failedPutBack('Car receipt', 'Something broke'),
      w.someBack(0, 3, ''), w.someBack(1, 3, ''), w.someBack(2, 3, 'Something broke'),
      w.wasGone(['Car receipt']), w.wasGone(['a', 'b']), w.withGone('2 papers are back in Car', ['Tax code']),
      w.goesOn([car], goes), w.goesOn([car, tax], goes), w.goesSome(1, goes), w.decidedOn(1), w.thrownAway('Car receipt', goes),
      w.deleted(), w.deleted(1), w.deleted(10), w.deleted(0),
      w.count(11, 11), w.count(11, 2), w.waitingFor(1, true), w.waitingFor(2, false),
      w.searchHint(1000), w.onlyNewest(1000), ...w.more(240),
      w.deleteTitle('Car receipt'), w.deleteAllTitle(1240),
      w.emptyLine(11, 11, 2), w.emptyLine(11, 11, 1), w.emptyLine(3, 3, 0),
      w.emptyLine(1240, 1000, 2), w.emptyLine(1240, 1000, 1), w.emptyLine(1240, 1000, 0),
      w.wasGone([long]).length < 100, w.inDays(0), w.inDays(1), w.inDays(30),
      w.sectionOf(22), w.sectionOf(21), w.sectionOf(14), w.sectionOf(7),
    ];
  });
  expect(said).toEqual([
    '1 paper', '11 papers', '1,240 papers',
    '“Car receipt” is back in Car', '“Own letter” is back in its collection', '3 papers are back in Car', '2 papers are back in their folders',
    'Couldn’t put back “Car receipt”. Archive couldn’t be reached.', 'Couldn’t put back “Car receipt”. Something broke',
    'Couldn’t put back 3 papers. Archive couldn’t be reached.', '1 of 3 papers is back. Archive couldn’t be reached for the rest.', '2 of 3 papers are back. Something broke',
    '“Car receipt” was no longer in the Trash', '2 were no longer in the Trash', '2 papers are back in Car. “Tax code” was no longer in the Trash.',
    '“Car receipt” goes on 27 January', '2 papers go on 27 January', '1 paper goes on 27 January', '1 was already decided on.', '“Car receipt” is in the Trash until 27 January',
    'Deleted for good', '1 paper deleted for good', '10 papers deleted for good', 'The Trash is empty now',
    '11 papers', '2 of 11 papers', '1 waits for you', '2 wait for an answer',
    'Search 1,000 papers', 'Only the newest 1,000 were searched.', '240 more', 'not listed here',
    'Delete “Car receipt” for good?', 'Delete 1,240 papers for good?',
    'This empties the Trash, the 2 Claude asks about too. It can’t be undone.',
    'This empties the Trash, the one Claude asks about too. It can’t be undone.', 'This empties the Trash. It can’t be undone.',
    'This empties the Trash, also the 240 papers not listed here and the 2 Claude asks about. It can’t be undone.',
    'This empties the Trash, also the 240 papers not listed here and the one Claude asks about. It can’t be undone.',
    'This empties the Trash, also the 240 papers not listed here. It can’t be undone.',
    true, 'today', 'tomorrow', 'in 30 days',
    'A month left', '3 weeks', '2 weeks', 'Last week',
  ]);
});

test.describe('days in the reader’s own zone', () => {
  test.use({ timezoneId: 'Europe/London' });

  test('turn at midnight and are not thrown by the clocks changing', async ({ page }) => {
    await page.clock.setFixedTime(new Date('2027-03-27T23:30:00Z'));
    await page.goto('/');
    const said = await page.evaluate(async () => {
      const { daysTo, dayOf, longDay } = await import('/js/trash/words.js');
      // The clocks go forward on 28 March at 01:00.
      return [dayOf('2027-03-28T22:59:00Z'), dayOf('2027-03-28T23:00:00Z'), daysTo('2027-03-27T00:10:00Z'), daysTo('2027-03-28T23:30:00Z'),
        daysTo('2027-04-26T22:30:00Z'), daysTo('2027-03-01T00:00:00Z'), longDay('2027-01-27')];
    });
    expect(said).toEqual(['2027-03-28', '2027-03-29', 0, 2, 30, 0, '27 January']);
  });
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
