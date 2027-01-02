const { expect } = require('@playwright/test');

// The document is not wider than the window.
async function noSidewaysScroll(page) {
  const { width } = page.viewportSize();
  await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth), { message: 'document width' }).toBeLessThanOrEqual(width);
}

// Every animation that ends has ended; the endless ones (background, spinners) are left running.
async function settled(page) {
  await page.waitForFunction(() => document.getAnimations()
    .every((a) => a.playState !== 'running' || a.effect.getComputedTiming().endTime === Infinity));
}

const showText = (page) => page.getByRole('toolbar', { name: 'Document' }).getByRole('button', { name: 'Text', exact: true }).click();

// A phone keeps its search box out of sight until a Search is pressed.
async function searchBox(page) {
  const box = page.getByRole('combobox', { name: 'Search' });
  // The foot bar's, or the selection bar's while choosing.
  const press = page.getByRole('button', { name: 'Search', exact: true });
  await box.or(press).first().waitFor();
  // The button goes away as the box comes by itself, so a press that finds none looks for the box again.
  await expect(async () => {
    // Last, as the bar that the selection's replaces fades out for a moment.
    if (!await box.isVisible()) await press.last().click({ timeout: 2_000 });
  }).toPass();
  return box;
}

// A press on a paper of the Library shows it large, and Open there leads to its own page.
async function openPaper(page, paper) {
  await paper.click();
  await page.getByRole('dialog').getByRole('link', { name: 'Open', exact: true }).click();
}

// Every way to choose that has no place of its own is in a sheet, opened from under the search field.
async function openChoices(page) {
  await (await searchBox(page)).click();
  await page.getByRole('button', { name: 'More ways to choose' }).click();
  return page.getByRole('dialog', { name: 'Choose papers' });
}

// A phone's bar has no room for Trash and Settings: the account menu holds them.
async function openPage(page, name) {
  if (page.viewportSize().width >= 700) return page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name }).click();
  await page.getByRole('button', { name: /^Account/ }).click();
  return page.getByRole('menuitem', { name }).click();
}

// A wide window shows a document's details beside the paper; on any other, one line above it opens them in a sheet.
function besidePaper(page) {
  const { width, height } = page.viewportSize();
  return width >= 1060 && height >= 500;
}

// A sheet on its way out still holds its boxes for a moment, beside those of the next.
const gone = (page) => expect(page.locator('.leaving .doc-sheet')).toHaveCount(0);

// Returns where the details are, opening the sheet first where they are in one.
async function openDetails(page) {
  if (besidePaper(page)) return page.getByRole('complementary', { name: 'Details' });
  const sheet = page.getByRole('dialog', { name: 'Details' });
  await gone(page);
  if (!await sheet.isVisible()) await page.getByRole('button', { name: /All details$/ }).click();
  return sheet;
}

// Puts a sheet of details away, for what stands behind it. Beside the paper there is nothing to do.
async function closeDetails(page) {
  if (besidePaper(page)) return;
  const sheet = page.getByRole('dialog', { name: 'Details' });
  if (await sheet.isVisible()) await sheet.getByRole('button', { name: 'Close', exact: true }).click();
  await gone(page);
  // Closing it also takes a step back in history, and the browser can drop a Back pressed before that has landed.
  await expect.poll(() => page.evaluate(() => Boolean(history.state?.overlay))).toBe(false);
}

// A save is said by the sheet of the details while it is open, and by the page otherwise.
async function saveSaid(page, word) {
  const sheet = page.getByRole('dialog', { name: 'Details' });
  const where = await sheet.isVisible() ? sheet.getByRole('status') : page.locator('#savepill');
  return where.getByText(word, { exact: true });
}

// The bodies of every answer the page gets from a matching address. Each is read before the page has it, as the
// browser throws one away when the page is left.
async function keepAnswers(page, url) {
  const answers = [];
  await page.route(url, (route) => {
    const answer = (async () => {
      const response = await route.fetch();
      const body = await response.text();
      await route.fulfill({ response });
      return body;
    })();
    answers.push(answer);
    return answer;
  });
  return answers;
}

// A phone has what a document asks behind a line on its tabs; elsewhere it stands on the page or beside it.
async function openQuestion(page) {
  if (page.viewportSize().width >= 700) return;
  await page.locator('.nav button.ask-line').click();
  await expect(page.locator('[role="dialog"] .ask-sheet')).toBeVisible();
  // Past the moment in which a press on a question just shown is ignored.
  await pastMoment(page);
}

// Puts a phone's sheet of the question away, for what stands behind it.
async function closeQuestion(page) {
  if (page.viewportSize().width >= 700) return;
  await page.locator('[role="dialog"]:has(.ask-sheet)').getByRole('button', { name: 'Close', exact: true }).click();
  await expect(page.locator('.ask-sheet')).toHaveCount(0);
}

// A message leaves by itself after 3.5 s, or 7 s with a button, so a check that one is not there has to end first,
// or its leaving would pass it.
const SOON = { timeout: 2_000 };

// Waits out the moment in which a press on what has just come is ignored. It counts from when that is on the screen, so
// the wait is by the page's own clock, from its next paint.
const pastMoment = (page) => page.evaluate(() => new Promise((read) => requestAnimationFrame(() => setTimeout(() => setTimeout(read, 400)))));

// What has just come into its place on Activity drops a press for a moment, as it was meant for what stood there before.
async function ready(page) {
  // Activity shows its heading before it has been read.
  await expect(page.locator('.dk-main > .wait')).toHaveCount(0);
  // The pile shows before its question has been read: an empty card for the first one, then Skip marked busy.
  await expect(page.locator('.rv-bar:not([hidden]) .rv-hold, .rv-skip[aria-busy="true"]')).toHaveCount(0);
  await pastMoment(page);
}

// WebKit on a Mac moves to buttons and links only with Option+Tab, and a click there gives a button no focus.
const macWebkit = (page) => process.platform === 'darwin' && page.context().browser().browserType().name() === 'webkit';
const tabKey = (page) => (macWebkit(page) ? 'Alt+Tab' : 'Tab');
// A press that leaves the focus on the button: by the keyboard where a click would not.
const pressToFocus = (button) => (macWebkit(button.page()) ? button.press('Enter') : button.click());

module.exports = { tabKey, pressToFocus, pastMoment, ready, SOON, openQuestion, closeQuestion, keepAnswers, noSidewaysScroll, settled, showText, searchBox, openChoices, openPaper, openPage, besidePaper, openDetails, closeDetails, saveSaid };
