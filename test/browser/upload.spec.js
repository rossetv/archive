const { test, expect } = require('./support/fixtures');
const { openDetails, openQuestion, ready } = require('./support/helpers');
const { newPDF, filed } = require('./support/documents');
const { account, answerFirstPages, endsSession, signOutFromMenu } = require('./support/session');

test.describe.configure({ mode: 'parallel' });

// The message on screen; the status role also reads each one out and marks loading.
const message = (page) => page.locator('.toast:not(.leaving) .msg');
const tray = (page) => page.getByRole('region', { name: 'Files being added' });

// Upload at the top, or Add in the bar at the foot of a phone: whichever the page shows.
const addButton = (page) => page.getByRole('button', { name: /^(Upload|Add)$/ }).first();

async function upload(page, file) {
  const chooser = page.waitForEvent('filechooser');
  await addButton(page).click();
  const [response] = await Promise.all([
    page.waitForResponse((r) => r.request().method() === 'POST' && new URL(r.url()).pathname === '/api/documents'),
    (await chooser).setFiles(file),
  ]);
  return (await response.json()).results[0];
}

test('an uploaded file arrives and is filed', async ({ page, standin }) => {
  const file = newPDF(standin);
  await page.goto('/#/activity');
  const { document_id: id } = await upload(page, file);
  await expect(tray(page)).toContainText(file.name);

  const doc = await filed(page, id);
  expect(doc.status).toBe('ready');
  expect(doc.sender.name).toBeTruthy();
  await expect(message(page)).toContainText(`Filed: ${doc.title}`, { timeout: 20000 });
  await page.goto(`/#/doc/${id}`);
  await expect(page.getByRole('textbox', { name: 'Title' })).toHaveValue(doc.title);
});

// Pasting as the browser reports it, with a file or with words.
const paste = (target, kind) => target.evaluate((el, what) => {
  const data = new DataTransfer();
  if (what === 'file') data.items.add(new File(['%PDF pasted'], 'pasted.pdf', { type: 'application/pdf' }));
  else if (what === 'words') data.setData('text/plain', 'some words');
  else {
    data.items.add(new File(['%PDF pasted'], `${what.name}.pdf`, { type: 'application/pdf' }));
    for (const [type, text] of Object.entries(what.text)) data.setData(type, text);
  }
  el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
}, kind);
// The names of the files sent, the sending answered here.
async function posted(page) {
  const sent = [];
  await page.route('**/api/documents', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    sent.push(route.request().postDataBuffer().toString().match(/filename="([^"]+)"/)[1]);
    return route.fulfill({ json: { results: [{ error: 'refused' }] } });
  });
  return sent;
}

test('a file pasted outside a text field is added, and words or a paste into a field are not', async ({ page }) => {
  const sent = await posted(page);
  await page.goto('/#/library?sort=newest');
  // Not the account button, which a phone hides while the Library is open.
  await expect(addButton(page)).toBeVisible();
  await paste(page.locator('body'), 'words');
  await paste(page.locator('#q'), { name: 'field', text: {} });
  await paste(page.locator('body'), 'file');
  // Files are sent one at a time in the order taken, so one wrongly taken before would be here too.
  await expect.poll(() => sent).toContain('pasted.pdf');
  expect(sent).toEqual(['pasted.pdf']);
});

test('a picture that comes with copied words is left, and a copied picture or file is added', async ({ page }) => {
  const sent = await posted(page);
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  const clips = {
    cells: { 'text/plain': 'a\tb', 'text/html': '<table><tr><td>a</td><td>b</td></tr></table>' },
    web: { 'text/html': '<img src="https://example.com/a.png">' },
    safari: { 'text/plain': 'https://example.com/a.png', 'text/html': '<meta charset="utf-8"><img src="https://example.com/a.png">' },
    finder: { 'text/plain': 'finder.pdf' },
  };
  for (const [name, text] of Object.entries(clips)) {
    await paste(page.locator('body'), { name, text });
    if (name !== 'cells') await expect(tray(page)).toContainText(`${name}.pdf`);
  }
  await expect.poll(() => sent).toContain('finder.pdf');
  expect(sent).toEqual(['web.pdf', 'safari.pdf', 'finder.pdf']);
});

test('nothing is pasted or dropped onto an open dialog', async ({ page }) => {
  const sent = await posted(page);
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('sheet.js')).sheet(document.createElement('p'), { label: 'Open dialog' }));
  const dialog = page.getByRole('dialog', { name: 'Open dialog' });
  await expect(dialog).toBeVisible();
  await paste(page.locator('body'), 'file');
  await drag(page, 'dragenter', 'over-dialog');
  await expect(veil(page)).toHaveCount(0);
  await drag(page, 'drop', 'over-dialog');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await drag(page, 'dragenter');
  await drag(page, 'drop');
  await expect.poll(() => sent).toContain('dragged.pdf');
  expect(sent).toEqual(['dragged.pdf']);
});

test('a picture dragged from the page is not added again, and a drag from outside still is', async ({ page }) => {
  const sent = await posted(page);
  await page.goto('/#/library?sort=newest');
  const picture = page.locator('.l-card img').first();
  await expect(picture).toBeVisible();
  for (const ending of ['dragend', 'pointermove']) {
    await picture.dispatchEvent('dragstart');
    await drag(page, 'dragenter', 'from-page');
    await expect(veil(page, 'library')).toHaveCount(0);
    await drag(page, 'drop', 'from-page');
    // A row redrawn during the drag takes its dragend with it: moving the pointer afterwards says it is over.
    if (ending === 'dragend') await picture.dispatchEvent('dragend');
    else await page.mouse.move(5, 300);
  }
  await drag(page, 'dragenter');
  await expect(veil(page, 'library')).toHaveCount(1);
  await drag(page, 'drop');
  await expect.poll(() => sent).toContain('dragged.pdf');
  expect(sent).toEqual(['dragged.pdf']);
});

test('a file already in the archive is said to be', async ({ page, standin }) => {
  const file = newPDF(standin);
  await page.goto('/#/activity');
  const first = await upload(page, file);
  // The first one's filing is reported later: waited for, so that it cannot land on top of the answer to the second.
  await expect(message(page)).toContainText('Filed: ', { timeout: 20000 });
  const second = await upload(page, file);
  await expect(message(page)).toContainText(`${file.name} is already in the archive`);
  expect(second.document_id).toBe(first.document_id);
});

// A file held over the window, as the browser reports it.
const drag = (page, type, name = 'dragged') => page.evaluate(([kind, file]) => {
  const data = new DataTransfer();
  data.items.add(new File(['%PDF dragged'], `${file}.pdf`, { type: 'application/pdf' }));
  document.body.dispatchEvent(new DragEvent(kind, { dataTransfer: data, bubbles: true, cancelable: true }));
}, [type, name]);
const veil = (page, where = 'activity') => page.getByRole('heading', { name: where === 'library' ? 'Drop it on the desk' : 'Drop to add to Archive' });

// Changing pages takes the sign away, and goto may return before the page has heard of the change.
const turnTo = (page, where) => page.evaluate((hash) => new Promise((done) => {
  if (location.hash === hash) { done(); return; }
  addEventListener('hashchange', () => done(), { once: true });
  location.hash = hash;
}), `#/${where}`);

test('the drop sign shows on every page and goes with the drag', async ({ page }) => {
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ name: 'dragged.pdf', error: 'refused' }] } }) : route.fallback()));
  await page.goto('/#/library');
  await expect(account(page)).toBeVisible();
  for (const where of ['library', 'activity', 'trash']) {
    await turnTo(page, where);
    await drag(page, 'dragenter');
    await expect(veil(page, where)).toHaveCount(1);
    await drag(page, 'dragleave');
    await expect(veil(page, where)).toHaveCount(0);
  }
  await drag(page, 'dragenter');
  await page.keyboard.press('Escape');
  await expect(veil(page)).toHaveCount(0);
  await drag(page, 'dragenter');
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(veil(page)).toHaveCount(0);
  await drag(page, 'dragenter');
  await drag(page, 'drop');
  await expect(veil(page)).toHaveCount(0);
  await expect(tray(page)).toContainText('dragged.pdf');
});

test('the drop sign goes when a drag leaves for nowhere, however many it was told it entered', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  // A row redrawn under the pointer is entered and never left.
  await drag(page, 'dragenter');
  await drag(page, 'dragenter');
  await drag(page, 'dragleave');
  await expect(veil(page)).toHaveCount(0);
});

test.describe('someone who may only view', () => {
  test.use({ user: 'robin' });

  test('is shown no Upload and no drop sign', async ({ page }) => {
    await page.goto('/#/activity');
    await expect(account(page)).toBeVisible();
    await expect(page.getByRole('button', { name: /^(Upload|Add)$/ })).toHaveCount(0);
    await drag(page, 'dragenter');
    await expect(veil(page)).toHaveCount(0);
  });
});

test('on a short screen the tray waits behind a message, and comes back', async ({ page }) => {
  await page.setViewportSize({ width: 844, height: 390 });
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ name: 'a.txt', error: 'refused' }] } }) : route.fallback()));
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([new File(['x'], 'a.txt')]));
  await expect(tray(page)).toBeVisible();
  await page.evaluate(async () => { window.note = (await window.appModule('toast.js')).toast('Moved', { undo: () => {} }); });
  await expect(tray(page)).toBeHidden();
  await page.evaluate(() => window.note.close());
  await expect(tray(page)).toBeVisible();
});

test('a new photo of the same name does not take the place of one still to be sent', async ({ page, expectError }) => {
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ status: 500, json: { error: 'disk full' } }) : route.fallback()));
  expectError(500, '/api/documents');
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  const add = (words) => page.evaluate(async (text) => (await window.appModule('upload.js')).uploadFiles([new File([text], 'image.jpg')]), words);
  await add('first photo');
  await expect(tray(page).getByRole('button', { name: 'Retry', exact: true })).toBeVisible();
  expectError(500, '/api/documents');
  await add('a second, different photo');
  await expect(tray(page).getByRole('button', { name: 'Retry 2 files' })).toBeVisible();
});

test('after a reload, what had not arrived is named and what had is still followed', async ({ page, standin }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  let asked = 0;
  await page.route('**/api/documents', (route) => {
    if (route.request().method() !== 'POST') return route.fallback();
    return asked++ ? undefined : route.continue();
  });
  const sent = newPDF(standin);
  const chooser = page.waitForEvent('filechooser');
  await addButton(page).click();
  await (await chooser).setFiles([sent, { name: 'held.pdf', mimeType: 'application/pdf', buffer: Buffer.from('%PDF held') }]);
  await expect.poll(() => asked).toBe(2);
  page.on('dialog', (d) => d.accept());
  await page.reload();
  const rows = tray(page).getByRole('listitem');
  await expect(rows.filter({ hasText: 'held.pdf' })).toContainText('Not sent: the page was reloaded');
  await expect(rows.filter({ hasText: 'held.pdf' }).locator('button')).toHaveText('Add again');
  await expect(rows.filter({ hasText: sent.name })).toContainText('Filed', { timeout: 20000 });
});

const stored = (page) => page.evaluate(() => sessionStorage.getItem('archive-tray'));
const store = (page, person, rows) => page.evaluate((kept) => sessionStorage.setItem('archive-tray', JSON.stringify(kept)), { person, rows });

test('another person is not shown the files stored in the tab, and their names do not stay', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await store(page, 999999, [{ name: 'theirs.pdf', state: 'failed', reason: 'Disk full' }]);
  await page.reload();
  await expect(account(page)).toBeVisible();
  await expect.poll(() => stored(page)).toBeNull();
  await expect(tray(page)).toHaveCount(0);
});

test('a stored file in a state the page does not know is left out', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  const { user } = await (await page.request.get('/api/me')).json();
  await store(page, user.id, [{ name: 'odd.pdf', state: 'constructor' }, { name: 'known.pdf', state: 'failed', reason: 'Disk full' }]);
  await page.reload();
  await expect(tray(page)).toContainText('known.pdf');
  await expect(tray(page)).not.toContainText('odd.pdf');
});

test('signing out drops the stored files', async ({ page, expectError }) => {
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ status: 500, json: { error: 'disk full' } }) : route.fallback()));
  expectError(500, '/api/documents');
  await answerFirstPages(page);
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([new File(['x'], 'mine.pdf')]));
  await expect.poll(() => stored(page)).toContain('mine.pdf');
  await endsSession(page);
  expectError(401, '/api/me');
  await signOutFromMenu(page);
  await page.getByRole('button', { name: 'Sign out anyway' }).click();
  await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
  expect(await stored(page)).toBeNull();
});

test('a file that could not be read is still said to be after a reload', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => {
    const file = new File(['x'], 'gone.pdf');
    Object.defineProperty(file, 'slice', { value: () => ({ arrayBuffer: () => Promise.reject(new Error('gone')) }) });
    (await window.appModule('upload.js')).uploadFiles([file]);
  });
  await expect(tray(page)).toContainText('Couldn’t be read');
  await page.reload();
  await expect(account(page)).toBeVisible();
  await expect(tray(page)).toContainText('Couldn’t be read');
});

test('an unfolded tray is not closed by itself', async ({ page }) => {
  await page.clock.install();
  await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
    ? route.fulfill({ json: { results: [{ document_id: 1, duplicate: true }] } }) : route.fallback()));
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([new File(['a'], 'a.pdf'), new File(['b'], 'b.pdf')]));
  const fold = tray(page).getByRole('button', { name: '2 already here' });
  await fold.click();
  await page.mouse.move(0, 0);
  // The press leaves no keyboard focus ring, which would hold it open by itself.
  await page.clock.runFor(20_000);
  await expect(fold).toHaveAttribute('aria-expanded', 'true');
  await fold.click();
  await page.mouse.move(0, 0);
  await page.clock.runFor(20_000);
  await expect(tray(page)).toHaveCount(0);
});

test('the drop sign fades away, and goes at once where motion is reduced', async ({ page }) => {
  await page.goto('/#/activity');
  await expect(account(page)).toBeVisible();
  // Read in the same breath as the file leaves, before the sign is taken out.
  const leaving = () => page.evaluate(() => {
    const data = new DataTransfer();
    data.items.add(new File(['x'], 'a.pdf'));
    for (const type of ['dragenter', 'dragleave']) document.body.dispatchEvent(new DragEvent(type, { dataTransfer: data, bubbles: true }));
    const sign = document.querySelector('.drop-veil');
    // The style, not getAnimations(): WebKit may start an animation only with the next frame.
    return sign && { display: getComputedStyle(sign).display, motion: getComputedStyle(sign).animationName };
  });
  expect((await leaving()).motion).toBe('fade-out');
  // A name with no keyframes behind it would move nothing.
  expect(await page.evaluate(() => [...document.styleSheets].some((s) => [...s.cssRules].some((r) => r.name === 'fade-out')))).toBe(true);
  await expect(page.locator('.drop-veil')).toHaveCount(0);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  expect((await leaving()).display).toBe('none');
});

test.describe('a document the tray says needs a look', () => {
  test.use({ ownStandin: true });

  // The sending is answered with a seeded document that waits because of a doubt.
  async function addDoubted(page) {
    const { documents } = await (await page.request.get('/api/documents?status=needs')).json();
    const { id, title } = documents.find((d) => d.reason.includes('two different dates'));
    await page.route('**/api/documents', (route) => (route.request().method() === 'POST'
      ? route.fulfill({ json: { results: [{ document_id: id }] } }) : route.fallback()));
    await page.goto('/#/activity');
    await expect(account(page)).toBeVisible();
    await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([new File(['x'], 'doubted.pdf')]));
    await expect(tray(page)).toContainText('needs a look', { timeout: 10_000 });
    return { id, title };
  }

  for (const where of ['its own page', 'Review']) {
    test(`is said to be filed once answered in ${where}, and to need a look again after Undo`, async ({ page }) => {
      const { id, title } = await addDoubted(page);
      if (where === 'Review') await tray(page).getByRole('link', { name: `Review ${title}` }).click();
      else await page.evaluate((n) => { location.hash = `#/doc/${n}`; }, id);
      if (where !== 'Review') await openQuestion(page);
      await expect(page.getByRole('button', { name: 'Looks right' })).toBeVisible();
      // A press on a question only just shown is ignored.
      await ready(page);
      await page.getByRole('button', { name: 'Looks right' }).click();
      const undo = page.locator('.toast:not(.tray)').getByRole('button', { name: 'Undo' });
      // Held, one as by the keyboard and one as by a mouse: by themselves both go after 7 seconds, however slow the machine.
      await undo.focus();
      await tray(page).dispatchEvent('pointerenter', { pointerType: 'mouse' });
      await expect(tray(page)).toContainText(`Filed: ${title}`);
      await undo.click();
      await expect(tray(page)).toContainText(`${title} needs a look`);
    });
  }

  test('is followed again once it is read again from its own page', async ({ page, standin }) => {
    const { id } = await addDoubted(page);
    // Read slowly enough that it is still being read when the page first asks.
    await standin.control('/ai', { mode: 'slow', delayMs: 2500 });
    await page.evaluate((n) => { location.hash = `#/doc/${n}`; }, id);
    if (page.viewportSize().width < 700) await openDetails(page);
    await page.getByRole('button', { name: 'More actions' }).click();
    await page.getByRole('menuitem', { name: 'Read the text again' }).click();
    await expect(tray(page)).toContainText('Reading doubted.pdf');
    await expect(tray(page)).toContainText('Filed', { timeout: 20_000 });
  });
});

const waitsSet = (page) => page.evaluate(() => window.waitsSet);

// Papers sent here, the server answering as `server.docs` has them, which a test may change between two asks.
async function onTheWay(page, ...docs) {
  const server = { docs: docs.map((more, i) => ({ id: 901 + i, title: '', status: 'processing', step: 1, ...more })), asked: 0 };
  let posts = 0;
  await page.route((url) => /^\/api\/documents(\/\d+)?$/.test(url.pathname), (route) => {
    const request = route.request();
    if (request.method() === 'POST') return route.fulfill({ json: { results: [{ document_id: server.docs[posts++].id }] } });
    server.asked++;
    const id = Number(new URL(request.url()).pathname.split('/')[3]);
    return route.fulfill({ json: id ? server.docs.find((d) => d.id === id) : { documents: server.docs } });
  });
  await page.clock.install();
  // Counts the waits the tray sets between its asks (SOON, OFTEN and SELDOM in upload.js).
  await page.addInitScript(() => {
    const set = window.setTimeout;
    window.waitsSet = 0;
    window.setTimeout = (run, ms, ...args) => {
      if ([2000, 4000, 30_000].includes(ms)) window.waitsSet++;
      return set(run, ms, ...args);
    };
  });
  // A page that reads nothing of what is being filed, or its news would have the tray ask between its own times.
  await page.goto('/#/trash');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async (n) => (await window.appModule('upload.js')).uploadFiles(Array.from({ length: n }, (_, i) => new File(['x'], `paper-${i + 1}.pdf`))), docs.length);
  await expect.poll(() => waitsSet(page)).toBeGreaterThan(0);
  return server;
}

// Lets `ms` pass and waits for the ask that falls in it, and for the page to have set the wait for the next one:
// time let pass before that would bring none.
async function nextAsk(page, server, ms) {
  const [before, waits] = [server.asked, await waitsSet(page)];
  await page.clock.runFor(ms);
  await expect.poll(() => server.asked).toBeGreaterThan(before);
  await expect.poll(() => waitsSet(page)).toBeGreaterThan(waits);
}

test('a paper that only waits in the queue is said to wait its turn, until it is read', async ({ page }) => {
  const server = await onTheWay(page, { queued: true, step: 3 });
  await nextAsk(page, server, 2100);
  await expect(tray(page)).toContainText('paper-1.pdf is waiting its turn');
  server.docs[0].queued = false;
  await nextAsk(page, server, 4100);
  await expect(tray(page)).toContainText('Reading paper-1.pdf');
});

test('the tray counts the papers that wait apart from those being read, and says which is which', async ({ page }) => {
  const server = await onTheWay(page, {}, { queued: true }, { queued: true });
  await nextAsk(page, server, 2100);
  await expect(tray(page)).toContainText('Reading 1 file, 2 waiting their turn');
  await tray(page).getByRole('button', { name: /Reading 1 file/ }).click();
  const rows = tray(page).getByRole('listitem');
  await expect(rows.filter({ hasText: 'paper-1.pdf' })).toContainText('Being read');
  await expect(rows.filter({ hasText: 'paper-2.pdf' })).toContainText('Waiting its turn');
});

test('the tray asks every few seconds while papers move, and seldom once nothing has moved for long', async ({ page }) => {
  const server = await onTheWay(page, {});
  await nextAsk(page, server, 2100);
  // Real time runs on beside the page's: together the steps stay a good way short of two minutes with nothing new.
  for (let i = 0; i < 25; i++) await nextAsk(page, server, 4100);
  await nextAsk(page, server, 20_000);
  await expect(tray(page)).toContainText('paper-1.pdf is still being read');
  const quiet = server.asked;
  await page.clock.runFor(20_000);
  expect(server.asked).toBe(quiet);
  await nextAsk(page, server, 11_000);
  server.docs[0].step = 2;
  await nextAsk(page, server, 30_100);
  await expect(tray(page)).toContainText('Reading paper-1.pdf');
  await nextAsk(page, server, 4100);
});

test('a paper in the queue says so in the letterbox and the Library, and never stands before one being read', async ({ page }) => {
  const paper = (id, more) => ({
    id, file: `letter-${id}.pdf`, status: 'processing', step: 1, pages: 1, added_at: '2026-01-05T12:00:00Z',
    collection: { id: 1, name: 'Household' }, people: [], tags: [], via: { how: 'upload', by: 'Alex' }, ...more,
  });
  const activity = { needs_look: [], needs_look_total: 0, held: [], warnings: [], rules_need: [], came: [], changed: [], new: false, lately: { entries: [], more: false, changes: true } };
  let processing = [paper(12, { queued: true, step: 3 }), paper(11)];
  await page.route('**/api/activity**', (route) => route.fulfill({ json: { ...activity, processing, processing_total: processing.length } }));
  await page.route('**/api/documents/*/thumb*', (route) => route.fulfill({ status: 204 }));
  await page.goto('/#/activity');
  const box = page.locator('.dk-came .dk-box');
  await expect(box).toContainText('letter-11.pdf');
  await expect(box.locator('.dk-step')).toHaveText('Reading it, 1 more');

  processing = [processing[0]];
  await page.reload();
  await expect(box.locator('.dk-step')).toHaveText('Waiting its turn');

  await page.route((url) => url.pathname === '/api/documents', (route) => route.fulfill({ json: { documents: processing, total: 1, sort: 'added', next_cursor: '' } }));
  await page.goto('/#/library?sort=added');
  await expect(page.locator('.l-card').first()).toContainText('Waiting its turn');
});

// Sends `n` papers from the Library, the server answering that the first `reading` are being read and the rest wait.
async function addAtTheLibrary(page, n, reading) {
  const docs = Array.from({ length: n }, (_, i) => ({ id: 901 + i, title: '', status: 'processing', step: 1, queued: i >= reading }));
  let posts = 0;
  await page.route((url) => url.pathname === '/api/documents' || /^\/api\/documents\/9\d\d$/.test(url.pathname), (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (request.method() === 'POST') return route.fulfill({ json: { results: [{ document_id: docs[posts++].id }] } });
    const one = docs.find((d) => url.pathname.endsWith(`/${d.id}`));
    if (one) return route.fulfill({ json: one });
    return url.searchParams.get('limit') === '100' ? route.fulfill({ json: { documents: docs } }) : route.fallback();
  });
  await page.goto('/#/library');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async (count) => (await window.appModule('upload.js')).uploadFiles(Array.from({ length: count }, (_, i) => new File(['x'], `paper-${i + 1}.pdf`))), n);
}

// Away from the desk, where a message says what is on its way.
const openList = (page) => page.evaluate(() => { location.hash = '#/library?sort=added'; });

test('the Library counts the papers being read apart from those that wait', async ({ page }) => {
  await addAtTheLibrary(page, 3, 1);
  await expect(page.locator('.l-add-cap b')).toHaveText('1 being read');
  await expect(page.locator('.l-add-cap i')).toHaveText('2 waiting their turn');
  await openList(page);
  await expect(message(page)).toContainText('1 being read, 2 waiting their turn');
});

test('the Library says of a single paper in the queue that it waits its turn', async ({ page }) => {
  await addAtTheLibrary(page, 1, 0);
  await expect(page.locator('.l-add-slot')).toContainText('Waiting its turn');
  await openList(page);
  await expect(message(page)).toContainText('paper-1.pdf is waiting its turn');
});

test('the page of a paper in the queue says that it waits, also to a screen reader, until it is read', async ({ page }) => {
  const { documents } = await (await page.request.get('/api/documents')).json();
  const { id } = documents[0];
  const real = await (await page.request.get(`/api/documents/${id}`)).json();
  let queued = true;
  await page.route(`**/api/documents/${id}`, (route) => route.fulfill({ json: { ...real, status: 'processing', step: 0, queued } }));
  await page.route(`**/api/documents/${id}/pages/**`, (route) => route.fulfill({ status: 204 }));
  await page.clock.install();
  await page.goto(`/#/doc/${id}`);
  const note = page.getByRole('status').filter({ hasText: 'You can leave this page' });
  await expect(note).toContainText('Waiting its turn.');
  await expect(note).not.toContainText('within a minute');
  await expect(note.getByLabel('Waiting its turn')).toBeAttached();

  queued = false;
  await page.clock.runFor(3100);
  await expect(note).toContainText('Usually ready within a minute.');
  await expect(note.getByLabel(/^Step 1 of 4/)).toBeAttached();
  await expect(page.getByText(/Waiting its turn/)).toHaveCount(0);
});

// The list holds none of them, as it holds none of those past its limit, so each is asked for by itself.
for (const [which, statuses, filed] of [
  ['the last added', ['processing', 'processing', 'processing', 'processing', 'processing', 'ready'], 'paper-6.pdf'],
  ['one still being read, behind five that need a look', ['ready', 'needs', 'needs', 'needs', 'needs', 'needs'], 'paper-1.pdf'],
]) {
  test(`past the newest the server lists, ${which} is still asked about`, async ({ page }) => {
    const docs = statuses.map((status, i) => ({ id: 901 + i, title: `Letter ${i + 1}`, status, step: 1 }));
    let posts = 0;
    await page.route((url) => /^\/api\/documents(\/9\d\d)?$/.test(url.pathname), (route) => {
      const request = route.request();
      if (request.method() === 'POST') return route.fulfill({ json: { results: [{ document_id: docs[posts++].id }] } });
      const one = docs.find((d) => request.url().endsWith(`/${d.id}`));
      return route.fulfill({ json: one || { documents: [] } });
    });
    await page.goto('/#/trash');
    await expect(account(page)).toBeVisible();
    await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles(Array.from({ length: 6 }, (_, i) => new File(['x'], `paper-${i + 1}.pdf`))));
    await expect(tray(page).getByRole('listitem', { includeHidden: true }).filter({ hasText: filed })).toContainText('Filed', { timeout: 15_000 });
  });
}

test('a paper that only begins to be read has no list read again, and one that is filed has', async ({ page }) => {
  const server = await onTheWay(page, { queued: true }, { queued: true });
  await page.evaluate(() => { window.filings = 0; addEventListener('archive:filed', () => { window.filings++; }); });
  await nextAsk(page, server, 2100);
  server.docs[0].queued = false;
  await nextAsk(page, server, 4100);
  await expect(tray(page)).toContainText('Reading 1 file, 1 waiting its turn');
  expect(await page.evaluate(() => window.filings)).toBe(0);
  server.docs[0].status = 'ready';
  await nextAsk(page, server, 4100);
  await expect.poll(() => page.evaluate(() => window.filings)).toBe(1);
});

test('papers are followed from the first one being read, though a duplicate went before it', async ({ page }) => {
  let posts = 0;
  let asked = false;
  await page.route((url) => /^\/api\/documents(\/9\d\d)?$/.test(url.pathname), (route) => {
    if (route.request().method() !== 'POST') {
      // The page under the upload asks for lists of its own.
      asked ||= route.request().url().endsWith('/902');
      return route.fulfill({ json: { id: 902, status: 'processing', step: 1 } });
    }
    posts++;
    // The third is never answered, so the sending does not end.
    if (posts === 3) return undefined;
    return route.fulfill({ json: { results: [posts === 1 ? { document_id: 901, duplicate: true } : { document_id: 902 }] } });
  });
  await page.goto('/#/trash');
  await expect(account(page)).toBeVisible();
  await page.evaluate(async () => (await window.appModule('upload.js')).uploadFiles([1, 2, 3].map((i) => new File(['x'], `paper-${i}.pdf`))));
  await expect.poll(() => asked).toBe(true);
});
