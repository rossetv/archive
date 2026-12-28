const { test, expect } = require('./support/fixtures');
const { noSidewaysScroll } = require('./support/helpers');

test.describe.configure({ mode: 'parallel' });

const part = (key, state, summary, more = {}) => ({ key, title: key, state, summary, link: key === 'files' ? '' : `#/settings/${key}`, ...more });
const well = [
  part('email', 'ok', 'Connected'), part('ai', 'ok', 'Working'), part('claude', 'ok', 'Last used for Alex'),
  part('signin', 'info', 'Archive’s own: passkey'), part('rules', 'info', '2 instructions'), part('attributes', 'info', '5 of up to 12 on'),
  part('files', 'ok', 'PDFs and photos are opened closed off from the rest'),
];
const answer = async (page, health) => {
  await page.route('**/api/health', (route) => route.fulfill({ json: health }));
  await page.goto('/#/settings/overview');
  await expect(panel(page).locator('.item').first()).toBeVisible();
};
const panel = (page) => page.locator('.p-overview');
const title = (page) => panel(page).getByRole('heading', { level: 2 });
const items = (page) => panel(page).locator('.item');

test('all is well: the title says so, and each part that works has a way to it', async ({ page }) => {
  await answer(page, { parts: well });
  await expect(title(page)).toHaveText('Everything is working');
  await expect(items(page).locator('b')).toHaveText(['Post is coming in', 'The AI answers', 'Claude is connected', 'Sign-in is safe', 'Files open safely']);
  await expect(items(page).filter({ hasText: 'Files open safely' }).getByRole('link')).toHaveCount(0);
  await items(page).filter({ hasText: 'Claude is connected' }).getByRole('link', { name: 'Show' }).click();
  await expect(page.getByRole('dialog', { name: 'Claude', exact: true })).toBeVisible();
});

test('it does not say everything is working while something is not', async ({ page }) => {
  const parts = well.map((p) => (p.key === 'files' ? part('files', 'warn', 'This server cannot close off PDFs.') : p));
  await answer(page, { parts });
  await expect(title(page)).toHaveText('1 thing needs you');
  await expect(items(page).first()).toContainText('This server cannot close off PDFs.');
  await expect(items(page).filter({ hasText: 'Files open safely' })).toHaveCount(0);
});

test('two parts of one place are one row, with what is wrong in either, and problems come first', async ({ page }) => {
  const parts = [
    part('email', 'bad', 'Enter the mail password again.', { fault: 'needs_password' }),
    part('confirmations', 'bad', 'The emails cannot be sent', { link: '#/settings/confirmations' }),
    part('rules', 'info', '2 instructions'), part('attributes', 'bad', 'The details could not be read'),
    part('ai', 'ok', 'Working'),
  ];
  await answer(page, { parts, todo: [{ key: 'claude', text: 'Connect Claude, to find and file documents by asking', link: '#/settings/claude' }] });
  await expect(title(page)).toHaveText('2 things need you');
  await expect(items(page).locator('b')).toHaveText(['Enter the mail password again.', 'The details could not be read', 'Connect Claude', 'The AI answers']);
  await expect(items(page).first()).toContainText('The emails cannot be sent');
  await expect(items(page).first().getByRole('link', { name: 'Enter it again' })).toBeVisible();
  await noSidewaysScroll(page);
});

test('what is left to set up is told with a button to do it', async ({ page }) => {
  await answer(page, {
    parts: [part('claude', 'info', 'Nobody has connected yet')],
    todo: [
      { key: 'mail_sender', text: 'Say whose email is let in', link: '#/settings/email' },
      { key: 'unknown_files', text: '12 stored files belong to no document. Look first', link: 'https://github.com/rossetv/archive/blob/main/docs/backup.md#files-no-document-knows' },
      { key: 'clean_up', text: 'The nightly clean-up could not go through every stored file. The log says why', link: 'https://github.com/rossetv/archive/blob/main/docs/backup.md#files-no-document-knows' },
      { key: 'claude', text: 'Connect Claude, to find and file documents by asking', link: '#/settings/claude' },
    ],
  });
  await expect(title(page)).toHaveText('4 things left to set up');
  await expect(items(page).filter({ hasText: 'Claude is connected' })).toHaveCount(0);
  await expect(items(page).locator('b')).toHaveText(['Say whose email is let in', '12 stored files belong to no document', 'The nightly clean-up could not go through every stored file', 'Connect Claude']);
  await expect(panel(page).getByRole('link', { name: 'Read how' })).toHaveCount(2);
  await panel(page).getByRole('link', { name: 'Show me how' }).click();
  await expect(page.getByRole('dialog', { name: 'Claude', exact: true })).toBeVisible();
});

test('a connection left unused for a month is not told as connected', async ({ page }) => {
  await answer(page, { parts: [part('claude', 'info', 'Last used for Alex', { at: '2026-01-05T10:00:00Z' }), part('files', 'ok', 'Closed off')] });
  await expect(title(page)).toHaveText('Everything is working');
  await expect(panel(page)).not.toContainText('Claude is connected');
});
