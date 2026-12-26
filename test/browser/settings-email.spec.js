const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

const open = async (page) => {
  await page.goto('/#/settings/email');
  await expect(page.getByRole('heading', { level: 1, name: 'Email inbox' })).toBeVisible();
};

test('long addresses, names and subjects fit the window', async ({ page }) => {
  const long = 'averyveryverylongunbrokenmailboxnameindeed'.repeat(3);
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.senders = [{ address: `${long}@example.com`, user: { id: 1, name: long } }];
    body.recent_skipped = [{ at: '2026-03-01T12:00:00Z', from: `${long}@example.com`, subject: long, outcome: 'held' }];
    Object.assign(body, { server: `${long}.example.com`, password: { ...body.password, set: true } });
    await route.fulfill({ response: res, json: body });
  });
  await open(page);
  await expect(page.getByRole('textbox', { name: 'Sender address' })).toHaveValue(`${long}@example.com`);
  await expect(page.getByRole('combobox', { name: 'Files as' })).toBeVisible();
  // The warning names the server the saved password is for.
  await page.getByRole('textbox', { name: 'Server', exact: true }).fill('imap.example.com');
  await expect(page.getByRole('alert')).toContainText(long);
  await noSidewaysScroll(page);
});

test('a button worked from the keyboard keeps the focus', async ({ page }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Test connection' });
  await button.press('Enter');
  await expect(page.locator('.mail-status [role="status"]')).toContainText('Connected to the mailbox.');
  await expect(button).toBeFocused();
});

// Nothing here is saved, so the other tests' stand-in keeps its mailbox.
test('Test connection tries what is on the page before it is saved', async ({ page }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Test connection' });
  const result = page.locator('.mail-status [role="status"]');
  await button.click();
  await expect(result).toContainText('Connected to the mailbox.');
  await page.getByRole('textbox', { name: 'Folder to read' }).fill('Nowhere');
  await button.click();
  await expect(result).toContainText('folder could not be opened');
});

test('a new server asks for the password again and the port follows the security', async ({ page }) => {
  await open(page);
  const port = page.getByRole('spinbutton', { name: 'Port' });
  // The stand-in's mail server is on a port of its own, so the folded fields start open.
  await port.fill('993');
  await page.getByRole('combobox', { name: 'Security' }).selectOption('starttls');
  await expect(port).toHaveValue('143');
  await expect(page.getByRole('alert')).toHaveCount(0);
  await page.getByRole('textbox', { name: 'Server', exact: true }).fill('imap.example.org');
  await expect(page.getByRole('alert')).toContainText('enter the password again');
});

test('Check now says how the check ended', async ({ page, standin }) => {
  await open(page);
  const button = page.getByRole('button', { name: 'Check now' });
  const result = page.locator('.mail-status [role="status"]');
  await button.click();
  await expect(result).toHaveText('Nothing new.');
  await standin.control('/mailserver', { mode: 'down' });
  await button.click();
  await expect(result).toContainText('Could not reach the mail server');
  await expect(page.locator('.mail-status').first()).not.toContainText('Connected');
  await standin.control('/mailserver', { mode: 'ok' });
});

test('rarely changed fields are folded away unless one of them is not the usual', async ({ page }) => {
  let changed = {};
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), port: 143, security: 'none', read_folder: 'INBOX', trusted_authserv_id: '', recent_skipped: [], ...changed } });
  });
  await open(page);
  const folder = page.getByRole('textbox', { name: 'Folder to read' });
  await expect(folder).toBeHidden();
  await expect(page.getByText('Recently skipped')).toHaveCount(0);
  await page.getByText('Technical details').click();
  await expect(folder).toBeVisible();

  for (const odd of [{ port: 1143 }, { read_folder: 'Documents' }, { trusted_authserv_id: 'mx.example.com' }]) {
    changed = odd;
    await page.reload();
    await expect(folder, JSON.stringify(odd)).toBeVisible();
  }
});

test('a password that can no longer be read is asked for only until a new one is typed', async ({ page }) => {
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    await route.fulfill({ response: res, json: { ...body, password: { ...body.password, needs_reentry: true } } });
  });
  await open(page);
  const asked = page.getByText('It needs to be entered again.');
  await expect(asked).toBeVisible();
  await page.getByRole('button', { name: 'Replace', exact: true }).click();
  await page.getByRole('dialog').getByLabel('New password').fill('made-up');
  await page.getByRole('button', { name: 'Use this password' }).click();
  await expect(page.getByText('Will be replaced when you save')).toBeVisible();
  await expect(asked).toHaveCount(0);
});

test('a save is done although who is signed in is never answered', async ({ page }) => {
  await page.goto('/#/settings/email');
  const login = page.getByRole('textbox', { name: 'Email address or login' });
  await expect(login).toBeVisible();
  await page.route('**/api/me', () => {});
  await page.route('**/api/settings/mail', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: {} }) : route.continue()));
  await login.fill('docs@example.com');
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

test('a mail password whose save got no answer stays to be saved, and is said to be in doubt', async ({ page, expectError }) => {
  await testClock(page);
  expectError(0, '/api/settings/mail');
  await unanswered(page, '**/api/settings/mail');
  await page.goto('/#/settings/email');
  await page.getByRole('button', { name: /^(Set|Replace)$/ }).click();
  await page.getByRole('dialog').getByLabel('Password').fill('made-up');
  await page.getByRole('button', { name: 'Use this password' }).click();
  const sent = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await sent;
  await page.clock.runFor(61_000);
  await expect(page.locator('.savebar')).toContainText('may or may not have been saved');
  await expect(page.getByText('Will be replaced when you save')).toBeVisible();
});

const choose = (page, name) => page.getByRole('radio', { name }).click();
const field = (page, name) => page.getByRole('textbox', { name, exact: true });
const result = (page) => page.locator('.mail-status [role="status"]');
const stateRow = (page) => page.locator('.mail-status').first();
const stateLabel = (page) => stateRow(page).locator('.head span');
const testConnection = (page) => page.getByRole('button', { name: 'Test connection' }).click();

async function typeSecret(page, button, label, secret, use) {
  await page.getByRole('button', { name: button, exact: true }).click();
  await page.getByRole('dialog').getByLabel(label).fill(secret);
  await page.getByRole('button', { name: use }).click();
  // The dialog holds what was typed until it has gone.
  await expect(page.locator('input[type=password]')).toHaveCount(0);
}

// Everything the page holds, what is folded or typed too, but for the other choice's own card.
const words = (page, { savedMailbox } = {}) => page.evaluate((savedMailbox) => {
  const body = document.body.cloneNode(true);
  body.querySelector('[data-kind="imap"]').remove();
  // Until the change is saved, the status row is named for what is still saved.
  if (savedMailbox) body.querySelector('.mail-status .head').remove();
  return [body.textContent, ...[...document.querySelectorAll('input, textarea')].flatMap((x) => [x.value, x.placeholder])].join('\n');
}, savedMailbox);

async function noMailbox(page, when, allow) {
  expect(await words(page, allow), when).not.toMatch(/mailbox/i);
}

test('changing the kind and back keeps what was typed, and leaves nothing to save', async ({ page }) => {
  await open(page);
  await expect(page.getByRole('radio', { name: 'Mailbox (IMAP)' })).toBeChecked();
  const accept = field(page, 'Addresses to accept');
  const mailbox = await accept.inputValue();
  await choose(page, 'Amazon SES');
  await expect(field(page, 'Server')).toHaveCount(0);
  await expect(accept).toHaveValue('');
  await field(page, 'Bucket').fill('example-archive-inbox');
  await accept.fill('docs@inbox.example.com');
  await choose(page, 'Mailbox (IMAP)');
  await expect(field(page, 'Server')).not.toHaveValue('');
  await expect(accept).toHaveValue(mailbox);
  await expect(page.getByRole('button', { name: 'Save', exact: true })).toHaveCount(0);
  await choose(page, 'Amazon SES');
  await expect(field(page, 'Bucket')).toHaveValue('example-archive-inbox');
  await expect(accept).toHaveValue('docs@inbox.example.com');
});

test('the two kinds of inbox work from the keyboard as radio buttons do', async ({ page }) => {
  await open(page);
  const mailbox = page.getByRole('radio', { name: 'Mailbox (IMAP)' });
  const amazon = page.getByRole('radio', { name: 'Amazon SES' });
  await expect(amazon).toHaveAttribute('tabindex', '-1');
  await mailbox.press('ArrowDown');
  await expect(amazon).toBeChecked();
  await expect(amazon).toBeFocused();
  await expect(mailbox).toHaveAttribute('tabindex', '-1');
  await amazon.press('ArrowDown');
  await expect(mailbox).toBeChecked();
});

test('a test of the mailbox is not left beside the Amazon choice', async ({ page }) => {
  await open(page);
  await testConnection(page);
  await expect(result(page)).toContainText('Connected to the mailbox.');
  await choose(page, 'Amazon SES');
  await expect(result(page)).toHaveText('');
});

test('an answer about the mailbox that comes after Amazon SES is picked is not shown', async ({ page }) => {
  await open(page);
  let answer;
  const held = new Promise((r) => { answer = r; });
  await page.route('**/api/settings/mail/test', async (route) => { await held; await route.continue(); });
  const button = page.getByRole('button', { name: 'Test connection' });
  await button.click();
  await choose(page, 'Amazon SES');
  answer();
  await expect(button).toBeEnabled();
  await expect(result(page)).toHaveText('');
});

test('the status row and Check now speak of the saved mailbox while Amazon SES is only picked', async ({ page }) => {
  await open(page);
  await choose(page, 'Amazon SES');
  await expect(stateLabel(page)).toHaveText('Mailbox');
  // The reads that would end the check are never answered, so what it says meanwhile stays.
  let begun = false;
  await page.route('**/api/settings/mail/poll', (route) => { begun = true; return route.continue(); });
  await page.route('**/api/settings/mail', (route) => (begun ? undefined : route.continue()));
  await page.getByRole('button', { name: 'Check now' }).click();
  await expect(result(page)).toHaveText('Checking the mailbox…');
});

test('before an inbox is set up, the status row is named for the kind picked', async ({ page }) => {
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), server: '', bucket: '' } });
  });
  await open(page);
  await choose(page, 'Amazon SES');
  await expect(stateLabel(page)).toHaveText('Inbox');
  await expect(stateRow(page)).toContainText('Not set up yet.');
});

test('the steps say to enter the address under Addresses to accept', async ({ page }) => {
  await open(page);
  await choose(page, 'Amazon SES');
  await expect(page.locator('details.how').getByText('Fill in the fields below')).toContainText('Addresses to accept');
});

test('an Amazon inbox saved half way through the steps is not set up yet', async ({ page }) => {
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), kind: 'ses', bucket: 'example-inbox', region: '', access_key_id: '' } });
  });
  await open(page);
  await expect(stateRow(page)).toContainText('Not set up yet.');
});

test('the template downloads from the steps', async ({ page }) => {
  await open(page);
  await choose(page, 'Amazon SES');
  const [download] = await Promise.all([page.waitForEvent('download'), page.getByRole('link', { name: 'Download the template' }).click()]);
  expect(download.suggestedFilename()).toBe('archive-inbox.yaml');
  expect(require('node:fs').readFileSync(await download.path(), 'utf8')).toContain('AWS::S3::Bucket');
});

test('the last group says whether confirmation emails are on and leads to them', async ({ page }) => {
  let on = false;
  await page.route('**/api/settings/mail', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), confirmations: on } });
  });
  await open(page);
  const group = page.locator('.sgroup').filter({ hasText: 'An email once a document is filed' });
  await expect(group).toContainText('Off');
  await expect(group.getByRole('link', { name: 'Set up' })).toHaveAttribute('href', '#/settings/confirmations');
  on = true;
  await page.reload();
  await expect(group).toContainText('On');
  await expect(group.getByRole('link', { name: 'Change' })).toHaveAttribute('href', '#/settings/confirmations');
});

test.describe('with Amazon SES', () => {
  test.use({ ownStandin: true });

  test('is set up, checked and put right, and never shows a secret or calls the inbox a mailbox', async ({ page, standin }) => {
    test.slow();
    const { ses, mail } = standin.info;
    const answers = [];
    page.on('response', (r) => {
      if (new URL(r.url()).pathname.includes('/api/')) answers.push(r.text().catch(() => ''));
    });
    const noSecret = async (when) => {
      for (const secret of [ses.secret_key, mail.password]) {
        expect(await words(page), when).not.toContain(secret);
        expect((await Promise.all(answers)).join('\n'), when).not.toContain(secret);
      }
    };
    const count = async () => (await (await page.request.get('/api/documents')).json()).total;

    await open(page);
    await choose(page, 'Amazon SES');
    const steps = page.locator('details.how');
    await expect(steps).toHaveAttribute('open', '');
    await expect(page.locator('.sub').first()).toContainText('from this inbox');
    await expect(stateLabel(page)).toHaveText('Mailbox');
    await noMailbox(page, 'just chosen', { savedMailbox: true });
    await testConnection(page);
    await expect(result(page)).toContainText('Fill in the region, the bucket and the key first.');
    await noMailbox(page, 'a test with nothing filled in', { savedMailbox: true });

    for (const [name, value] of [['AWS region', ses.region], ['Bucket', ses.bucket], ['Folder in the bucket', ses.folder], ['Access key ID', ses.access_key_id], ['Addresses to accept', ses.accept_for]]) await field(page, name).fill(value);
    await typeSecret(page, 'Set', 'Secret access key', ses.secret_key, 'Use this key');
    await expect(page.getByText('Will be saved when you save')).toBeVisible();
    await noSecret('typed');
    await testConnection(page);
    await expect(result(page)).toContainText('Archive can open the bucket.');
    await page.getByRole('button', { name: 'Save', exact: true }).click();

    await expect(page.getByText(/^Saved \d/)).toBeVisible();
    await expect(steps).not.toHaveAttribute('open', '');
    await expect(stateLabel(page)).toHaveText('Inbox');
    await noSecret('saved');
    await noMailbox(page, 'saved');
    await choose(page, 'Mailbox (IMAP)');
    await expect(stateLabel(page)).toHaveText('Inbox');
    await expect(field(page, 'Addresses to accept')).toHaveValue(mail.accept_for);
    await choose(page, 'Amazon SES');

    const before = await count();
    await standin.control('/mail');
    await page.getByRole('button', { name: 'Check now' }).click();
    await expect(result(page)).toContainText(/new messages? read|Nothing new/);
    await expect.poll(count).toBe(before + 1);
    await expect(stateRow(page)).toContainText('Connected');
    await standin.control('/mail', { files: ['word'] });
    await expect(async () => {
      await page.reload();
      await expect(page.getByText('Recently skipped')).toBeVisible({ timeout: 1000 });
    }).toPass();
    await noMailbox(page, 'mail read and skipped');
    await noSecret('mail read');

    for (const [mode, sentence] of [
      ['badkey', 'Amazon doesn’t know this access key ID.'],
      ['badsecret', 'This secret access key does not belong to this access key ID.'],
      ['denied', 'Amazon doesn’t let this access key open the bucket.'],
      ['nobucket', 'There is no bucket with this name.'],
      ['region', 'This bucket is in another region. Check the AWS region.'],
      ['down', 'Can’t reach Amazon.'],
    ]) {
      await standin.control('/amazon', { mode });
      await testConnection(page);
      await expect(result(page), mode).toContainText(sentence);
      await noMailbox(page, mode);
    }

    await standin.control('/amazon', { mode: 'denied' });
    await page.getByRole('button', { name: 'Check now' }).click();
    await expect(result(page)).toContainText('open the bucket');
    await expect(stateRow(page)).toContainText(/open the bucket\. · last checked/);
    await expect(page.locator('.snav a[data-page="email"] .dot')).toHaveCount(1);
    await noMailbox(page, 'a failed check');
    await noSecret('a failed check');
    await standin.control('/amazon', { mode: 'ok' });

    const alert = page.getByRole('alert');
    await field(page, 'Bucket').fill(`${ses.bucket}-2`);
    await expect(alert).toHaveText(`New bucket: enter the secret access key again. The saved one is only for ${ses.bucket} and is removed when you save.`);
    await field(page, 'AWS region').fill('eu-central-1');
    await expect(alert).toContainText('New bucket');
    await field(page, 'Bucket').fill(ses.bucket);
    await expect(alert).toHaveText(`New region: enter the secret access key again. The saved one is only for ${ses.bucket} in ${ses.region} and is removed when you save.`);
    await noMailbox(page, 'another region');
    await typeSecret(page, 'Replace', 'Secret access key', ses.secret_key, 'Use this key');
    await expect(alert).toHaveCount(0);
    await expect(page.getByText('Will be replaced when you save')).toBeVisible();
    await noSecret('replaced');
  });
});
