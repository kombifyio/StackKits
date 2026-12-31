package architecturev2renderer

import (
	"maps"

	"github.com/kombifyio/stackkits/internal/engine"
)

// nativeDockerSecretReader is how one container reads its secret values
// from files (ADR-0045 addendum A1 secret delivery rule; plan 20 S2.2).
// Exactly one form is set.
type nativeDockerSecretReader struct {
	// Mode names the pinned image's built-in file reader.
	Mode engine.AppModuleV3NativeSecretReader
	// Shim is the governed entrypoint shim for an image that reads a secret
	// only from its environment (owner decision 2026-10-02, plan 20 option
	// 1): every secret variable is its own mounted file, which the shim
	// reads into the process environment before it execs the image's own
	// entrypoint and command. Valid only for the pinned image it names.
	Shim *nativeDockerShim
	// Files are the fixed-path files the pinned image itself reads its
	// secrets from (a config file, a libpq password file, a value file at
	// a fixed path, a dotenv file). Each is rendered by the executor from
	// the private .env and copied into the container by the provider with
	// its owner and mode, like a Compose secret file; only its path and
	// digest enter the root and the state. Every secret variable of the
	// container is bound by exactly one file.
	Files []nativeDockerSecretFileSpec
	// Environment holds the literal, non-secret variables a Files reader
	// needs to find its files (a path such as PGPASSFILE). Only valid with
	// Files.
	Environment map[string]string
}

// nativeDockerSecretFileSpec is one fixed-path secret file of a Files
// reader.
type nativeDockerSecretFileSpec struct {
	// Target is the absolute path the image reads.
	Target string
	// Format is NativeDockerSecretFormatValue, ...Dotenv, ...YAML or
	// ...Pgpass.
	Format string
	// Variables are the container's secret variables in file order.
	Variables []string
	// Keys name each variable's entry: the dotted mapping path in a YAML
	// file, the variable name in a dotenv file (defaults to the variable).
	Keys []string
	// Optional variables may be absent from the container (a companion
	// secret that exists only with another workload); a file left with no
	// value is not written.
	Optional []string
	// UID, GID and Mode are the owner and mode the image's reader needs.
	UID, GID string
	Mode     int
}

// nativeDockerShim is the original start of one pinned image, read from the
// image configuration at that digest; the shim execs exactly this.
type nativeDockerShim struct {
	ImageDigest string
	Entrypoint  []string
	Command     []string
}

// nativeDockerReadersFor combines image capabilities owned by the embedded
// release module with the few readers requiring a typed adapter. Neither the
// input Compose document nor a Blueprint can register a reader.
func nativeDockerReadersFor(moduleRef string) (map[string]nativeDockerSecretReader, error) {
	module, ok, err := engine.EmbeddedAppModuleV3(moduleRef)
	if err != nil {
		return nil, wrap(ErrRendererFailure, "renderer.native-docker.module", "read embedded module", err)
	}
	readers := maps.Clone(nativeDockerSpecialReaders[moduleRef])
	if !ok {
		return readers, nil
	}
	for _, c := range module.Components {
		if c.NativeSecretReader == "" {
			continue
		}
		if _, exists := readers[c.ID]; exists {
			return nil, fail(ErrRendererFailure, "renderer.native-docker.module", "component %s declares two secret readers", c.ID)
		}
		if readers == nil {
			readers = make(map[string]nativeDockerSecretReader)
		}
		readers[c.ID] = nativeDockerSecretReader{Mode: c.NativeSecretReader}
	}
	return readers, nil
}

// Fixed formats and entrypoint shims are verified against the pinned image.
var nativeDockerSpecialReaders = map[string]map[string]nativeDockerSecretReader{
	// The init job runs psql and createdb as root. libpq requires mode 0600.
	"stackkits-immich-runtime":      {"immich-postgres-init": immichInitPgpassReader},
	"stackkits-immich-lite-runtime": {"immich-postgres-init": immichInitPgpassReader},
	// immich-power-tools reads IMMICH_API_KEY (and DB_PASSWORD) only from
	// its environment. Image config: Entrypoint ["docker-entrypoint.sh"],
	// Cmd ["node", "server.js"], user nextjs. `module raise` refuses a version
	// whose start differs (assumedStarts).
	"stackkits-immich-power-tools-runtime": {"immich-power-tools": {Shim: &nativeDockerShim{
		ImageDigest: immichPowerToolsImageDigest,
		Entrypoint:  []string{"docker-entrypoint.sh"}, Command: []string{"node", "server.js"},
	}}},
	// SearXNG reads server.secret_key from settings.yml unless SEARXNG_SECRET
	// is set; the governed entrypoint appends this file to the settings it
	// writes, as root, before the image entrypoint.
	"stackkits-searxng-runtime": {"searxng": {Files: []nativeDockerSecretFileSpec{{
		Target: SearxngSecretSettingsPath, Format: NativeDockerSecretFormatYAML,
		Variables: []string{"SEARXNG_SECRET"}, Keys: []string{"server.secret_key"}, UID: "0", GID: "0", Mode: 0o600,
	}}}},
	// The Roundcube image prefers /run/secrets/roundcube_des_key (read with
	// file_get_contents, not trimmed); the governed config reads it as the
	// web server user (www-data, gid 33) when the variable is unset.
	"stackkits-roundcube-runtime": {"roundcube": {Files: []nativeDockerSecretFileSpec{{
		Target: "/run/secrets/roundcube_des_key", Format: NativeDockerSecretFormatValue,
		Variables: []string{"ROUNDCUBEMAIL_DES_KEY"}, UID: "0", GID: "33", Mode: 0o440,
	}}}},
	// The Euro-Office entrypoint (root) reads Data/.private/jwt_secret when
	// JWT_SECRET is unset, the file it otherwise generates in the data
	// volume.
	"stackkits-euro-office-runtime": {"euro-office": {Files: []nativeDockerSecretFileSpec{{
		Target: "/var/www/euro-office/Data/.private/jwt_secret", Format: NativeDockerSecretFormatValue,
		Variables: []string{"JWT_SECRET"}, UID: "0", GID: "0", Mode: 0o600,
	}}}},
	// Open WebUI v0.14.3: start.sh (root) reads WEBUI_SECRET_KEY_FILE when
	// the variable is unset; open_webui/env.py loads /app/.env without
	// overriding the environment. The speech keys exist only with the
	// SpeechKit companion.
	"stackkits-private-ai-runtime": {"open-webui": {
		Files: []nativeDockerSecretFileSpec{{
			Target: "/run/stackkit/secrets/open-webui-secret-key", Format: NativeDockerSecretFormatValue,
			Variables: []string{"WEBUI_SECRET_KEY"}, UID: "0", GID: "0", Mode: 0o600,
		}, {
			Target: "/app/.env", Format: NativeDockerSecretFormatDotenv,
			Variables: []string{"WEBUI_ADMIN_PASSWORD", "AUDIO_STT_OPENAI_API_KEY", "AUDIO_TTS_OPENAI_API_KEY"},
			Optional:  []string{"AUDIO_STT_OPENAI_API_KEY", "AUDIO_TTS_OPENAI_API_KEY"}, UID: "0", GID: "0", Mode: 0o600,
		}},
		Environment: map[string]string{"WEBUI_SECRET_KEY_FILE": "/run/stackkit/secrets/open-webui-secret-key"},
	}},
}

// immichInitPgpassReader is the libpq password file of the Immich database
// init job.
var immichInitPgpassReader = nativeDockerSecretReader{
	Files: []nativeDockerSecretFileSpec{{
		Target: "/run/stackkit/secrets/pgpass", Format: NativeDockerSecretFormatPgpass,
		Variables: []string{"PGPASSWORD"}, UID: "0", GID: "0", Mode: 0o600,
	}},
	Environment: map[string]string{"PGPASSFILE": "/run/stackkit/secrets/pgpass"},
}

// SearxngSecretSettingsPath is where a native SearXNG container receives
// its secret settings; the governed entrypoint appends the file to
// settings.yml when it exists.
const SearxngSecretSettingsPath = "/run/stackkit/secrets/searxng-settings.yml"

// NativeDockerSpec is the complete input of one native workload root.
