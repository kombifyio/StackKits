// Structured notes are published beside the release index under the same attestation.
// A scoped fix beginning with "security:" names an app patched without approval.
import assert from "node:assert/strict";

const maxReleases = 40;

const sectionKinds = new Map([
  ["security", "security"],
  ["added", "added"],
  ["fixed", "fixed"],
  ["changed", "changed"],
  ["reverted", "reverted"],
]);

// Scopes of release engineering, not of a node: they never reach a proposal.
const releaseEngineeringScopes = new Set([
  "affected-tests", "beads", "ci", "compat", "consolidation", "delivery", "deps", "docs", "e2e", "early-access", "matrix",
  "preview", "public", "publicexport", "rack-kvm", "release", "homelab", "toolchain", "train", "website", "window",
]);

function versionTag(raw) {
  return `v${raw.replace(/^v/, "")}`;
}

function compareVersions(left, right) {
  const a = left.replace(/^v/, "").split(".").map(Number);
  const b = right.replace(/^v/, "").split(".").map(Number);
  for (let i = 0; i < 3; i += 1) {
    if (a[i] !== b[i]) return a[i] - b[i];
  }
  return 0;
}

// The public mirror also runs this renderer on its own. Both its structured
// notes and Markdown use the same definition of an issue reference. A decision
// id (D-<date>-<number>) is one too: the public docs refuse notes that carry it.
const issueWord = /(?<![\w-])(?:(?:platform|kombify-[A-Z][A-Za-z0-9]*)-[a-z0-9]{3,8}(?:\.\d+)*|D-\d{4}-\d{2}-\d{2}-\d{2})(?![\w-]|\.[\da-zA-Z])/gu;
const issueOnly = new RegExp("^" + issueWord.source + "$", "u");
// As in the workspace note checker, letter-only IDs need positive evidence.
// "platform-wide" and names like "kombify-Cloud-main" are ordinary prose.
const historicalPlatformIds = new Set(["boxllx", "nisyi", "qujge", "usggv", "xtnpe", "zkutf", "zrxsrz"]);
const historicalProductIds = new Set(["karq", "kbch", "rnkzt", "skblue", "v237", "ytlt", "zibt", "znnb"]);
const technicalTerm = /^(?:amd64|aarch64|arm(?:64(?:v8)?|32|v[5-9])|x64|x86|386|s390x|riscv64|ppc64le|(?:linux|win)(?:32|64)|ipv[46]|sha256|ed25519|utf8|k8s|http[23]|oauth2|e2e|i18n|l10n)$/u;

function isTrackingId(value) {
  if (!issueOnly.test(value)) return false;
  const id = value.slice(value.lastIndexOf("-") + 1);
  const known = value.startsWith("platform-") ? historicalPlatformIds : historicalProductIds;
  if (known.has(id)) return true;
  if (technicalTerm.test(id) || /^(?:(?:19|20)\d\d|(?:go|v)\d+(?:\.\d+)*)$/u.test(id)) return false;
  return /\d/u.test(id);
}

// Check the visible text independently of list parsing, including malformed
// annotations. A link destination is never a tracker label.
const destination = /\]\([^\s()]*\)|https?:\/\/\S+/gu;
const destinationOrWord = new RegExp(destination.source + "|" + issueWord.source, "gu");
export function findTrackingReference(text) {
  const visible = text.replace(destination, " ");
  for (const [id] of visible.matchAll(issueWord)) if (isTrackingId(id)) return id;
}

function withoutIssues(body) {
  const parts = body.split(/([,;])/u);
  let kept = "";
  let afterIssue = false;
  let changed = false;
  for (let i = 0; i < parts.length; i += 2) {
    const item = parts[i].trim();
    const id = item.replace(/^(?:refs?|see)\s+/iu, "").replace(/\s+P[0-4]$/u, "")
      .replace(/^(?:`([^`]+)`|\*\*([^*]+)\*\*)$/u, "$1$2");
    afterIssue = isTrackingId(id) || (afterIssue && /^\.\d+(?:\.\d+)*$/u.test(id));
    if (afterIssue) changed = true;
    else kept += (kept ? parts[i - 1] : "") + parts[i];
  }
  return changed ? kept.trim() : body;
}

// Capture the line prefix so deleting the last words of a bullet also
// removes its marker. Leave the space before another list to that list.
const bullet = /[-*][ \t]+(?:\*\*[^*\r\n]+:\*\*[ \t]+)?/u;
const annotation = new RegExp(
  `(^[ \\t]*(?:${bullet.source})?|[ \\t]*)` + String.raw`\(([^()]+)\)(\.?)([ \t]+(?![ \t(])|)`,
  "gmu",
);

export function stripTrackingReferences(text) {
  // Flatten only linked issue labels before removing annotations. A matched
  // inner annotation can expose another one in an enclosing list.
  let result = text.replace(/\[([^\]\r\n]+)\]\([^()\r\n]+\)/gu,
    (link, label) => isTrackingId(label) ? label : link);
  let previous;
  do {
    previous = result;
    result = previous.replace(annotation, (match, prefix, body, dot, space, offset) => {
      if ((!prefix && previous[offset - 1] === "]") || /\n\s*\n/u.test(body)) return match;
      if (!prefix && /https?:\/\/\S*$/u.test(previous.slice(previous.lastIndexOf("\n", offset) + 1, offset))) return match;
      const clean = withoutIssues(body);
      if (clean === body) return match;
      if (clean) return prefix + "(" + clean + ")" + dot + space;
      const next = previous[offset + match.length];
      if (previous[offset - 1] === "(" && next === ")") return body;
      if (offset === 0 || previous[offset - 1] === "\n")
        return next && next !== "\r" && next !== "\n" ? prefix : "";
      return (previous[offset - 1] === "." ? "" : dot) + space;
    });
  } while (result !== previous);
  // An immutable tag can also contain a reference in running text. Keep
  // the sentence and any link destinations, even in a later release's notes.
  return result.replace(destinationOrWord, word => isTrackingId(word) ? "issue" : word);
}

function cleanText(text) {
  return text
    .replace(/\s*\(\s*\[#?\w+\]\([^)]*\)\s*\)/g, "")
    .replace(/\s*\(\s*,\s*\)/g, "")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/\*\*/g, "")
    .replace(/\s+/g, " ")
    .trim();
}

function parseEntry(line) {
  const body = line.replace(/^[-*]\s+/, "");
  const scoped = /^\*\*([a-z0-9][a-z0-9._/-]*):\*\*\s*(.+)$/i.exec(body);
  if (scoped) return { scope: scoped[1].toLowerCase(), text: cleanText(scoped[2]) };
  return { scope: "", text: cleanText(body) };
}

/** Render the release notes of every released section up to `version`. */
export function renderReleaseNotes(changelog, version) {
  assert.match(version, /^v\d+\.\d+\.\d+(?:-(?:beta|edge)\.\d+)?$/, "StackKits version must be exact");
  const stableVersion = version.split("-")[0];
  const releases = [];
  let release = null;
  let kind = null;
  let entry = null;
  const flush = () => {
    if (entry && release && kind && entry.text) {
      const security = kind === "fixed" && /^security:\s*/i.test(entry.text);
      release.entries.push({ kind: security ? "security" : kind, ...entry,
        text: security ? entry.text.replace(/^security:\s*/i, "") : entry.text });
    }
    entry = null;
  };
  for (const line of stripTrackingReferences(changelog).split("\n")) {
    const heading = /^## \[?(\d+\.\d+\.\d+)(?=[\]\s(]|$)\]?(?:\([^)]*\))?\s*(?:\((\d{4}-\d{2}-\d{2})\))?/.exec(line);
    if (heading) {
      flush();
      release = { version: versionTag(heading[1]), date: heading[2] ?? "", entries: [] };
      releases.push(release);
      kind = null;
      continue;
    }
    if (/^## /.test(line)) {
      flush();
      release = null;
      kind = null;
      continue;
    }
    const section = /^### (.+?)\s*$/.exec(line);
    if (section) {
      flush();
      kind = sectionKinds.get(section[1].toLowerCase()) ?? null;
      continue;
    }
    if (!release || !kind) continue;
    if (/^[-*]\s+/.test(line)) {
      flush();
      entry = parseEntry(line.trim());
    } else if (entry && line.trim()) {
      entry.text = cleanText(`${entry.text} ${line.trim()}`);
    } else {
      flush();
    }
  }
  flush();
  const published = releases
    .filter((candidate) => compareVersions(candidate.version, stableVersion) <= 0)
    .map((candidate) => ({
      ...candidate,
      entries: candidate.entries.filter((item) => item.kind === "security" || !releaseEngineeringScopes.has(item.scope)),
    }))
    .sort((a, b) => compareVersions(b.version, a.version))
    .slice(0, maxReleases);
  assert(published.some((candidate) => candidate.version === stableVersion), `CHANGELOG.md has no section for ${version}`);
  return {
    schemaVersion: "stackkits.release-notes/v1",
    version,
    changelogUrl: "https://stackkit.cc/changelog",
    releases: published,
  };
}

