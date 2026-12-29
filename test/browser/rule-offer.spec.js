// Clearer words for a rule that keeps causing questions: offered beside the Review card and in Settings, Filing.
// What the server offers is made up here; how it works one out is tested in Go.
const { test, expect } = require('./support/fixtures');
const { bar, rows } = require('./support/pile');
const { ready } = require('./support/helpers');

test.use({ standinFlags: ['-attributes', 'settings'] });
test.describe.configure({ mode: 'parallel' });

const NAME = 'A clearer rule for Account';
const account = { id: 7, subject: { kind: 'attribute', key: 'account', name: 'Account' }, was: 'The account number with whoever sent the paper.', words: 'The account number with whoever sent the paper, the one on every letter.', reason: 'Many papers print two numbers.', papers: 7 };
const button = (scope, name) => scope.getByRole('button', { name, exact: true });
const opener = (page) => button(bar(page), NAME);
const panel = (page) => page.getByRole('dialog', { name: NAME });
const toast = (page) => page.locator('.toasts');

// Every paper asks its date, with the offer, or without while offered() gives none.
async function card(page, offered = () => account, change) {
  await rows(page, change);
  await page.route(/\/api\/documents\/\d+\/review$/, async (route) => {
    const clearer = await offered();
    const doubt = { field: 'date', why: 'Two dates appear on it', guess: null, others: [{ value: '2025-06-03' }], ...(clearer && { clearer }) };
    await route.fulfill({ json: { cause: 'doubt', can_retry: false, reason: 'Not sure', doubts: [doubt] } });
  });
  await page.goto('/#/activity');
  await ready(page);
}

// The presses that reach the server, which answers as told.
async function presses(page, status = 204) {
  const sent = [];
  await page.route('**/api/rule-offers/*/*', (route) => {
    sent.push(route.request().url().replace(/.*\/api\//, ''));
    return route.fulfill(status === 204 ? { status } : { status, json: { error: 'It has changed.', stale: true } });
  });
  return sent;
}

// Where the answers stand within the card, which is what a finger or a pointer aims by.
async function places(page) {
  await expect(bar(page).locator('.rv-answers button').first()).toBeVisible();
  return bar(page).evaluate((el) => {
    const card = el.getBoundingClientRect();
    return [...el.querySelectorAll('.rv-answers button, .rv-skip')].map((b) => {
      const r = b.getBoundingClientRect();
      return [r.left - card.left, r.top - card.top, r.width].map(Math.round);
    });
  });
}

test('the offer never opens by itself and leaves every answer where it stands', async ({ page }) => {
  let offer = null;
  await card(page, () => offer);
  await expect(opener(page)).toHaveCount(0);
  const without = await places(page);

  offer = account;
  await page.reload();
  await expect(opener(page)).toHaveAttribute('aria-expanded', 'false');
  await expect(panel(page)).toHaveCount(0);
  expect(await places(page)).toEqual(without);
  await opener(page).click();
  await expect(panel(page)).toContainText(account.was);
  await expect(panel(page).locator('mark')).toContainText('every letter');
  await expect(panel(page).locator('del')).toHaveText('paper.');
  expect(await places(page)).toEqual(without);
});

test('an offer that comes while a box is open waits for it to close, and the box stays put', async ({ page }) => {
  let offer = null;
  await card(page, () => offer);
  await button(bar(page), 'Skip').click();
  await ready(page);
  // Read again on the way back, and answered once the box is open.
  let come;
  offer = new Promise((resolve) => { come = resolve; });
  await button(bar(page), 'Back').click();
  await ready(page);
  await button(bar(page), 'Another date…').click();
  const box = bar(page).getByLabel('Date', { exact: true });
  const top = () => box.evaluate((el) => el.getBoundingClientRect().top);
  const was = await top();
  const read = page.waitForResponse(/\/review$/);
  come(account);
  await (await read).finished();
  await page.evaluate(() => new Promise((drawn) => { requestAnimationFrame(() => requestAnimationFrame(drawn)); }));
  expect(Math.abs(await top() - was)).toBeLessThan(1);
  await button(bar(page), 'Cancel').click();
  await expect(opener(page)).toBeVisible();
});

// Opened on a phone with words so long that the question goes out of sight above it.
async function openedLong(page) {
  const long = 'Give the number that comes back on every letter, not the number of this one paper. '.repeat(5);
  await card(page, () => ({ ...account, was: long, words: long + 'Then any other that is printed.' }));
  const heading = bar(page).locator('.rv-q h2');
  // A desk with much below the card, or the page would fall back by itself as it gets shorter.
  await page.evaluate(() => {
    const below = document.createElement('div');
    below.style.height = '2000px';
    document.getElementById('page').append(below);
  });
  await opener(page).click();
  await expect(panel(page)).toBeInViewport({ ratio: 0.6 });
  await expect(heading).not.toBeInViewport();
  return heading;
}

test('closing it on a phone comes back to the question, unless the person has scrolled away', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'two columns have room beside the card');
  const heading = await openedLong(page);
  // By the keyboard: a click may itself scroll to what it presses.
  await page.keyboard.press('Escape');
  // Below what lies over the top of the page.
  await expect.poll(async () => (await heading.boundingBox()).y).toBeGreaterThan(60);

  await opener(page).click();
  await expect(panel(page)).toBeInViewport({ ratio: 0.6 });
  await expect(heading).not.toBeInViewport();
  await page.evaluate(() => scrollTo({ top: document.documentElement.scrollHeight, behavior: 'instant' }));
  await expect(panel(page)).not.toBeInViewport();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await expect(heading).not.toBeInViewport();
});

test('Skip on a phone with the offer open brings the next question into sight', async ({ page, isMobile }) => {
  test.skip(!isMobile, 'two columns have room beside the card');
  const heading = await openedLong(page);
  const paper = bar(page).locator('.rv-name');
  const first = await paper.textContent();
  // In the page: a click may itself scroll to what it presses.
  await button(bar(page), 'Skip').evaluate((el) => el.click());
  await expect(paper).not.toHaveText(first);
  await expect(panel(page)).toHaveCount(0);
  // Below what lies over the top of the page.
  await expect.poll(async () => (await heading.boundingBox()).y).toBeGreaterThan(60);
});

test('Escape closes only the offer and gives its button the keyboard, and the next question closes it', async ({ page }) => {
  await card(page);
  await opener(page).click();
  await expect(panel(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await expect(opener(page)).toBeFocused();

  await opener(page).click();
  const paper = bar(page).locator('.rv-name');
  const first = await paper.textContent();
  await button(bar(page), 'Skip').click();
  // The next paper asks the same, with the same words offered.
  await expect(paper).not.toHaveText(first);
  await expect(opener(page)).toBeVisible();
  await expect(panel(page)).toHaveCount(0);
});

test('Tab comes to the offer after every answer and before Skip', async ({ page, browserName, isMobile }) => {
  test.skip(browserName !== 'chromium' || isMobile, 'a keyboard that tabs through buttons');
  await card(page);
  await bar(page).locator('.rv-answers button').last().focus();
  await page.keyboard.press('Tab');
  await expect(opener(page)).toBeFocused();
  await page.keyboard.press('Tab');
  await expect(button(bar(page), 'Skip')).toBeFocused();
});

test('the larger pile keeps its Escape until the offer is closed', async ({ page, isMobile }) => {
  test.skip(isMobile, 'a phone is not offered it there');
  await card(page);
  await page.getByRole('button', { name: /larger$/ }).click();
  await opener(page).click();
  await page.keyboard.press('Escape');
  await expect(panel(page)).toHaveCount(0);
  await expect(page).toHaveURL(/#\/review/);
  await page.keyboard.press('Escape');
  await expect(page).toHaveURL(/#\/activity/);
});

test('on the last paper the foot holds the offer', async ({ page }) => {
  await card(page, undefined, (docs) => docs.slice(0, 1));
  await expect(opener(page)).toBeVisible();
});

test('"Use this" takes the offer away, and Undo brings it back', async ({ page }) => {
  const sent = await presses(page);
  await card(page);
  await opener(page).click();
  await button(panel(page), 'Use this').click();
  await expect(toast(page)).toContainText('Rule saved. New papers follow it.');
  await expect(opener(page)).toHaveCount(0);
  await toast(page).getByRole('button', { name: 'Undo' }).click();
  await expect(opener(page)).toBeVisible();
  expect(sent).toEqual(['rule-offers/7/use', 'rule-offers/7/undo']);
});

test('"Keep mine" sends no words and takes the offer away', async ({ page }) => {
  const sent = await presses(page);
  await card(page);
  await opener(page).click();
  await button(panel(page), 'Keep mine').click();
  await expect(opener(page)).toHaveCount(0);
  await expect(panel(page)).toHaveCount(0);
  expect(sent).toEqual(['rule-offers/7/keep']);
});

test('words for a rule that has changed since are not saved, and the rule can be seen', async ({ page, expectError }) => {
  expectError(409, '/api/rule-offers/7/use');
  await presses(page, 409);
  await card(page);
  await opener(page).click();
  await button(panel(page), 'Use this').click();
  await expect(toast(page)).toContainText('Not saved: the rule has changed since.');
  await expect(opener(page)).toHaveCount(0);
  await toast(page).getByRole('button', { name: 'See the rule' }).click();
  await expect(page).toHaveURL(/#\/settings\/attributes\/account$/);
});

test.describe('in Settings', () => {
  // The offers there are by detail, each gone once it has been pressed.
  async function offers(page) {
    const sent = await presses(page);
    const { attributes } = await (await page.request.get('/api/attributes')).json();
    const { rules } = await (await page.request.get('/api/rules')).json();
    const line = rules[0];
    const byField = {
      account: { ...account, was: attributes.find((a) => a.key === 'account').rule },
      date: { id: 8, subject: { kind: 'line', id: line.id, line: 1, name: '' }, was: line.text, words: `${line.text} On a renewal, the day it was written.`, reason: 'Renewals print two days.', papers: 9 },
    };
    await page.route('**/api/rule-offers?*', (route) => {
      const offer = byField[new URL(route.request().url()).searchParams.get('field')];
      return route.fulfill({ json: { offer: offer && !sent.some((s) => s.startsWith(`rule-offers/${offer.id}/`)) ? offer : null } });
    });
    return { sent, byField };
  }

  test('a detail is marked in the list and offers the words under its rule', async ({ page }) => {
    const { sent, byField } = await offers(page);
    await page.goto('/#/settings/attributes');
    const row = page.locator('.p-filing .index-card div').filter({ has: page.getByRole('button', { name: 'Open Account' }) });
    await expect(row).toContainText('Could be clearer');
    await page.getByRole('button', { name: 'Open Account' }).click();
    const offered = page.locator('.sb-advised');
    await expect(offered).toContainText('This could be clearer:');
    await expect(offered).toContainText(byField.account.words);
    await expect(offered).toContainText('Asked about or corrected on 7 papers');
    await button(offered, 'Keep mine').click();
    await expect(offered).not.toContainText(byField.account.words);
    expect(sent).toEqual(['rule-offers/7/keep']);
  });

  test('a line offers the words open beneath it, is not counted to look at, and saves them', async ({ page }) => {
    const { sent, byField } = await offers(page);
    await page.goto('/#/settings/rules');
    const first = page.locator('.p-filing .sb-line').first();
    await expect(first).toContainText('Could be better.');
    await expect(first).toContainText(byField.date.words);
    await expect(page.getByRole('button', { name: /lines? .*to look at/ })).toHaveCount(0);
    await button(first, 'Use this').click();
    await expect(first).not.toContainText(byField.date.words);
    expect(sent).toEqual(['rule-offers/8/use']);
  });

  test('a rule that can’t work says that before it offers anything', async ({ page }) => {
    const { byField } = await offers(page);
    await page.route('**/api/rule-advice?list=filing', async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const broken = { text: byField.date.was, verdict: 'broken', reason: 'Filing cannot send emails.', rewrite: '', note: '', kept: false, due: false, failed: false };
      await route.fulfill({ response, json: { ...json, advice: [broken] } });
    });
    await page.goto('/#/settings/rules');
    const first = page.locator('.p-filing .sb-line').first();
    await expect(first).toContainText('Can’t work');
    await expect(first).not.toContainText(byField.date.words);
  });
});
