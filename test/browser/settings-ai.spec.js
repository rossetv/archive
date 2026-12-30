const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// These tests turn the made-up provider against the app, so this file gets a stand-in nothing else uses.
test.use({ standinFlags: ['-docs', '4'] });

test.afterEach(async ({ standin }) => {
  await standin.control('/ai', { mode: 'ok' });
});

const panel = (page) => page.getByRole('dialog', { name: 'AI', exact: true });
const menu = (page, job) => panel(page).getByRole('combobox', { name: job });
const chosen = (page, job) => menu(page, job).locator('option:checked');
const job = (page, step) => panel(page).locator(`[data-job="${step}"]`);
const key = (page, provider) => panel(page).locator(`[data-key="${provider}"]`);
const lists = '**/api/ai/models?provider=*';

const READS = 'Reads your scans';
const FILES = 'Files your documents';
const SEARCHES = 'Searches by meaning';

// Every call that changes something or costs money, as the page sends it.
function sent(page) {
  const all = [];
  page.on('request', (r) => {
    if (r.method() !== 'GET' && r.url().includes('/api/settings/ai')) all.push({ method: r.method(), path: new URL(r.url()).pathname, body: r.postDataJSON() });
  });
  return all;
}

// The settings as the test keeps them: nothing sent reaches the stand-in, whose keys the other tests use.
async function faked(page, change) {
  const state = await (await page.request.get('/api/settings/ai')).json();
  change(state);
  const puts = [];
  await page.route('**/api/settings/ai', (route) => {
    if (route.request().method() !== 'PUT') return route.fulfill({ json: state });
    const body = route.request().postDataJSON();
    puts.push(body);
    for (const p of ['anthropic', 'openai']) {
      const k = `${p}_key`;
      if (k in body) state[k] = body[k] === null ? { set: false } : { set: true, set_at: '2026-12-28T10:00:00Z' };
    }
    for (const step of ['read', 'classify', 'embed']) if (body[step]) state[step] = body[step];
    return route.fulfill({ json: state });
  });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true, message: 'The key works.' } }));
  return { state, puts };
}

const noKeys = (s) => {
  Object.assign(s, { anthropic_key: { set: false }, openai_key: { set: false } });
  for (const step of ['read', 'classify', 'embed']) s[step] = { provider: '', model: '' };
};

async function addKey(page, provider, label, text = 'sk-made-up') {
  await key(page, provider).getByRole('button', { name: `Add the ${label} key` }).click();
  await key(page, provider).getByLabel(`${label} key`, { exact: true }).fill(text);
  await key(page, provider).getByRole('button', { name: 'Save and test' }).click();
}

test('a choice of model is saved at once, and each job can be tried', async ({ page, standin }) => {
  const calls = sent(page);
  await page.goto('/#/settings/ai');
  // The list is in. The models chosen are named without it.
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  await expect(menu(page, SEARCHES).getByRole('option', { name: 'OpenAI · text-embedding-3-small' })).toBeAttached();
  await expect(menu(page, SEARCHES).getByRole('option', { name: /ada-002/ })).toHaveCount(0);
  await expect(panel(page)).toContainText('Test and Try it each send one very small paid request.');
  // Nothing is tried, tested or saved by looking.
  expect(calls).toEqual([]);
  await noSidewaysScroll(page);

  for (const [step, title] of [['read', READS], ['classify', FILES], ['embed', SEARCHES]]) {
    await panel(page).getByRole('button', { name: `Try it: ${title}` }).click();
    await expect(job(page, step).getByRole('status')).toHaveText('It works.');
  }

  await menu(page, FILES).selectOption('openai/gpt-4.1');
  await expect(panel(page).locator('.saved-mark.on:not(.busy)')).toHaveText('Saved');
  // An answer is about the model that was asked.
  await expect(job(page, 'classify').locator('.said')).toHaveText('');
  const put = calls.at(-1);
  expect(put.method).toBe('PUT');
  expect(put.body.version).toBeTruthy();
  expect(put.body.classify).toEqual({ provider: 'openai', model: 'gpt-4.1' });
  expect(put.body.read.model).toBe('gpt-5-mini');
  expect(put.body.embed.model).toBe('text-embedding-3-small');

  await standin.control('/ai', { mode: 'error400' });
  const tried = page.waitForResponse('**/api/settings/ai/try');
  await panel(page).getByRole('button', { name: `Try it: ${FILES}` }).click();
  expect((await (await tried).request().postDataJSON()).model).toBe('gpt-4.1');
  await expect(job(page, 'classify').getByRole('status')).toContainText('this request is refused on purpose');
  await standin.control('/ai', { mode: 'ok' });
  // Put back for the tests that follow, which share the stand-in.
  const back = page.waitForResponse((r) => r.request().method() === 'PUT');
  await menu(page, FILES).selectOption('openai/gpt-5-mini');
  await (await back).finished();
});

test('a reading asked for before a save does not put the old model back', async ({ page }) => {
  await page.goto('/#/settings/ai');
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  const old = await (await page.request.get('/api/settings/ai')).json();
  // The reading after a try is answered only once the choice made meanwhile is saved, with what stood before it.
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() === 'PUT') return route.fulfill({ json: { ...old, classify: route.request().postDataJSON().classify } });
    await held;
    return route.fulfill({ json: old });
  });
  const reading = page.waitForRequest((r) => r.method() === 'GET' && r.url().endsWith('/api/settings/ai'));
  await panel(page).getByRole('button', { name: `Try it: ${READS}` }).click();
  await reading;
  await menu(page, FILES).selectOption('openai/gpt-4.1');
  await expect(panel(page).locator('.saved-mark.on:not(.busy)')).toHaveText('Saved');
  const late = page.waitForResponse((r) => r.request().method() === 'GET' && r.url().endsWith('/api/settings/ai'));
  answer();
  await (await late).finished();
  // One more turn of the page's event loop, for the answer to be acted on.
  await page.evaluate(() => new Promise((r) => setTimeout(r)));
  await expect(menu(page, FILES)).toHaveValue('openai/gpt-4.1');
});

test('another model for search by meaning is asked about before anything is sent', async ({ page }) => {
  const calls = sent(page);
  await page.goto('/#/settings/ai');
  const large = 'openai/text-embedding-3-large';
  await menu(page, SEARCHES).selectOption(large);
  const question = panel(page).getByRole('group', { name: 'Use another model for search by meaning?' });
  await expect(question).toContainText('Every document is prepared again');
  await expect(question).toContainText('paid');
  await question.getByRole('button', { name: 'Keep it as it is' }).click();
  await expect(menu(page, SEARCHES)).toHaveValue('openai/text-embedding-3-small');
  expect(calls).toEqual([]);

  await menu(page, SEARCHES).selectOption(large);
  await question.getByRole('button', { name: 'Change it' }).click();
  await expect(panel(page).locator('.saved-mark.on:not(.busy)')).toHaveText('Saved');
  expect(calls.map((c) => c.body.embed.model)).toEqual(['text-embedding-3-large']);

  // Off costs nothing and is not asked about; on again does.
  await menu(page, SEARCHES).selectOption('');
  // Off is nothing to try.
  await expect(panel(page).getByRole('button', { name: `Try it: ${SEARCHES}` })).toBeHidden();
  await expect.poll(() => calls.length).toBe(2);
  expect(calls[1].body.embed).toEqual({ provider: '', model: '' });
  await menu(page, SEARCHES).selectOption('openai/text-embedding-3-small');
  await panel(page).getByRole('group', { name: 'Turn on search by meaning?' }).getByRole('button', { name: 'Turn it on' }).click();
  await expect.poll(() => calls.length).toBe(3);
  await expect(panel(page).getByRole('button', { name: `Try it: ${SEARCHES}` })).toBeVisible();
  await expect(menu(page, SEARCHES)).toHaveValue('openai/text-embedding-3-small');
});

test('a key the provider refuses cannot be saved, and stays typed', async ({ page }) => {
  const calls = sent(page);
  await page.goto('/#/settings/ai');
  await key(page, 'openai').getByRole('button', { name: 'Replace the OpenAI key' }).click();
  const field = key(page, 'openai').getByLabel('OpenAI key', { exact: true });
  await field.fill('sk-bad-made-up');
  await field.press('Enter');
  await expect(key(page, 'openai').getByRole('alert')).toContainText('Nothing is saved.');
  await expect(key(page, 'openai').getByRole('button', { name: 'Save anyway' })).toHaveCount(0);
  await expect(field).toHaveValue('sk-bad-made-up');
  expect(calls.map((c) => [c.method, c.path])).toEqual([['POST', '/api/settings/ai/test']]);

  // Leaving with it typed asks first.
  await page.keyboard.press('Escape');
  await expect(panel(page)).toContainText('Leave without saving?');
  await panel(page).getByRole('button', { name: 'Keep editing' }).click();
  await key(page, 'openai').getByRole('button', { name: 'Cancel' }).click();
  await expect(field).toHaveCount(0);
  await expect(key(page, 'openai')).toContainText('Key saved');
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
});

test('a key that could not be tried can be saved anyway, and is never shown again', async ({ page, standin }) => {
  const calls = sent(page);
  await page.goto('/#/settings/ai');
  await expect(chosen(page, FILES)).toHaveText('OpenAI · gpt-5-mini');
  // The list is in. The model chosen is named without it.
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  await standin.control('/ai', { mode: 'error500' });
  await key(page, 'openai').getByRole('button', { name: 'Replace the OpenAI key' }).click();
  await key(page, 'openai').getByLabel('OpenAI key', { exact: true }).fill('sk-made-up-other');
  await key(page, 'openai').getByRole('button', { name: 'Save and test' }).click();
  await expect(key(page, 'openai').getByRole('alert')).toContainText('Nothing is saved.');
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([]);
  await standin.control('/ai', { mode: 'ok' });
  await key(page, 'openai').getByRole('button', { name: 'Save anyway' }).click();
  await expect(key(page, 'openai').locator('.said')).toHaveText('Saved.');
  await expect(key(page, 'openai').locator('input')).toHaveCount(0);
  const put = calls.find((c) => c.method === 'PUT');
  expect(put.body.openai_key).toBe('sk-made-up-other');
  expect(put.body.classify).toBeUndefined();
  await page.reload();
  await expect(key(page, 'openai')).toContainText('Key saved');
  expect(await page.content()).not.toContain('sk-made-up-other');
});

async function save(page, standin, data) {
  const res = await page.request.put('/api/settings/ai', { headers: { 'X-Archive': '1', Origin: standin.url }, data });
  expect(res.ok()).toBe(true);
}

test('the saved model stands by its name while the list is held back and when it cannot be had', async ({ page, standin, expectError }) => {
  // A provider whose names are not its ids.
  const before = await (await page.request.get('/api/settings/ai')).json();
  const sonnet = { provider: 'anthropic', model: 'claude-sonnet-5' };
  await save(page, standin, { anthropic_key: 'sk-made-up' });
  await save(page, standin, { read: sonnet, classify: sonnet, embed: before.embed });
  await page.request.get('/api/ai/models?provider=anthropic');

  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(lists, async (route) => { await held; await route.fallback(); });
  // The panel is measured where it stands, not on its way there.
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/#/settings');
  await expect(page.locator('.t-ai')).toContainText('Working');
  await page.locator('.t-ai > .open').click();
  await expect(chosen(page, FILES)).toHaveText('Anthropic · Claude Sonnet 5');
  await expect(menu(page, FILES)).toBeEnabled();
  const stood = await menu(page, FILES).boundingBox();
  answer();
  await expect(menu(page, FILES).getByRole('option', { name: 'Anthropic · Claude Haiku 4.5' })).toBeAttached();
  await expect(chosen(page, FILES)).toHaveText('Anthropic · Claude Sonnet 5');
  expect(await menu(page, FILES).boundingBox()).toEqual(stood);

  await page.unroute(lists);
  await page.route(lists, (route) => route.fulfill({ status: 502, json: { error: 'the provider is not answering' } }));
  expectError(502, '/api/ai/models');
  expectError(502, '/api/ai/models');
  await page.reload();
  await expect(panel(page)).toContainText('Couldn’t refresh the model list.');
  await expect(chosen(page, FILES)).toHaveText('Anthropic · Claude Sonnet 5');
  await expect(menu(page, FILES).getByRole('option', { name: 'Anthropic · Claude Haiku 4.5' })).toBeAttached();

  await page.unroute(lists);
  await save(page, standin, { anthropic_key: null, read: before.read, classify: before.classify, embed: before.embed });
});

test('the menus are full from the last lists while the provider is asked again', async ({ page, expectError }) => {
  await page.goto('/#/settings/ai');
  const mini = menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' });
  await expect(mini).toBeAttached();
  const added = menu(page, FILES).getByRole('option', { name: 'OpenAI · made-up-later' });

  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  const later = { id: 'made-up-later', name: 'made-up-later', purposes: ['classify'] };
  const renamed = { id: 'gpt-5-mini', name: 'another name', purposes: ['read', 'classify'] };
  await page.route(lists, async (route) => { await held; await route.fulfill({ json: { models: [renamed, later] } }); });
  await page.reload();
  await expect(mini).toBeAttached();
  await expect(chosen(page, FILES)).toHaveText('OpenAI · gpt-5-mini');
  // A menu somebody is in is left as it is until they leave it.
  await menu(page, FILES).focus();
  const listed = page.waitForResponse(lists);
  answer();
  await expect(menu(page, READS).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toHaveCount(0);
  await (await listed).finished();
  await expect(added).toHaveCount(0);
  await menu(page, FILES).blur();
  await expect(added).toBeAttached();
  await expect(chosen(page, FILES)).toHaveText('OpenAI · gpt-5-mini');

  await page.unroute(lists);
  await page.route(lists, (route) => route.fulfill({ status: 502, json: { error: 'not answering' } }));
  expectError(502, '/api/ai/models');
  await page.reload();
  await expect(panel(page)).toContainText('Couldn’t refresh the model list.');
  await expect(added).toBeAttached();
});

test('a kept list whose key has gone is not used', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('archive-models', JSON.stringify({ anthropic: [{ id: 'claude-kept', name: 'Claude kept', purposes: ['read', 'classify'] }] })));
  await faked(page, (s) => { s.anthropic_key = { set: false }; });
  await page.goto('/#/settings/ai');
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  await expect(menu(page, FILES).getByRole('option', { name: /Claude kept/ })).toHaveCount(0);
});

for (const refused of [false, true]) {
  const title = refused ? 'a refusal of the first models is told when the panel has been closed' : 'a panel closed right after the first key still ends with both models chosen';
  test(title, async ({ page, expectError }) => {
    const { puts, state } = await faked(page, noKeys);
    let answer;
    const held = new Promise((resolve) => { answer = resolve; });
    await page.route(lists, async (route) => { await held; await route.fallback(); });
    if (refused) {
      expectError(400, '/api/settings/ai');
      await page.route('**/api/settings/ai', (route) => {
        const body = route.request().method() === 'PUT' && route.request().postDataJSON();
        return body && body.read ? route.fulfill({ status: 400, json: { error: 'that model is not allowed' } }) : route.fallback();
      });
    }
    await page.goto('/#/settings/ai');
    await addKey(page, 'openai', 'OpenAI');
    await expect(key(page, 'openai')).toContainText('Saved.');
    await page.keyboard.press('Escape');
    // Gone for good, and not only on its way back into the tile.
    await expect(page.locator('.spanel')).toHaveCount(0);
    answer();
    if (refused) {
      await expect(page.getByText('Not saved: AI. That model is not allowed').first()).toBeVisible();
      return;
    }
    await expect.poll(() => [state.read.provider, state.classify.provider]).toEqual(['openai', 'openai']);
    expect(puts).toHaveLength(2);
    await expect(page.locator('.t-ai')).toContainText('Working');
  });
}

test('a saved model nobody has named is waited for, and its id is never shown', async ({ page, expectError }) => {
  await faked(page, (s) => { s.classify = { provider: 'openai', model: 'made-up-model-7' }; });
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route(lists, async (route) => { await held; await route.fulfill({ status: 502, json: { error: 'not answering' } }); });
  await page.goto('/#/settings/ai');
  await expect(chosen(page, FILES)).toHaveText('Loading models…');
  await expect(panel(page)).not.toContainText('made-up-model-7');
  expectError(502, '/api/ai/models');
  answer();
  await expect(chosen(page, FILES)).toHaveText('Couldn’t list models: check the key');
  await expect(panel(page)).not.toContainText('made-up-model-7');
});

test('a first key chooses the models for reading and filing, and only offers search by meaning', async ({ page }) => {
  const { puts } = await faked(page, noKeys);
  await page.goto('/#/settings/ai');
  await expect(panel(page)).toContainText('Without a key nothing is read or filed.');
  await expect(job(page, 'read')).toContainText('Needs a key');
  await expect(job(page, 'embed')).toContainText('Off: match words only');
  await addKey(page, 'openai', 'OpenAI');

  const question = panel(page).getByRole('group', { name: 'Turn on search by meaning?' });
  await expect(question).toContainText('paid');
  expect(puts).toHaveLength(2);
  expect(puts[1].read.provider).toBe('openai');
  expect(puts[1].classify.model).toBeTruthy();
  expect(puts[1].embed.provider).toBe('');
  await question.getByRole('button', { name: 'Leave it off' }).click();
  await expect(chosen(page, SEARCHES)).toHaveText('Off: match words only');
  expect(puts).toHaveLength(2);
});

test('with a first key whose models cannot be listed, the person is left to choose', async ({ page, expectError }) => {
  const { puts } = await faked(page, noKeys);
  await page.route(lists, (route) => route.fulfill({ status: 502, json: { error: 'not answering' } }));
  await page.goto('/#/settings/ai');
  expectError(502, '/api/ai/models');
  await addKey(page, 'openai', 'OpenAI');
  await expect(chosen(page, READS)).toHaveText('Choose a model');
  await expect(panel(page)).toContainText('Couldn’t list models: check the key');
  expect(puts).toHaveLength(1);
});

test('removing a key asks first', async ({ page }) => {
  const { puts } = await faked(page, () => {});
  await page.goto('/#/settings/ai');
  const remove = key(page, 'openai').getByRole('button', { name: 'Remove the OpenAI key' });
  await remove.click();
  const question = panel(page).getByRole('group', { name: 'Remove the OpenAI key?' });
  await expect(question).toContainText('Steps that use it stop working');
  await question.getByRole('button', { name: 'Cancel' }).click();
  expect(puts).toEqual([]);
  await remove.click();
  await question.getByRole('button', { name: 'Remove' }).click();
  await expect(key(page, 'openai')).toContainText('No key');
  expect(puts.map((p) => p.openai_key)).toEqual([null]);
});

test('what a job was tried with is forgotten when its key is removed', async ({ page }) => {
  await faked(page, (s) => { s.read = { provider: 'openai', model: 'made-up', name: 'Made up' }; });
  await page.route('**/api/settings/ai/try', (route) => route.fulfill({ json: { ok: true, message: 'It works.' } }));
  await page.goto('/#/settings/ai');
  await panel(page).getByRole('button', { name: `Try it: ${READS}` }).click();
  await expect(job(page, 'read').getByRole('status')).toHaveText('It works.');
  await key(page, 'openai').getByRole('button', { name: 'Remove the OpenAI key' }).click();
  await panel(page).getByRole('group', { name: 'Remove the OpenAI key?' }).getByRole('button', { name: 'Remove' }).click();
  await expect(key(page, 'openai')).toContainText('No key');
  await expect(job(page, 'read').locator('.said')).toHaveText('');
});

test('a refused key stops the tile and the panel, and a test says what was started again', async ({ page, standin }) => {
  await page.goto('/#/settings/ai');
  // The list is in before the provider starts refusing. The models chosen are named without it.
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  await standin.control('/ai', { mode: 'badkey' });
  await key(page, 'openai').getByRole('button', { name: 'Test the OpenAI key' }).click();
  await expect(panel(page).locator('.trouble')).toContainText('OpenAI refused the key');
  await expect(page.locator('.t-ai')).toContainText('Stopped');
  await expect(page.locator('.t-ai')).toContainText('A key was refused');
  await panel(page).getByRole('button', { name: 'Replace the key' }).click();
  await expect(key(page, 'openai').getByLabel('OpenAI key', { exact: true })).toBeFocused();
  await key(page, 'openai').getByRole('button', { name: 'Cancel' }).click();

  await standin.control('/ai', { mode: 'ok' });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true, message: 'The key works.', restarted: { documents: 4 } } }));
  await key(page, 'openai').getByRole('button', { name: 'Test the OpenAI key' }).click();
  await expect(key(page, 'openai').locator('.said')).toHaveText('The key works. 4 documents started again.');
  await page.unroute('**/api/settings/ai/test');
  await key(page, 'openai').getByRole('button', { name: 'Test the OpenAI key' }).click();
  await expect(panel(page).locator('.trouble')).toHaveCount(0);
  await expect(page.locator('.t-ai')).toContainText('Working');
});

test('a rebuild of the search index shows how far it is', async ({ page }) => {
  await faked(page, (s) => { s.reindex = { running: true, percent: 42 }; });
  await page.goto('/#/settings/ai');
  await expect(panel(page)).toContainText('Rebuilding the search index: 42%. Searching for words keeps working.');
});

test('a first key says before the press what it starts, and no later key does', async ({ page }) => {
  await faked(page, noKeys);
  await page.goto('/#/settings/ai');
  const line = (provider) => key(page, provider).getByText('Archive then chooses a model for reading and one for filing');
  await key(page, 'openai').getByRole('button', { name: 'Add the OpenAI key' }).click();
  await expect(line('openai')).toBeVisible();
  await key(page, 'openai').getByLabel('OpenAI key', { exact: true }).fill('sk-made-up');
  await key(page, 'openai').getByRole('button', { name: 'Save and test' }).click();
  await panel(page).getByRole('button', { name: 'Leave it off' }).click();

  await key(page, 'openai').getByRole('button', { name: 'Replace the OpenAI key' }).click();
  await expect(key(page, 'openai').getByLabel('OpenAI key', { exact: true })).toBeVisible();
  await expect(line('openai')).toBeHidden();
  await key(page, 'anthropic').getByRole('button', { name: 'Add the Anthropic key' }).click();
  await expect(key(page, 'anthropic').getByLabel('Anthropic key', { exact: true })).toBeVisible();
  await expect(line('anthropic')).toBeHidden();
});

test('a panel filled anew leaves no older round of asking how far the rebuild is', async ({ page, expectError }) => {
  const state = await (await page.request.get('/api/settings/ai')).json();
  state.reindex = { running: true, percent: 42 };
  let asked = 0;
  let gate;
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() === 'PUT') return route.fulfill({ status: 409, json: { error: 'changed meanwhile', stale: true } });
    asked += 1;
    await gate;
    return route.fulfill({ json: state });
  });
  await page.clock.install();
  await page.goto('/#/settings/ai');
  await expect(panel(page)).toContainText('42%');
  await expect(menu(page, FILES).getByRole('option', { name: 'OpenAI · gpt-4.1' })).toBeAttached();
  await page.clock.pauseAt(Date.now() + 1000);
  // Time for the page to act on what it was answered.
  const settled = () => page.waitForTimeout(200);

  let answer;
  gate = new Promise((resolve) => { answer = resolve; });
  const before = asked;
  await page.clock.runFor(5000);
  await expect.poll(() => asked).toBe(before + 1);
  expectError(409, '/api/settings/ai');
  await menu(page, FILES).selectOption('openai/gpt-4.1');
  // The panel is filled anew while that answer is still on its way, and is done two seconds after it came.
  let drawn;
  const held = new Promise((resolve) => { drawn = resolve; });
  await page.route('**/api/health', async (route) => { await held; await route.fallback(); });
  await panel(page).getByRole('button', { name: 'Reload' }).click();
  answer();
  await settled();
  await page.clock.runFor(2000);
  drawn();
  await settled();

  const from = asked;
  for (let second = 0; second < 12; second += 1) {
    await page.clock.runFor(1000);
    await page.waitForTimeout(50);
  }
  // One round asks twice in twelve seconds, and two would ask four times.
  expect(asked - from).toBeGreaterThan(0);
  expect(asked - from).toBeLessThanOrEqual(2);
});

test('a model saved only on trying again is the one Try it tries', async ({ page, expectError }) => {
  await faked(page, () => {});
  expectError(0, '/api/settings/ai');
  let lost = false;
  await page.route('**/api/settings/ai', (route) => {
    if (route.request().method() !== 'PUT' || lost) return route.fallback();
    lost = true;
    return route.abort();
  });
  const tried = [];
  await page.route('**/api/settings/ai/try', (route) => {
    tried.push(route.request().postDataJSON());
    return route.fulfill({ json: { ok: true, message: 'It works.' } });
  });
  await page.goto('/#/settings/ai');
  await menu(page, FILES).selectOption('openai/gpt-4.1');
  await panel(page).getByRole('button', { name: 'Try again' }).click();
  await expect(panel(page).locator('.saved-mark.on:not(.busy)')).toHaveText('Saved');
  await panel(page).getByRole('button', { name: `Try it: ${FILES}` }).click();
  await expect.poll(() => tried.map((t) => t.model)).toEqual(['gpt-4.1']);
});

test('a spend limit reached is told on the tile and in the panel', async ({ page }) => {
  const summary = 'Anthropic has reached a spend limit you set; raise or remove it at Anthropic, then press Test in Settings, AI.';
  await page.route('**/api/health', (route) => route.fulfill({ json: { parts: [{ key: 'ai', title: 'AI', state: 'bad', summary, link: '#/settings/ai' }], todo: [] } }));
  await page.goto('/#/settings');
  await expect(page.getByText('Spend limit reached', { exact: true })).toBeVisible();
  await page.goto('/#/settings/ai');
  await expect(panel(page)).toContainText('Documents wait until you press Test.');
});
