const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { job } = require('./legs');
const { kind, made } = require('./support/standin');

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
  if (PROJECT && SHARD) await Promise.all([...job(PROJECT, SHARD).kinds].map((flags) => made(kind(JSON.parse(flags)))));
  return () => fs.rmSync(dir, { recursive: true, force: true });
};
