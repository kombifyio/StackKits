export const SCENARIO_ID = 'SK-S1';

export const MAX_TIMEOUT_MS = 15 * 60 * 1000;

export const MAX_TIMEOUT_SECONDS = MAX_TIMEOUT_MS / 1000;

export const DEFAULT_TOTAL_TIMEOUT_MS = 14 * 60 * 1000;

export const DEFAULT_PER_CHECK_TIMEOUT_MS = 2 * 60 * 1000;

export const SETUP_ACTION_PER_SERVICE_TIMEOUT_MS = 6 * 60 * 1000;

export const SETUP_ACTION_RETRY_DELAY_MS = 2000;

export const DEFAULT_VIEWPORT = { width: 1440, height: 1000 };

export const LOCAL_PORT_MAPPED_URL_FIELDS = ['browserUrl', 'ownerSetupUrl', 'authUrl', 'photosUrl', 'filesUrl', 'vaultUrl'];

export const REQUIRED_CHECKS = [
  {
    name: 'pocketid-owner-passkey',
    serviceKey: 'id',
    urlField: 'ownerSetupUrl',
    expectedText: 'PocketID Owner passkey setup completed or visible',
    expectedPatterns: [/passkey|security key|webauthn|credential/i],
    evidencePolicy: 'pocketid-passkey-credential',
    interaction: 'owner-passkey',
  },
  {
    name: 'tinyauth-owner-session',
    serviceKey: 'auth',
    urlField: 'authUrl',
    expectedText: 'TinyAuth Owner session is active or ready through PocketID',
    expectedPatterns: [/logout|signed in|owner|tinyauth|pocket.?id/i],
    evidencePolicy: 'tinyauth-owner-session',
    interaction: 'login',
  },
  {
    name: 'photos-demo-content',
    serviceKey: 'photos',
    urlField: 'photosUrl',
    expectedText: 'Photos app renders at least one seeded Immich demo asset for the Owner',
    expectedPatterns: [/photos|immich/i],
    evidencePolicy: 'immich-demo-assets',
    interaction: 'login',
  },
  {
    name: 'files-demo-content',
    serviceKey: 'files',
    urlField: 'filesUrl',
    expectedText: 'Files app renders StackKit Demo/README.txt for the Owner',
    requiredPatterns: [/stackkit demo/i, /readme\.txt/i],
    evidencePolicy: 'cloudreve-demo-file',
    interaction: 'login',
  },
  {
    name: 'vault-auth-boundary',
    serviceKey: 'vault',
    urlField: 'vaultUrl',
    expectedText: 'Vault route stays behind the Owner authentication boundary',
    expectedPatterns: [/vaultwarden|bitwarden|sign in|login|tinyauth|pocket.?id/i],
    evidencePolicy: 'vault-auth-boundary',
    interaction: 'login',
  },
];

export const REQUIRED_SETUP_DROPS = [
  'kuma-platform-bootstrap',
  'cloudreve-owner-bootstrap',
  'vaultwarden-admin-handoff',
  'immich-owner-bootstrap',
];

export const REQUIRED_OWNER_SETUP_DROPS_BY_SERVICE = {
  photos: 'immich-owner-bootstrap',
  files: 'cloudreve-owner-bootstrap',
  vault: 'vaultwarden-admin-handoff',
};
