const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { webkit } = require('@playwright/test');
const { job } = require('./legs');
const { drawOne } = require('./support/draw-one');
const { kind, made, startStandin } = require('./support/standin');

// Builds the stand-in program, beside which the tests keep the made-up Archive of each kind to copy.
module.exports = async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'archive-standin-bin-'));
  const bin = path.join(dir, 'standin');
  execFileSync('go', ['build', '-tags', 'dev,nodynamic,wasm2go', '-o', bin, './internal/devtools/standin'], {
    cwd: path.join(__dirname, '../..'),
    env: { ...process.env, CGO_ENABLED: '0' },
    stdio: 'inherit',
  });
  process.env.STANDIN_BIN = bin;
  // A CI job makes its kinds side by side now, as one at a time would leave the tests waiting for each.
  const { PROJECT, SHARD } = process.env;
  if (PROJECT && SHARD) {
    const kinds = [...job(PROJECT, SHARD).kinds].map((flags) => JSON.parse(flags));
    const drawn = PROJECT.startsWith('webkit') && kinds.find((flags) => !flags.includes('-empty'));
    // Each worker draws one too, so a failure here is left for a test to show.
    await Promise.all([...kinds.map((flags) => made(kind(flags))), drawn && drawFirst(drawn).catch(() => {})]);
  }
  return () => fs.rmSync(dir, { recursive: true, force: true });
};

// The first page WebKit draws on a machine takes it many seconds, and later ones do not: better now, beside the
// building, than with every worker waiting for it.
async function drawFirst(flags) {
  const standin = await startStandin(kind(flags));
  const browser = await webkit.launch();
  try {
    await drawOne(browser, standin);
  } finally {
    await browser.close();
    await standin.stop();
  }
}
