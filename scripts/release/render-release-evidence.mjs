#!/usr/bin/env node
import { writeFile } from 'node:fs/promises';
import path from 'node:path';
import {
  PUBLIC_BROWSER_PENDING_SUMMARY,
  VALID_STATUS,
} from './render-release-evidence/constants.mjs';
import {
  browserEvidenceCheck,
  browserPreflightCheck,
  checkFromMap,
  collectArtifacts,
  enforcePublicSKS1EvidenceBoundary,
  mergePendingGates,
  mergeRequiredKnownLimitations,
  mergeRequiredMissingAlternatives,
  mergeRequiredScenarioEvidence,
  publicSKS1PendingCheck,
  releaseEvidenceDefaults,
  securityBaselineReleaseCheck,
} from './render-release-evidence/artifacts-and-policy.mjs';
import { loadBrowserEvidence } from './render-release-evidence/browser-evidence.mjs';
import { loadBrowserPreflight } from './render-release-evidence/browser-preflight.mjs';
import { loadScenarioArtifactEvidence } from './render-release-evidence/scenario-artifact.mjs';

function parseArgs(argv) {
  const opts = {
    checks: new Map(),
    knownLimitations: [],
    missingAlternatives: [],
    pendingGates: [],
    scenarioArtifacts: [],
    scenarioEvidence: [],
    browserEvidence: '',
    browserPreflight: '',
    browserEvidenceRoot: process.cwd(),
    dist: 'dist',
    output: 'dist/release-evidence.json',
    visibility: 'unknown',
  };
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    const next = argv[i + 1];
    switch (arg) {
      case '--tag':
        opts.tag = next;
        i += 1;
        break;
      case '--commit':
        opts.commit = next;
        i += 1;
        break;
      case '--source-repo':
        opts.sourceRepository = next;
        i += 1;
        break;
      case '--release-repo':
        opts.releaseRepository = next;
        i += 1;
        break;
      case '--visibility':
        opts.visibility = next;
        i += 1;
        break;
      case '--release-url':
        opts.releaseUrl = next;
        i += 1;
        break;
      case '--workflow-run-id':
        opts.workflowRunId = next;
        i += 1;
        break;
      case '--workflow-run-url':
        opts.workflowRunUrl = next;
        i += 1;
        break;
      case '--dist':
        opts.dist = next;
        i += 1;
        break;
      case '--output':
        opts.output = next;
        i += 1;
        break;
      case '--check':
        addCheck(opts.checks, next);
        i += 1;
        break;
      case '--known-limitation':
        opts.knownLimitations.push(next);
        i += 1;
        break;
      case '--missing-alternative':
        opts.missingAlternatives.push(next);
        i += 1;
        break;
      case '--pending-gate':
        opts.pendingGates.push(next);
        i += 1;
        break;
      case '--scenario-evidence':
        opts.scenarioEvidence.push(parseScenarioEvidence(next));
        i += 1;
        break;
      case '--scenario-artifact':
        opts.scenarioArtifacts.push(next);
        i += 1;
        break;
      case '--browser-evidence':
        opts.browserEvidence = next;
        i += 1;
        break;
      case '--browser-preflight':
        opts.browserPreflight = next;
        i += 1;
        break;
      case '--browser-evidence-root':
        opts.browserEvidenceRoot = next;
        i += 1;
        break;
      default:
        throw new Error(`unknown argument: ${arg}`);
    }
  }
  return opts;
}

function addCheck(checks, value) {
  if (!value || !value.includes('=')) {
    throw new Error('--check expects name=status[,summary]');
  }
  const [name, rawRest] = value.split('=', 2);
  const [status, ...summaryParts] = rawRest.split(',');
  if (!VALID_STATUS.has(status)) {
    throw new Error(`invalid status for ${name}: ${status}`);
  }
  checks.set(name, {
    status,
    ...(summaryParts.length ? { summary: summaryParts.join(',').trim() } : {}),
  });
}

function parseScenarioEvidence(value) {
  if (!value || !value.includes('=')) {
    throw new Error('--scenario-evidence expects scenarioId=status[,summary]');
  }
  const [scenarioId, rawRest] = value.split('=', 2);
  const [status, ...summaryParts] = rawRest.split(',');
  if (!VALID_STATUS.has(status)) {
    throw new Error(`invalid status for ${scenarioId}: ${status}`);
  }
  return {
    scenarioId,
    status,
    ...(summaryParts.length ? { summary: summaryParts.join(',').trim() } : {}),
  };
}

function required(opts, name) {
  if (!opts[name]) {
    throw new Error(`missing required --${name.replace(/[A-Z]/g, (m) => `-${m.toLowerCase()}`)}`);
  }
  return opts[name];
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const outputPath = path.resolve(opts.output);
  const publicRelease = opts.visibility === 'public';
  // The existing browser inputs are Docker-development evidence without a
  // protected product-run producer identity. Public releases ignore them and
  // stay pending until a dedicated leased-Proxmox provenance contract exists.
  const browserPreflight = publicRelease ? null : await loadBrowserPreflight(opts.browserPreflight);
  const browserEvidence = publicRelease
    ? null
    : await loadBrowserEvidence(
        opts.browserEvidence,
        opts.browserEvidenceRoot,
        browserPreflight?.browserChannel || '',
        browserPreflight?.evidenceRoot || '',
        browserPreflight?.runId || '',
      );
  const scenarioEvidence = [...opts.scenarioEvidence];
  for (const artifactPath of opts.scenarioArtifacts) {
    scenarioEvidence.push(await loadScenarioArtifactEvidence(artifactPath));
  }
  if (browserPreflight) {
    scenarioEvidence.push({
      scenarioId: `${browserPreflight.scenarioId}-browser-preflight`,
      status: browserPreflight.status,
      summary: browserPreflight.summary,
      url: browserPreflight.path,
    });
  }
  if (browserEvidence) {
    scenarioEvidence.push({
      scenarioId: `${browserEvidence.scenarioId}-browser`,
      status: browserEvidence.status,
      summary: browserEvidence.summary,
      url: browserEvidence.path,
    });
  }
  const boundedScenarioEvidence = enforcePublicSKS1EvidenceBoundary(scenarioEvidence, opts.visibility);
  const mergedScenarioEvidence = mergeRequiredScenarioEvidence(boundedScenarioEvidence);
  const releaseDefaults = releaseEvidenceDefaults(opts.tag);
  const evidence = {
    schemaVersion: '1.0.0',
    generatedAt: new Date().toISOString(),
    release: {
      tag: required(opts, 'tag'),
      commit: required(opts, 'commit'),
      sourceRepository: required(opts, 'sourceRepository'),
      releaseRepository: required(opts, 'releaseRepository'),
      visibility: opts.visibility,
      ...(opts.releaseUrl ? { releaseUrl: opts.releaseUrl } : {}),
      ...(opts.workflowRunId ? { workflowRunId: opts.workflowRunId } : {}),
      ...(opts.workflowRunUrl ? { workflowRunUrl: opts.workflowRunUrl } : {}),
    },
    artifacts: await collectArtifacts(path.resolve(opts.dist), outputPath),
    checks: {
      publicExport: checkFromMap(opts.checks, 'publicExport', 'pending'),
      archiveValidation: checkFromMap(opts.checks, 'archiveValidation', 'pending'),
      candidateE2E: checkFromMap(
        opts.checks,
        'candidateE2E',
        'pending',
        'Exact-source device Candidate evidence has not been attached to this release.',
      ),
      securityScans: checkFromMap(opts.checks, 'securityScans', 'pending'),
      securityBaseline: securityBaselineReleaseCheck(mergedScenarioEvidence),
      liveInstallerSmoke: checkFromMap(opts.checks, 'liveInstallerSmoke', 'pending'),
      freshUbuntuBaseKit: publicRelease
        ? publicSKS1PendingCheck()
        : checkFromMap(opts.checks, 'freshUbuntuBaseKit', 'pending'),
      browserPreflight: publicRelease
        ? publicSKS1PendingCheck(PUBLIC_BROWSER_PENDING_SUMMARY)
        : opts.checks.has('browserPreflight')
          ? opts.checks.get('browserPreflight')
          : browserPreflightCheck(browserPreflight),
      browserEvidence: publicRelease
        ? publicSKS1PendingCheck(PUBLIC_BROWSER_PENDING_SUMMARY)
        : opts.checks.has('browserEvidence')
          ? opts.checks.get('browserEvidence')
          : browserEvidenceCheck(browserEvidence),
      upgradeRollbackVm: checkFromMap(opts.checks, 'upgradeRollbackVm', 'pending'),
      defaultL3PaaSDelivery: checkFromMap(opts.checks, 'defaultL3PaaSDelivery', 'pending'),
      osCompatMatrix: checkFromMap(opts.checks, 'osCompatMatrix', 'pending', 'Public OS compatibility is unverified while the controlled HostConformanceReceipt projector is unavailable.'),
      attestationVerification: checkFromMap(opts.checks, 'attestationVerification', 'pending'),
    },
    scenarioEvidence: mergedScenarioEvidence,
    pendingGates: mergePendingGates(opts.pendingGates, mergedScenarioEvidence),
    missingAlternatives: mergeRequiredMissingAlternatives(
      opts.missingAlternatives,
      releaseDefaults.missingAlternatives,
    ),
    knownLimitations: mergeRequiredKnownLimitations(
      opts.knownLimitations.length
        ? opts.knownLimitations
        : releaseDefaults.defaultKnownLimitations,
      releaseDefaults.requiredKnownLimitations,
      !publicRelease && browserEvidence?.status === 'pass',
    ),
  };

  await writeFile(outputPath, `${JSON.stringify(evidence, null, 2)}\n`);
}

main().catch((err) => {
  console.error(err.message);
  process.exit(1);
});
