#!/usr/bin/env node
import { realpathSync } from 'node:fs';
import { readdir } from 'node:fs/promises';
import path from 'node:path';
import { spawn } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { validateReleaseEvidenceFile } from './validate-release-evidence.mjs';

const DEFAULT_JOBS = 6;
const MAX_JOBS = 8;

function parseJobs(value) {
  const jobs = Number(value);
  if (!Number.isInteger(jobs) || jobs < 1 || jobs > MAX_JOBS) {
    throw new Error(`--jobs must be an integer between 1 and ${MAX_JOBS}`);
  }
  return jobs;
}

export function parseArgs(argv) {
  const opts = {
    dist: '',
    includeEvidence: false,
    evidenceOnly: false,
    dryRun: false,
    images: [],
    jobs: DEFAULT_JOBS,
  };

  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    const next = argv[i + 1];
    switch (arg) {
      case '--repo':
        opts.repo = next;
        i += 1;
        break;
      case '--dist':
        opts.dist = next;
        i += 1;
        break;
      case '--image':
        opts.images.push(next);
        i += 1;
        break;
      case '--jobs':
        opts.jobs = parseJobs(next);
        i += 1;
        break;
      case '--include-evidence':
        opts.includeEvidence = true;
        break;
      case '--evidence-only':
        opts.evidenceOnly = true;
        break;
      case '--dry-run':
        opts.dryRun = true;
        break;
      default:
        throw new Error(`unknown argument: ${arg}`);
    }
  }

  if (!opts.repo) {
    throw new Error('missing required --repo');
  }
  return opts;
}

function isReleaseArtifact(name, opts) {
  if (opts.evidenceOnly) return name === 'release-evidence.json';
  if (name === 'release-evidence.json') return opts.includeEvidence;
  if (name === 'checksums.txt') return true;
  if (name.endsWith('.spdx.json') || name.endsWith('.cdx.json')) return true;
  if (name.endsWith('.tar.gz') || name.endsWith('.zip')) return true;
  if (name.endsWith('.sh')) return true;
  if (name.endsWith('.deb') || name.endsWith('.rpm') || name.endsWith('.apk')) return true;
  return false;
}

async function collectSubjects(opts) {
  const subjects = [];
  if (opts.dist) {
    const entries = await readdir(opts.dist, { withFileTypes: true }).catch((err) => {
      if (err.code === 'ENOENT') {
        throw new Error(`dist directory does not exist: ${opts.dist}`);
      }
      throw err;
    });
    for (const entry of entries) {
      if (!entry.isFile() || !isReleaseArtifact(entry.name, opts)) continue;
      const subjectPath = path.join(opts.dist, entry.name);
      if (entry.name === 'release-evidence.json') {
        const errors = await validateReleaseEvidenceFile(subjectPath);
        if (errors.length > 0) {
          throw new Error(errors.join('\n'));
        }
      }
      subjects.push({ type: 'file', value: subjectPath });
    }
  }

  for (const image of opts.images) {
    if (!image) continue;
    subjects.push({ type: 'image', value: image.startsWith('oci://') ? image : `oci://${image}` });
  }

  subjects.sort((a, b) => a.value.localeCompare(b.value));
  return subjects;
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function spawnCommand(command, args) {
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      stdio: 'inherit',
      shell: process.platform === 'win32',
    });
    child.once('error', reject);
    child.once('close', (status) => resolve({ status }));
  });
}

export async function verifySubject(repo, subject, options = {}) {
  const run = options.run ?? spawnCommand;
  const retryDelayMs = options.retryDelayMs ?? 5000;
  const args = ['attestation', 'verify', subject.value, '-R', repo];
  const attempts = 6;
  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    const result = await run('gh', args);
    if (result.status === 0) {
      return;
    }
    if (attempt === attempts) {
      throw new Error(`gh ${args.join(' ')} failed with exit code ${result.status}`);
    }
    console.error(`attestation for ${subject.value} not ready yet; retrying (${attempt}/${attempts})`);
    await sleep(retryDelayMs);
  }
}

export async function verifySubjects(subjects, options = {}) {
  const jobs = parseJobs(options.jobs ?? DEFAULT_JOBS);
  const verify = options.verify;
  if (typeof verify !== 'function') {
    throw new Error('verify worker is required');
  }

  let nextIndex = 0;
  let firstError;
  async function worker() {
    while (nextIndex < subjects.length) {
      const subject = subjects[nextIndex];
      nextIndex += 1;
      try {
        await verify(subject);
      } catch (err) {
        firstError ??= err;
      }
    }
  }

  const workerCount = Math.min(jobs, subjects.length);
  await Promise.all(Array.from({ length: workerCount }, () => worker()));
  if (firstError) {
    throw firstError;
  }
}

export async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const subjects = await collectSubjects(opts);
  if (subjects.length === 0) {
    throw new Error('no release attestation subjects found');
  }

  if (opts.dryRun) {
    for (const subject of subjects) {
      console.log(`${subject.type}:${subject.value}`);
    }
    return;
  }

  await verifySubjects(subjects, {
    jobs: opts.jobs,
    verify: (subject) => verifySubject(opts.repo, subject),
  });
}

if (process.argv[1] && realpathSync(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main().catch((err) => {
    console.error(err.message);
    process.exit(1);
  });
}
