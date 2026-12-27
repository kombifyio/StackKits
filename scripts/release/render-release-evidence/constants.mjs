export const VALID_STATUS = new Set(['pass', 'fail', 'pending', 'not_applicable']);
export const PUBLIC_SK_S1_PENDING_SUMMARY =
  'SK-S1 public product evidence is recorded by the registered Linux producer on the exact public release archive; pending until its fresh-install receipt is bound to this release. Candidate and compatibility evidence do not substitute.';
export const PUBLIC_SK_S1_PENDING_GATE =
  'SK-S1 public product evidence is pending the registered Linux producer receipt for this release.';
export const PUBLIC_BROWSER_PENDING_SUMMARY =
  'SK-S1 browser evidence is pending; it is produced by the registered producer on the exact public release, not by this publication.';

export const LEGACY_V04_MISSING_ALTERNATIVES = [
  {
    service: 'Photos',
    message:
      'Photos has no accepted v0.4 alternative yet; Immich remains the beta default and the gap is release-blocking unless documented as a beta limitation.',
  },
  {
    service: 'Vault',
    message:
      'Vault has no accepted v0.4 alternative yet; Vaultwarden remains the beta default and the gap is release-blocking unless documented as a beta limitation.',
  },
];

export const CURRENT_MISSING_ALTERNATIVES = [
  {
    service: 'Photos',
    message:
      'Photos currently uses Immich as its supported default; no additional Photos alternative is claimed or verified by this release.',
  },
  {
    service: 'Vault',
    message:
      'Vault currently uses Vaultwarden as its supported default; no additional Vault alternative is claimed or verified by this release.',
  },
];

export const LEGACY_V04_KNOWN_LIMITATIONS = [
  'v0.4 browser evidence still must prove PocketID/passkey Owner login, TinyAuth ForwardAuth session acceptance, and default L3 app content; Immich StackKit demo photo and Cloudreve StackKit Demo/README.txt need live browser proof.',
];

export const CURRENT_KNOWN_LIMITATIONS = [
  'Live browser evidence still must prove PocketID/passkey Owner login, TinyAuth ForwardAuth session acceptance, and application content before those support claims are marked verified.',
];

export const LEGACY_V04_DEFAULT_KNOWN_LIMITATIONS = [
  'v0.4 is a BaseKit beta-hardening release and does not claim production readiness.',
  'Unreleased kit definitions remain out of v0.4 scope.',
  'Dokploy remains draft/non-beta until its full bootstrap path has evidence.',
];

export const CURRENT_DEFAULT_KNOWN_LIMITATIONS = [
  'Architecture v2 generation and apply capabilities are defined per kit and runtime owner; implemented operations do not establish application usability or recovery without matching runtime evidence.',
  'Modern Homelab is included as a public Preview definition but remains excluded from the supported live runtime until its concrete federation bridge, edge/verifier, TLS, health, and multi-site evidence exist.',
  'Dokploy remains draft/non-beta until its full bootstrap path has evidence.',
];

export const REQUIRED_BROWSER_EVIDENCE_CHECKS = [
  'pocketid-owner-passkey',
  'tinyauth-owner-session',
  'photos-demo-content',
  'files-demo-content',
  'vault-auth-boundary',
];

export const REQUIRED_BROWSER_CHECK_ROUTES = {
  'pocketid-owner-passkey': { host: 'id.lab.home', paths: ['/setup', '/settings/account'] },
  'tinyauth-owner-session': { host: 'auth.lab.home', paths: ['/', '/logout'] },
  'photos-demo-content': { host: 'photos.lab.home', paths: ['/photos'] },
  'files-demo-content': { host: 'files.lab.home', paths: ['/', '/home'] },
  'vault-auth-boundary': { host: 'vault.lab.home', paths: ['/'] },
};

export const MAX_BROWSER_CHECK_DURATION_SECONDS = 15 * 60;
export const MIN_BROWSER_SCREENSHOT_WIDTH = 320;
export const MIN_BROWSER_SCREENSHOT_HEIGHT = 240;

export const REQUIRED_BROWSER_PREFLIGHT_CHECKS = [
  'Required command: go',
  'Required command: node',
  'Required command: npm',
  'Required command: docker',
  'Docker Desktop availability',
  'Docker Desktop context',
  'Install isolated Playwright package',
  'Install isolated Playwright Chromium',
  'Playwright package availability',
  'Playwright Chromium availability',
];

export const REQUIRED_SETUP_DROPS = [
  'kuma-platform-bootstrap',
  'cloudreve-owner-bootstrap',
  'vaultwarden-admin-handoff',
  'immich-owner-bootstrap',
];

export const REQUIRED_OWNER_SETUP_SERVICES = [
  'photos',
  'files',
  'vault',
];

export const REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE = {
  photos: 'immich-owner-bootstrap',
  files: 'cloudreve-owner-bootstrap',
  vault: 'vaultwarden-admin-handoff',
};

export const CANONICAL_SCENARIOS = [
  {
    id: 'SK-S1',
    label: 'SK-S1 local no-mail Coolify beta',
    pendingSummary: PUBLIC_SK_S1_PENDING_SUMMARY,
    pendingGate: PUBLIC_SK_S1_PENDING_GATE,
  },
  {
    id: 'SK-S2',
    label: 'SK-S2 kombify.me cloud-owner Komodo beta',
    pendingSummary: 'SK-S2 kombify.me cloud-owner Komodo beta scenario artifact has not been attached to release evidence.',
    pendingGate: 'SK-S2 kombify.me cloud-owner Komodo beta scenario is pending released-archive evidence.',
  },
  {
    id: 'SK-S3',
    label: 'SK-S3 custom-domain explicit-owner Coolify beta',
    pendingSummary: 'SK-S3 custom-domain explicit-owner Coolify beta scenario artifact has not been attached to release evidence.',
    pendingGate: 'SK-S3 custom-domain explicit-owner Coolify beta scenario is pending released-archive evidence.',
  },
  {
    id: 'SK-S5',
    label: 'SK-S5 missing-mail negative',
    pendingSummary: 'SK-S5 missing-mail negative scenario artifact has not been attached to release evidence.',
    pendingGate: 'SK-S5 missing-mail negative scenario is pending released-archive evidence.',
  },
  {
    id: 'SK-S6',
    label: 'SK-S6 HA backup release-readiness',
    defaultStatus: 'not_applicable',
    pendingSummary:
      'SK-S6 HA backup release-readiness is not claimed by this release; HA or multi-server backup recovery remains unverified unless matching evidence is attached.',
    pendingGate: 'SK-S6 HA backup release-readiness contract evidence is pending.',
  },
];

export const SECURITY_BASELINE_SCENARIOS = new Set(['SK-S1', 'SK-S2', 'SK-S3']);
export const SECURITY_BASELINE_SCHEMA_VERSION = 'stackkit.security-baseline/v2';
export const SECURITY_BASELINE_MODE = 'architecture-v2-foundation';
export const HOST_SECURITY_SCHEMA_VERSION = 'stackkit.host-security-evidence/v1';
export const HOST_SECURITY_ENFORCED_CONTROLS = [
  'firewall.default_inbound',
  'ssh.password_authentication',
  'ssh.root_login',
  'ssh.port',
  'bruteforce.fail2ban',
  'updates.unattended_upgrades',
  'kernel.sysctl',
];
// The universal Architecture v2 host policy applies unattended security
// updates and kernel parameters; firewall, ssh and fail2ban are delegated to
// the Home and Cloud host-security owners (see hostSecurity evidence).
export const REQUIRED_SECURITY_BASELINE_CONTROLS = new Map([
  ['firewall', 'delegated'],
  ['sshPasswordAuthentication', 'delegated'],
  ['sshRootLogin', 'delegated'],
  ['sshPort', 'delegated'],
  ['fail2ban', 'delegated'],
  ['unattendedUpgrades', 'security'],
  ['sysctl', 'applied'],
]);

export const ALLOWED_BROWSER_FAILURE_PHASES = new Set([
  'wrapper',
  'command-preflight',
  'browser-preflight',
  'fresh-vm-rollout',
  'setup-state-export',
  'homelab-artifact',
  'browser-capture',
  'manifest-validation',
]);
