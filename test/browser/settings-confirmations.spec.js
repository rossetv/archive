const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

// Each test saves the settings, which every other one would see.
test.use({ ownStandin: true });

const PAGE = '/#/settings/confirmations';
const ME = 'alex@example.com';
const headers = (standin) => ({ 'X-Archive': '1', Origin: standin.url });

const sent = async (standin) => (await fetch(`${standin.info.control}/sent`, { signal: AbortSignal.timeout(10_000) })).json();
const onSwitch = (page) => page.getByRole('switch', { name: 'Send confirmation emails' });
const field = (page, name) => page.getByRole('textbox', { name, exact: true });
const port = (page) => page.getByRole('spinbutton', { name: 'Port' });
// What "Send me a test" answered.
const answer = (page) => page.locator('.srow', { hasText: 'Try it' }).getByRole('status');
const save = async (page) => {
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Recorded in the security log' })).toBeVisible();
};
const sendTest = (page) => page.getByRole('button', { name: 'Send me a test' }).click();

async function setPassword(page, password) {
  await page.getByRole('button', { name: /^(Set|Replace)$/ }).click();
  await page.getByLabel('New password').fill(password);
  await page.getByRole('button', { name: 'Use this password' }).click();
}

async function fill(page, smtp) {
  await onSwitch(page).click();
  await field(page, 'Server').fill(smtp.server);
  await field(page, 'Login').fill(smtp.login);
  await setPassword(page, smtp.password);
  await page.getByRole('textbox', { name: 'Send from' }).fill(smtp.from);
}

// The page as it would be saved, without the clicking.
async function saveByApi(page, standin) {
  const was = await (await page.request.get('/api/settings/confirmations')).json();
  const { smtp } = standin.info;
  const res = await page.request.put('/api/settings/confirmations', {
    headers: headers(standin),
    data: { on: true, server: smtp.server, port: smtp.port, security: smtp.security, login: smtp.login, from: smtp.from, password: smtp.password, version: was.version },
  });
  expect(res.ok(), await res.text()).toBe(true);
}

test('off until set up: the server appears with the switch, a test reaches me and the password is never shown', async ({ page, standin }) => {
  const { smtp } = standin.info;
  const answers = [];
  page.on('response', (r) => {
    if (r.url().includes('/api/settings/confirmations')) answers.push(r.text());
  });
  await page.goto(PAGE);
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'false');
  await expect(field(page, 'Server')).toBeHidden();

  await fill(page, smtp);
  await expect(page.getByText('Will be saved when you save')).toBeVisible();
  await noSidewaysScroll(page);
  // Typed and not yet saved, it is not written into the page either; the dialog it was typed in has gone.
  await expect(page.getByRole('dialog')).toHaveCount(0);
  expect(await page.content()).not.toContain(smtp.password);

  // The port follows the security choice, unless one was chosen by hand.
  await expect(port(page)).toHaveValue('465');
  const security = page.getByRole('combobox', { name: 'Security' });
  await security.selectOption('starttls');
  await expect(port(page)).toHaveValue('587');
  await security.selectOption('none');
  await expect(port(page)).toHaveValue('25');
  await port(page).fill('2525');
  await security.selectOption('tls');
  await expect(port(page)).toHaveValue('2525');
  await port(page).fill('465');

  await sendTest(page);
  await expect(answer(page)).toHaveText(`Sent to ${ME}.`);
  expect((await sent(standin)).map((m) => [m.subject, m.to])).toEqual([['Test from Archive', [ME]]]);

  await save(page);
  await page.reload();
  await expect(onSwitch(page)).toHaveAttribute('aria-checked', 'true');
  await expect(field(page, 'Server')).toHaveValue(smtp.server);
  await expect(page.getByText(/^Saved \d/)).toBeVisible();
  await sendTest(page);
  await expect(answer(page)).toHaveText(`Sent to ${ME}.`);

  const shown = [await page.content(), ...await Promise.all(answers)];
  expect(answers.length).toBeGreaterThan(3);
  for (const text of shown) expect(text).not.toContain(smtp.password);
});

test('what stops a test or a save is said in words', async ({ page, standin, expectError }) => {
  const { smtp } = standin.info;
  await page.goto(PAGE);
  await onSwitch(page).click();
  await sendTest(page);
  await expect(answer(page)).toHaveText('Fill in the server and the address first.');
  expectError(400, '/api/settings/confirmations');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.getByRole('region', { name: 'Unsaved changes' })).toContainText('Enter the server and the address to send from.');

  await onSwitch(page).click();
  await fill(page, smtp);
  for (const [mode, says] of [
    ['badlogin', 'The server refused the login or the password.'],
    ['badsender', `The server doesn’t let this login send from ${smtp.from}.`],
    ['badrecipient', `The server refused to send to ${ME}.`],
    ['notverified', 'Amazon SES has not verified this address yet. See Using Amazon SES? above.'],
    // The stand-in stands where a proxy would, so a server that is down is told as the proxy's doing.
    ['down', /closed it|Can’t reach the server/],
  ]) {
    await standin.control('/smtp', { mode });
    await sendTest(page);
    await expect(answer(page)).toHaveText(says);
  }
  await standin.control('/smtp', { mode: 'ok' });
  await save(page);

  // A saved password belongs to its server.
  await field(page, 'Server').fill('smtp.example.org');
  await expect(page.getByRole('alert')).toHaveText(`New server: enter the password again. The saved one is only for ${smtp.server} and is removed when you save.`);
  await sendTest(page);
  await expect(answer(page)).toHaveText('Enter the password again.');
});

test('switching off keeps the server in sight only while its fields hold changes', async ({ page, standin }) => {
  await page.goto(PAGE);
  await saveByApi(page, standin);
  await page.reload();
  await onSwitch(page).click();
  await expect(field(page, 'Server')).toBeHidden();
  await onSwitch(page).click();
  await field(page, 'Server').fill('smtp.example.org');
  await onSwitch(page).click();
  await expect(page.getByRole('alert')).toContainText('is removed when you save');
});

test('the last problem stays until a test of the saved settings gets through', async ({ page, standin }) => {
  await page.goto(PAGE);
  await saveByApi(page, standin);
  await standin.control('/smtp', { mode: 'badlogin' });
  await standin.control('/mail', { files: ['text-pdf'] });
  // It shows from the second failure on; each call makes the waiting email due again.
  await expect.poll(async () => {
    await standin.control('/retry');
    return (await (await page.request.get('/api/settings/confirmations')).json()).problem?.message;
  }, { timeout: 20_000, intervals: [1000] }).toBe('The server refused the login or the password.');

  await page.reload();
  const problem = page.locator('.srow', { hasText: 'Last problem' });
  await expect(problem).toContainText(/Not sent today \d\d:\d\d · The server refused the login or the password\./);
  if (page.viewportSize().width >= 900) {
    await expect(page.getByRole('navigation', { name: 'Settings' }).getByRole('img', { name: 'needs attention' })).toBeVisible();
  }

  await standin.control('/smtp', { mode: 'ok' });
  // What is not saved is not what failed.
  await field(page, 'Login').fill('other@example.com');
  await setPassword(page, standin.info.smtp.password);
  await sendTest(page);
  await expect(answer(page)).toHaveText(`Sent to ${ME}.`);
  await expect(problem).toBeVisible();

  await page.getByRole('button', { name: 'Discard' }).click();
  await expect(field(page, 'Login')).toHaveValue(standin.info.smtp.login);
  await sendTest(page);
  await expect(answer(page)).toHaveText(`Sent to ${ME}.`);
  await expect(problem).toHaveCount(0);
});

test('without a public address there is no switch, and what was on is paused', async ({ page, standin }) => {
  await page.route('**/api/settings/confirmations', async (route) => {
    if (route.request().method() !== 'GET') return route.continue();
    const reply = await route.fetch();
    return route.fulfill({ response: reply, json: { ...await reply.json(), public_address: false } });
  });
  await page.goto(PAGE);
  const row = page.locator('.srow', { hasText: 'Send confirmation emails' });
  await expect(page.getByText('Set Archive’s public address first')).toBeVisible();
  await expect(row).toContainText('Off');
  await expect(onSwitch(page)).toHaveCount(0);
  await expect(field(page, 'Server')).toBeHidden();
  await expect(page.getByRole('link', { name: 'Open Sign-in' })).toHaveAttribute('href', '#/settings/signin');

  await saveByApi(page, standin);
  await page.reload();
  await expect(row).toContainText('Paused');
  await expect(field(page, 'Server')).toHaveValue(standin.info.smtp.server);
});

test('the emails say what was filed, partly filed and not filed, with links that open', async ({ page, standin }) => {
  await page.goto(PAGE);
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
  expect(partly.text).toContain('Not read: it is locked with a password. Send it again without one.');
  expect(partly.html.match(/href=/g)).toHaveLength(2);
  const nothing = await arrive({ attachment: 'word' }, /^Nothing filed: /);
  expect(nothing.text).toContain('Your message held nothing Archive can file.');
  expect(nothing.html).not.toContain('href=');

  const [link] = filed.text.match(/https:\S+\/#\/doc\/\d+/);
  await page.goto(link);
  await expect(page.getByRole('heading', { level: 1, name: filed.subject.replace('Filed: ', '') })).toBeVisible();
});
