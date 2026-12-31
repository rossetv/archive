const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, keepAnswers } = require('./support/helpers');

// Each test saves the settings, which every other one would see.
test.use({ ownStandin: true });

const ME = 'alex@example.com';
const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

const sent = async (standin) => (await fetch(`${standin.info.control}/sent`, { signal: AbortSignal.timeout(10_000) })).json();
const panel = (page) => page.getByRole('dialog', { name: 'Email' });
const press = (page, name) => panel(page).getByRole('button', { name, exact: true }).click();
const onSwitch = (page) => panel(page).getByRole('switch', { name: 'Email us once it’s filed' });
const field = (page, name) => panel(page).getByRole('textbox', { name, exact: true });
const password = (page) => panel(page).getByLabel('App password', { exact: true });
const heading = (page) => panel(page).getByRole('heading', { name: 'How are the confirmation emails sent?' });
const result = (page) => panel(page).locator('.finish-area .result');
const open = async (page, address = '/#/settings/email') => {
  await page.goto(address);
  await expect(panel(page)).toBeVisible();
};

async function fill(page, smtp) {
  await field(page, 'Server').fill(smtp.server);
  await field(page, 'Login').fill(smtp.login);
  await password(page).fill(smtp.password);
  await field(page, 'They come from').fill(smtp.from);
  await panel(page).getByRole('combobox', { name: 'Security' }).selectOption(smtp.security);
  await field(page, 'Port').fill(String(smtp.port));
}

// The page as it would be saved, without the clicking.
async function saveByApi(page, standin, on = true) {
  const was = await (await page.request.get('/api/settings/confirmations')).json();
  const { smtp } = standin.info;
  const res = await page.request.put('/api/settings/confirmations', {
    headers: headers(standin),
    data: { on, server: smtp.server, port: smtp.port, security: smtp.security, login: smtp.login, from: smtp.from, password: smtp.password, version: was.version },
  });
  expect(res.ok(), await res.text()).toBe(true);
}

test('the switch asks how to send first, and the test reaches me, turns it on and never shows the password', async ({ page, standin }) => {
  const { smtp } = standin.info;
  const answers = await keepAnswers(page, '**/api/settings/confirmations**');
  await open(page);
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'false');
  await onSwitch(page).click();
  await expect(heading(page)).toBeVisible();

  // The port follows the security choice.
  const port = field(page, 'Port');
  await expect(port).toHaveValue('465');
  await panel(page).getByRole('combobox', { name: 'Security' }).selectOption('starttls');
  await expect(port).toHaveValue('587');

  await fill(page, smtp);
  await noSidewaysScroll(page);
  expect(await page.content()).not.toContain(smtp.password);
  await press(page, 'Send me a test and save');
  await expect(panel(page).getByText('Sent, and saved.')).toBeVisible();
  expect((await sent(standin)).map((m) => [m.subject, m.to])).toEqual([['Test from Archive', [ME]]]);
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'true');
  await expect(panel(page)).toContainText(`Sent from ${smtp.from}.`);

  await page.reload();
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'true');
  await press(page, 'Send me a test');
  await expect(panel(page).getByRole('button', { name: `Sent to ${ME}.` })).toBeVisible();
  const shown = [await page.content(), ...await Promise.all(answers)];
  for (const text of shown) expect(text).not.toContain(smtp.password);
});

test('what stops a test is said and saves nothing, and a new server says the password goes', async ({ page, standin, expectError }) => {
  const { smtp } = standin.info;
  await saveByApi(page, standin);
  await open(page);
  await press(page, 'Change how they’re sent');
  await expect(heading(page)).toBeVisible();
  for (const [mode, says] of [
    ['badlogin', 'The server refused the login or the password.'],
    ['badsender', `The server doesn’t let this login send from ${smtp.from}.`],
    ['badrecipient', `The server refused to send to ${ME}.`],
    ['notverified', 'Amazon SES has not verified this address yet.'],
  ]) {
    await standin.control('/smtp', { mode });
    await field(page, 'Login').fill(`${mode}@example.com`);
    await press(page, 'Send me a test and save');
    await expect(result(page)).toContainText(says);
    await expect(result(page)).toContainText('Nothing is saved.');
  }
  await standin.control('/smtp', { mode: 'ok' });
  const stored = await (await page.request.get('/api/settings/confirmations')).json();
  expect(stored.login).toBe(smtp.login);

  // A saved password belongs to its server.
  await field(page, 'Server').fill('smtp.example.org');
  await expect(panel(page).getByRole('alert').filter({ hasText: 'New server' })).toHaveText(`New server: enter the password again. The saved one is only for ${smtp.server} and is removed when you save.`);
  await press(page, 'Send me a test and save');
  await expect(result(page)).toContainText('Nothing is saved.');
  await press(page, 'Save anyway');
  await expect(panel(page).getByRole('group', { name: 'Save without the password?' })).toContainText(smtp.server);
});

test('an address the inbox accepts is refused before anything is sent', async ({ page }) => {
  await open(page);
  await onSwitch(page).click();
  const accepted = (await (await page.request.get('/api/settings/mail')).json()).accept_for.split(',')[0];
  await field(page, 'Server').fill('smtp.example.com');
  await field(page, 'They come from').fill(accepted);
  await press(page, 'Send me a test and save');
  await expect(result(page)).toContainText('the inbox accepts this one');
});

test('the last problem stays until a test of the saved settings gets through, and its address opens the page', async ({ page, standin }) => {
  await saveByApi(page, standin);
  await standin.control('/smtp', { mode: 'badlogin' });
  await standin.control('/mail', { files: ['text-pdf'] });
  // It shows from the second failure on; each call makes the waiting email due again.
  await expect.poll(async () => {
    await standin.control('/retry');
    return (await (await page.request.get('/api/settings/confirmations')).json()).problem?.message;
  }, { timeout: 20_000, intervals: [1000] }).toBe('The server refused the login or the password.');

  await open(page, '/#/settings/confirmations');
  await expect(heading(page)).toBeVisible();
  await press(page, 'Email');
  const problem = panel(page).locator('.problem');
  await expect(problem).toContainText(/Not sent today \d\d:\d\d · The server refused the login or the password\./);
  await standin.control('/smtp', { mode: 'ok' });
  await press(page, 'Send me a test');
  await expect(problem).toHaveCount(0);
});

test('without a public address the switch is off limits, what was on is paused, and the way to set it is there', async ({ page, standin }) => {
  await page.route('**/api/settings/confirmations', async (route) => {
    if (route.request().method() !== 'GET') return route.continue();
    const reply = await route.fetch();
    return route.fulfill({ response: reply, json: { ...await reply.json(), public_address: false } });
  });
  // Sign-in is another area's panel: a made-up one tells that the way there was taken.
  await page.route(/\/js\/settings\/signin\.js$/, (route) => route.fulfill({
    contentType: 'text/javascript',
    body: "export const tile = { draw: () => [] }; export const panel = { title: 'Sign-in', fill: async () => {} };",
  }));
  await saveByApi(page, standin);
  await open(page);
  await expect(onSwitch(page)).toBeDisabled();
  await expect(panel(page)).toContainText('Paused.');
  await press(page, 'Set it');
  await expect(page).toHaveURL(/#\/settings\/signin\/address$/);
});

test('a double click on the switch turns it once', async ({ page, standin }) => {
  await saveByApi(page, standin);
  await open(page);
  await onSwitch(page).dblclick();
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'false');
  await expect.poll(async () => (await (await page.request.get('/api/settings/confirmations')).json()).on).toBe(false);
});

test('a saved server can be tested and changed while the emails are off', async ({ page, standin }) => {
  await saveByApi(page, standin, false);
  await open(page);
  await press(page, 'Send me a test');
  await expect(panel(page).getByRole('button', { name: `Sent to ${ME}.` })).toBeVisible();
  await press(page, 'Change how they’re sent');
  await expect(heading(page)).toBeVisible();
});

test('the emails say what was filed, partly filed and not filed, with links that open', async ({ page, standin }) => {
  await saveByApi(page, standin);
  const arrive = async (mail, subject) => {
    await standin.control('/mail', mail);
    let found;
    await expect.poll(async () => {
      found = (await sent(standin)).find((m) => subject.test(m.subject));
      await standin.control('/retry');
      return Boolean(found);
    }, { timeout: 30_000, intervals: [1000] }).toBe(true);
    expect(found.to).toEqual([ME]);
    return found;
  };

  const filed = await arrive({ files: ['text-pdf'] }, /^Filed: /);
  expect(filed.text).toContain('Your document is filed.');
  const partly = await arrive({ files: ['text-pdf', 'text-pdf', 'locked'] }, /^Filed 2 of 3: one file could not be read$/);
  expect(partly.text).toContain('Not read: it is locked with a password. Type the password in Archive and it is filed.');
  expect(partly.html.match(/href=/g)).toHaveLength(2);
  const nothing = await arrive({ attachment: 'word' }, /^Nothing filed: /);
  expect(nothing.text).toContain('Your message held nothing Archive can file.');
  expect(nothing.html).not.toContain('href=');

  const [link] = filed.text.match(/https:\S+\/#\/doc\/\d+/);
  await page.goto(link);
  await expect(page.getByRole('heading', { level: 1, name: filed.subject.replace('Filed: ', '') })).toBeVisible();
});
