// The ways into the desk and the grown pile from elsewhere, and where each leads back to.
const { test, expect } = require('./support/fixtures');
const { newPDF, filed } = require('./support/documents');
const { bar, leaving, rows } = require('./support/pile');
const { answerFirstPages, signIn } = require('./support/session');
const { openQuestion, ready } = require('./support/helpers');

// Papers are added and settled, so each test has an Archive of its own.
test.use({ ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const grown = (page) => page.getByRole('dialog', { name: 'Papers that need you' });
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const at = (page, hash) => expect.poll(() => page.evaluate(() => location.hash)).toBe(hash);
const desk = (page) => page.getByRole('heading', { level: 1, name: 'Activity' });
const cross = (page) => button(grown(page), 'Close').click();
// The way into the pile from the note that asks on the Library.
const elsewise = (page) => button(page.locator('.l-note'), 'Something else…');
async function openFromNote(page) {
  await expect(elsewise(page)).toBeVisible();
  // A press this soon after a question appears is ignored.
  await ready(page);
  await elsewise(page).click();
}

// Papers the AI could not read, so that they wait for a look.
async function unread(page, standin, count) {
  const headers = { 'X-Archive': '1', Origin: standin.url };
  await standin.control('/ai', { mode: 'error400' });
  const ids = [];
  for (let i = 0; i < count; i++) {
    const added = await page.request.post('/api/documents', { headers, multipart: { files: newPDF(standin) } });
    const [{ document_id: id }] = (await added.json()).results;
    await filed(page, id);
    ids.push(id);
  }
  await standin.control('/ai', { mode: 'ok' });
  return ids;
}

// The same, waiting over a doubt, and the pile holds nothing else. Each is asked for its title unless ask is false.
async function asked(page, standin, count, { ask = true } = {}) {
  const ids = await unread(page, standin, count);
  const doubts = ask ? [{ field: 'title', why: 'The top is cut off', guess: null, others: [] }] : [];
  for (const id of ids) {
    await page.route(`**/api/documents/${id}/review`, (route) => route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts } }));
    // The document's own page words what waits by its cause.
    await page.route(`**/api/documents/${id}`, async (route) => {
      if (route.request().method() !== 'GET') return route.fallback();
      const response = await route.fetch();
      const doc = await response.json();
      await route.fulfill({ response, json: doc.status === 'needs' ? { ...doc, cause: 'doubt', can_retry: false } : doc });
    });
  }
  await rows(page, (docs) => docs.filter((d) => ids.includes(d.id)));
  return ids;
}

async function answer(page, title) {
  await expect(button(bar(page), 'Something else…')).toBeVisible();
  // A press this soon after a question appears is ignored.
  await ready(page);
  await button(bar(page), 'Something else…').click();
  await type(page, title);
}

async function type(page, title) {
  const field = bar(page).getByRole('textbox', { name: 'Title' });
  await field.fill(title);
  await ready(page);
  await field.press('Enter');
}

test('the Library’s question opens the pile, which Back and the last answer lead out of to the Library', async ({ page, standin }) => {
  await asked(page, standin, 2);
  await page.goto('/#/library');
  await openFromNote(page);
  await expect(grown(page)).toBeVisible();
  await page.goBack();
  await expect(grown(page)).toHaveCount(0);
  await at(page, '#/library');

  // Pressed on the note already, the box to type in is open.
  await openFromNote(page);
  await type(page, 'First');
  await expect(bar(page)).toContainText('1 left');
  await answer(page, 'Second');
  await at(page, '#/library');
  await expect(page.locator('.toasts')).toContainText('2 papers filed');
});

test('a document’s questions open the pile at it, and closing or answering leads back to the document', async ({ page, standin }) => {
  const [id] = await asked(page, standin, 1);
  await page.goto(`/#/doc/${id}`);
  const review = button(page, 'Review');
  const press = async () => {
    await openQuestion(page);
    await expect(review).toBeVisible();
    // A press this soon after the questions appear is ignored.
    await page.waitForTimeout(400);
    await review.click();
  };
  await press();
  await at(page, `#/review/${id}`);
  await cross(page);
  await at(page, `#/doc/${id}`);

  await press();
  await answer(page, 'Summer fair');
  await at(page, `#/doc/${id}`);
  await expect(page.locator('.toasts')).toContainText('1 paper filed');
});

test('a document’s notice of why it waits opens the pile at it, and leads back', async ({ page, standin }) => {
  const [id] = await asked(page, standin, 1, { ask: false });
  await page.goto(`/#/doc/${id}`);
  await openQuestion(page);
  await button(page, 'Review').click();
  await expect(grown(page)).toBeVisible();
  await at(page, `#/review/${id}`);
  await cross(page);
  await expect(grown(page)).toHaveCount(0);
  await at(page, `#/doc/${id}`);
});

test('a file just added opens the pile from the Library and from the tray, and each leads back', async ({ page, standin }) => {
  await standin.control('/ai', { mode: 'error400' });
  await page.goto('/#/library');
  const chooser = page.waitForEvent('filechooser');
  await page.getByRole('button', { name: /^(Upload|Add)$/ }).first().click();
  await (await chooser).setFiles(newPDF(standin));
  // The Library tells of the file itself: its message leads to the paper, whose question leads to the pile.
  await page.locator('.toasts').getByRole('button', { name: 'Look', exact: true }).click();
  await expect.poll(() => page.evaluate(() => location.hash)).toMatch(/^#\/library\?paper=\d+$/);
  const paper = await page.evaluate(() => location.hash);
  const id = paper.split('=')[1];
  const fill = button(page.locator('.l-note[data-at="view"]'), 'Fill it in');
  await expect(fill).toBeVisible();
  // A press this soon after a question appears is ignored.
  await ready(page);
  await fill.click();
  await at(page, `#/review/${id}`);
  await expect(grown(page)).toBeVisible();
  await cross(page);
  await at(page, paper);

  // Elsewhere the tray tells of it.
  await page.evaluate(() => { location.hash = '#/activity'; });
  await expect(desk(page)).toBeVisible();
  // The tray that is leaving can still stand beside the new one.
  await page.locator('.tray:not(.leaving)').getByRole('link', { name: /^Review / }).click();
  await at(page, `#/review/${id}`);
  await expect(grown(page)).toBeVisible();
  await page.goBack();
  await expect(grown(page)).toHaveCount(0);
  await at(page, '#/activity');
});

for (const [name, path] of [['the Library', () => '/library'], ['a document', (id) => `/doc/${id}`]]) {
  test(`opened from ${name}, nothing pressed while the pile asks about leaving answers it`, async ({ page, standin, isMobile }) => {
    const [id] = await asked(page, standin, 1);
    const from = `#${path(id)}`;
    await page.goto(`/${from}`);
    if (name === 'a document') {
      await openQuestion(page);
      await expect(button(page, 'Review')).toBeVisible();
      await page.waitForTimeout(400);
      await button(page, 'Review').click();
      await expect(button(bar(page), 'Something else…')).toBeVisible();
      await ready(page);
      await button(bar(page), 'Something else…').click();
    } else await openFromNote(page);
    const field = bar(page).getByRole('textbox', { name: 'Title' });
    await field.fill('Half typed');
    await cross(page);
    await expect(leaving(page)).toBeVisible();
    // Past the moment in which a second press is taken for the first one.
    await page.waitForTimeout(1100);
    await cross(page);
    // On a phone the grown pile is the whole screen, with nothing dim beside it to press.
    if (!isMobile) await page.locator('.dk-dim').click({ position: { x: 5, y: 300 } });
    await page.locator('.nav a[href="#/activity"]').first().evaluate((a) => a.click());
    await at(page, from);
    await expect(leaving(page)).toBeVisible();
    await expect(grown(page)).toBeVisible();
    await button(leaving(page), 'Keep editing').click();
    await expect.poll(() => page.evaluate(() => location.hash)).toMatch(/^#\/review/);
    await expect(grown(page)).toBeVisible();
    await expect(field).toHaveValue('Half typed');
    // Nothing pressed meanwhile waits to take effect: closing still leads back to where the pile was opened from.
    await field.fill('');
    await cross(page);
    await at(page, from);
  });
}

for (const [name, opener] of [['its round button', /^See .* larger$/], ['"1 left"', '1 left']]) {
  test(`the pile opened by keyboard from ${name} gives it the keyboard back, by Escape and by Back`, async ({ page, standin }) => {
    await asked(page, standin, 1, { ask: false });
    await page.goto('/#/activity');
    const from = page.getByRole('button', { name: opener });
    await expect(bar(page)).toBeVisible();
    for (const close of [() => page.keyboard.press('Escape'), () => page.goBack()]) {
      // Enter this soon after a question appears is ignored.
      await ready(page);
      await from.focus();
      await page.keyboard.press('Enter');
      await expect(grown(page)).toBeVisible();
      await close();
      await expect(grown(page)).toHaveCount(0);
      await expect(from).toBeFocused();
    }
  });
}

test('what a click opened gives the keyboard back to what was clicked', async ({ page, standin }) => {
  await asked(page, standin, 1, { ask: false });
  await page.goto('/#/activity');
  await expect(bar(page)).toBeVisible();
  for (const opener of [/^See .* larger$/, 'Everything lately']) {
    const from = page.getByRole('button', { name: opener });
    await from.click();
    await expect(page.getByRole('dialog')).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.getByRole('dialog')).toHaveCount(0);
    await expect(from).toBeFocused();
  }
});

test('a view opened by Forward does not take what was clicked before for what opened it', async ({ page, standin }) => {
  await asked(page, standin, 1, { ask: false });
  await page.goto('/#/activity');
  await expect(bar(page)).toBeVisible();
  const lately = page.getByRole('button', { name: 'Everything lately' });
  await lately.click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toHaveCount(0);
  const other = page.getByRole('button', { name: /^See .* larger$/ });
  await other.focus();
  await page.goForward();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(other).toBeFocused();
});

test('the pile opened by a link, closed by Escape, leaves the keyboard on no answer', async ({ page, standin }) => {
  await asked(page, standin, 1, { ask: false });
  await page.goto('/#/review');
  // The button is there once the question has been read.
  await expect(bar(page).locator('[data-main]')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(grown(page)).toHaveCount(0);
  await expect(page.getByRole('button', { name: /^See .* larger$/ })).toBeFocused();
});

test.describe('an old link opened signed out', () => {
  test.use({ user: null });

  const links = {
    Activity: async () => ['#/activity', async (page) => expect(desk(page)).toBeVisible()],
    'a held email': async (page, standin) => {
      const { session } = standin.info.alex;
      const cookie = { Cookie: `__Host-archive=${session}` };
      const { held } = await (await page.request.get('/api/activity', { headers: cookie })).json();
      return [`#/activity/${held[0].id}`, async () => expect(page.getByRole('dialog').getByText(held[0].subject).first()).toBeVisible()];
    },
    Review: async () => ['#/review', async (page) => expect(grown(page)).toBeVisible()],
    'Review at one document': async (page, standin) => {
      const cookie = { Cookie: `__Host-archive=${standin.info.alex.session}` };
      const { documents } = await (await page.request.get('/api/documents?status=needs', { headers: cookie })).json();
      // Not the one Review would open by itself.
      const { id } = documents.at(-1);
      return [`#/review/${id}`, async () => { await expect(grown(page)).toBeVisible(); await at(page, `#/review/${id}`); }];
    },
  };

  for (const [name, link] of Object.entries(links)) {
    test(`${name} opens after signing in, and closes to the desk`, async ({ page, standin, expectError }) => {
      await answerFirstPages(page);
      expectError(401, '/api/me');
      const [hash, shows] = await link(page, standin);
      await page.goto(`/${hash}`);
      await expect(page.getByRole('heading', { name: 'Sign in', exact: true })).toBeVisible();
      await page.getByRole('link', { name: 'Use email and password' }).click();
      await signIn(page, standin, 'alex');
      await shows(page);
      if (hash === '#/activity') return;
      await page.getByRole('dialog').getByRole('button', { name: 'Close', exact: true }).click();
      await at(page, '#/activity');
      await expect(desk(page)).toBeVisible();
    });
  }
});

test('Back from Activity, reached from the Library, returns to the Library', async ({ page }) => {
  await page.goto('/#/library');
  await page.locator('.nav a[href="#/activity"]').filter({ visible: true }).click();
  await expect(desk(page)).toBeVisible();
  await page.goBack();
  await at(page, '#/library');
});
