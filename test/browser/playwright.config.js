const { defineConfig } = require('@playwright/test');
const { testMatch } = require('./legs');

const laptop = { viewport: { width: 1440, height: 900 } };
const phone = { viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true };
// The stand-in's certificate is made up, and Chromium starts a request anew at each certificate error: with every
// connection busy loading pictures it gives up after 32 starts.
const chromium = { browserName: 'chromium', launchOptions: { args: ['--ignore-certificate-errors'] } };

module.exports = defineConfig({
  testDir: '.',
  testMatch: '*.spec.js',
  globalSetup: './global-setup.js',
  workers: process.env.CI ? 4 : 2,
  // A CI machine is full from start to end, so what a page or the server owes a test can come seconds late there.
  timeout: process.env.CI ? 60_000 : 30_000,
  expect: { timeout: process.env.CI ? 15_000 : 5_000 },
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  // A trace of every test doubles what each costs the machine, so CI runs what failed again to record it.
  use: { trace: 'off' },
  projects: [
    { name: 'chromium-laptop', use: { ...chromium, ...laptop } },
    { name: 'chromium-phone', use: { ...chromium, ...phone } },
    { name: 'webkit-laptop', use: { browserName: 'webkit', ...laptop } },
    { name: 'webkit-phone', use: { browserName: 'webkit', ...phone } },
    // SHARD, such as "2/6", is one CI job's share of each project's files (see legs.js).
  ].map((project) => (process.env.SHARD ? { ...project, testMatch: testMatch(project.name, process.env.SHARD) } : project)),
});
