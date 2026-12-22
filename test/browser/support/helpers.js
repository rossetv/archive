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

module.exports = { noSidewaysScroll, settled, showText };
