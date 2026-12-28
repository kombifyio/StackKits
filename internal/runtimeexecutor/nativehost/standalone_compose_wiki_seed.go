package nativehost

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const wikiStarterRestartTimeout = 30 * time.Second

var wikiStarterIdentityPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{2,63}$`)

// SeedStandaloneComposeWikiStarter imports a canonical kombify.wiki.v1 starter
// bundle into the admitted local Wiki volume by stopping the Wiki service,
// exclusively re-verifying the stopped SQLite database is still an untouched
// empty generation-1 database for the exact expected Space/writer identity,
// preserving a recoverable pre-starter backup, running `/app/wiki import` inside
// the exact pinned Compose service image with `--pull never`, and restarting
// the existing container with `compose start wiki` under a bounded independent
// recovery context.
func SeedStandaloneComposeWikiStarter(
	ctx context.Context,
	workspace string,
	deployment SelectedPaaSWorkloadDeployment,
	expectedSpaceID, expectedWriterID string,
	bundle map[string][]byte,
) (returnErr error) {
	if deployment.WorkloadRef != "wiki" || deployment.ModuleRef != "stackkits-wiki-runtime" || deployment.RuntimeAdapter.ID != standaloneComposeAdapterRef {
		return errors.New("Wiki starter seed requires the applied standalone Wiki workload")
	}
	if !wikiStarterIdentityPattern.MatchString(expectedSpaceID) || !wikiStarterIdentityPattern.MatchString(expectedWriterID) {
		return errors.New("Wiki starter seed requires valid initialized space_id and writer_id")
	}
	if _, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-wiki-runtime", deployment.Bundle); err != nil {
		return err
	}
	archive, err := packWikiStarterTar(bundle)
	if err != nil {
		return err
	}
	ops, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return err
	}
	o := ops.(*osStandaloneComposeWorkloadOperations)
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return err
	}
	if err := o.verifyPersisted(project); err != nil {
		return err
	}
	raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
	if err != nil {
		return fmt.Errorf("observe Wiki container before starter seed: %w", err)
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return err
	}
	if _, err := observeStandaloneComposeComponentsWithIdentity(project.bundle.Components, statuses, true); err != nil {
		return err
	}

	prefix := []string{
		"compose", "--project-name", project.name,
		"--env-file", filepath.Join(project.directory, standaloneComposeEnvFile),
		"-f", filepath.Join(project.directory, "compose.yaml"),
	}
	// Register restart recovery BEFORE stopping Wiki so even cancellation
	// during `stop` leaves Wiki running again via `compose start wiki`.
	restarted := false
	defer func() {
		if restarted {
			return
		}
		restartCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wikiStarterRestartTimeout)
		defer cancel()
		startArgs := append(append([]string(nil), prefix...), "start", "wiki")
		if _, startErr := o.runner.Run(restartCtx, startArgs, project.directory); startErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("restart Wiki after starter import: %w", startErr))
		}
	}()

	if _, err := o.runner.Run(ctx, append(append([]string(nil), prefix...), "stop", "wiki"), project.directory); err != nil {
		return fmt.Errorf("stop Wiki before starter import: %w", err)
	}

	if err := o.runGovernedWikiStarterImport(ctx, project.directory, prefix, expectedSpaceID, expectedWriterID, archive); err != nil {
		return err
	}

	// Start immediately before waiting for HTTP readiness so waitForApplicationHTTP
	// observes the restarted container within ctx.
	startArgs := append(append([]string(nil), prefix...), "start", "wiki")
	if _, err := o.runner.Run(ctx, startArgs, project.directory); err != nil {
		return fmt.Errorf("start Wiki after starter import: %w", err)
	}
	restarted = true
	return o.waitForApplicationHTTP(ctx, project)
}

func packWikiStarterTar(bundle map[string][]byte) ([]byte, error) {
	if len(bundle) == 0 {
		return nil, errors.New("Wiki starter bundle is empty")
	}
	paths := make([]string, 0, len(bundle))
	for name := range bundle {
		cleaned := path.Clean(name)
		if cleaned != name || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") || strings.Contains(cleaned, "\\") {
			return nil, fmt.Errorf("Wiki starter bundle path %q is not a clean relative path", name)
		}
		paths = append(paths, name)
	}
	sort.Strings(paths)

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	dirs := map[string]bool{}
	for _, name := range paths {
		if dir := path.Dir(name); dir != "." && !dirs[dir] {
			dirs[dir] = true
			if err := tw.WriteHeader(&tar.Header{
				Name:     dir + "/",
				Mode:     0o755,
				Typeflag: tar.TypeDir,
			}); err != nil {
				return nil, err
			}
		}
		data := bundle[name]
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// wikiStarterUntouchedExportCheck fails unless the stopped database export in
// "$cur" is the expected Space at generation 1 whose writer is the expected
// writer at epoch 1, with every content table empty. Binding epoch 1 to the
// writer object means a writer takeover after the HTTP inspection (a new epoch
// for the same or another writer) refuses the seed instead of overwriting it.
const wikiStarterUntouchedExportCheck = `grep -Fq "\"space_id\":\"$STACKKIT_EXPECTED_SPACE_ID\"" "$cur/manifest.json" || { echo wiki-space-mismatch >&2; exit 22; }; ` +
	`grep -Fq "\"writer\":{\"epoch\":1,\"writer_id\":\"$STACKKIT_EXPECTED_WRITER_ID\"}" "$cur/manifest.json" || { echo wiki-writer-not-epoch-1 >&2; exit 22; }; ` +
	`grep -Fq '"generation":1,' "$cur/manifest.json" || { echo wiki-not-generation-1 >&2; exit 22; }; ` +
	`for f in pages.jsonl revisions.jsonl sections.jsonl entities.jsonl claims.jsonl sources.jsonl activations.jsonl claim_events.jsonl page_claims.jsonl; do [ -f "$cur/$f" ] && [ ! -s "$cur/$f" ] || { echo "wiki-not-empty:$f" >&2; exit 22; }; done`

// runGovernedWikiStarterImport runs the bounded, offline (`--pull never`)
// starter import through the same closed local Docker contract used by
// osStandaloneComposeProcessRunner, re-verifying the stopped SQLite database
// under exclusive ownership and preserving a pre-starter backup before replacing
// /var/lib/wiki/wiki.db.
func (o *osStandaloneComposeWorkloadOperations) runGovernedWikiStarterImport(
	ctx context.Context,
	directory string,
	prefix []string,
	expectedSpaceID, expectedWriterID string,
	archive []byte,
) error {
	if len(prefix) != 7 || prefix[0] != "compose" || prefix[1] != "--project-name" ||
		!strings.HasPrefix(prefix[2], "stackkit-wiki-") ||
		prefix[3] != "--env-file" || filepath.Dir(prefix[4]) != directory || filepath.Base(prefix[4]) != standaloneComposeEnvFile ||
		prefix[5] != "-f" || filepath.Dir(prefix[6]) != directory || filepath.Base(prefix[6]) != "compose.yaml" {
		return errors.New("Wiki starter import rejected outside closed Compose contract")
	}
	// Verify the stopped wiki.db is still the exact untouched generation-1,
	// writer-epoch-1 empty database before importing and replacing it; keep a
	// recoverable pre-starter backup copy beside it.
	script := strings.Join([]string{
		"set -eu",
		`dir=$(mktemp -d /var/lib/wiki/.starter-XXXXXX)`,
		`cur=$(mktemp -d /var/lib/wiki/.current-XXXXXX)`,
		`bak_tmp="/var/lib/wiki/.wiki.db.pre-starter.bak.tmp.$$"`,
		`trap 'rm -rf "$dir" "$cur" "$bak_tmp" /var/lib/wiki/wiki.db.incoming /var/lib/wiki/wiki.db.incoming-journal' EXIT`,
		`/app/wiki export -file /var/lib/wiki/wiki.db "$cur"`,
		wikiStarterUntouchedExportCheck,
		`tar -xf - -C "$dir"`,
		`/app/wiki import -file /var/lib/wiki/wiki.db.incoming "$dir" >/dev/null`,
		`if [ ! -f /var/lib/wiki/.wiki.db.pre-starter.bak ]; then (umask 077; cp /var/lib/wiki/wiki.db "$bak_tmp"); cmp -s /var/lib/wiki/wiki.db "$bak_tmp"; mv -f "$bak_tmp" /var/lib/wiki/.wiki.db.pre-starter.bak; fi`,
		`mv -f /var/lib/wiki/wiki.db.incoming /var/lib/wiki/wiki.db`,
		`rm -f /var/lib/wiki/wiki.db-journal /var/lib/wiki/wiki.db-wal /var/lib/wiki/wiki.db-shm`,
	}, "; ")

	executable, err := exec.LookPath("docker")
	if err != nil {
		return &standaloneComposeProcessError{output: "docker-not-found", cause: err}
	}
	args := append([]string{"--host", ownLocalDockerEndpoint()}, prefix...)
	args = append(args,
		"run", "--rm", "--no-deps", "--pull", "never", "-T",
		"-e", "STACKKIT_EXPECTED_SPACE_ID="+expectedSpaceID,
		"-e", "STACKKIT_EXPECTED_WRITER_ID="+expectedWriterID,
		"--entrypoint", "/bin/sh", "wiki", "-ec", script,
	)
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = directory
	cmd.Env = []string{"LANG=C", "LC_ALL=C"}
	cmd.Stdin = bytes.NewReader(archive)
	tail := &standaloneComposeTailBuffer{limit: 4 << 10}
	cmd.Stdout = tail
	cmd.Stderr = tail
	if err := cmd.Run(); err != nil {
		return &standaloneComposeProcessError{
			output: boundedBasementCoreProcessDiagnostic(tail.Bytes()),
			cause:  fmt.Errorf("import Wiki starter bundle: %w", err),
		}
	}
	return nil
}
