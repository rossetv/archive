// node times.js <run id>: writes times.json, the seconds each spec file takes in each
// project, from the job logs of a green CI run.
const { execFile } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const { promisify } = require('node:util');

const gh = async (...args) => (await promisify(execFile)('gh', ['api', ...args], { maxBuffer: 1 << 26 })).stdout;

// A line of the list reporter: ✓  12 [webkit-laptop] › review.spec.js:40:1 › title (4.0s)
const passed = /✓ +\d+ \[([\w-]+)\] › (.+?\.spec\.js):\d+:\d+ › .*\(([\d.]+)(ms|s|m)\)\r?$/gm;
const unit = { ms: 0.001, s: 1, m: 60 };

async function main(run) {
  if (!run) throw new Error('usage: node times.js <run id>');
  const jobs = (await gh('--paginate', `repos/{owner}/{repo}/actions/runs/${run}/jobs`,
    '--jq', '.jobs[] | select(.name | startswith("browser (")) | "\\(.id) \\(.conclusion)"')).trim().split('\n');
  if (!jobs.every((job) => job.endsWith(' success'))) throw new Error(`run ${run} has no browser jobs, or not all green`);

  const logs = await Promise.all(jobs.map((job) =>
    gh('--allow-escape-sequences', `repos/{owner}/{repo}/actions/jobs/${job.split(' ')[0]}/logs`)));

  const times = {};
  for (const [, project, file, amount, of] of logs.join('\n').matchAll(passed)) {
    times[file] ??= {};
    times[file][project] = (times[file][project] ?? 0) + amount * unit[of];
  }
  if (!Object.keys(times).length) throw new Error(`no test times in the logs of run ${run}`);

  const lines = Object.keys(times).sort().map((file) => {
    const projects = Object.keys(times[file]).sort()
      .map((project) => `"${project}": ${Math.round(times[file][project])}`);
    return `  "${file}": {${projects.join(', ')}}`;
  });
  fs.writeFileSync(path.join(__dirname, 'times.json'), `{\n${lines.join(',\n')}\n}\n`);
}

main(process.argv[2]).catch((error) => {
  console.error(error.message);
  process.exitCode = 1;
});
