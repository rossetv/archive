// node times.js <run id>...: writes times.json, the seconds each spec file takes in each project, from
// the job logs of CI runs whose browser jobs are green. Some machines are a third faster than others and
// a file meets another one in each run, so with two runs or more the speed of the machines is taken out.
const { execFile } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { promisify } = require('node:util');

const gh = async (...args) => (await promisify(execFile)('gh', ['api', ...args], { maxBuffer: 1 << 26 })).stdout;

// A line of the list reporter: ✓  12 [webkit-laptop] › review.spec.js:40:1 › title (4.0s)
const passed = /✓ +\d+ \[([\w-]+)\] › (.+?\.spec\.js):\d+:\d+ › (.*) \(([\d.]+)(ms|s|m)\)\r?$/gm;
const unit = { ms: 0.001, s: 1, m: 60 };
const median = (list) => list.sort((a, b) => a - b)[list.length >> 1];

// The tests of each browser job of a run, with the seconds each took.
async function jobsOf(run) {
  const jobs = (await gh('--paginate', `repos/{owner}/{repo}/actions/runs/${run}/jobs`,
    '--jq', '.jobs[] | select(.name | startswith("browser (")) | "\\(.id) \\(.conclusion)"')).trim().split('\n');
  if (!jobs.every((job) => job.endsWith(' success'))) throw new Error(`run ${run} has no browser jobs, or not all green`);
  return Promise.all(jobs.map(async (job) => {
    const log = await gh('--allow-escape-sequences', `repos/{owner}/{repo}/actions/jobs/${job.split(' ')[0]}/logs`);
    return [...log.matchAll(passed)].map(([, project, file, title, amount, of]) => ({ project, file, test: `${project} ${file} ${title}`, seconds: amount * unit[of] }));
  }));
}

// What each test takes on a machine of the usual speed.
function even(jobs) {
  let usual = new Map();
  let speeds = jobs.map(() => 1);
  for (let round = 0; round < 10; round++) {
    const seen = new Map();
    jobs.forEach((tests, i) => tests.forEach(({ test, seconds }) => seen.set(test, [...seen.get(test) ?? [], seconds / speeds[i]])));
    usual = new Map([...seen].map(([test, list]) => [test, list.reduce((a, b) => a + b, 0) / list.length]));
    speeds = jobs.map((tests) => median(tests.map(({ test, seconds }) => seconds / (usual.get(test) || 1))) || 1);
    const middle = median([...speeds]);
    speeds = speeds.map((speed) => speed / middle);
  }
  return usual;
}

async function main(runs) {
  if (!runs.length) throw new Error('usage: node times.js <run id>...');
  const jobs = (await Promise.all(runs.map(jobsOf))).flat();
  const usual = even(jobs);
  const times = {};
  for (const { project, file, test } of jobs.flat()) {
    if (!usual.has(test)) continue;
    times[file] ??= {};
    times[file][project] = (times[file][project] ?? 0) + usual.get(test);
    usual.delete(test);
  }
  if (!Object.keys(times).length) throw new Error('no test times in the logs of these runs');

  const lines = Object.keys(times).sort().map((file) => {
    const projects = Object.keys(times[file]).sort()
      .map((project) => `"${project}": ${Math.round(times[file][project])}`);
    return `  "${file}": {${projects.join(', ')}}`;
  });
  fs.writeFileSync(path.join(__dirname, 'times.json'), `{\n${lines.join(',\n')}\n}\n`);
}

if (require.main === module) {
  main(process.argv.slice(2)).catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
