const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');

// Builds the stand-in program, beside which the tests keep the made-up Archive of each kind to copy.
module.exports = () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'archive-standin-bin-'));
  const bin = path.join(dir, 'standin');
  execFileSync('go', ['build', '-tags', 'dev,nodynamic,wasm2go', '-o', bin, './internal/devtools/standin'], {
    cwd: path.join(__dirname, '../..'),
    env: { ...process.env, CGO_ENABLED: '0' },
    stdio: 'inherit',
  });
  process.env.STANDIN_BIN = bin;
  return () => fs.rmSync(dir, { recursive: true, force: true });
};
