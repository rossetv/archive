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

module.exports = { noSidewaysScroll, settled };
