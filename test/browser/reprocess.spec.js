const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, SOON } = require('./support/helpers');

// gpt-6-luna has a known price, so the estimates carry one.
const PRICED = ['-attributes', 'settings', '-model', 'gpt-6-luna'];
test.use({ standinFlags: PRICED, ownStandin: true });
test.describe.configure({ mode: 'parallel' });

const BRITISH = 'Always write in British English.';
const LONG = 30_000;

const api = (page, method, path, body) => page.evaluate(async ([m, p, b]) => (await window.appModule('api.js')).api[m](p, b), [method, path, body]);
const runs = async (page) => (await api(page, 'get', '/api/reprocess')).runs;
const byName = async (page, name) => (await api(page, 'get', '/api/attributes')).attributes.find((a) => a.name === name);

// The household's school letters print an invoice number, which an attribute of that name fills from.
async function addAttribute(page, name = 'Invoice number') {
  return api(page, 'post', '/api/attributes', { name, kind: 'id', rule: `The ${name} the document prints.` });
}

const panel = (page) => page.getByRole('dialog', { name: 'Filing' });
// A question, or the list of what changed, asked inside the panel.
const question = (page, name) => panel(page).getByRole('group', { name });
const nameField = (page) => page.getByRole('textbox', { name: 'Name of the detail' });
const ruleBox = (page) => page.getByRole('textbox', { name: 'What to write here' });
const fillButton = (page) => page.getByRole('button', { name: 'Fill in older documents' });
const filledQuestion = (page, name) => question(page, `Fill in ${name} on older documents?`);

async function openAttribute(page, key, name) {
  await page.goto('about:blank');
  await page.goto(`/#/settings/attributes/${key}`);
  await expect(nameField(page)).toHaveValue(name);
}

async function home(page) {
  await page.goto('/#/settings/rules');
  await expect(panel(page).locator('.sheet-of ol > li').first()).toBeVisible();
}

async function saveRule(page, text) {
  await ruleBox(page).fill(text);
  await ruleBox(page).press('Enter');
}

// The rows and the rows' questions of the module, on a settings page that has no screen for them.
async function mount(page, { full = true, view = true, parts = 'strips' } = {}) {
  await page.evaluate(async ([all, what, sees]) => {
    const [m, t, s, d] = await Promise.all(['settings/reprocess.js', 'toast.js', 'sheet.js', 'dom.js'].map(window.appModule));
    const me = { all_collections: all, user: { id: 1 } };
    const ctx = { me: () => me, can: (perm) => sees || perm !== 'view', toast: t.toast, sheet: s.sheet };
    window.rp = { m, ctx, d };
    if (what === 'strips') document.querySelector('.spage').replaceChildren(m.strips(ctx, {}));
  }, [full, parts, view]);
}

// Every start the page asks for, as it was sent.
function starts(page) {
  const sent = [];
  page.on('request', (r) => {
    if (r.method() === 'POST' && new URL(r.url()).pathname === '/api/reprocess') sent.push(r.postDataJSON());
  });
  return sent;
}

const estimates = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.url().endsWith('/api/reprocess/estimate')) sent.push(r.postDataJSON()); });
  return sent;
};

const job = (page, text) => page.locator('.job').filter({ hasText: text, visible: true });
// A sheet over the page, where the module is used outside a panel.
const sheet = (page) => page.locator('.panel[role="dialog"]');
const addBritish = async (page) => {
  const { version } = await api(page, 'get', '/api/rules');
  await api(page, 'post', '/api/rules/add', { text: BRITISH, version });
};
// Starts what a press on the question would.
const begin = (page, subjects) => page.evaluate(async (subs) => {
  const { m, ctx } = window.rp;
  const est = await m.estimate(subs);
  await m.start(ctx, subs, est.agreed);
}, subjects);

test('a fill shows its cost before it starts, runs to the end and lists what it filled', async ({ page, standin }) => {
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  const sent = starts(page);
  let free;
  const held = new Promise((resolve) => { free = resolve; });
  await page.route('**/api/reprocess/estimate', async (route) => { await held; await route.continue(); });
  await fillButton(page).click();
  const asked = filledQuestion(page, a.name);
  await expect(asked).toContainText('Working out the cost…');
  await expect(asked.getByRole('button', { name: 'Fill in', exact: true })).toBeDisabled();
  // The safe answer has the keyboard, so a second Enter starts nothing.
  await expect(asked.getByRole('button', { name: 'Cancel' })).toBeFocused();
  const stood = await asked.getByRole('button', { name: 'Cancel' }).boundingBox();
  free();
  await expect(asked).toContainText(/(About|Less than) \$\d.*On your own AI key\. This is an estimate, at the provider’s half price/);
  // The room was kept, so nothing moved when the cost came.
  expect(Math.abs((await asked.getByRole('button', { name: 'Cancel' }).boundingBox()).y - stood.y)).toBeLessThan(20);
  expect(sent).toHaveLength(0);
  await standin.control('/ai', { batch: 'hold' });
  await asked.getByRole('button', { name: 'Fill in', exact: true }).click();

  const running = job(page, `Filling in ${a.name}`);
  await expect(running).toContainText(/0 of \d+/);
  await expect(running.getByRole('progressbar')).toHaveAttribute('aria-valuenow', '0');
  // Over a reload, and no second one is offered.
  await page.reload();
  // The run stands beside the list until the detail has loaded, and then in the detail.
  await expect(nameField(page)).toHaveValue(a.name);
  await expect(running).toBeVisible();
  await expect(fillButton(page)).toBeHidden();
  const stop = running.getByRole('button', { name: 'Stop' });
  await stop.focus();
  // A later look leaves the keyboard where it was.
  await page.waitForResponse((r) => r.url().endsWith('/api/reprocess'), { timeout: LONG });
  await expect(stop).toBeFocused();

  await standin.control('/ai', { batch: 'go' });
  await expect(job(page, new RegExp(`${a.name} is filled in on [1-9]\\d* documents`))).toContainText('so they stay empty', { timeout: LONG });
  // The values it brought are listed without a reload.
  await expect(page.getByRole('button', { name: /^Change / }).first()).toBeVisible();
  await noSidewaysScroll(page);
});

test('a stopped run carries on, and one undo in the list of changes puts it all back', async ({ page, standin }) => {
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  await standin.control('/ai', { batch: 'hold' });
  await fillButton(page).click();
  await filledQuestion(page, a.name).getByRole('button', { name: 'Fill in', exact: true }).click();
  await job(page, 'Filling in').getByRole('button', { name: 'Stop' }).click();
  const stopped = job(page, `Stopped: ${a.name}`);
  await expect(stopped).toContainText('Work already sent may still be charged.');
  await standin.control('/ai', { batch: 'go' });
  await stopped.getByRole('button', { name: /^Carry on · (about|less)/ }).click();
  const done = job(page, `${a.name} is filled in on`);
  await expect(done).toBeVisible({ timeout: LONG });

  // What changed is a page of its side, and Esc turns it back without closing the panel.
  const see = done.getByRole('button', { name: 'See what changed' });
  await see.click();
  const list = question(page, 'What changed');
  await expect(list.locator('.changes li').first()).toContainText(`${a.name}: was empty`);
  await expect(list.getByRole('button', { name: 'All details' }).or(list.getByRole('button', { name: 'Back' }))).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(list).toHaveCount(0);
  await expect(panel(page)).toBeVisible();
  await see.click();
  // Undoing asks first.
  const undos = [];
  page.on('request', (r) => { if (r.url().endsWith('/undo')) undos.push(r.url()); });
  await list.getByRole('button', { name: 'Undo all' }).click();
  await expect(list.getByRole('button', { name: 'Cancel' })).toBeFocused();
  await list.getByRole('button', { name: 'Cancel' }).click();
  await list.getByRole('button', { name: 'Undo all' }).click();
  expect(undos).toHaveLength(0);
  await list.getByRole('button', { name: 'Undo all' }).click();
  await expect(page.locator('.toasts .msg').filter({ hasText: /^Put back \d+ documents?$/ })).toBeVisible();
  await expect(job(page, `Undone: ${a.name}`)).toContainText('New documents still follow it.');
  expect((await byName(page, a.name)).documents).toBe(0);
});

test('a saved rule offers the filed ones with the cost first, and a change shows what became empty', async ({ page }) => {
  await openAttributeByName(page, 'Team');
  const asked = estimates(page);
  const sent = starts(page);
  await saveRule(page, 'The sports team the document is about.');
  const offer = page.getByRole('group', { name: 'Saved for new documents' });
  await expect(offer).toContainText(/Check the \d+ filed ones too\?.*(About|Less than) \$\d.*What you set by hand stays, and nothing changes collection\./);
  expect(sent).toHaveLength(0);
  expect(asked.at(-1).subjects).toEqual([{ key: (await byName(page, 'Team')).key, way: 'redo' }]);
  await offer.getByRole('button', { name: 'No need' }).click();
  await expect(offer).toHaveCount(0);
  expect(sent).toHaveLength(0);

  // The stand-in empties nothing, so the list of a run that did is made up.
  const empties = { changed: 1, unseen: false, next: '', documents: [{ id: 1, title: 'School fees', changes: [{ detail: 'Team', before: 'Under-12s', after: '' }] }] };
  await page.route('**/api/reprocess/*/changes*', (r) => r.fulfill({ json: empties }));
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', name: 'Team', changed: 1, can: ['undo'] })] } }));
  await home(page);
  await mount(page);
  await job(page, '1 of 218 changed').getByRole('button', { name: 'See what changed' }).click();
  await expect(sheet(page).locator('.changes li')).toContainText('Under-12s → , now empty');
  await page.route('**/api/reprocess/*/undo', (r) => r.fulfill({ json: { count: 171, unseen: false, skipped: [{ id: 1, why: 'a later change replaced this one' }, { id: 2, why: 'a later change replaced this one' }] } }));
  await sheet(page).getByRole('button', { name: 'Undo all' }).click();
  await expect(page.locator('.toasts .msg').filter({ hasText: 'Put back 171 documents. 2 have later changes, which stay' })).toBeVisible();

  await page.route('**/api/reprocess/*/undo', (r) => r.fulfill({ json: { count: 0, unseen: true, skipped: [{ id: 1, why: 'no longer possible' }] } }));
  await job(page, '1 of 218 changed').getByRole('button', { name: 'See what changed' }).click();
  await sheet(page).getByRole('button', { name: 'Undo all' }).click();
  await expect(page.locator('.toasts .msg').filter({ hasText: 'Nothing you can see was put back. 1 could not be put back in full' })).toBeVisible();
});

test('until its rule is edited an attribute’s page offers to fill the older documents, and after that to check them', async ({ page }) => {
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  await fillButton(page).click();
  await expect(filledQuestion(page, a.name)).toContainText('On your own AI key');
  await filledQuestion(page, a.name).getByRole('button', { name: 'Cancel' }).click();
  await api(page, 'patch', `/api/attributes/${a.key}`, { rule: 'The number of the invoice.' });
  await openAttribute(page, a.key, a.name);
  await expect(page.getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  await expect(fillButton(page)).toHaveCount(0);
});

test('a rule saved while its run goes leaves one offer to check the filed ones', async ({ page, standin }) => {
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  await standin.control('/ai', { batch: 'hold' });
  await fillButton(page).click();
  await filledQuestion(page, a.name).getByRole('button', { name: 'Fill in', exact: true }).click();
  await expect(job(page, `Filling in ${a.name}`)).toBeVisible();
  await saveRule(page, 'The number of the invoice.');
  await standin.control('/ai', { batch: 'go' });
  await expect(job(page, `The rule of ${a.name} was changed`)).toBeVisible({ timeout: LONG });
  await expect(page.getByRole('button', { name: /filed ones? too$/ })).toHaveCount(1);
});

async function openAttributeByName(page, name) {
  await home(page);
  await openAttribute(page, (await byName(page, name)).key, name);
}

// A run as the server lists it, for the states the stand-in can't be brought to.
const made = (over) => ({
  id: 7, way: 'fill', key: 'amount', name: 'Amount', rules: ['r'], state: 'ended', why: '', resting: '', rate: 'half', within: 'day',
  documents: 218, done: 218, changed: 171, empty: 47, unanswered: 0, unseen: false, cost: '$0.30', known: true, rest: '',
  together: [], started_at: '', ended_at: '', undone: false, can: [], ...over,
});

test('the tokens are said before a start and before carrying on, and no money', async ({ page, standin }) => {
  await home(page);
  // Archive has no price for this model.
  const ai = await api(page, 'get', '/api/settings/ai');
  await api(page, 'put', '/api/settings/ai', { version: ai.version, read: ai.read, classify: { ...ai.classify, model: 'gpt-5-mini' }, embed: ai.embed });
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  await standin.control('/ai', { batch: 'hold' });
  await fillButton(page).click();
  const asked = filledQuestion(page, a.name);
  await expect(asked).toContainText(/The cost isn’t known: about [\d,]+ tokens\./);
  await expect(asked).not.toContainText('$');
  await asked.getByRole('button', { name: 'Fill in', exact: true }).click();
  await job(page, 'Filling in').getByRole('button', { name: 'Stop' }).click();
  const stopped = job(page, `Stopped: ${a.name}`);
  await expect(stopped).toContainText(/Carrying on would send about [\d,]+ tokens more\./);
  await expect(stopped).not.toContainText('$');
  await expect(stopped.getByRole('button', { name: 'Carry on', exact: true })).toBeVisible();
});

test('with no AI key nothing with AI can start, and Origin still can, for nothing', async ({ page }) => {
  // Every sample document is gone through, which a slow machine needs longer for.
  test.slow();
  await home(page);
  await api(page, 'patch', '/api/attributes/origin', { on: true });
  await api(page, 'put', '/api/settings/ai', { openai_key: null });
  const sent = starts(page);
  const team = await byName(page, 'Team');
  await openAttribute(page, team.key, 'Team');
  await fillButton(page).click();
  const asked = filledQuestion(page, 'Team');
  await expect(asked).toContainText('Needs a working AI key.');
  await expect(asked.getByRole('button', { name: 'Fill in', exact: true })).toBeHidden();
  await asked.getByRole('button', { name: 'Cancel' }).click();
  // On a phone the question's step in history is taken back, which would cut off a load begun meanwhile.
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);

  await openAttribute(page, 'origin', 'Origin');
  await expect(page.getByText('Archive does this itself, so no AI is used:')).toBeVisible();
  await expect(ruleBox(page)).toHaveCount(0);
  await fillButton(page).click();
  await expect(filledQuestion(page, 'Origin')).toContainText('Costs nothing.');
  await filledQuestion(page, 'Origin').getByRole('button', { name: 'Fill in', exact: true }).click();
  await expect(job(page, 'Origin is filled in on')).toBeVisible({ timeout: 2 * LONG });
  expect(sent).toHaveLength(1);
});

test('a refused half price is said, and the filed ones start again at the full price', async ({ page, standin }) => {
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  await standin.control('/ai', { batch: 'refuse' });
  await fillButton(page).click();
  await filledQuestion(page, a.name).getByRole('button', { name: 'Fill in', exact: true }).click();
  const stopped = job(page, `Stopped: ${a.name}`);
  await expect(stopped).toContainText('doesn’t offer the half price for this model. Nothing more was sent.', { timeout: LONG });
  await stopped.getByRole('button', { name: /filed ones? too$/ }).click();
  const asked = filledQuestion(page, a.name);
  await expect(asked).toContainText('On your own AI key. This is an estimate.');
  await expect(asked).not.toContainText('half price');
  await asked.getByRole('button', { name: 'Fill in', exact: true }).click();
  await expect(job(page, `${a.name} is filled in on`)).toBeVisible({ timeout: LONG });
});

test('a run past its estimate asks before it goes on, with the figure it sends back', async ({ page }) => {
  let body;
  const over = made({ state: 'stopped', why: 'over_estimate', done: 70, cost: '$0.10', rest: '$0.50', can: ['carry_on'] });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [over] } }));
  await page.route('**/api/reprocess/7/carry-on', (r) => { body = r.request().postDataJSON(); return r.fulfill({ json: over }); });
  await home(page);
  await mount(page);
  const row = job(page, 'Stopped: Amount');
  await expect(row).toContainText('It costs more than estimated. 70 of 218 gone through. It cost about $0.10 so far, and the rest would cost about $0.50.');
  await row.getByRole('button', { name: 'Carry on · about $0.50' }).click();
  await expect.poll(() => body).toEqual({ rest: '$0.50' });
});

test('the two runs of one press are two rows, with one list of changes and one undo', async ({ page }) => {
  await home(page);
  const a = await addAttribute(page);
  const b = await addAttribute(page, 'Customer number');
  await mount(page);
  await begin(page, [{ key: a.key, way: 'fill' }, { key: b.key, way: 'fill' }]);
  await expect(job(page, 'is filled in on')).toHaveCount(2, { timeout: LONG });
  await job(page, `${a.name} is filled in on`).getByRole('button', { name: 'See what changed' }).click();
  const dialog = page.getByRole('dialog', { name: /changed$/ });
  await expect(dialog).toContainText(`${a.name} · ${b.name}`);
  // While the sheet still rises, a press and its release can meet two places, which is no click.
  await dialog.evaluate((el) => Promise.all([el, el.parentElement].flatMap((n) => n.getAnimations()).map((x) => x.finished.catch(() => {}))));
  await dialog.getByRole('button', { name: 'Undo all' }).click();
  await expect(job(page, 'Undone:')).toHaveCount(2);
  expect((await byName(page, a.name)).documents + (await byName(page, b.name)).documents).toBe(0);
});

// The stand-in only leaves a document unanswered after minutes of retries, so the runs here are made up.
test('a fill that found nothing says so, and an undone run read anew gives no count', async ({ page }) => {
  const nothing = made({ changed: 0, empty: 75, done: 75, documents: 75 });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [{ ...nothing, together: [8] }, made({ id: 8, undone: true, together: [7] })] } }));
  await home(page);
  await mount(page);
  await expect(job(page, 'Nothing for Amount was found in the 75 documents')).toBeVisible();
  // Some of what it changed may have been left, which the run does not say.
  await expect(job(page, 'Undone: Amount')).toContainText('What had not changed since is as before. New documents still follow it.');
});

test('documents with no answer are said, and tried again with the figure that was shown', async ({ page }) => {
  let body;
  const none = made({ unanswered: 218, changed: 0, empty: 0, rest: '$0.01', can: ['retry'] });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [none] } }));
  await page.route('**/api/reprocess/7/retry', (r) => { body = r.request().postDataJSON(); return r.fulfill({ json: none }); });
  await home(page);
  await mount(page);
  await job(page, 'No document got an answer.').getByRole('button', { name: 'Try those again · about $0.01' }).click();
  await expect.poll(() => body).toEqual({ rest: '$0.01' });
});

test('paid answers still to be used are tried again with no figure and no cost', async ({ page }) => {
  let body;
  const some = made({ unanswered: 4, empty: 43, rest: '', can: ['retry'] });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [some] } }));
  await page.route('**/api/reprocess/7/retry', (r) => { body = r.request().postDataJSON(); return r.fulfill({ json: some }); });
  await home(page);
  await mount(page);
  const row = job(page, 'Amount is filled in on 171 documents');
  await expect(row).toContainText('On the other 43 it found none, so they stay empty. 4 got no answer.');
  await expect(row).not.toContainText('would send');
  await row.getByRole('button', { name: 'Try those again', exact: true }).click();
  await expect.poll(() => body).toEqual({ rest: '' });
});

test('a rule changed, turned off or deleted stops its run and says which', async ({ page, standin }) => {
  await home(page);
  const [a, b, c] = [await addAttribute(page, 'Invoice number'), await addAttribute(page, 'Customer number'), await addAttribute(page, 'Date printed')];
  await mount(page);
  await standin.control('/ai', { batch: 'hold' });
  // One press, so that the rules page shows all three once they end.
  await begin(page, [a, b, c].map((x) => ({ key: x.key, way: 'fill' })));
  await api(page, 'patch', `/api/attributes/${a.key}`, { rule: 'The number of the invoice.' });
  await api(page, 'patch', `/api/attributes/${b.key}`, { on: false });
  await api(page, 'del', `/api/attributes/${c.key}?confirm=1`);
  await standin.control('/ai', { batch: 'go' });
  await expect(job(page, `The rule of ${a.name} was changed while it ran, so it stopped.`)).toBeVisible({ timeout: LONG });
  await expect(job(page, `${a.name} was changed`).getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  await expect(job(page, `${b.name} was turned off while it ran`)).toBeVisible();
  await expect(job(page, `${c.name} was deleted while it ran`)).toBeVisible();
});

test('somebody who sees only some collections gets no count of the others, and the whole cost', async ({ page }) => {
  const estimate = { documents: 120, unseen: true, nothing: false, rate: 'half', cost: '$0.40', known: true, tokens: 330000, within: 'day', no_key: false, agreed: 'x' };
  await page.route('**/api/reprocess/estimate', (r) => r.fulfill({ json: estimate }));
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ state: 'running', unseen: true, documents: 120, done: 70, cost: '$0.10', can: ['stop'] })] } }));
  await home(page);
  await mount(page, { full: false });
  await expect(job(page, 'Filling in')).toContainText('70 of the 120 documents you can see, and any in collections you can’t see · about $0.10 so far.');
  await page.evaluate(() => {
    const { m, ctx, d } = window.rp;
    const w = m.which(ctx, { subjects: { key: 'amount', way: 'fill' }, touched: 'Only Amount is filled in.' });
    document.querySelector('.spage').append(d.h('div', { class: 'card pad', id: 'demo' }, w.el));
  });
  const old = page.getByRole('radio', { name: 'Also those filed' });
  await expect(old).toHaveAccessibleDescription(/The 120 you can see, and any in collections you can’t see\. About \$0\.40 in all, including any in collections you can’t see\./);
});

test('an instruction’s cost is worked out only once the filed ones are wanted', async ({ page }) => {
  await home(page);
  await addBritish(page);
  await mount(page, { parts: 'none' });
  const asked = estimates(page);
  const sent = starts(page);
  await page.evaluate((text) => {
    const { m, ctx, d } = window.rp;
    const w = m.which(ctx, { subjects: { rules: [text] }, touched: 'Only what this instruction affects can change.' });
    const button = d.h('button', { type: 'button', class: 'btn' });
    const paint = () => { button.textContent = w.label('Add'); button.disabled = !w.ready(); };
    document.querySelector('.spage').prepend(d.h('div', { class: 'card pad' }, w.el, button));
    m.offer(ctx, { subject: { rules: [text] } });
    window.paint = paint;
    w.el.addEventListener('change', () => queueMicrotask(paint));
    const watch = new MutationObserver(paint);
    watch.observe(w.el, { childList: true, subtree: true, characterData: true });
    paint();
  }, BRITISH);
  await expect(page.locator('.toasts .toast').getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  await expect(page.getByRole('radio', { name: 'New ones' })).toBeChecked();
  const stays = 'No document moves to another collection; only a collection’s own rule decides that.';
  await expect(page.locator('.toasts .toast')).not.toContainText('another collection', SOON);
  await expect(page.getByRole('radio', { name: /^Also .* filed$/ })).toHaveAccessibleDescription(/nothing changes collection/);
  expect(asked).toHaveLength(0);
  await page.getByRole('radio', { name: /^Also the \d+ filed$/ }).check();
  await expect(page.getByRole('button', { name: /^Add and start · / })).toBeEnabled();
  expect(asked).toHaveLength(1);
  expect(sent).toHaveLength(0);
  await page.locator('.toasts .toast').getByRole('button', { name: /filed ones? too$/ }).click();
  await expect(sheet(page)).toContainText(stays);
});

test('a price that moved is said again, and nothing starts before that yes, which starts once', async ({ page, expectError }) => {
  expectError(409, '/api/reprocess');
  await home(page);
  const a = await addAttribute(page);
  await openAttribute(page, a.key, a.name);
  const sent = starts(page);
  let refused = false;
  await page.route('**/api/reprocess', async (route) => {
    if (route.request().method() !== 'POST' || refused) return route.continue();
    refused = true;
    return route.fulfill({ status: 409, json: { error: 'estimate_changed' } });
  });
  await fillButton(page).click();
  await filledQuestion(page, a.name).getByRole('button', { name: 'Fill in', exact: true }).click();
  const again = question(page, 'Nothing was started');
  await expect(again).toContainText(/The cost has changed: (about|less than) \$\d.*\. Start\?/);
  await expect(again.getByRole('button', { name: 'Don’t start' })).toBeFocused();
  expect(sent).toHaveLength(1);
  expect(await runs(page)).toEqual([]);
  await again.getByRole('button', { name: 'Start', exact: true }).dblclick();
  await expect.poll(async () => (await runs(page)).length).toBe(1);
  expect(sent).toHaveLength(2);
});

test('a run of a deleted instruction offers no other one to check, and one that kept its heading does', async ({ page }) => {
  const changedUnder = (id, rules) => made({ id, together: [3 - id], way: 'redo', key: '', name: rules[0], rules, state: 'stopped', why: 'rule_changed', done: 80, changed: 14 });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [
    // Most of its words are those of an instruction that is still there.
    changedUnder(1, ['Use the date the document is about, not the date it was scanned or sent.']),
    changedUnder(2, ['Money: keep the currency symbol.']),
  ] } }));
  // The instructions come after the rows, which wait for them before they say what can be checked.
  await page.route('**/api/rules', async (r) => {
    await new Promise((resolve) => { setTimeout(resolve, 800); });
    await r.fallback();
  });
  await home(page);
  await expect(job(page, 'Stopped: Money').getByRole('button', { name: /filed ones? too$/ })).toBeVisible();
  await expect(job(page, 'Stopped: Use the date').getByRole('button', { name: /filed ones? too$/ })).toHaveCount(0);
});

test('a stopped row asks about the words its instruction has now, not those it was drawn with', async ({ page }) => {
  const stopped = made({ way: 'redo', key: '', name: BRITISH, rules: ['Money: keep the currency symbol.'], state: 'stopped', why: 'rule_changed' });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [stopped] } }));
  await home(page);
  const sent = estimates(page);
  await page.evaluate(async () => {
    const [m, t] = await Promise.all(['settings/reprocess.js', 'toast.js'].map(window.appModule));
    const ctx = { me: () => ({ all_collections: true, user: { id: 1 } }), can: () => true, toast: t.toast, sheet: (await window.appModule('sheet.js')).sheet };
    window.words = ['Money: first words.'];
    document.querySelector('.spage').replaceChildren(m.strips(ctx, { onEdit: () => ({ rules: window.words }) }));
  });
  const check = page.locator('.job').getByRole('button', { name: /filed ones? too$/ });
  await expect(check).toBeVisible();
  await page.evaluate(() => { window.words = ['Money: newer words.']; });
  await check.click();
  await expect.poll(() => sent.at(-1)?.subjects).toEqual([{ rules: ['Money: newer words.'] }]);
});

test('a start refused because an attribute went says nothing about instructions', async ({ page, expectError }) => {
  await page.route('**/api/reprocess', (r) => (r.request().method() === 'POST' ? r.fulfill({ status: 409, json: { error: 'not_stored' } }) : r.continue()));
  expectError(409, '/api/reprocess');
  await home(page);
  await mount(page);
  await page.evaluate(() => window.rp.m.start(window.rp.ctx, [{ key: 'amount', way: 'fill' }], 'x'));
  await expect(page.locator('.toasts .msg').filter({ hasText: 'has been removed or turned off, so nothing was started.' })).toBeVisible();
});

test('an estimate that gets no answer in time lets the next one go', async ({ page, expectError }) => {
  let first = true;
  await page.route('**/api/reprocess/estimate', (r) => {
    if (!first) return r.fulfill({ json: { documents: 5, agreed: 'x' } });
    first = false;
    return undefined;
  });
  expectError(0, '/api/reprocess/estimate');
  await home(page);
  await mount(page);
  const got = await page.evaluate(async () => {
    const { m } = window.rp;
    // An estimate's minute is made a moment, only now: what the page reads as it loads is given a minute too.
    const real = AbortSignal.timeout.bind(AbortSignal);
    // The first estimate only: the next one is answered in the page's own time.
    let cut = false;
    AbortSignal.timeout = (ms) => {
      if (ms !== 60_000 || cut) return real(ms);
      cut = true;
      return real(300);
    };
    m.estimate([{ key: 'amount', way: 'fill' }]).catch(() => {});
    return (await m.estimate([{ key: 'due', way: 'fill' }])).documents;
  });
  expect(got).toBe(5);
});

test('a row closed by one person still shows the next its way to carry on', async ({ page }) => {
  const stopped = made({ state: 'stopped', why: 'person', done: 70, rest: '$0.10', can: ['carry_on'] });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [stopped] } }));
  await home(page);
  const draw = (id) => page.evaluate(async (who) => {
    const [m, t, d] = await Promise.all(['settings/reprocess.js', 'toast.js', 'dom.js'].map(window.appModule));
    const ctx = { me: () => ({ all_collections: true, user: { id: who } }), can: () => true, toast: t.toast };
    document.querySelector('.spage').replaceChildren(m.strips(ctx, {}), d.h('p', null, `Drawn for ${who}`));
  }, id);
  await draw(1);
  await job(page, 'Stopped: Amount').getByRole('button', { name: /^Close/ }).click();
  await expect(job(page, 'Stopped: Amount')).toHaveCount(0);
  await draw(2);
  await expect(job(page, 'Stopped: Amount').getByRole('button', { name: /^Carry on/ })).toBeVisible();
  await draw(1);
  await expect(page.getByText('Drawn for 1')).toBeVisible();
  await expect(job(page, 'Stopped: Amount')).toHaveCount(0);
});

test('a run with nothing seen or nothing unanswered in sight still says what is out of sight', async ({ page }) => {
  const running = (id, over) => made({ id, name: `Run ${id}`, state: 'running', unseen: true, done: 0, cost: '$0.10', can: ['stop'], ...over });
  const retry = made({ id: 9, name: 'Team', way: 'redo', unseen: true, documents: 98, done: 98, changed: 2, empty: 0, rest: '$0.01', can: ['retry'] });
  const none = { name: 'Team', unseen: true, documents: 0, done: 0, changed: 0, empty: 0, state: 'stopped', can: ['carry_on'] };
  const stopped = [made({ ...none, id: 10, why: 'person' }), made({ ...none, id: 11, why: 'over_estimate' })];
  const over = made({ ...none, id: 12, way: 'redo', state: 'ended', can: [], together: [9] });
  retry.together = [12];
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [running(7, { documents: 98 }), running(8, { documents: 0 }), retry, over, ...stopped] } }));
  await home(page);
  await mount(page, { full: false });
  await expect(job(page, 'Filling in Run 7')).toContainText('0 of the 98 documents you can see, and any in collections you can’t see · about $0.10 so far.');
  await expect(job(page, 'Filling in Run 8')).toContainText('Any in collections you can’t see · about $0.10 so far.');
  await expect(job(page, 'Filling in Run 8')).not.toContainText('0 of the 0');
  await expect(job(page, 'Filling in Run 8')).toContainText('It can take up to two days');
  await expect(job(page, 'filed documents: Team')).toContainText('Some in collections you can’t see got no answer.');
  for (const row of [page.locator('[data-run="10"]'), page.locator('[data-run="11"]'), job(page, 'Finished: Team')]) {
    await expect(row).toContainText('Any in collections you can’t see.');
    await expect(row).not.toContainText('0 of the 0');
  }
  await noSidewaysScroll(page);
});

test('an instruction’s estimate is waited for as long as the server may take, and asked once', async ({ page }) => {
  // A request's time limit is made to run on the page's clock.
  await page.addInitScript(() => {
    AbortSignal.timeout = (ms) => {
      const c = new AbortController();
      setTimeout(() => c.abort(new DOMException('', 'TimeoutError')), ms);
      return c.signal;
    };
  });
  await page.clock.install();
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/reprocess/estimate', async (r) => {
    await held;
    await r.fulfill({ json: { documents: 5, unseen: false, nothing: false, rate: 'half', cost: '$0.40', known: true, tokens: 330000, within: 'day', no_key: false, agreed: 'x' } }).catch(() => {});
  });
  const asked = estimates(page);
  await home(page);
  await mount(page, { parts: 'none' });
  await page.evaluate((text) => {
    const { m, ctx, d } = window.rp;
    const w = m.which(ctx, { subjects: { rules: [text] }, touched: '' });
    document.querySelector('.spage').prepend(d.h('div', { class: 'card pad' }, w.el));
  }, BRITISH);
  await page.getByRole('radio', { name: /^Also .* filed$/ }).check();
  await expect.poll(() => asked.length).toBe(1);
  await page.clock.fastForward('04:59');
  answer();
  await expect(page.getByRole('radio', { name: /^Also .* filed$/ })).toHaveAccessibleDescription(/About \$0\.40/);
  expect(asked).toHaveLength(1);
});

test('the rules page keeps every run that can be carried on, and of the ended ones only the newest press’s', async ({ page }) => {
  const run = (id, over) => made({ id, key: `a${id}`, name: `Run ${id}`, ...over });
  const newest = [run(9, { together: [8] }), run(8, { together: [9] })];
  const older = run(7, { unanswered: 3, rest: '$0.01', can: ['retry'] });
  const stopped = run(6, { state: 'stopped', why: 'person', rest: '$0.10', can: ['carry_on'] });
  const going = run(5, { state: 'running', can: ['stop'] });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [...newest, older, stopped, going] } }));
  await home(page);
  await mount(page);
  await expect(page.locator('.job b')).toHaveText([/Run 9/, /Run 8/, /Run 6/, /Run 5/]);
  // Closing the newest does not bring an older one up in its place.
  for (const id of [9, 8]) await job(page, `Run ${id}`).getByRole('button', { name: /^Close/ }).click();
  await expect(page.locator('.job b')).toHaveText([/Run 6/, /Run 5/]);
});

test('a manager of every collection who may not view documents is not told that none is filed', async ({ page }) => {
  const estimate = { documents: 0, unseen: true, nothing: false, rate: 'half', cost: '$0.40', known: true, tokens: 330000, within: 'day', no_key: false, agreed: 'x' };
  await page.route('**/api/reprocess/estimate', (r) => r.fulfill({ json: estimate }));
  await home(page);
  await mount(page, { view: false, parts: 'none' });
  await page.evaluate(() => {
    const { m, ctx, d } = window.rp;
    const w = m.which(ctx, { subjects: { key: 'amount', way: 'fill' }, touched: '', filed: 0 });
    document.querySelector('.spage').prepend(d.h('div', { class: 'card pad' }, w.el));
  });
  const old = page.getByRole('radio', { name: 'Also those filed' });
  await old.check();
  await expect(old).toHaveAccessibleDescription(/Any in collections you can’t see\. About \$0\.40/);
  await page.evaluate(() => { window.rp.m.ask(window.rp.ctx, { key: 'amount', way: 'fill' }, { name: 'Amount' }); });
  const dialog = sheet(page);
  await expect(dialog).toContainText('Any in collections you can’t see');
  await expect(dialog).not.toContainText('No document');
  await expect(dialog.getByRole('button', { name: /^Fill in · / })).toBeVisible();
});

test('of the ended runs the one that ended last is shown, though another was started after it', async ({ page }) => {
  const run = (id, ended) => made({ id, key: `a${id}`, name: `Run ${id}`, ended_at: ended });
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [run(9, '2026-12-01T10:01:00Z'), run(8, '2026-12-01T10:30:00Z')] } }));
  await home(page);
  await mount(page);
  await expect(page.locator('.job b')).toHaveText([/Run 8/]);
});

test('a run that changed only what is out of sight still lists and undoes', async ({ page }) => {
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', name: 'Team', unseen: true, changed: 0, empty: 0, documents: 98, done: 98, can: ['undo'] })] } }));
  await page.route('**/api/reprocess/7/changes*', (r) => r.fulfill({ json: { changed: 0, unseen: true, next: '', documents: [] } }));
  await home(page);
  await mount(page, { full: false });
  await job(page, 'filed documents: Team').getByRole('button', { name: 'See what changed' }).click();
  const dialog = page.getByRole('dialog', { name: 'What changed' });
  await expect(dialog).toContainText('Nothing you can see changed.');
  await expect(dialog).toContainText('There may be more in collections you can’t see.');
  await expect(dialog.getByRole('button', { name: 'Undo all' })).toBeVisible();
});

test('an undo by somebody with limited sight says that more may be back than they see', async ({ page }) => {
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', name: 'Team', unseen: true, changed: 46, can: ['undo'] })] } }));
  await page.route('**/api/reprocess/7/changes*', (r) => r.fulfill({ json: { changed: 46, unseen: true, next: '', documents: [] } }));
  await page.route('**/api/reprocess/7/undo', (r) => r.fulfill({ json: { count: 46, unseen: true, skipped: [] } }));
  await home(page);
  await mount(page, { full: false });
  await job(page, 'filed documents: Team').getByRole('button', { name: 'See what changed' }).click();
  await sheet(page).getByRole('button', { name: 'Undo all' }).click();
  await expect(page.locator('.toasts .msg').filter({ hasText: 'Put back 46 documents, and any in collections you can’t see' })).toBeVisible();
});

test('a refusal to say how far a run is ends the asking', async ({ page, expectError }) => {
  await page.clock.install();
  await home(page);
  let looks = 0;
  await page.route('**/api/reprocess', (r) => {
    looks += 1;
    return looks === 1 ? r.fulfill({ json: { runs: [made({ state: 'running', can: ['stop'] })] } }) : r.fulfill({ status: 403, json: { error: 'forbidden' } });
  });
  expectError(403, '/api/reprocess');
  await mount(page);
  await expect(job(page, 'Filling in')).toBeVisible();
  const refused = page.waitForResponse((r) => r.status() === 403);
  await page.clock.fastForward('00:04');
  await (await refused).finished();
  // Long enough for several more looks, had one been set up.
  for (let i = 0; i < 3; i += 1) await page.clock.fastForward('00:04');
  expect(looks).toBe(2);
});

test('the end of a redo does not say that a value set by hand followed the instruction', async ({ page }) => {
  await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', key: '', name: 'Be brief.', rules: ['Be brief.'], documents: 98, done: 98, changed: 14 })] } }));
  await home(page);
  await mount(page);
  await expect(job(page, '14 of 98 changed')).toContainText('The other 84 stayed as they were.');
});

test('an attribute’s estimate does not wait for an instruction’s, which is asked one at a time', async ({ page }) => {
  let answer;
  const held = new Promise((resolve) => { answer = resolve; });
  await page.route('**/api/reprocess/estimate', async (r) => {
    if (r.request().postDataJSON().subjects[0].rules) await held;
    await r.fulfill({ json: { documents: 5 } });
  });
  const asked = estimates(page);
  await home(page);
  await mount(page, { parts: 'none' });
  await page.evaluate((text) => {
    const { m } = window.rp;
    window.instructions = Promise.all([m.estimate([{ rules: [text] }]), m.estimate([{ rules: [text] }])]);
  }, BRITISH);
  const got = await page.evaluate(async () => (await window.rp.m.estimate([{ key: 'amount', way: 'fill' }])).documents);
  expect(got).toBe(5);
  expect(asked.filter((a) => a.subjects[0].rules)).toHaveLength(1);
  answer();
  await page.evaluate(() => window.instructions);
  expect(asked).toHaveLength(3);
});

// A button of a page to ask and offer under, and the answers ask() and offer() give.
async function under(page) {
  await page.evaluate(() => {
    const { d } = window.rp;
    document.querySelector('.spage').replaceChildren(d.h('button', { type: 'button', class: 'btn', id: 'under' }, 'Under here'));
  });
}
const press = (page, fn, arg) => page.evaluate(([src, a]) => {
  const { m, ctx } = window.rp;
  new Function('m', 'ctx', 'at', 'a', src)(m, ctx, document.getElementById('under'), a);
}, [fn, arg]);


test('an offer under an element counts an attribute’s cost at once and starts once for two presses', async ({ page }) => {
  await home(page);
  const a = await addAttribute(page);
  await mount(page, { parts: 'none' });
  await under(page);
  const sent = starts(page);
  await press(page, 'm.offer(ctx, { subject: { key: a.key, way: "fill" }, text: a.name + " is on for new documents", name: a.name, at });', a);
  const offer = page.getByRole('group', { name: `${a.name} is on for new documents` });
  await expect(offer).toContainText(/Fill in the \d+ filed ones too\?.*(About|Less than) \$\d/);
  expect(sent).toHaveLength(0);
  await offer.getByRole('button', { name: 'Fill in' }).dblclick();
  await expect.poll(() => runs(page).then((r) => r.length)).toBe(1);
  await expect(offer).toHaveCount(0);
  expect(sent).toHaveLength(1);
});

test('an offer under an element for an instruction asks the AI nothing until it is pressed, and No need starts nothing', async ({ page }) => {
  await home(page);
  await addBritish(page);
  await mount(page, { parts: 'none' });
  await under(page);
  const asked = estimates(page);
  const sent = starts(page);
  await press(page, 'm.offer(ctx, { subject: { rules: [a] }, at });', BRITISH);
  const offer = page.getByRole('group', { name: 'Saved for new documents' });
  await expect(offer.getByRole('button', { name: /^Check the \d+ filed ones too$/ })).toBeVisible();
  expect(asked).toHaveLength(0);
  await offer.getByRole('button', { name: 'No need' }).click();
  await expect(offer).toHaveCount(0);
  await press(page, 'm.offer(ctx, { subject: { rules: [a] }, at });', BRITISH);
  await offer.getByRole('button', { name: /filed ones too$/ }).click();
  const dialog = page.getByRole('dialog', { name: /^Check the \d+ documents already filed\?$/ });
  await expect(dialog).toContainText(/(About|Less than) \$\d/);
  expect(asked).toHaveLength(1);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(offer).toHaveCount(0);
  expect(sent).toHaveLength(0);
});

test('“Check filed ones too” on an open line of the sheet asks with the cost, and starts once', async ({ page }) => {
  await home(page);
  await addBritish(page);
  await page.reload();
  const sent = starts(page);
  await panel(page).getByRole('button', { name: new RegExp(`^Change line \\d+: .*${BRITISH.slice(0, 20)}`) }).click();
  await panel(page).getByRole('button', { name: 'Check filed ones too' }).click();
  const asked = question(page, /^Check the \d+ documents already filed\?$/);
  await expect(asked).toContainText(/(About|Less than) \$\d/);
  expect(sent).toHaveLength(0);
  await asked.getByRole('button', { name: 'Start', exact: true }).dblclick();
  await expect.poll(async () => (await runs(page)).length).toBe(1);
  await expect(job(page, /Checking filed documents|Checked filed documents/)).toBeVisible({ timeout: LONG });
  expect(sent).toHaveLength(1);
});

test('a question about a line far down the sheet leaves that line in sight', async ({ page }) => {
  await home(page);
  const { version, rules } = await api(page, 'get', '/api/rules');
  await api(page, 'put', '/api/rules', { version, rules: [...rules, ...Array.from({ length: 12 }, (_, i) => ({ text: `Line ${i}: file the made-up leaflet number ${i} as it comes.` }))] });
  await page.reload();
  await panel(page).getByRole('button', { name: /^Change line \d+: Line 11/ }).click();
  const line = panel(page).locator('li.open');
  await panel(page).getByRole('button', { name: 'Check filed ones too' }).click();
  await expect(question(page, /^Check the \d+ documents already filed\?$/)).toBeInViewport();
  await expect(line).toBeInViewport();
});

test('a question asked from the sheet stays in sight while a detail’s page is open', async ({ page }) => {
  await home(page);
  await panel(page).getByRole('button', { name: /^Change line 1:/ }).click();
  await panel(page).getByRole('button', { name: 'Check filed ones too' }).click();
  const asked = question(page, /^Check the \d+ documents already filed\?$/);
  await expect(asked).toContainText(/(About|Less than) \$\d/);
  await panel(page).getByRole('button', { name: 'Open Team' }).click();
  await expect(nameField(page)).toHaveValue('Team');
  await expect(asked).toBeInViewport({ ratio: 0.99 });
});

// The first line of the sheet, written anew.
async function rewrite(page) {
  await panel(page).getByRole('button', { name: /^Change line 1:/ }).click();
  await panel(page).locator('li.open textarea').last().fill('Write every title in capital letters.');
  await panel(page).locator('li.open').getByRole('button', { name: 'Save', exact: true }).click();
}
// One line saved is named in what is said of it.
const SAVED = /is saved for new documents$/;
const messages = (page) => page.locator('.toasts .toast').filter({ hasText: /saved for new documents/i });

test('new words saved on the sheet are offered for the filed ones in the page, above the sheet, and not as a message', async ({ page }) => {
  await home(page);
  await rewrite(page);
  const offer = page.getByRole('group', { name: SAVED });
  await expect(offer.getByRole('button', { name: /^Check the \d+ filed ones too$/ })).toBeVisible();
  expect(await messages(page).count()).toBe(0);
  // It stays in sight over the sheet once the panel is scrolled, so what is measured is its own place in the page.
  const sheet = await panel(page).locator('.sheet-of').elementHandle();
  expect(await offer.evaluate((o, s) => {
    o.closest('.filed-box').style.position = 'static';
    // The column may have scrolled, to keep what was pressed where it stood.
    s.closest('.thing').scrollTop = 0;
    return s.getBoundingClientRect().top - o.getBoundingClientRect().bottom;
  }, sheet)).toBeGreaterThanOrEqual(0);
});

test('with nothing filed, new words saved on the sheet bring up no message over the panel', async ({ page }) => {
  await page.route('**/api/attributes', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), filed: 0 } });
  });
  await home(page);
  const saved = page.waitForResponse((r) => r.request().method() === 'PUT' && r.url().endsWith('/api/rules'));
  await rewrite(page);
  await saved;
  // The offer asks how many are filed after the save. Long enough for that and for a message, were one coming.
  await page.waitForTimeout(1500);
  expect(await messages(page).count()).toBe(0);
});

// A row drawn again under a finger takes no press.
for (const [state, over, unread] of [
  ['finished', {}, false],
  ['stopped by a changed instruction not yet read', { key: '', name: BRITISH, rules: [BRITISH], state: 'stopped', why: 'rule_changed' }, true],
]) {
  test(`the row of a run ${state} stays in place while nothing about it changes`, async ({ page }) => {
    await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', ...over })] } }));
    if (unread) await page.route('**/api/rules', () => {});
    await page.goto('/#/settings/rules');
    const close = await page.locator('.job').getByRole('button', { name: /^Close/ }).elementHandle();
    // There is nothing to wait for but time: several times as long as the shortest wait before a row could be drawn again.
    await page.waitForTimeout(500);
    expect(await close.evaluate((el) => el.isConnected)).toBe(true);
  });
}

test.describe('the question before “Undo all” in a panel', () => {
  const list = (page) => question(page, 'What changed');
  const asked = (page) => page.getByRole('group', { name: 'Undo all' });
  async function askedOf(page) {
    await page.route('**/api/reprocess', (r) => r.fulfill({ json: { runs: [made({ way: 'redo', name: 'Team', changed: 1, can: ['undo'] })] } }));
    const changes = { changed: 1, unseen: false, next: '', documents: [{ id: 1, title: 'School fees', changes: [{ detail: 'Team', before: 'Under-12s', after: 'Seniors' }] }] };
    await page.route('**/api/reprocess/7/changes*', (r) => r.fulfill({ json: changes }));
    const undos = [];
    await page.route('**/api/reprocess/7/undo', (r) => { undos.push(r); return r.fulfill({ json: { count: 1, unseen: false, skipped: [] } }); });
    await home(page);
    await job(page, '1 of 218 changed').getByRole('button', { name: 'See what changed' }).click();
    await list(page).getByRole('button', { name: 'Undo all' }).click();
    await expect(asked(page).getByRole('button', { name: 'Cancel' })).toBeFocused();
    return undos;
  }
  async function stayed(page) {
    await expect(asked(page)).toHaveCount(0);
    await expect(list(page).locator('.changes li')).toContainText('School fees');
    await expect(list(page).getByRole('button', { name: 'Undo all' })).toBeFocused();
  }

  test('Esc answers the question alone, and the next Esc turns the list back', async ({ page }) => {
    const undos = await askedOf(page);
    await page.keyboard.press('Escape');
    await stayed(page);
    await page.keyboard.press('Escape');
    await expect(list(page)).toHaveCount(0);
    await expect(panel(page)).toBeVisible();
    expect(undos).toHaveLength(0);
  });

  test('Back on a phone answers the question alone', async ({ page, isMobile }) => {
    test.skip(!isMobile, 'elsewhere Back leaves the panel');
    const undos = await askedOf(page);
    await page.evaluate(() => { history.back(); });
    await stayed(page);
    await expect(panel(page)).toBeVisible();
    expect(undos).toHaveLength(0);
  });

  test('a list turned back while it asks leaves no question behind for Esc to answer', async ({ page }) => {
    const undos = await askedOf(page);
    await list(page).getByRole('button', { name: /^(All details|Back)$/ }).click();
    await expect(list(page)).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(panel(page)).toHaveCount(0);
    expect(undos).toHaveLength(0);
  });

  test('Esc after the yes does not stop it: it is undone once and said', async ({ page }) => {
    await askedOf(page);
    let go;
    const held = new Promise((resolve) => { go = resolve; });
    const sent = [];
    await page.route('**/api/reprocess/7/undo', async (r) => {
      sent.push(r);
      await held;
      await r.fulfill({ json: { count: 1, unseen: false, skipped: [] } });
    });
    await asked(page).getByRole('button', { name: 'Undo all' }).click();
    await expect.poll(() => sent.length).toBe(1);
    await page.keyboard.press('Escape');
    go();
    await expect(page.locator('.toasts .msg').filter({ hasText: /^Put back 1 document$/ })).toBeVisible();
    expect(sent).toHaveLength(1);
  });
});
