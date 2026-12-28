const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { webkit } = require('@playwright/test');
const { job } = require('./legs');
const { drawOne } = require('./support/draw-one');
const { kind, made, startStandin } = require('./support/standin');

// Builds the stand-in program, beside which the tests keep the made-up Archive of each kind to copy.
function build() {
  const bin = path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'archive-standin-bin-')), 'standin');
  execFileSync('go', ['build', '-tags', 'dev,nodynamic,wasm2go', '-o', bin, './internal/devtools/standin'], {
    cwd: path.join(__dirname, '../..'),
    env: { ...process.env, CGO_ENABLED: '0' },
    stdio: 'inherit',
  });
  return bin;
}

// The kinds a CI job needs. It makes them side by side first, as one at a time would leave the tests waiting for each.
const { PROJECT, SHARD } = process.env;
const kinds = PROJECT && SHARD ? [...job(PROJECT, SHARD).kinds].map((flags) => JSON.parse(flags)) : [];
const makeKinds = () => Promise.all(kinds.map((flags) => made(kind(flags))));

module.exports = async () => {
  // A CI job has built it already, with its kinds, while the image with the browsers was on its way.
  const built = process.env.STANDIN_BIN;
  process.env.STANDIN_BIN ??= build();
  const drawn = PROJECT?.startsWith('webkit') && kinds.find((flags) => !flags.includes('-empty'));
  // Each worker draws one too, so a failure here is left for a test to show.
  await Promise.all([makeKinds(), drawn && drawFirst(drawn).catch(() => {})]);
  return () => built || fs.rmSync(path.dirname(process.env.STANDIN_BIN), { recursive: true, force: true });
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

// Run by itself, it makes all this ahead of the tests and prints where: what they need in STANDIN_BIN.
if (require.main === module) {
  process.env.STANDIN_BIN = build();
  makeKinds().then(() => console.log(process.env.STANDIN_BIN));
}
