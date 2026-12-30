// What the Library, a paper's own page and the upload tray show of a possible second scan (the stand-in's -copies).
const { test, expect } = require('./support/fixtures');
const { bar } = require('./support/pile');
const { ready, openDetails } = require('./support/helpers');
const { ASKS, answerPath, asking, asks, button, toast, writes } = require('./support/copies');

test.use({ standinFlags: ['-copies'] });
test.describe.configure({ mode: 'parallel' });

const WAITS = 'Waiting for someone else to answer a question about it';

const papers = async (page, query = '') => (await (await page.request.get(`/api/documents?limit=200${query}`)).json()).documents;
const idOf = async (page, file) => {
  const doc = (await papers(page, '&sort=added')).find((d) => d.file === file);
  expect(doc, file).toBeTruthy();
  return doc.id;
};
const notice = (page) => page.locator('.callout');

// The notice of a paper's own page: on a phone it is behind the line on the tabs.
async function openNotice(page, isMobile) {
  if (isMobile) await page.getByRole('button', { name: 'Second copy Open' }).click();
  await expect(notice(page)).toContainText('Second copy.');
}

async function seeBoth(page) {
  await ready(page);
  await button(page, 'See both').click();
  await asks(page);
  // A press that comes as the question does is not taken, so it has to have arrived.
  await expect(page.locator('.dk-grown .rv-pair')).toBeVisible();
  await ready(page);
}

async function onPaper(page, id, isMobile) {
  await page.goto(`/#/doc/${id}`);
  await openNotice(page, isMobile);
}

test('the note in the Library only leads to the question', async ({ page }) => {
  await page.goto('/#/library');
  const note = page.locator('.l-note-paper');
  await expect(note.locator('.l-note-q')).toHaveText('Is this a second copy?');
  await expect(note.locator('.l-note-why')).toHaveText('You already have this paper.');
  // Nothing else to press on it: no "Looks right", nothing that keeps or drops a scan.
  await expect(note.locator('.l-note-opts button')).toHaveText(['See both']);
  const sent = writes(page);
  await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
  await seeBoth(page);
  await expect(bar(page)).toContainText('Window guarantee');
  expect(sent).toEqual([]);
});

test('the note in the Library can be put off, and the next paper behind it comes', async ({ page }) => {
  await page.goto('/#/library');
  const note = page.locator('.l-note-paper');
  await expect(page.getByRole('link', { name: 'Look at window-scan.pdf' })).toBeVisible();
  await expect(page.locator('.l-note[aria-busy]')).toHaveCount(0);
  await ready(page);
  await note.getByRole('button', { name: 'Not now' }).click();
  await expect(page.getByRole('link', { name: 'Look at back-door-scan.pdf' })).toBeVisible();
});

// No filed pair of the stand-in has a question of its own besides, so one is put on the answers read.
for (const [file, which] of [['gutter-scan.pdf', 'the newer'], ['gutter-first-scan.pdf', 'the older']]) {
  test(`${which} scan with a date to ask for as well asks neither on its page`, async ({ page, isMobile }) => {
    await page.goto('/#/library');
    const id = await idOf(page, file);
    const changed = (change) => async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: change(await response.json()) });
    };
    await page.route(`**/api/documents/${id}`, changed((doc) => ({ ...doc, status: 'needs', cause: 'date', fix: 'date', date: '' })));
    await page.route(`**/api/documents/${id}/review`, changed((review) => ({ ...review, doubts: [{ field: 'date', why: 'No date was found.', others: [] }] })));
    await onPaper(page, id, isMobile);
    await expect(notice(page).getByRole('button')).toHaveText(['See both']);
    await expect(page.getByRole('textbox', { name: /date/i })).toHaveCount(0);
    await expect(page.getByRole('button', { name: /^(Looks right|Keep it as it is|No copy|It has no date|Set date)$/ })).toHaveCount(0);
  });
}

test('the note beside the large paper is the same', async ({ page }) => {
  await page.goto('/#/library');
  await page.getByRole('link', { name: 'Look at window-scan.pdf' }).click();
  const note = page.getByRole('dialog').locator('.l-note-paper');
  await expect(note.locator('.l-note-opts button')).toHaveText(['See both']);
  await expect(note).toContainText('Is this a second copy?');
});

for (const [file, which] of [['gutter-scan.pdf', 'the newer'], ['gutter-first-scan.pdf', 'the older']]) {
  test(`${which} of two filed scans says so and leads to the question`, async ({ page, isMobile }) => {
    await page.goto('/#/library');
    await onPaper(page, await idOf(page, file), isMobile);
    await expect(notice(page)).toContainText('You have this paper twice.');
    await expect(notice(page).getByRole('button')).toHaveText(['See both']);
    const sent = writes(page);
    await seeBoth(page);
    await expect(bar(page)).toContainText('Gutter guarantee');
    expect(sent).toEqual([]);
  });
}

test('a paper that waits to be filed offers nothing but to see both', async ({ page, isMobile }) => {
  await page.goto('/#/library');
  await onPaper(page, await idOf(page, 'window-scan.pdf'), isMobile);
  // Neither "Looks right", "Keep it as it is" nor a question of its own.
  await expect(page.getByRole('button', { name: /^(Looks right|Keep it as it is|Save answers|Review)$/ })).toHaveCount(0);
  await expect(notice(page).getByRole('button')).toHaveText(['See both']);
});

test('where a number differs the page says so in the question’s words', async ({ page, isMobile }) => {
  await page.goto('/#/library');
  await onPaper(page, await idOf(page, 'skylight-scan.pdf'), isMobile);
  await expect(notice(page)).toContainText('The two look alike, but Archive can’t tell whether a number differs, so it suggests both.');
});

// The asking paper's first question can be about it and a third scan: it is put on the answers read.
test('the words of a question about two other scans are not said of this one', async ({ page, isMobile }) => {
  await page.goto('/#/library');
  const id = await idOf(page, 'skylight-first-scan.pdf');
  const asking = await idOf(page, 'skylight-scan.pdf');
  await page.route(`**/api/documents/${asking}/review`, async (route) => {
    const response = await route.fetch();
    const review = await response.json();
    review.copy.old.id = 999999;
    await route.fulfill({ response, json: review });
  });
  const read = page.waitForResponse(`**/api/documents/${asking}/review`);
  await onPaper(page, id, isMobile);
  await read;
  await ready(page);
  await expect(notice(page)).toContainText('Second copy.');
  await expect(notice(page)).not.toContainText('number');
});

test('an answer is taken back from the paper’s history, and both pages say so', async ({ page, isMobile }) => {
  test.skip(isMobile, 'the history of a phone is in a sheet, the same list');
  await page.goto('/#/library');
  const [kept, dropped] = [await idOf(page, 'window-scan.pdf'), await idOf(page, 'window-first-scan.pdf')];
  await onPaper(page, dropped, isMobile);
  await seeBoth(page);
  await button(bar(page), 'Keep the new scan').click();
  await expect(toast(page)).toContainText('New scan kept');

  await page.goto(`/#/doc/${kept}`);
  await page.getByRole('button', { name: 'History' }).click();
  await expect(notice(page)).toHaveCount(0);
  await page.locator('.history .ev', { hasText: 'Kept this scan instead of the old one' }).getByRole('button', { name: 'Undo' }).click();
  await expect(notice(page)).toContainText('Second copy.');
  await expect(page.locator('.history .ev.undone', { hasText: 'Kept this scan' })).toBeVisible();

  await onPaper(page, dropped, isMobile);
  await expect(page.getByRole('link', { name: 'Library' }).first()).toBeVisible();
  await seeBoth(page);
});

test.describe('somebody who may see both scans and not answer', () => {
  test.use({ user: 'robin' });

  test('is told that a paper waits for someone else, and no more', async ({ page }) => {
    await page.goto('/#/library');
    await page.goto(`/#/doc/${await idOf(page, 'window-scan.pdf')}`);
    await expect(notice(page)).toHaveText(`${WAITS}. You can leave this page.`);
    await expect(page.getByText(ASKS)).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'See both' })).toHaveCount(0);
  });

  test('can read the pages of a paper that waits for someone else', async ({ page }) => {
    await page.goto('/#/library');
    await page.goto(`/#/doc/${await idOf(page, 'window-scan.pdf')}`);
    await expect.poll(() => page.getByRole('img', { name: 'Page 1 of 1' }).evaluate((img) => img.naturalWidth)).toBeGreaterThan(0);
    await expect(page.getByRole('button', { name: /^Enlarge/ })).toBeVisible();
    await expect(notice(page)).toHaveText(`${WAITS}. You can leave this page.`);
  });

  test('sees the lists count it apart from those waiting their turn', async ({ page }) => {
    await page.goto('/#/library');
    await expect(page.locator('.l-add-cap')).toContainText('waiting for someone else');
    await expect(page.locator('.l-add-cap')).toContainText('1 waiting its turn');
    await page.goto('/#/library?sort=added');
    const card = (file) => page.locator('.l-card', { hasText: file });
    await expect(card('window-scan.pdf')).toContainText(WAITS);
    await expect(card('roof-scan.pdf')).toContainText('Waiting its turn');
    await expect(card('roof-scan.pdf')).not.toContainText('someone else');
  });

  for (const [file, said] of [['window-scan.pdf', WAITS], ['roof-scan.pdf', 'Waiting its turn']]) {
    test(`reads "${said}" under a paper shown large`, async ({ page }) => {
      await page.goto('/#/library?sort=added');
      await page.locator('.l-card', { hasText: file }).click();
      const large = page.getByRole('dialog');
      await expect(large.getByText(said, { exact: true })).toBeVisible();
      await expect(large.getByText('Being read')).toHaveCount(0);
    });
  }

  test('is told so in the tray', async ({ page }) => {
    await page.goto('/#/activity');
    const id = await idOf(page, 'window-scan.pdf');
    const person = (await (await page.request.get('/api/me')).json()).user.id;
    // What a reload leaves of an upload that was still being read.
    await page.evaluate((kept) => sessionStorage.setItem('archive-tray', JSON.stringify(kept)),
      { person, rows: [{ id, name: 'window-scan.pdf', state: 'read' }] });
    await page.reload();
    await expect(page.locator('.tray')).toContainText('window-scan.pdf is waiting for someone else to answer a question about it');
  });
});

for (const who of ['sam', 'robin']) {
  test.describe(`${who}, who may not see the older scan`, () => {
    test.use({ user: who });

    test('sees the newer one as any paper waiting its turn', async ({ page }) => {
      await page.goto('/#/library');
      await page.goto(`/#/doc/${await idOf(page, 'roof-scan.pdf')}`);
      await expect(notice(page)).toHaveText('Waiting its turn. You can leave this page.');
      // As any queued paper: no pages yet.
      await expect(page.locator('.reader .paper.waiting')).toContainText('Waiting its turn');
      await expect(page.getByRole('img', { name: /^Page / })).toHaveCount(0);
      await expect(page.locator('body')).not.toContainText(/someone else|second copy|roof-first/i);
    });
  });
}

// Signed in as who may answer, on a stand-in of the test's own.
const sent = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

async function keepNew(page, standin, slug) {
  await page.goto('/#/library');
  const id = await asking(page, slug);
  const done = await page.request.post(await answerPath(page, id), { headers: sent(standin), data: { answer: 'new' } });
  expect(done.ok(), await done.text()).toBe(true);
  return { id, ...await done.json() };
}

test.describe('the notes of two scans, joined by the answer', () => {
  test.use({ ownStandin: true });

  // Opens the kept paper's details on a note over the limit, with its first word selected.
  async function joinedNote(page, standin) {
    await page.goto('/#/library');
    for (const [file, word] of [['window-first-scan.pdf', 'old '], ['window-scan.pdf', 'new ']]) {
      const done = await page.request.patch(`/api/documents/${await idOf(page, file)}`, { headers: sent(standin), data: { note: word.repeat(300) } });
      expect(done.ok(), await done.text()).toBe(true);
    }
    const { id } = await keepNew(page, standin, 'window');
    const saved = async () => (await (await page.request.get(`/api/documents/${id}`)).json()).note;
    const was = await saved();
    expect(was.length).toBeGreaterThan(2000);

    await page.goto(`/#/doc/${id}`);
    await openDetails(page);
    const box = page.getByRole('textbox', { name: 'Note' });
    await box.evaluate((el) => { el.focus(); el.setSelectionRange(0, 3); });
    return { id, box, saved, was };
  }

  test('longer than a note may be typed, can have a word replaced', async ({ page, standin }) => {
    const { box, saved, was } = await joinedNote(page, standin);
    await box.pressSequentially('one');
    await expect(box).toHaveValue(`one${was.slice(3)}`);
    await box.blur();
    await expect.poll(saved).toBe(`one${was.slice(3)}`);
  });

  test('keeps a longer word typed over a shorter one, and says that it is too long until it is shortened', async ({ page, standin, expectError }) => {
    const { id, box, saved, was } = await joinedNote(page, standin);
    const typed = `older${was.slice(3)}`;
    await box.pressSequentially('older');
    await expect(box).toHaveValue(typed);
    expectError(400, `/api/documents/${id}`);
    await box.blur();
    await expect(page.locator('.unsaved')).toContainText('The note is 2 characters too long. Shorten it first.');
    await expect(box).toHaveValue(typed);
    expect(await saved()).toBe(was);

    await box.fill(typed.slice(0, -2));
    await box.blur();
    await expect.poll(saved).toBe(typed.slice(0, -2));
    await expect(page.locator('.unsaved')).toHaveCount(0);
  });

  test('that arrive while the box is being typed in, can have a word replaced too', async ({ page }) => {
    await page.goto('/#/library');
    const id = await idOf(page, 'window-scan.pdf');
    const joined = 'old '.repeat(600);
    let answered = false;
    await page.route(`**/api/documents/${id}`, async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...await response.json(), ...(answered && { note: joined }) } });
    });
    await page.goto(`/#/doc/${id}`);
    await openDetails(page);
    const box = page.getByRole('textbox', { name: 'Note' });
    await box.click();
    answered = true;
    await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
    await expect(box).toHaveValue(joined);
    await box.evaluate((el) => el.setSelectionRange(0, 3));
    await box.pressSequentially('one');
    await expect(box).toHaveValue(`one${joined.slice(3)}`);
  });

  test('given back into the box of a question about the note, can have a word replaced too', async ({ page, isMobile }) => {
    test.skip(isMobile, 'a phone shows the same box in a sheet');
    await page.goto('/#/library');
    const id = await idOf(page, 'window-scan.pdf');
    const picked = 'old '.repeat(600);
    let note = picked;
    const changed = (change) => async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: change(await response.json()) });
    };
    await page.route(`**/api/documents/${id}`, changed((doc) => ({ ...doc, status: 'needs', cause: 'doubt', fix: '', second_copy: undefined, note })));
    const doubts = ['note', 'title'].map((field) => ({ field, why: 'The AI is not sure.', others: [] }));
    await page.route(`**/api/documents/${id}/review`, changed((review) => ({ ...review, copy: undefined, doubts })));
    await page.goto(`/#/doc/${id}`);
    // A press that comes as the question does is not taken, so it has to have arrived.
    const main = notice(page).locator('.answers [data-main]').first();
    await expect(main).toBeVisible();
    await ready(page);
    await main.click();
    await expect(notice(page)).toContainText('1 left');
    note = 'Changed elsewhere';
    await page.evaluate(() => dispatchEvent(new CustomEvent('archive:uploaded')));
    const box = notice(page).locator('[data-field="answer-note"]');
    await expect(box).toHaveValue(picked);
    await box.evaluate((el) => { el.focus(); el.setSelectionRange(0, 3); });
    await box.pressSequentially('older');
    await expect(box).toHaveValue(`older${picked.slice(3)}`);
  });
});

test.describe('a dropped scan', () => {
  test.use({ ownStandin: true });

  test('leads from the Trash to the kept one, where the answer is undone', async ({ page, standin, isMobile }) => {
    const { kept, dropped } = await keepNew(page, standin, 'window');
    await page.goto(`/#/doc/${dropped}`);
    // A phone says it on the page itself, beside no sheet that has to be opened first.
    if (isMobile) await expect(page.getByRole('link', { name: 'Open the kept scan' })).toBeInViewport();
    const where = await openDetails(page);
    await where.getByRole('link', { name: 'Open the kept scan' }).click();
    await expect(page).toHaveURL(new RegExp(`#/doc/${kept}$`));
    // A phone's sheet leaves a moment after the address has changed.
    await expect(page.getByRole('dialog', { name: 'Details' })).toHaveCount(0);
    const details = await openDetails(page);
    await details.getByRole('button', { name: 'History' }).click();
    await expect(details.locator('.history .ev', { hasText: 'Kept this scan instead of the old one' }).getByRole('button', { name: 'Undo' })).toBeVisible();
  });
});

test.describe('an answer undone after the kept scan was changed', () => {
  test.use({ ownStandin: true });

  test('says which collection the scan stays in', async ({ page, standin }) => {
    // The older scan of the roof light is in Medical, which the kept one takes over.
    const { kept } = await keepNew(page, standin, 'roof');
    const edited = await page.request.patch(`/api/documents/${kept}`, { headers: sent(standin), data: { title: 'Roof light, corrected' } });
    expect(edited.ok(), await edited.text()).toBe(true);
    await page.goto(`/#/doc/${kept}`);
    const details = await openDetails(page);
    await details.getByRole('button', { name: 'History' }).click();
    await details.locator('.history .ev', { hasText: 'Kept this scan' }).getByRole('button', { name: 'Undo' }).click();
    await expect(toast(page)).toContainText('Undone. This document stays in Medical.');
  });
});

test.describe('two filed scans', () => {
  test.use({ user: 'robin' });

  test('say nothing to somebody who may not answer', async ({ page }) => {
    await page.goto('/#/library');
    for (const file of ['gutter-scan.pdf', 'gutter-first-scan.pdf']) {
      await page.goto(`/#/doc/${await idOf(page, file)}`);
      await expect(page.getByRole('heading', { name: 'Gutter guarantee' })).toBeVisible();
      await expect(notice(page)).toHaveCount(0);
    }
  });
});
