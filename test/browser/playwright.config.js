const { defineConfig } = require('@playwright/test');

const laptop = { viewport: { width: 1440, height: 900 } };
const phone = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };

module.exports = defineConfig({
  testDir: '.',
  testMatch: '*.spec.js',
  globalSetup: './global-setup.js',
  workers: 2,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: { trace: 'retain-on-failure' },
  projects: [
    { name: 'chromium-laptop', use: { browserName: 'chromium', ...laptop } },
    { name: 'chromium-phone', use: { browserName: 'chromium', ...phone } },
    { name: 'webkit-laptop', use: { browserName: 'webkit', ...laptop } },
    { name: 'webkit-phone', use: { browserName: 'webkit', ...phone } },
  ],
});
