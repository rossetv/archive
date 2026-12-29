const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll, keepAnswers } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const panel = (page) => page.getByRole('dialog', { name: 'Email' });
const tile = (page) => page.locator('.tile.t-email');
const press = (page, name) => panel(page).getByRole('button', { name, exact: true }).click();
const field = (page, name) => panel(page).getByRole('textbox', { name, exact: true });
const addresses = (page) => panel(page).locator('.sender .chip .cut');
const forged = (page) => panel(page).getByRole('switch', { name: 'Turn away forged senders' });
const result = (page) => panel(page).locator('.finish-area .result');
const open = async (page, address = '/#/settings/email') => {
  await page.goto(address);
  await expect(panel(page)).toBeVisible();
};
const mailbox = async (page) => {
  await open(page, '/#/settings/email/mailbox');
  await expect(panel(page).getByRole('heading', { name: 'Where does the post arrive?' })).toBeVisible();
};
// The bodies of the saves of the inbox the page sends.
const saves = (page) => {
  const sent = [];
  page.on('request', (r) => { if (r.method() === 'PUT' && new URL(r.url()).pathname === '/api/settings/mail') sent.push(r.postDataJSON()); });
  return sent;
};
// Answers the inbox, as saved, changed by fn.
const inbox = (page, fn) => page.route('**/api/settings/mail', async (route) => {
  const res = await route.fetch();
  const body = await res.json();
  fn(body);
  await route.fulfill({ response: res, json: body });
});

test('long addresses, names and subjects fit the window', async ({ page }) => {
  const long = 'averyveryverylongunbrokenmailboxnameindeed'.repeat(3);
  await inbox(page, (body) => {
    body.senders = [{ address: `${long}@example.com`, user: { id: 1, name: long } }];
    body.recent_skipped = [{ at: '2026-03-01T12:00:00Z', from: `${long}@example.com`, subject: long, outcome: 'held' }];
    Object.assign(body, { server: `${long}.example.com`, accept_for: `${long}@example.com`, password: { ...body.password, set: true } });
  });
  await open(page);
  await expect(addresses(page)).toHaveText(`${long}@example.com`);
  await panel(page).getByText('1 email left out this week').click();
  await noSidewaysScroll(page);
  await press(page, 'Change');
  await press(page, 'iCloud');
  await expect(panel(page).getByRole('alert')).toContainText(long);
  await noSidewaysScroll(page);
});

test('a mailbox that fails its test saves nothing, and saving it anyway says only that it is saved', async ({ page }) => {
  const sent = saves(page);
  await mailbox(page);
  await field(page, 'Then move the email to').fill('Kept');
  await panel(page).getByText('Rarely needed').waitFor();
  await field(page, 'Folder to read').fill('Nowhere');
  await press(page, 'Test and save');
  await expect(result(page)).toContainText('Nothing is saved.');
  expect(sent).toHaveLength(0);
});

test.describe('saved', () => {
  test.use({ ownStandin: true });

  test('an address saved late takes the keyboard from nobody', async ({ page }) => {
    let land;
    const held = new Promise((resolve) => { land = resolve; });
    await page.route('**/api/settings/mail', async (route) => {
      if (route.request().method() === 'PUT') await held;
      await route.fallback();
    });
    await open(page);
    await field(page, 'Another address').fill('late@example.com');
    await field(page, 'Another address').press('Enter');
    await forged(page).focus();
    land();
    await expect(addresses(page).filter({ hasText: 'late@example.com' })).toBeVisible();
    await expect(forged(page)).toBeFocused();
  });

  test('an address is added for a person and removed again, and the switch beside it sends none of a half-typed one', async ({ page }) => {
    const sent = saves(page);
    await open(page);
    // The panel is there before what it lists has been read.
    await expect(addresses(page)).not.toHaveCount(0);
    const before = await addresses(page).count();
    const add = field(page, 'Another address');
    await add.fill('robin');
    await press(page, 'Add');
    await expect(panel(page)).toContainText('Enter a whole address');
    expect(sent).toHaveLength(0);

    // Half typed, it is neither sent by the switch beside it nor lost without asking.
    await add.fill('half@example');
    await forged(page).click();
    await expect.poll(() => sent.length).toBe(1);
    expect(sent[0].senders).toHaveLength(before);
    await panel(page).getByRole('button', { name: 'Close', exact: true }).click();
    await expect(panel(page).getByRole('group', { name: 'Leave without saving?' })).toBeVisible();
    await press(page, 'Keep editing');

    await add.fill('*@Example.ORG');
    await panel(page).getByRole('combobox', { name: 'Files as' }).selectOption({ label: 'Sam' });
    await press(page, 'Add');
    await expect(addresses(page)).toHaveCount(before + 1);
    await expect(panel(page).locator('.sender', { hasText: 'Sam' })).toContainText('*@example.org');
    await press(page, 'Remove *@example.org');
    await expect(addresses(page)).toHaveCount(before);
    const stored = await (await page.request.get('/api/settings/mail')).json();
    expect(stored.senders.map((s) => s.address)).not.toContain('*@example.org');
  });

  test('an address whose first save got no answer shows as added once trying again works', async ({ page, expectError }) => {
    expectError(0, '/api/settings/mail');
    let lost = false;
    await page.route('**/api/settings/mail', (route) => {
      if (route.request().method() !== 'PUT' || lost) return route.fallback();
      lost = true;
      return route.abort();
    });
    await open(page);
    const add = field(page, 'Another address');
    await add.fill('robin@example.com');
    await press(page, 'Add');
    await press(page, 'Try again');
    await expect(addresses(page).filter({ hasText: 'robin@example.com' })).toBeVisible();
    await expect(add).toHaveValue('');
  });

  test('a new server says the saved password goes, and asks before it is dropped', async ({ page, expectError }) => {
    // A test without the password is refused, once for each press.
    expectError(400, '/api/settings/mail/test');
    expectError(400, '/api/settings/mail/test');
    const sent = saves(page);
    // The stand-in reaches no server but its own, so what another one would be sent is answered here.
    const stored = await (await page.request.get('/api/settings/mail')).json();
    await page.route('**/api/settings/mail', (route) => (route.request().method() === 'PUT' ? route.fulfill({ json: stored }) : route.fallback()));
    await mailbox(page);
    await expect(panel(page).getByText(/^Saved \d/)).toBeVisible();
    await field(page, 'Its incoming (IMAP) server').fill('imap.example.org');
    await expect(panel(page).getByRole('alert')).toContainText('New server: enter the password again.');
    await press(page, 'Test and save');
    await expect(result(page)).toContainText('Nothing is saved.');
    await press(page, 'Save anyway');
    const question = panel(page).getByRole('group', { name: 'Save without the password?' });
    await expect(question).toContainText('is removed');
    await question.getByRole('button', { name: 'Cancel' }).click();
    expect(sent).toHaveLength(0);

    await press(page, 'Test and save');
    await press(page, 'Save anyway');
    await question.getByRole('button', { name: 'Save anyway' }).click();
    await expect(panel(page).getByText('Saved.', { exact: true })).toBeVisible();
    expect(sent).toHaveLength(1);
    expect(sent[0]).not.toHaveProperty('password');
  });

  test('a mailbox that passes its test is saved and the page turns back', async ({ page }) => {
    await mailbox(page);
    await panel(page).getByRole('spinbutton', { name: 'Check every … minutes' }).fill('15');
    await press(page, 'Test and save');
    await expect(panel(page).getByText('Connected, and saved.')).toBeVisible();
    await expect(panel(page)).toContainText('every 15 minutes.');
  });
});

test('a mail fault only the health report knows is not told as one of the confirmation emails', async ({ page }) => {
  await page.route('**/api/health', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    Object.assign(body.parts.find((x) => x.key === 'email'), { state: 'bad', summary: 'Enter the mail password again.' });
    await route.fulfill({ response: res, json: body });
  });
  await page.goto('/#/settings');
  await expect(tile(page)).toContainText('Enter the mail password again.');
  await expect(tile(page)).not.toContainText('filed all the same');
  await tile(page).getByRole('button', { name: 'Enter it again' }).click();
  await expect(panel(page).getByLabel('App password', { exact: true })).toBeVisible();
});

test('the mailbox’s provider is named with the article it takes', async ({ page }) => {
  let server = 'imap.mail.me.com';
  await inbox(page, (mail) => { Object.assign(mail, { kind: 'imap', server }); });
  await open(page);
  await expect(panel(page)).toContainText('Archive checks an iCloud mailbox every');
  server = 'imap.gmail.com';
  await page.reload();
  await expect(panel(page)).toContainText('Archive checks a Gmail mailbox every');
});

test('a look at another provider keeps the name of one’s own server', async ({ page }) => {
  await mailbox(page);
  const server = field(page, 'Its incoming (IMAP) server');
  const own = await server.inputValue();
  expect(own).not.toBe('');
  await press(page, 'Gmail');
  await press(page, 'Another');
  await expect(server).toHaveValue(own);
});

test('what a check left out is listed at once', async ({ page }) => {
  let skipped = [];
  await inbox(page, (mail) => { mail.recent_skipped = skipped; });
  await open(page);
  await expect(panel(page).getByRole('button', { name: 'Check now' })).toBeVisible();
  await expect(panel(page).getByText(/left out this week/)).toHaveCount(0);
  skipped = [{ at: '2026-03-01T12:00:00Z', from: 'someone@example.com', subject: 'Minutes', outcome: 'held' }];
  await press(page, 'Check now');
  await expect(panel(page).getByText('1 email left out this week')).toBeVisible();
});

test('adding an address is not offered to someone who cannot see every collection', async ({ page }) => {
  await page.route('**/api/me', async (route) => {
    const response = await route.fetch();
    await route.fulfill({ response, json: { ...await response.json(), all_collections: false } });
  });
  await open(page);
  await expect(panel(page)).toContainText('Only someone who manages people and sees every collection can add an address.');
  await expect(field(page, 'Another address')).toHaveCount(0);
});

test('the port follows the security choice unless one was chosen by hand', async ({ page }) => {
  await mailbox(page);
  const port = panel(page).getByRole('textbox', { name: 'Port' });
  const security = panel(page).getByRole('combobox', { name: 'Security' });
  // The stand-in's mail server is on a port of its own, so the folded fields start open.
  await port.fill('993');
  await security.selectOption('starttls');
  await expect(port).toHaveValue('143');
  await port.fill('2525');
  await security.selectOption('tls');
  await expect(port).toHaveValue('2525');
});

test('rarely changed fields are folded away unless one of them is not the usual', async ({ page }) => {
  let changed = {};
  await inbox(page, (body) => Object.assign(body, { port: 143, security: 'none', read_folder: 'INBOX', trusted_authserv_id: '', recent_skipped: [] }, changed));
  await mailbox(page);
  const folder = field(page, 'Folder to read');
  await expect(folder).toBeHidden();
  await panel(page).getByText('Rarely needed').click();
  await expect(folder).toBeVisible();
  for (const odd of [{ port: 1143 }, { read_folder: 'Documents' }, { trusted_authserv_id: 'mx.example.com' }]) {
    changed = odd;
    await page.reload();
    await expect(folder, JSON.stringify(odd)).toBeVisible();
  }
});

test('a password that can no longer be read says so, on the panel and the tile', async ({ page }) => {
  await inbox(page, (body) => { body.password = { ...body.password, needs_reentry: true }; });
  await page.goto('/#/settings');
  await expect(tile(page)).toContainText('can’t be read any more');
  await tile(page).getByRole('button', { name: 'Enter it again' }).click();
  await expect(panel(page)).toContainText('it needs to be entered again');
});

test('“Enter it again” pressed with the keyboard, or its address, puts it in the password’s field', async ({ page }) => {
  await inbox(page, (body) => { body.password = { ...body.password, needs_reentry: true }; });
  const password = panel(page).getByLabel('App password', { exact: true });
  await page.goto('/#/settings');
  await tile(page).getByRole('button', { name: 'Enter it again' }).press('Enter');
  await expect(password).toBeFocused();
  await expect(password).toBeInViewport();
  await page.goto('about:blank');
  await open(page, '/#/settings/email/password');
  await expect(password).toBeFocused();
});

test('the tile waits for the letter rather than saying there is none', async ({ page }) => {
  let release;
  const held = new Promise((resolve) => { release = resolve; });
  await page.route('**/api/settings/letter', async (route) => { await held; await route.continue(); });
  await page.goto('/#/settings');
  await expect(tile(page)).toBeVisible();
  await expect(tile(page)).not.toContainText(/No letterbox|Nothing has come in|Send documents to/);
  release();
  await expect(tile(page)).toContainText('Send documents to');
});

test('Check now says how it ended, keeps the keyboard, and tells of a mailbox that is out of reach', async ({ page, standin }) => {
  await open(page);
  const button = panel(page).getByRole('button', { name: /Check now|Checking|Nothing new|new letter/ });
  await button.press('Enter');
  await expect(button).toHaveText('Nothing new');
  await expect(button).toBeFocused();
  await standin.control('/mailserver', { mode: 'down' });
  await expect(button).toHaveText('Check now');
  await button.click();
  await expect(panel(page).locator('.trouble')).toContainText('Could not reach the mail server');
  await standin.control('/mailserver', { mode: 'ok' });
});

test('a letter still being read is waited for and then drops into the box', async ({ page }) => {
  let pressed = false;
  let asked = 0;
  await page.route('**/api/settings/letter', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    // What the check asks finds one still being read, and after that it is there.
    if (pressed) asked += 1;
    if (asked === 1) return route.fulfill({ response: res, json: { ...body, reading: true } });
    if (asked > 1) {
      body.letter = { id: 999, title: 'A made-up letter', by: { id: 1, name: 'Alex Example' }, when: new Date().toISOString(), collection: { id: 1, name: 'Household' }, lines: [] };
      body.reading = false;
    }
    return route.fulfill({ response: res, json: body });
  });
  await open(page);
  pressed = true;
  await press(page, 'Check now');
  await expect(panel(page).locator('.came b')).toHaveText('A made-up letter');
  await expect(panel(page).locator('.art-letter strong')).toHaveText('A made-up letter');
});

test('the template downloads from the steps', async ({ page }) => {
  await mailbox(page);
  await press(page, 'Amazon SES, at my own domain');
  const [download] = await Promise.all([page.waitForEvent('download'), panel(page).getByRole('link', { name: 'Download the template' }).click()]);
  expect(download.suggestedFilename()).toBe('archive-inbox.yaml');
  expect(require('node:fs').readFileSync(await download.path(), 'utf8')).toContain('AWS::S3::Bucket');
});

test.describe('with Amazon SES', () => {
  test.use({ ownStandin: true });

  test('is set up, checked and put right, never shows a secret, and does not call the inbox a mailbox', async ({ page, standin }) => {
    test.slow();
    const { ses, mail } = standin.info;
    const answers = await keepAnswers(page, '**/api/**');
    const noSecret = async (when) => {
      expect(answers.length, when).toBeGreaterThan(0);
      const shown = await page.evaluate(() => [...document.querySelectorAll('input:not([type=password]), textarea')].map((x) => x.value).join('\n'));
      const everything = [await page.content(), shown, ...await Promise.all(answers)].join('\n');
      for (const secret of [ses.secret_key, mail.password]) expect(everything, when).not.toContain(secret);
    };
    const count = async () => (await (await page.request.get('/api/documents')).json()).total;

    await mailbox(page);
    await press(page, 'Amazon SES, at my own domain');
    const steps = panel(page).locator('details.how');
    await expect(steps).toHaveAttribute('open', '');
    for (const [name, value] of [['AWS region', ses.region], ['Bucket', ses.bucket], ['Folder in the bucket', ses.folder], ['Access key ID', ses.access_key_id], ['Addresses it accepts', ses.accept_for]]) await field(page, name).fill(value);
    await panel(page).getByLabel('Secret access key', { exact: true }).fill(ses.secret_key);
    await noSecret('typed');
    await press(page, 'Test and save');
    await expect(panel(page).getByText('Connected, and saved.')).toBeVisible();
    await expect(panel(page).getByText(/^Archive collects post from Amazon/)).toBeVisible();
    await noSecret('saved');

    const before = await count();
    await standin.control('/mail');
    await press(page, 'Check now');
    await expect.poll(count).toBe(before + 1);
    await expect(panel(page).getByRole('button', { name: /new letter|Nothing new/ })).toBeVisible();
    await standin.control('/mail', { files: ['word'] });
    await expect(async () => {
      await page.reload();
      await expect(panel(page).getByText(/left out this week/)).toBeVisible({ timeout: 1000 });
    }).toPass();
    expect(await panel(page).textContent()).not.toMatch(/mailbox/i);

    await press(page, 'Change');
    for (const [mode, sentence] of [
      ['badkey', 'Amazon doesn’t know this access key ID.'],
      ['badsecret', 'This secret access key does not belong to this access key ID.'],
      ['denied', 'Amazon doesn’t let this access key open the bucket.'],
      ['nobucket', 'There is no bucket with this name.'],
      ['region', 'This bucket is in another region. Check the AWS region.'],
      ['down', 'Can’t reach Amazon.'],
    ]) {
      await standin.control('/amazon', { mode });
      await press(page, 'Test and save');
      await expect(result(page), mode).toContainText(sentence);
    }
    await standin.control('/amazon', { mode: 'ok' });

    const alert = panel(page).getByRole('alert');
    await field(page, 'Bucket').fill(`${ses.bucket}-2`);
    await expect(alert.filter({ hasText: 'New bucket' })).toHaveText(`New bucket: enter the secret access key again. The saved one is only for ${ses.bucket} and is removed when you save.`);
    await field(page, 'Bucket').fill(ses.bucket);
    await field(page, 'AWS region').fill('eu-central-1');
    await expect(alert.filter({ hasText: 'New region' })).toHaveText(`New region: enter the secret access key again. The saved one is only for ${ses.bucket} in ${ses.region} and is removed when you save.`);
    await noSecret('another region');
  });
});
