// Shares the spec files out over the CI jobs of a project by how long they take, since
// Playwright's own shards are even in the number of tests and not in time.
// Run with no arguments, it checks that the jobs in ci.yml leave no spec file out.
const fs = require('node:fs');
const path = require('node:path');
const times = require('./times.json');

// Not in what is installed or what a run writes: folders come and go there while a worker reads this.
const passedOver = /^(node_modules|test-results|playwright-report)/;
const specFiles = () => fs.readdirSync(__dirname, { withFileTypes: true })
  .filter((entry) => !(entry.isDirectory() && passedOver.test(entry.name)))
  .flatMap((entry) => (entry.isDirectory()
    ? fs.readdirSync(path.join(__dirname, entry.name), { recursive: true }).map((file) => path.join(entry.name, file))
    : [entry.name]))
  .filter((file) => file.endsWith('.spec.js'))
  .sort();

// The kinds of stand-in a file starts, as written in it.
const kinds = (file) => {
  const flags = [...fs.readFileSync(path.join(__dirname, file), 'utf8').matchAll(/standinFlags: (\[[^\]]*\])/g)];
  return flags.length ? flags.map((found) => found[1].replaceAll("'", '"')) : ['[]'];
};
// About what a kind costs a job, in seconds of one worker: it is built once, and every worker starts anew for it.
const BUILD = 40;

// The jobs of a project, longest file first, each into the job that then has the least to do.
function share(project, of) {
  const files = specFiles();
  const known = files.map((file) => times[file]?.[project]).filter((time) => time !== undefined);
  const mean = known.reduce((sum, time) => sum + time, 0) / known.length || 1;
  const seconds = (file) => times[file]?.[project] ?? mean;

  const jobs = Array.from({ length: of }, () => ({ files: [], seconds: 0, kinds: new Set() }));
  for (const file of files.sort((a, b) => seconds(b) - seconds(a))) {
    const own = kinds(file);
    const after = (job) => job.seconds + seconds(file) + BUILD * own.filter((kind) => !job.kinds.has(kind)).length;
    const job = jobs.reduce((least, next) => (after(next) < after(least) ? next : least));
    job.seconds = after(job);
    job.files.push(file);
    own.forEach((kind) => job.kinds.add(kind));
  }
  return jobs;
}

// Job "2/6" of a project.
function job(project, shard) {
  const [, at, of] = /^(\d+)\/(\d+)$/.exec(shard) || [];
  if (!(+at >= 1 && +at <= +of)) throw new Error(`SHARD is "${shard}", not a job such as 2/6`);
  return share(project, +of)[at - 1];
}

const testMatch = (project, shard) => job(project, shard).files.map((file) => `**/${file}`);

module.exports = { job, share, testMatch };

// Asks the config what Playwright will be given for each job, rather than trusting the sums above.
function check() {
  const workflow = fs.readFileSync(path.join(__dirname, '../../.github/workflows/ci.yml'), 'utf8');
  const legs = [...workflow.matchAll(/^ *- \{ project: ([\w-]+), shard: (\d+)\/(\d+) \}$/gm)];
  if (process.env.LEGS && legs.length !== Number(process.env.LEGS)) throw new Error('not every leg was read');
  const filtered = workflow.split('\n').some((line) => line.includes('playwright test') && /\s(--grep|-g)/.test(line));
  if (filtered) throw new Error('ci.yml filters the tests Playwright runs by name, so the legs do not run them all');

  const config = (shard) => {
    process.env.SHARD = shard;
    delete require.cache[require.resolve('./playwright.config.js')];
    return require('./playwright.config.js');
  };

  for (const { name } of config('').projects) {
    const own = legs.filter((leg) => leg[1] === name);
    const shards = own.map(([, , at, of]) => `${at}/${of}`).sort();
    const all = own.map((_, i) => `${i + 1}/${own.length}`).sort();
    if (!own.length || String(shards) !== String(all)) throw new Error(`the legs of ${name} do not run all of it`);

    const matches = shards.flatMap((shard) => {
      const loaded = config(shard);
      const own = loaded.projects.find((project) => project.name === name);
      for (const key of ['testIgnore', 'grep', 'grepInvert']) {
        if ((own[key] ?? loaded[key]) !== undefined) throw new Error(`${key} leaves tests of ${name} out of its legs`);
      }
      return [own.testMatch ?? loaded.testMatch].flat();
    });
    const wrong = specFiles().filter((file) => matches.filter((glob) => path.matchesGlob(file, glob)).length !== 1);
    if (wrong.length) throw new Error(`the legs of ${name} do not run each of these exactly once: ${wrong.join(', ')}`);
  }
}

if (require.main === module) check();
