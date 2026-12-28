const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// These tests turn the made-up provider against the app, so this file gets a stand-in nothing else uses.
test.use({ standinFlags: ['-docs', '4'] });

test.afterEach(async ({ standin }) => {
  await standin.control('/ai', { mode: 'ok' });
});

const row = (page, name) => page.locator('.srow', { has: page.getByText(name, { exact: true }) });
const keyRow = (page, name) => page.locator('.srow', { has: page.locator('.with-mark', { hasText: name }) });

test('each step offers usable models and can try the chosen one', async ({ page, standin }) => {
  await page.goto('/#/settings/ai');
  const embed = page.getByRole('combobox', { name: 'Search by meaning: model' });
  await expect(embed.getByRole('option', { name: 'text-embedding-3-small' })).toBeAttached();
  await expect(embed.getByRole('option', { name: /ada-002/ })).toHaveCount(0);

  for (const step of ['Read scans', 'File documents', 'Search by meaning']) {
    await page.getByRole('button', { name: `Try it: ${step}` }).click();
    await expect(row(page, step).getByRole('status')).toHaveText('It works.');
  }
  await expect(page.getByText('Test and Try it each send one very small paid request.')).toBeVisible();
  await noSidewaysScroll(page);

  // An answer is about the model that was asked, and goes when another is chosen.
  await page.getByRole('combobox', { name: 'File documents: model' }).selectOption('gpt-4.1');
  await expect(row(page, 'File documents').getByRole('status')).toHaveText('');
  await standin.control('/ai', { mode: 'error400' });
  await page.getByRole('button', { name: 'Try it: File documents' }).click();
  await expect(row(page, 'File documents').getByRole('status')).toContainText('this request is refused on purpose');
});

test('a key has one status line, and search off says what to do with the saved key', async ({ page, standin, expectError }) => {
  await page.goto('/#/settings/ai');
  const key = keyRow(page, 'OpenAI');
  // The model lists are in before the provider starts refusing.
  await expect(page.getByRole('option', { name: 'text-embedding-3-small' })).toBeAttached();
  await standin.control('/ai', { mode: 'badkey' });
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(key.getByRole('status')).toContainText('refused the key');
  // A refused key cannot list models either.
  expectError(502, '/api/ai/models');
  await page.reload();
  await expect(key.getByRole('status')).toContainText('refused the key');

  await standin.control('/ai', { mode: 'ok' });
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(key.getByRole('status')).toHaveText('The key works.');
  await expect(key).not.toContainText('refused');

  await page.getByRole('combobox', { name: 'Search by meaning: provider' }).selectOption('');
  await expect(page.getByText('Choose OpenAI for it above to turn it on.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Try it: Search by meaning' })).toBeHidden();
});

test('the saved model shows, and can be tried, while the provider is still listing its models', async ({ page }) => {
  let answer;
  const hold = async () => {
    const held = new Promise((resolve) => { answer = resolve; });
    await page.unroute('**/api/ai/models?provider=*');
    await page.route('**/api/ai/models?provider=*', async (route) => { await held; await route.fallback(); });
  };
  await hold();
  await page.goto('/#/settings/ai');
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await expect(model.locator('option:checked')).toHaveText('gpt-5-mini');
  await expect(model).toBeEnabled();
  const tried = row(page, 'File documents').getByRole('status');
  await page.getByRole('button', { name: 'Try it: File documents' }).click();
  await expect(tried).toHaveText('It works.');
  // The list says nothing of the model that was tried, so the answer stays.
  answer();
  await expect(model.getByRole('option', { name: 'gpt-4.1' })).toBeAttached();
  await expect(model).toHaveValue('gpt-5-mini');
  await expect(tried).toHaveText('It works.');

  // Come back to, the page offers the last list while it asks again.
  await hold();
  await page.goto('/#/settings/mail');
  await expect(model).toHaveCount(0);
  await page.goto('/#/settings/ai');
  await expect(model.getByRole('option', { name: 'gpt-4.1' })).toBeAttached();
  await expect(model).toHaveValue('gpt-5-mini');
  answer();
});

test('a saved model shows by its name at once after a reload', async ({ page }) => {
  // The made-up provider names a model by its id, so this list names it otherwise.
  const list = { json: { models: [{ id: 'gpt-5-mini', name: 'GPT-5 mini', purposes: ['read', 'classify'] }] } };
  await page.route('**/api/ai/models?provider=*', (route) => route.fulfill(list));
  await page.goto('/#/settings/ai');
  const chosen = page.getByRole('combobox', { name: 'File documents: model' }).locator('option:checked');
  await expect(chosen).toHaveText('GPT-5 mini');

  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.unroute('**/api/ai/models?provider=*');
  await page.route('**/api/ai/models?provider=*', async (route) => { await held; await route.fulfill(list); });
  await page.reload();
  await expect(chosen).toHaveText('GPT-5 mini');
  answer();
});

// A response the page has had, and one more turn of its event loop to act on it.
async function actedOn(page, response) {
  await (await response).finished();
  await page.evaluate(() => new Promise((r) => setTimeout(r)));
}

test('a saved model keeps its name when the list cannot be fetched again', async ({ page, expectError }) => {
  await page.route('**/api/ai/models?provider=*', (route) => route.fulfill({ json: { models: [{ id: 'gpt-5-mini', name: 'GPT-5 mini', purposes: ['read', 'classify'] }] } }));
  await page.goto('/#/settings/ai');
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await expect(model.locator('option:checked')).toHaveText('GPT-5 mini');

  await page.unroute('**/api/ai/models?provider=*');
  await page.route('**/api/ai/models?provider=*', (route) => route.fulfill({ status: 502, json: { error: 'the provider is not answering' } }));
  expectError(502, '/api/ai/models');
  const failed = page.waitForResponse('**/api/ai/models?provider=*');
  await page.reload();
  await actedOn(page, failed);
  await expect(model.locator('option:checked')).toHaveText('GPT-5 mini');
  await expect(model).toBeEnabled();
});

const keptLists = (page) => page.evaluate(() => Object.keys(JSON.parse(localStorage.getItem('archive-models') || '{}')));

// The removal is answered here, so the stand-in keeps its key for the other tests.
async function removeOpenAIKey(page) {
  const settings = await (await page.request.get('/api/settings/ai')).json();
  await page.route('**/api/settings/ai', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: { ...settings, openai_key: { set: false } } }) : route.fallback()));
  await keyRow(page, 'OpenAI').getByRole('button', { name: 'Remove' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Remove' }).click();
  await expect(keyRow(page, 'OpenAI')).toContainText('No key saved');
}

test('removing a key forgets the models it listed', async ({ page }) => {
  await page.goto('/#/settings/ai');
  await expect.poll(() => keptLists(page)).toEqual(['openai']);
  await removeOpenAIKey(page);
  await expect.poll(() => keptLists(page)).toEqual([]);
});

test('a list that arrives after its key was removed is not kept', async ({ page }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/ai/models?provider=*', async (route) => { await held; await route.fallback(); });
  await page.goto('/#/settings/ai');
  await removeOpenAIKey(page);
  const late = page.waitForResponse('**/api/ai/models?provider=*');
  answer();
  await actedOn(page, late);
  expect(await keptLists(page)).toEqual([]);
});

test('a list that fails after its key was replaced does not hide the list of the new key', async ({ page, expectError }) => {
  // Each request for a list is answered only when the test says so, in the order they were made.
  const asked = [];
  await page.route('**/api/ai/models?provider=*', (route) => { asked.push(route); });
  await page.goto('/#/settings/ai');
  // The replacement and its test are answered here, so the stand-in keeps its key for the other tests.
  const settings = await (await page.request.get('/api/settings/ai')).json();
  await page.route('**/api/settings/ai', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: settings }) : route.fallback()));
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true, message: 'The key works.' } }));
  await keyRow(page, 'OpenAI').getByRole('button', { name: 'Replace' }).click();
  await page.getByRole('dialog').getByLabel('API key').fill('made-up');
  await page.getByRole('dialog').getByRole('button', { name: 'Save and test' }).click();
  await expect.poll(() => asked.length).toBe(2);

  expectError(502, '/api/ai/models');
  const failed = page.waitForResponse('**/api/ai/models?provider=*');
  await asked[0].fulfill({ status: 502, json: { error: 'the provider is not answering' } });
  await actedOn(page, failed);
  const listed = page.waitForResponse('**/api/ai/models?provider=*');
  await asked[1].fulfill({ json: { models: [{ id: 'gpt-5-mini', name: 'GPT-5 mini', purposes: ['read', 'classify'] }] } });
  await actedOn(page, listed);
  await expect(page.getByRole('combobox', { name: 'File documents: model' }).locator('option:checked')).toHaveText('GPT-5 mini');
});

test('a kept list is not offered for a provider whose key is gone', async ({ page }) => {
  // As left by a key removed from another browser.
  await page.addInitScript(() => localStorage.setItem('archive-models', JSON.stringify({ anthropic: [{ id: 'claude-kept', name: 'Claude kept', purposes: ['read', 'classify'] }] })));
  await page.route('**/api/settings/ai', async (route) => {
    const res = await route.fetch();
    const json = await res.json();
    await route.fulfill({ response: res, json: { ...json, anthropic_key: { set: false } } });
  });
  await page.goto('/#/settings/ai');
  await page.getByRole('combobox', { name: 'File documents: provider' }).selectOption('anthropic');
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await expect(model.getByRole('option')).toHaveText(['Add a key to choose a model']);
  await expect(model).toBeDisabled();
});

test('a newly chosen provider says its models are loading until they are listed', async ({ page }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/ai/models?provider=*', async (route) => { await held; await route.fallback(); });
  await page.goto('/#/settings/ai');
  const provider = page.getByRole('combobox', { name: 'File documents: provider' });
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await provider.selectOption('');
  await provider.selectOption('openai');
  await expect(model.getByRole('option')).toHaveText(['Loading models…']);
  await expect(model).toBeDisabled();
  answer();
  await expect(model).toBeEnabled();
  await expect(model).not.toHaveValue('');
});

test('a model list that arrives after the provider changed again is dropped', async ({ page }) => {
  // Each provider offers one model, and the lists are answered only when the test says so.
  const held = {};
  await page.route('**/api/ai/models?provider=*', (route) => {
    const provider = new URL(route.request().url()).searchParams.get('provider');
    held[provider] = () => route.fulfill({ json: { models: [{ id: `${provider}-only`, name: `${provider}-only`, purposes: ['read', 'classify'] }] } });
  });
  await page.route('**/api/settings/ai', async (route) => {
    const res = await route.fetch();
    const s = await res.json();
    await route.fulfill({ response: res, json: { ...s, anthropic_key: { set: true }, openai_key: { set: true }, read: { provider: '', model: '' }, classify: { provider: '', model: '' }, embed: { provider: '', model: '' } } });
  });
  await page.goto('/#/settings/ai');
  const provider = page.getByRole('combobox', { name: 'File documents: provider' });
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await provider.selectOption('anthropic');
  await provider.selectOption('openai');
  await expect.poll(() => Object.keys(held).sort().join()).toBe('anthropic,openai');
  await held.openai();
  await expect(model).toHaveValue('openai-only');
  const late = page.waitForResponse((r) => r.url().endsWith('provider=anthropic'));
  await held.anthropic();
  await (await late).finished();
  // One more turn of the page's event loop, for the answer to be acted on.
  await page.evaluate(() => new Promise((r) => setTimeout(r)));
  await expect(model).toHaveValue('openai-only');
  await expect(model.getByRole('option')).toHaveText(['openai-only']);
});

test('a key test says how many stopped documents were started again, counting those the save of the key started', async ({ page }) => {
  let after = { documents: 1 };
  await page.route('**/api/settings/ai', async (route) => {
    if (route.request().method() !== 'PUT') return route.fallback();
    const settings = await (await route.fetch({ method: 'GET', postData: '' })).json();
    return route.fulfill({ json: { ...settings, restarted: { documents: 2 } } });
  });
  await page.route('**/api/settings/ai/test', (route) => route.fulfill({ json: { ok: true, message: 'The key works.', restarted: after } }));
  await page.goto('/#/settings/ai');
  const key = keyRow(page, 'OpenAI');
  await key.getByRole('button', { name: 'Replace' }).click();
  await page.getByRole('dialog').getByLabel('API key').fill('made-up');
  await page.getByRole('dialog').getByRole('button', { name: 'Save and test' }).click();
  await expect(key.getByRole('status')).toHaveText('The key works. 3 documents started again.');

  after = {};
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(key.getByRole('status')).toHaveText('The key works. Waiting documents were started again.');
});

test('the warning at the top goes once a test shows the key works again', async ({ page, standin }) => {
  await page.goto('/#/settings/ai');
  const key = keyRow(page, 'OpenAI');
  await expect(page.getByRole('option', { name: 'text-embedding-3-small' })).toBeAttached();
  await standin.control('/ai', { mode: 'badkey' });
  await key.getByRole('button', { name: 'Test' }).click();
  const banner = page.locator('.health');
  await expect(banner).toContainText('refused the key');
  // A phone has no list of pages beside this one: there the overview's card says it.
  const phone = page.viewportSize().width < 700;
  const sidebar = page.getByRole('navigation', { name: 'Settings' }).getByRole('link', { name: 'AI providers' }).getByRole('img', { name: 'needs attention' });
  const card = page.locator('.overview').getByRole('link', { name: /AI providers/ });
  if (phone) {
    await page.goto('/#/settings/overview');
    await expect(card.getByRole('img', { name: 'Needs attention' })).toBeVisible();
  } else await expect(sidebar).toBeVisible();
  await standin.control('/ai', { mode: 'ok' });
  if (phone) await page.goto('/#/settings/ai');
  await key.getByRole('button', { name: 'Test' }).click();
  await expect(banner).toHaveCount(0);
  if (phone) {
    await page.goto('/#/settings/overview');
    await expect(card).toBeVisible();
    await expect(card.getByRole('img', { name: 'Needs attention' })).toHaveCount(0);
  } else await expect(sidebar).toHaveCount(0);
});

test('adding a first key speaks of no old one, and replacing one does', async ({ page }) => {
  await page.route('**/api/settings/ai', async (route) => {
    const res = await route.fetch();
    const json = await res.json();
    await route.fulfill({ response: res, json: { ...json, anthropic_key: { set: false } } });
  });
  await page.goto('/#/settings/ai');
  await keyRow(page, 'Anthropic').getByRole('button', { name: 'Add key' }).click();
  await expect(page.getByRole('dialog')).toContainText('never shown again');
  await expect(page.getByRole('dialog')).not.toContainText('old');
  await page.getByRole('dialog').getByRole('button', { name: 'Close' }).click();
  await keyRow(page, 'OpenAI').getByRole('button', { name: 'Replace' }).click();
  await expect(page.getByRole('dialog')).toContainText('old one stops working');
});

test('a save is done although who is signed in is never answered', async ({ page }) => {
  await page.goto('/#/settings/ai');
  const model = page.getByRole('combobox', { name: 'File documents: model' });
  await expect(model).toBeEnabled();
  await page.route('**/api/me', () => {});
  await page.route('**/api/settings/ai', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.continue()));
  await model.selectOption('gpt-4.1');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Recorded in the security log' })).toBeVisible();
  await expect(page.locator('.spage')).not.toHaveAttribute('inert');
});

// Saves give up after a minute by the test's clock; the browser's own time limit does not follow it.
async function testClock(page) {
  await page.clock.install();
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('signal timed out', 'TimeoutError')), ms);
      return c.signal;
    };
  });
}

// Never answers the saves to a path.
const unanswered = (page, path) => page.route(path, (route) => (route.request().method() === 'PUT' ? undefined : route.fallback()));

test('a key whose save got no answer may have been saved, and stays typed', async ({ page, expectError }) => {
  await testClock(page);
  expectError(0, '/api/settings/ai');
  await unanswered(page, '**/api/settings/ai');
  await page.goto('/#/settings/ai');
  await keyRow(page, 'OpenAI').getByRole('button', { name: 'Replace' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('API key').fill('made-up');
  const sent = page.waitForRequest((r) => r.method() === 'PUT');
  await dialog.getByRole('button', { name: 'Save and test' }).click();
  await sent;
  const read = page.waitForRequest((r) => r.method() === 'GET' && r.url().endsWith('/api/settings/ai'));
  await page.clock.runFor(61_000);
  await expect(dialog.getByRole('alert')).toContainText('may or may not have been saved');
  await expect(dialog.getByLabel('API key')).toHaveValue('made-up');
  await read;
});
