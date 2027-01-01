const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, settled } = require('./support/helpers');

// Five ready-made details on, with Account, Team and Club: eight in all.
test.use({ standinFlags: ['-attributes', 'settings', '-model', 'gpt-6-luna'] });
test.describe.configure({ mode: 'parallel' });

const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
const row = (page, name) => page.locator('.index-card > div', { has: page.getByRole('button', { name: `Open ${name}`, exact: true }) });
const note = (page, name) => page.getByRole('button', { name: `Fill in the ${name}`, exact: true });
const own = (page) => page.getByRole('button', { name: 'Something of your own' });
// The offer's own press: the boxes that add a detail are called "Fill in the …" too.
const offeredFill = (page, name) => page.getByRole('group', { name: `${name} is on for new documents` }).getByRole('button', { name: 'Fill in', exact: true });
const posts = (page) => {
  const sent = [];
  // A check of the rule is paid for, so it counts as sent too.
  page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname.startsWith('/api/attributes')) sent.push([new URL(r.url()).pathname, r.postDataJSON()]); });
  return sent;
};
const listed = async (page) => (await (await page.request.get('/api/attributes')).json()).attributes;

async function open(page) {
  await page.goto('/#/settings/attributes');
  await expect(row(page, 'Sender')).toBeVisible();
}

// Changes what the list answers, for this page only.
const listing = (page, change) => page.route('**/api/attributes', async (route) => {
  if (route.request().method() !== 'GET') return route.fallback();
  const reply = await route.fetch();
  const body = await reply.json();
  change(body);
  await route.fulfill({ response: reply, json: body });
});

test('each detail that is on has the example the server gave, and those off stand below', async ({ page }) => {
  await page.route('**/api/attributes/examples', (route) => route.fulfill({ json: { examples: { sender: { key: 'sender', kind: 'one', refs: [{ id: 1, name: 'Acme Energy' }] } } } }));
  await listing(page, (body) => {
    body.attributes.find((a) => a.name === 'Sender').advice = { verdict: 'improve', reason: 'Words.' };
    body.attributes.find((a) => a.name === 'People').advice = { verdict: 'broken', kept: true, reason: 'Words.' };
  });
  await open(page);
  await expect(row(page, 'Sender')).toContainText('Acme Energy');
  await expect(row(page, 'Sender')).toContainText('Could be clearer');
  await expect(row(page, 'People')).not.toContainText(/Could be clearer|Can’t work/);
  await expect(row(page, 'Type')).toContainText('None yet');
  await expect(note(page, 'Due')).toBeVisible();
  await expect(row(page, 'Due')).toHaveCount(0);
  await noSidewaysScroll(page);
});

test('the list does not wait for the examples, says nothing of them until they come, and stays put', async ({ page }) => {
  let come;
  const held = new Promise((resolve) => { come = resolve; });
  await page.route('**/api/attributes/examples', async (route) => {
    await held;
    await route.fulfill({ json: { examples: { type: { key: 'type', kind: 'one', refs: [{ id: 1, name: 'Bill' }] } } } });
  });
  await open(page);
  await expect(panel(page).getByText('None yet')).toHaveCount(0);
  // The panel has grown to its place.
  await settled(page);
  const before = await row(page, 'Club').boundingBox();
  come();
  await expect(row(page, 'Type')).toContainText('Bill');
  expect(await row(page, 'Club').boundingBox()).toEqual(before);
});

test('with twelve on, nothing further is turned on or made', async ({ page }) => {
  await listing(page, (body) => { body.on = 12; });
  await open(page);
  await expect(note(page, 'Due')).toBeDisabled();
  await expect(own(page)).toBeDisabled();
  await expect(panel(page)).toContainText('Turn one off to add another.');
});

test('a deleted ready-made one is put back', async ({ page }) => {
  await listing(page, (body) => { body.put_back = [{ builtin: 'due', name: 'Due' }]; });
  let sent;
  await page.route('**/api/attributes/put-back', async (route) => {
    sent = route.request().postDataJSON();
    await route.fulfill({ json: { key: 'due', builtin: 'due', name: 'Due', on: true } });
  });
  await open(page);
  await page.getByRole('button', { name: 'Put back Due' }).click();
  await expect.poll(() => sent).toEqual({ builtin: 'due' });
  await expect(offeredFill(page, 'Due')).toBeVisible();
});

test.describe('changing what is noted', () => {
  test.use({ ownStandin: true });

  test('a detail is turned on by one press, and the filed documents are only offered', async ({ page }) => {
    const starts = [];
    page.on('request', (r) => { if (new URL(r.url()).pathname === '/api/reprocess' && r.method() === 'POST') starts.push(r); });
    await open(page);
    await note(page, 'Due').click();
    await expect(row(page, 'Due')).toBeVisible();
    await expect(page.getByRole('group', { name: 'Due is on for new documents' })).toBeInViewport({ ratio: 0.99 });
    expect((await listed(page)).find((a) => a.name === 'Due').on).toBe(true);
    expect(starts).toEqual([]);
  });

  test('what goes through filed documents stays in sight over a detail’s page, and stands on its own page once', async ({ page, standin }) => {
    await open(page);
    const { key } = (await listed(page)).find((x) => x.name === 'Team');
    await standin.control('/ai', { batch: 'hold' });
    await page.evaluate(async (subjects) => {
      const { api } = await window.appModule('api.js');
      const { agreed } = await api.post('/api/reprocess/estimate', { subjects });
      await api.post('/api/reprocess', { subjects, agreed });
    }, [{ key, way: 'fill' }]);
    await page.reload();
    const stop = panel(page).getByRole('button', { name: 'Stop' });
    const inBand = panel(page).locator('.filed-box').getByRole('button', { name: 'Stop' });
    await expect(inBand).toBeVisible();
    await expect(stop).toHaveCount(1);

    await page.getByRole('button', { name: 'Open Club' }).click();
    await expect(page.getByRole('textbox', { name: 'Name of the detail' })).toHaveValue('Club');
    await expect(inBand).toBeInViewport({ ratio: 0.99 });
    await page.getByRole('button', { name: 'All details' }).click();

    await page.getByRole('button', { name: 'Open Team' }).click();
    await expect(page.getByRole('textbox', { name: 'Name of the detail' })).toHaveValue('Team');
    await expect(inBand).toHaveCount(0);
    await expect(stop).toHaveCount(1);
    await expect(stop).toBeVisible();
    await page.getByRole('button', { name: 'All details' }).click();
    await expect(inBand).toBeVisible();
    await expect(stop).toHaveCount(1);
  });

  test('a detail’s page reached by a reload never draws its run a second time above itself', async ({ page, standin }) => {
    await open(page);
    const { key } = (await listed(page)).find((x) => x.name === 'Team');
    await standin.control('/ai', { batch: 'hold' });
    await page.evaluate(async (subjects) => {
      const { api } = await window.appModule('api.js');
      const { agreed } = await api.post('/api/reprocess/estimate', { subjects });
      await api.post('/api/reprocess', { subjects, agreed });
    }, [{ key, way: 'fill' }]);
    await page.goto('about:blank');
    await page.addInitScript(() => {
      new MutationObserver(() => { if (document.querySelector('.filed-box [data-run]')) window.drawnTwice = true; })
        .observe(document, { childList: true, subtree: true });
    });
    // The page is turned to only once the runs have been read.
    const read = page.waitForResponse((r) => new URL(r.url()).pathname === '/api/reprocess');
    await page.route('**/api/attributes', async (route) => { await read; return route.fallback(); });
    await page.goto(`/#/settings/attributes/${key}`);
    await expect(page.getByRole('textbox', { name: 'Name of the detail' })).toHaveValue('Team');
    await expect(panel(page).getByRole('button', { name: 'Stop' })).toHaveCount(1);
    expect(await page.evaluate(() => window.drawnTwice)).toBeFalsy();
    await panel(page).getByRole('button', { name: 'Stop' }).click();
  });

  test('something of your own is not sent under a name of Archive’s or a taken one, and is added under another', async ({ page }) => {
    const sent = posts(page);
    await open(page);
    await own(page).click();
    const name = page.getByRole('textbox', { name: 'What is it called?' });
    const rule = page.getByRole('textbox', { name: 'What should Archive look for?' });
    const add = page.getByRole('button', { name: 'Add it' });
    await name.pressSequentially('n'.repeat(45));
    await expect(name).toHaveValue('n'.repeat(40));
    await rule.fill('The voyage.');
    for (const [typed, said] of [['title', 'one of Archive’s own'], ['team', 'a detail with that name already']]) {
      await name.fill(typed);
      await add.click();
      await expect(panel(page).getByRole('alert')).toContainText(said);
    }
    expect(sent).toEqual([]);
    await name.fill('Voyage');
    await add.click();
    await expect(row(page, 'Voyage')).toBeVisible();
    expect(sent.filter(([path]) => path === '/api/attributes')).toEqual([['/api/attributes', { name: 'Voyage', kind: 'text', rule: 'The voyage.' }]]);
    // The filed documents are offered, with what it would cost.
    const offered = page.getByRole('group', { name: 'Voyage is on for new documents' });
    await expect(offered).toContainText(/Fill in the \d+ filed ones too\?.*\$\d/);
    await expect(offered.getByRole('button', { name: 'Fill in' })).toBeEnabled();
    await expect(offered).toBeInViewport({ ratio: 0.99 });
  });
});

// Something of the household's own, whose rule the AI checks before it is added.
test.describe('a new detail’s rule', () => {
  test.use({ ownStandin: true });

  const add = (page) => page.getByRole('button', { name: 'Add it' });
  const rule = (page) => page.getByRole('textbox', { name: 'What should Archive look for?' });
  const added = (page) => {
    const sent = [];
    page.on('request', (r) => { if (r.method() === 'POST' && new URL(r.url()).pathname === '/api/attributes') sent.push(r.postDataJSON().rule); });
    return sent;
  };
  async function typed(page, words) {
    await open(page);
    await own(page).click();
    await page.getByRole('textbox', { name: 'What is it called?' }).fill('League');
    await rule(page).fill(words);
  }

  test('one that can’t work is shown before anything is added, and keeping the words adds it once', async ({ page }) => {
    const sent = added(page);
    await typed(page, 'Its place in the league.');
    await add(page).click();
    await expect(panel(page)).toContainText('it can’t look up a league table');
    expect(sent).toEqual([]);
    // Other words, so what was said of these no longer holds.
    await rule(page).fill('Its place in the league table.');
    await expect(panel(page)).not.toContainText('it can’t look up a league table');
    await add(page).click();
    await page.getByRole('button', { name: 'Keep mine' }).click();
    await expect(row(page, 'League')).toBeVisible();
    expect(sent).toEqual(['Its place in the league table.']);
  });

  test('the suggestion is put in the field, and added only by the button, without a second check', async ({ page }) => {
    const sent = added(page);
    let checks = 0;
    page.on('request', (r) => { if (r.url().endsWith('/api/attributes/check')) checks += 1; });
    await typed(page, 'Its place in the league.');
    await add(page).click();
    await page.getByRole('button', { name: 'Use this rule' }).click();
    await expect(rule(page)).toHaveValue('The team the document is about, by its short everyday name.');
    expect(sent).toEqual([]);
    await add(page).dblclick();
    await expect(row(page, 'League')).toBeVisible();
    expect(sent).toEqual(['The team the document is about, by its short everyday name.']);
    expect(checks).toBe(1);
  });

  test('a check that does not answer is passed by, and leaving while it runs adds nothing', async ({ page }) => {
    const sent = added(page);
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    // The first answer comes after the page is left, and the second never does.
    await page.route('**/api/attributes/check', async (route) => {
      if (route.request().postDataJSON().rule !== 'The voyage.') return;
      await held;
      await route.fulfill({ json: { text: 'The voyage.', verdict: 'works' } });
    });
    await typed(page, 'The voyage.');
    await add(page).click();
    await page.getByRole('button', { name: 'All details' }).click();
    await page.getByRole('button', { name: 'Leave', exact: true }).click();
    await expect(own(page)).toBeVisible();
    const answered = page.waitForResponse('**/api/attributes/check');
    release();
    await answered;
    await own(page).click();
    await page.getByRole('textbox', { name: 'What is it called?' }).fill('Voyage');
    await rule(page).fill('The voyage it is about.');
    await add(page).click();
    await page.getByRole('button', { name: 'Add without checking' }).click();
    await expect(row(page, 'Voyage')).toBeVisible();
    expect(sent).toEqual(['The voyage it is about.']);
  });

  test('a name corrected while the rule is checked is the one it is added under', async ({ page }) => {
    const sent = posts(page);
    await page.route('**/api/attributes/check', () => {});
    await typed(page, 'The voyage.');
    await add(page).click();
    await expect(page.getByRole('button', { name: 'Add without checking' })).toBeVisible();
    await page.getByRole('textbox', { name: 'What is it called?' }).selectText();
    await page.keyboard.type('Regatta');
    await page.getByRole('button', { name: 'Add without checking' }).click();
    await expect(row(page, 'Regatta')).toBeVisible();
    expect(sent.filter(([path]) => path === '/api/attributes')).toEqual([['/api/attributes', { name: 'Regatta', kind: 'text', rule: 'The voyage.' }]]);
  });

  test('a name changed to one already there while the rule is checked is told of, and nothing is added', async ({ page }) => {
    const sent = added(page);
    await page.route('**/api/attributes/check', () => {});
    await typed(page, 'The voyage.');
    await add(page).click();
    await page.getByRole('textbox', { name: 'What is it called?' }).fill('Team');
    await page.getByRole('button', { name: 'Add without checking' }).click();
    await expect(panel(page).getByRole('alert')).toContainText('There is a detail with that name already.');
    expect(sent).toEqual([]);
  });

  test('with no working AI it is added all the same', async ({ page, expectError }) => {
    await typed(page, 'The voyage.');
    await page.evaluate(async () => (await window.appModule('api.js')).api.put('/api/settings/ai', { openai_key: null }));
    expectError(409, '/api/attributes/check');
    await add(page).click();
    await expect(row(page, 'League')).toBeVisible();
  });
});

// On a detail's own page, where much is saved as it is pressed.
test.describe('a detail’s page on a slow line', () => {
  test.use({ ownStandin: true });

  const stored = async (page, name) => (await listed(page)).find((a) => a.name === name);
  async function openDetail(page, name) {
    await open(page);
    const { key } = await stored(page, name);
    await page.goto(`/#/settings/attributes/${key}`);
    await expect(page.getByRole('textbox', { name: 'Name of the detail' })).toHaveValue(name);
    return key;
  }
  // Holds every save of a detail until it is let go, in the order they were sent.
  async function holding(page) {
    const waiting = [];
    await page.route('**/api/attributes/*', async (route) => {
      if (route.request().method() !== 'PATCH') return route.fallback();
      await new Promise((release) => { waiting.push(release); });
      return route.fallback();
    });
    return waiting;
  }

  test('folders ticked one after another all stay ticked, and are all saved', async ({ page }) => {
    await openDetail(page, 'Team');
    const waiting = await holding(page);
    const folder = (name) => page.getByRole('button', { name, exact: true });
    await folder('Car').click();
    await folder('Household').click();
    await expect.poll(() => waiting.length).toBe(1);
    waiting[0]();
    // The first is answered, and the second is on its way.
    await expect.poll(() => waiting.length).toBe(2);
    await expect(folder('Household')).toHaveAttribute('aria-pressed', 'true');
    await folder('Medical').click();
    waiting[1]();
    await expect.poll(() => waiting.length).toBe(3);
    waiting[2]();
    await expect.poll(async () => (await stored(page, 'Team')).collections.length).toBe(4);
    for (const name of ['Car', 'Household', 'Medical', 'Sam’s school']) await expect(folder(name)).toHaveAttribute('aria-pressed', 'true');
  });

  test('a switch pressed again is not put back by the first answer', async ({ page }) => {
    await openDetail(page, 'Team');
    const waiting = await holding(page);
    const used = page.getByRole('switch', { name: 'Note the Team' });
    await used.click();
    await used.click();
    await expect.poll(() => waiting.length).toBe(1);
    waiting[0]();
    await expect.poll(() => waiting.length).toBe(2);
    await expect(used).toHaveAttribute('aria-checked', 'true');
    waiting[1]();
    await expect.poll(async () => (await stored(page, 'Team')).on).toBe(true);
  });

  test('a detail deleted after its name and rule were edited goes without a word of somebody else’s change', async ({ page }) => {
    const key = await openDetail(page, 'Club');
    const waiting = await holding(page);
    await page.getByRole('textbox', { name: 'Name of the detail' }).fill('Society');
    await page.getByRole('textbox', { name: 'Name of the detail' }).press('Enter');
    await expect.poll(() => waiting.length).toBe(1);
    // Pressed while the name is on its way, it counts once that has been saved.
    await page.getByRole('textbox', { name: 'What to write here' }).fill('The society it comes from.');
    await page.getByRole('textbox', { name: 'What to write here' }).press('Enter');
    waiting[0]();
    await expect.poll(() => waiting.length).toBe(2);
    waiting[1]();
    await expect.poll(async () => (await stored(page, 'Society'))?.rule).toBe('The society it comes from.');
    const after = [];
    page.on('request', (r) => { if (r.method() === 'PATCH' && r.url().includes(key)) after.push(r.postDataJSON()); });
    await page.getByRole('button', { name: 'Delete', exact: true }).click();
    await page.getByRole('button', { name: 'Delete Society' }).click();
    await expect(row(page, 'Sender')).toBeVisible();
    await expect(panel(page)).not.toContainText('Someone else changed this');
    expect(after).toEqual([]);
    expect((await listed(page)).map((a) => a.key)).not.toContain(key);
  });

  test('Enter during a save takes what was typed by then, and not what is typed after it', async ({ page }) => {
    await openDetail(page, 'Club');
    const waiting = await holding(page);
    const [name, rule] = ['Name of the detail', 'What to write here'].map((label) => page.getByRole('textbox', { name: label }));
    await name.fill('Society');
    await name.press('Enter');
    await expect.poll(() => waiting.length).toBe(1);
    await rule.fill('A brand new rule.');
    await rule.press('Enter');
    await rule.pressSequentially(' And half a sent');
    waiting[0]();
    await expect.poll(() => waiting.length).toBe(2);
    waiting[1]();
    await expect.poll(async () => (await stored(page, 'Society'))?.rule).toBe('A brand new rule.');
    await expect(rule).toHaveValue('A brand new rule. And half a sent');
  });

  test('a number typed for an account and not added is asked about before the panel closes', async ({ page }) => {
    await openDetail(page, 'Account');
    await page.locator('.names button').first().click();
    await page.getByRole('button', { name: 'Add a number' }).click();
    await page.getByRole('textbox', { name: 'ID' }).fill('9999 0000');
    await panel(page).getByRole('button', { name: 'Close', exact: true }).click();
    await expect(panel(page)).toContainText('Leave without saving?');
    await page.getByRole('button', { name: 'Keep editing' }).click();
    await expect(page.getByRole('textbox', { name: 'ID' })).toHaveValue('9999 0000');

    // Nor is it dropped when the row is drawn anew, as after its name is changed.
    const going = new Set();
    page.on('request', (r) => going.add(r));
    for (const done of ['requestfinished', 'requestfailed']) page.on(done, (r) => going.delete(r));
    await page.getByRole('textbox', { name: 'Name', exact: true }).fill('Our supplier');
    await page.getByRole('textbox', { name: 'Name', exact: true }).press('Enter');
    await expect(page.locator('.saved-mark.on:not(.busy)')).toBeVisible();
    await expect.poll(() => going.size).toBe(0);
    await expect(page.getByRole('textbox', { name: 'ID' })).toHaveValue('9999 0000');
  });

  test('a name that is refused is asked about when the panel is left before its field', async ({ page, expectError }) => {
    await openDetail(page, 'Sender');
    const [first, other] = (await (await page.request.get('/api/taxonomy/sender')).json()).values;
    await page.locator('.names button').first().click();
    const field = page.getByRole('textbox', { name: 'Name', exact: true });
    await field.fill(other.name);
    expectError(409, `/api/taxonomy/sender/${first.id}/rename`);
    await page.keyboard.press('Escape');
    await expect(panel(page)).toContainText('Leave without saving?');
    await page.getByRole('button', { name: 'Keep editing' }).click();
    await expect(field).toHaveValue(other.name);
  });

  test('a name typed back while the one before is on its way is the one that stands', async ({ page }) => {
    await openDetail(page, 'Sender');
    let release;
    const held = new Promise((resolve) => { release = resolve; });
    await page.route('**/rename', async (route) => { await held; return route.fallback(); });
    const [first] = (await (await page.request.get('/api/taxonomy/sender')).json()).values;
    await page.locator('.names button').first().click();
    const field = page.getByRole('textbox', { name: 'Name', exact: true });
    let sent = 0;
    page.on('response', (r) => { if (r.url().endsWith('/rename')) sent += 1; });
    await field.fill('Another Company');
    await field.press('Enter');
    await field.fill(first.name);
    await field.press('Enter');
    release();
    await expect.poll(() => sent).toBe(2);
    await expect.poll(async () => (await (await page.request.get('/api/taxonomy/sender')).json()).values.find((v) => v.id === first.id).name).toBe(first.name);
  });

  test('a save that got through only by Try again is shown, on the card and on the page', async ({ page, expectError }) => {
    await open(page);
    // The first save of each gets no answer.
    const lost = new Set();
    await page.route('**/api/attributes/*', async (route) => {
      const { pathname } = new URL(route.request().url());
      if (route.request().method() !== 'PATCH' || lost.has(pathname)) return route.fallback();
      lost.add(pathname);
      return route.abort();
    });
    expectError(0, '/api/attributes/due');
    await note(page, 'Due').click();
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect(row(page, 'Due')).toBeVisible();
    await expect(offeredFill(page, 'Due')).toBeVisible();

    const { key } = await stored(page, 'Team');
    expectError(0, `/api/attributes/${key}`);
    await page.getByRole('button', { name: 'Open Team' }).click();
    await page.getByRole('button', { name: 'Ask me' }).click();
    await page.getByRole('button', { name: 'Try again' }).click();
    await expect.poll(async () => (await stored(page, 'Team')).unsure).toBe('ask');
    await expect(page.getByRole('button', { name: 'Ask me' })).toHaveAttribute('aria-pressed', 'true');
  });
});
