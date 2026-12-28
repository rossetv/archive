const { spawn } = require('node:child_process');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { request } = require('@playwright/test');

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
const tail = (data) => fs.readFileSync(path.join(data, 'standin.log'), 'utf8').split('\n').slice(-20).join('\n');

// The flags every test's stand-in starts with, and a file's own.
const kind = (flags) => ['-docs', '12', ...flags];

// Building a made-up Archive takes too long to do for each test, so each kind is built once in a run, by one
// worker while the others wait, and every stand-in gets a copy of that folder.
async function made(flags) {
  const dir = path.join(path.dirname(process.env.STANDIN_BIN), `seed-${createHash('sha1').update(JSON.stringify(flags)).digest('hex')}`);
  for (let turn = 0; !fs.existsSync(dir);) {
    // A link, because it names its maker from the moment it exists. A dead maker's is left and the next turn's
    // taken, since removing it could remove the lock another waiter has just made.
    const lock = `${dir}.lock-${turn}`;
    try {
      fs.symlinkSync(String(process.pid), lock);
    } catch (error) {
      if (error.code !== 'EEXIST') throw error;
      if (dead(lock)) turn++;
      else await sleep(100);
      continue;
    }
    try {
      // The last maker may have finished and left since the look above.
      if (!fs.existsSync(dir)) await make(dir, flags);
    } catch (error) {
      fs.unlinkSync(lock);
      throw error;
    }
  }
  return dir;
}

function dead(lock) {
  try {
    process.kill(Number(fs.readlinkSync(lock)), 0);
    return false;
  } catch (error) {
    // No link: its maker failed and took it away.
    if (error.code === 'ENOENT') return false;
    if (error.code === 'ESRCH') return true;
    throw error;
  }
}

async function make(dir, flags) {
  const data = fs.mkdtempSync(`${dir}-`);
  // The program that reads PDFs is compiled on first use, for seconds, and is the same for every kind.
  const compiled = path.join('cache', 'pdfium');
  const other = fs.readdirSync(path.dirname(dir)).find((name) => /^seed-[0-9a-f]+$/.test(name));
  if (other) fs.cpSync(path.join(path.dirname(dir), other, compiled), path.join(data, compiled), { recursive: true });
  const standin = await serve(data, flags);
  await drawPages(standin).catch(async (error) => {
    await standin.quit();
    throw new Error(`the stand-in could not draw its first pages: ${error.message}\n${tail(data)}`);
  });
  const code = await standin.quit();
  if (code !== 0) throw new Error(`the stand-in did not stop cleanly after it was built (${code}):\n${tail(data)}`);
  fs.renameSync(data, dir);
}

// Has it draw the pages most tests open, at the widths a laptop and a phone ask for: every copy then has them,
// where each would start the program that reads PDFs and draw them for itself.
async function drawPages({ url, info }) {
  // One started with -empty has nobody and nothing yet.
  if (!info.alex) return;
  const api = await request.newContext({
    baseURL: url,
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: info.mode === 'access' ? { 'Cf-Access-Jwt-Assertion': info.alex.access_jwt } : { Cookie: `__Host-archive=${info.alex.session}` },
  });
  const get = async (path) => {
    const answer = await api.get(path);
    if (!answer.ok()) throw new Error(`${path}: ${answer.status()}`);
    return answer;
  };
  const { documents } = await (await get('/api/documents?status=needs&limit=4')).json();
  for (const { id } of documents) await Promise.all([480, 800, 1200].map((width) => get(`/api/documents/${id}/pages/1?w=${width}`)));
  await api.dispose();
}

// Starts one Archive with made-up data in its own folder and resolves once it serves.
async function startStandin(flags) {
  const from = await made(flags);
  const data = emptyFolder();
  fs.cpSync(from, data, { recursive: true, mode: fs.constants.COPYFILE_FICLONE });
  return serve(data, flags);
}

const emptyFolder = () => fs.mkdtempSync(path.join(os.tmpdir(), 'archive-standin-'));

// Starts one from nothing, so that it has never been restarted.
const startFromNothing = (flags) => serve(emptyFolder(), flags);

async function serve(data, flags) {
  // A copied folder says it is ready before its stand-in is.
  const ready = path.join(data, 'standin.json');
  fs.rmSync(ready, { force: true });
  const out = fs.openSync(path.join(data, 'standin.log'), 'w');
  // https, because WebKit drops the Secure session cookie over plain http, even on localhost.
  const child = spawn(process.env.STANDIN_BIN, ['-data', data, '-port', '0', '-tls', ...flags], { stdio: ['ignore', out, out] });
  fs.closeSync(out);
  const exited = new Promise((resolve) => child.once('exit', resolve));
  const kill = () => child.kill('SIGKILL');
  process.once('exit', kill);

  const quit = async () => {
    child.kill('SIGTERM');
    const timer = setTimeout(kill, 10_000);
    const code = await exited;
    clearTimeout(timer);
    process.off('exit', kill);
    return code;
  };
  const stop = async () => {
    await quit();
    // A program it started may still write for a moment. rmSync would not wait for it: it counts the
    // pause between its tries in whole seconds, so the default 100 ms is none.
    await fs.promises.rm(data, { recursive: true, force: true, maxRetries: 5 });
  };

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
      return { info, url: info.url, control, quit, stop };
    } catch {
      if (child.exitCode !== null || child.signalCode !== null) {
        const last = tail(data);
        await stop();
        throw new Error(`the stand-in stopped before it was ready:\n${last}`);
      }
      await sleep(100);
    }
  }
}

module.exports = { kind, made, startStandin, startFromNothing };
