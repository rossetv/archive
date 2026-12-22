const { spawn } = require('node:child_process');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

const listen = (port) => new Promise((resolve, reject) => {
  const server = net.createServer().once('error', reject);
  server.listen(port, '127.0.0.1', () => resolve(server));
});

// A free port whose neighbour is free too (with -tls the stand-in serves https on port+1). It is picked
// below the range the system hands out, or the stand-in's own listeners could take it first.
async function freePort() {
  for (;;) {
    const port = 20000 + Math.floor(Math.random() * 12000);
    const taken = await Promise.all([port, port + 1].map((p) => listen(p).then((server) => { server.close(); return false; }, () => true)));
    if (!taken.includes(true)) return port;
  }
}

// Starts one Archive with made-up data in its own folder and resolves once it serves.
async function startStandin(flags) {
  const data = fs.mkdtempSync(path.join(os.tmpdir(), 'archive-standin-'));
  const port = await freePort();
  const log = path.join(data, 'standin.log');
  const out = fs.openSync(log, 'w');
  // https, because WebKit drops the Secure session cookie over plain http, even on localhost.
  const child = spawn(process.env.STANDIN_BIN, ['-data', data, '-port', String(port), '-tls', ...flags], { stdio: ['ignore', out, out] });
  fs.closeSync(out);
  const exited = new Promise((resolve) => child.once('exit', resolve));
  const kill = () => child.kill('SIGKILL');
  process.once('exit', kill);

  const stop = async () => {
    child.kill('SIGTERM');
    const timer = setTimeout(kill, 10_000);
    await exited;
    clearTimeout(timer);
    process.off('exit', kill);
    fs.rmSync(data, { recursive: true, force: true });
  };

  const ready = path.join(data, 'standin.json');
  for (;;) {
    try {
      // The file may be caught half written; the next look reads it whole.
      const info = JSON.parse(fs.readFileSync(ready, 'utf8'));
      // Drives the fake AI and mail, e.g. control('/ai', { mode: 'error400' }).
      const control = async (to, body = {}) => {
        const res = await fetch(info.control + to, { method: 'POST', body: JSON.stringify(body), signal: AbortSignal.timeout(10_000) });
        if (!res.ok) throw new Error(`${to}: ${res.status} ${await res.text()}`);
        return res.json();
      };
      return { info, url: info.url, control, stop };
    } catch {
      if (child.exitCode !== null || child.signalCode !== null) {
        const tail = fs.readFileSync(log, 'utf8').split('\n').slice(-20).join('\n');
        await stop();
        throw new Error(`the stand-in stopped before it was ready:\n${tail}`);
      }
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
  }
}

module.exports = { startStandin };
