import { readFile } from 'node:fs/promises';
import {
  REQUIRED_SETUP_DROPS,
} from './constants.mjs';
import {
  relativeEvidencePath,
} from './config.mjs';

export async function collectSetupStateDiagnostics(config) {
  const rawPath = String(config.setupStatePath || '').trim();
  if (!rawPath) return null;
  const sourcePath = relativeEvidencePath(config.evidenceRoot, rawPath);
  let text = '';
  try {
    text = await readFile(rawPath, 'utf8');
  } catch (error) {
    return {
      status: 'missing',
      sourcePath,
      error: error.code || error.message,
    };
  }
  const runs = summarizeSetupRuns(text);
  const drops = {};
  for (const dropName of REQUIRED_SETUP_DROPS) {
    const run = runs.find((item) => item.dropName === dropName);
    drops[dropName] = run ? {
      runId: run.runId || '',
      status: run.status || 'unknown',
      phase: run.phase || '',
      serviceKey: run.serviceKey || '',
      failureClass: run.failureClass || '',
      attempts: run.attempts || '',
      lastRequested: run.lastRequested || '',
      lastStarted: run.lastStarted || '',
      lastFinished: run.lastFinished || '',
      logCount: String(run.logCount || 0),
      rollbackNoteCount: String(run.rollbackNoteCount || 0),
      evidence: run.evidence || {},
    } : { status: 'missing' };
  }
  return {
    status: 'present',
    sourcePath,
    setupRunCount: String(runs.length),
    drops,
  };
}

function summarizeSetupRuns(text) {
  const runs = [];
  let inSetupRuns = false;
  let setupIndent = 0;
  let current = null;
  let currentFieldIndent = null;
  let currentListKey = '';
  let currentMapKey = '';
  const flush = () => {
    if (current) {
      runs.push(current);
    }
    current = null;
    currentFieldIndent = null;
    currentListKey = '';
    currentMapKey = '';
  };

  for (const rawLine of String(text || '').split(/\r?\n/)) {
    const trimmed = rawLine.trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const indent = rawLine.length - rawLine.trimStart().length;
    if (!inSetupRuns) {
      if (/^setupRuns\s*:/.test(trimmed)) {
        inSetupRuns = true;
        setupIndent = indent;
      }
      continue;
    }
    if (indent <= setupIndent && !trimmed.startsWith('- ')) {
      flush();
      break;
    }
    if (current && currentListKey && currentFieldIndent !== null && indent >= currentFieldIndent && trimmed.startsWith('- ')) {
      current[`${currentListKey}Count`] = String(Number(current[`${currentListKey}Count`] || 0) + 1);
      continue;
    }
    if (trimmed.startsWith('- ') && (currentFieldIndent === null || indent < currentFieldIndent)) {
      flush();
      current = {};
      assignSetupRunScalar(current, trimmed.slice(2).trim());
      continue;
    }
    if (!current) continue;
    if (currentFieldIndent === null) currentFieldIndent = indent;
    if (currentMapKey && indent > currentFieldIndent) {
      const pair = parseSetupRunScalar(trimmed);
      if (pair) {
        current[currentMapKey] = current[currentMapKey] || {};
        current[currentMapKey][pair.key] = pair.value;
      }
      continue;
    }
    if (indent !== currentFieldIndent) {
      continue;
    }
    assignSetupRunScalar(current, trimmed);
    currentListKey = current._currentListKey || '';
    currentMapKey = current._currentMapKey || '';
    delete current._currentListKey;
    delete current._currentMapKey;
  }
  flush();
  return runs.filter((run) => run.dropName || run.runId);
}

function assignSetupRunScalar(target, line) {
  const pair = parseSetupRunScalar(line);
  if (!pair) return;
  const { key, value } = pair;
  if (['logs', 'rollbackNotes'].includes(key) && value === '') {
    target[`${key === 'logs' ? 'log' : 'rollbackNote'}Count`] = '0';
    target._currentListKey = key === 'logs' ? 'log' : 'rollbackNote';
    return;
  }
  if (key === 'evidence' && value === '') {
    target.evidence = {};
    target._currentMapKey = 'evidence';
    return;
  }
  if (['runId', 'serviceKey', 'appName', 'dropName', 'status', 'phase', 'failureClass', 'attempts', 'lastRequested', 'lastStarted', 'lastFinished'].includes(key)) {
    target[key] = value;
  }
}

function parseSetupRunScalar(line) {
  const index = String(line || '').indexOf(':');
  if (index < 0) return null;
  const key = line.slice(0, index).trim();
  const value = line.slice(index + 1);
  if (!key) return null;
  return { key, value: cleanStateValue(value) };
}

function cleanStateValue(value) {
  return String(value || '').trim().replace(/^["']|["']$/g, '');
}
