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

// A phone's bar has no room for the switch from the pages to their text: its menu holds it.
async function showText(page) {
  if (page.viewportSize().width >= 700) return page.getByRole('button', { name: 'Text', exact: true }).click();
  await page.getByRole('button', { name: 'More actions' }).click();
  return page.getByRole('menuitem', { name: 'Show text' }).click();
}

// A phone keeps its search box out of sight until a Search is pressed.
async function searchBox(page) {
  const box = page.getByRole('searchbox', { name: 'Search' });
  // The foot bar's, or the selection bar's while choosing.
  const press = page.getByRole('button', { name: 'Search', exact: true });
  await box.or(press).first().waitFor();
  // Last, as the bar that the selection's replaces fades out for a moment.
  if (!await box.isVisible()) await press.last().click();
  return box;
}

// A phone's bar has no room for Trash and Settings: the account menu holds them.
async function openPage(page, name) {
  if (page.viewportSize().width >= 700) return page.getByRole('navigation', { name: 'Main' }).getByRole('link', { name }).click();
  await page.getByRole('button', { name: /^Account/ }).click();
  return page.getByRole('menuitem', { name }).click();
}

module.exports = { noSidewaysScroll, settled, showText, searchBox, openPage };
