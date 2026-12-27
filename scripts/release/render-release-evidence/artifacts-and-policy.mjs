import { createHash } from 'node:crypto';
import { createReadStream } from 'node:fs';
import { readdir, stat } from 'node:fs/promises';
import path from 'node:path';
import {
  CANONICAL_SCENARIOS,
  CURRENT_DEFAULT_KNOWN_LIMITATIONS,
  CURRENT_KNOWN_LIMITATIONS,
  CURRENT_MISSING_ALTERNATIVES,
  LEGACY_V04_DEFAULT_KNOWN_LIMITATIONS,
  LEGACY_V04_KNOWN_LIMITATIONS,
  LEGACY_V04_MISSING_ALTERNATIVES,
  PUBLIC_SK_S1_PENDING_SUMMARY,
  SECURITY_BASELINE_SCENARIOS,
} from './constants.mjs';

async function sha256File(filePath) {
  const hash = createHash('sha256');
  await new Promise((resolve, reject) => {
    const stream = createReadStream(filePath);
    stream.on('data', (chunk) => hash.update(chunk));
    stream.on('error', reject);
    stream.on('end', resolve);
  });
  return hash.digest('hex');
}

function artifactKind(name) {
  if (name === 'checksums.txt') return 'checksum';
  if (name.endsWith('.spdx.json') || name.endsWith('.cdx.json')) return 'sbom';
  if (name === 'release-evidence.json') return 'evidence';
  if (name.endsWith('.tar.gz') || name.endsWith('.zip')) return 'archive';
  if (name.endsWith('.deb') || name.endsWith('.rpm') || name.endsWith('.apk')) return 'package';
  return 'other';
}

export async function collectArtifacts(distDir, outputPath) {
  const entries = await readdir(distDir, { withFileTypes: true }).catch((err) => {
    if (err.code === 'ENOENT') return [];
    throw err;
  });
  const artifacts = [];
  for (const entry of entries) {
    if (!entry.isFile()) continue;
    const filePath = path.join(distDir, entry.name);
    if (path.resolve(filePath) === path.resolve(outputPath)) continue;
    const info = await stat(filePath);
    artifacts.push({
      name: entry.name,
      kind: artifactKind(entry.name),
      sha256: await sha256File(filePath),
      sizeBytes: info.size,
    });
  }
  artifacts.sort((a, b) => a.name.localeCompare(b.name));
  return artifacts;
}

export function checkFromMap(checks, name, fallbackStatus, summary) {
  if (checks.has(name)) return checks.get(name);
  return { status: fallbackStatus, ...(summary ? { summary } : {}) };
}

function isLegacyV04Tag(tag) {
  return /^v0\.4\./.test(String(tag || '').trim());
}

export function releaseEvidenceDefaults(tag) {
  if (isLegacyV04Tag(tag)) {
    return {
      missingAlternatives: LEGACY_V04_MISSING_ALTERNATIVES,
      requiredKnownLimitations: LEGACY_V04_KNOWN_LIMITATIONS,
      defaultKnownLimitations: LEGACY_V04_DEFAULT_KNOWN_LIMITATIONS,
    };
  }
  return {
    missingAlternatives: CURRENT_MISSING_ALTERNATIVES,
    requiredKnownLimitations: CURRENT_KNOWN_LIMITATIONS,
    defaultKnownLimitations: CURRENT_DEFAULT_KNOWN_LIMITATIONS,
  };
}

export function mergeRequiredMissingAlternatives(values, requiredAlternatives) {
  const result = [];
  const seen = new Set();
  const add = (value) => {
    if (!value || seen.has(value)) return;
    seen.add(value);
    result.push(value);
  };

  for (const value of values) {
    add(value);
  }
  for (const required of requiredAlternatives) {
    const covered = result.some((value) => value.toLowerCase().startsWith(`${required.service.toLowerCase()} `));
    if (!covered) {
      add(required.message);
    }
  }
  return result;
}

export function mergeRequiredKnownLimitations(values, requiredLimitations, browserEvidencePassed = false) {
  const result = [];
  const seen = new Set();
  const add = (value) => {
    if (!value || seen.has(value)) return;
    seen.add(value);
    result.push(value);
  };

  for (const value of values) {
    add(value);
  }
  if (!browserEvidencePassed) {
    for (const required of requiredLimitations) {
      add(required);
    }
  }
  return result;
}

export function mergeRequiredScenarioEvidence(values) {
  const canonicalIDs = new Set(CANONICAL_SCENARIOS.map((scenario) => scenario.id));
  const byID = new Map();
  const nonCanonicalOrder = [];

  for (const value of values) {
    const scenarioId = String(value.scenarioId || '').trim();
    if (!scenarioId) continue;
    if (!byID.has(scenarioId) && !canonicalIDs.has(scenarioId)) {
      nonCanonicalOrder.push(scenarioId);
    }
    byID.set(scenarioId, { ...value, scenarioId });
  }

  const result = [];
  for (const scenario of CANONICAL_SCENARIOS) {
    if (byID.has(scenario.id)) {
      result.push(byID.get(scenario.id));
    } else {
      result.push({
        scenarioId: scenario.id,
        status: scenario.defaultStatus || 'pending',
        summary: scenario.pendingSummary,
      });
    }
  }
  for (const scenarioId of nonCanonicalOrder) {
    result.push(byID.get(scenarioId));
  }
  return result;
}

export function enforcePublicSKS1EvidenceBoundary(values, visibility) {
  if (visibility !== 'public') return values;
  const retained = values.filter((value) => {
    const scenarioId = String(value.scenarioId || '').trim();
    return scenarioId !== 'SK-S1' && !scenarioId.startsWith('SK-S1-');
  });
  retained.push({
    scenarioId: 'SK-S1',
    status: 'pending',
    summary: PUBLIC_SK_S1_PENDING_SUMMARY,
  });
  return retained;
}

export function publicSKS1PendingCheck(summary = PUBLIC_SK_S1_PENDING_SUMMARY) {
  return {
    status: 'pending',
    summary,
  };
}

export function securityBaselineReleaseCheck(scenarioEvidence) {
  const pending = [];
  const failed = [];
  for (const scenarioId of SECURITY_BASELINE_SCENARIOS) {
    const evidence = scenarioEvidence.find((item) => item.scenarioId === scenarioId);
    if (!evidence) {
      pending.push(scenarioId);
      continue;
    }
    if (evidence.status === 'pass') {
      if (evidence.source === 'homelab-artifact') continue;
      pending.push(`${scenarioId} homelab artifact proof`);
      continue;
    }
    if (evidence.status === 'fail') {
      failed.push(scenarioId);
    } else {
      pending.push(scenarioId);
    }
  }

  if (failed.length > 0) {
    return {
      status: 'fail',
      summary: `Host security baseline evidence failed or is incomplete for ${failed.join(', ')}${
        pending.length > 0 ? `; pending ${pending.join(', ')}` : ''
      }.`,
    };
  }
  if (pending.length > 0) {
    return {
      status: 'pending',
      summary: `Host security baseline evidence is pending for ${pending.join(', ')}.`,
    };
  }
  return {
    status: 'pass',
    summary:
      'SK-S1, SK-S2, and SK-S3 released-content artifacts include measured host security baseline evidence.',
  };
}

export function mergePendingGates(values, scenarioEvidence) {
  const result = [];
  const seen = new Set();
  const add = (value) => {
    if (!value || seen.has(value)) return;
    seen.add(value);
    result.push(value);
  };

  for (const value of values) {
    add(value);
  }

  for (const scenario of CANONICAL_SCENARIOS) {
    const evidence = scenarioEvidence.find((item) => item.scenarioId === scenario.id);
    if (!evidence || evidence.status === 'pass' || evidence.status === 'not_applicable') continue;
    const alreadyCovered = result.some((gate) => gate.toLowerCase().includes(scenario.id.toLowerCase()));
    if (alreadyCovered) continue;
    if (evidence.status === 'pending') {
      add(scenario.pendingGate);
    } else {
      add(
        `${scenario.label} scenario evidence is ${evidence.status}; ${
          evidence.summary || 'inspect release-evidence scenarioEvidence.'
        }`,
      );
    }
  }
  return result;
}

export function browserEvidenceCheck(browserEvidence) {
  if (!browserEvidence) {
    return {
      status: 'pending',
      summary: 'SK-S1 browser evidence manifest has not been attached to release evidence.',
    };
  }
  return {
    status: browserEvidence.status,
    summary: browserEvidence.summary,
    url: browserEvidence.path,
  };
}

export function browserPreflightCheck(browserPreflight) {
  if (!browserPreflight) {
    return {
      status: 'pending',
      summary: 'SK-S1 browser preflight report has not been attached to release evidence.',
    };
  }
  return {
    status: browserPreflight.status,
    summary: browserPreflight.summary,
    url: browserPreflight.path,
  };
}
