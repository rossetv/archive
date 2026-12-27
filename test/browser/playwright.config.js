const { defineConfig } = require('@playwright/test');
const { testMatch } = require('./legs');

const laptop = { viewport: { width: 1440, height: 900 } };
const phone = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };

module.exports = defineConfig({
  testDir: '.',
  testMatch: '*.spec.js',
  globalSetup: './global-setup.js',
  workers: process.env.CI ? 4 : 2,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  // A trace of every test doubles what each costs the machine, so CI runs what failed again to record it.
  use: { trace: 'off', screenshot: 'only-on-failure' },
  projects: [
    { name: 'chromium-laptop', use: { browserName: 'chromium', ...laptop } },
    { name: 'chromium-phone', use: { browserName: 'chromium', ...phone } },
    { name: 'webkit-laptop', use: { browserName: 'webkit', ...laptop } },
    { name: 'webkit-phone', use: { browserName: 'webkit', ...phone } },
    // SHARD, such as "2/6", is one CI job's share of each project's files (see legs.js).
  ].map((project) => (process.env.SHARD ? { ...project, testMatch: testMatch(project.name, process.env.SHARD) } : project)),
});
