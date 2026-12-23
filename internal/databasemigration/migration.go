// Package databasemigration moves the data of one companion database of an
// application to a later version of its official image on the node.
//
// PostgreSQL opens only data of its own major and MariaDB only upgrades a
// release series in place and never back, so such a move exports a private copy
// of the prior data with the prior image, imports it with the new image into a
// staging volume of its own, compares every account, row and object of both,
// and replaces the live volume only after the new database opened once more on
// its own. The live volume is mounted read-only until then. Every other version
// opens the prior data as it is.
//
// The caller has stopped the application and holds a read-back copy of its
// volumes; nothing here restores one.
package databasemigration

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// Reasons of a move that did not reach the live data.
const (
	ReasonExportFailed   = "database_export_failed"
	ReasonImportFailed   = "database_import_failed"
	ReasonVerifyMismatch = "database_verify_mismatch"
)

// Error is a failed step of a move. Its text never carries data of the
// database: the steps answer with their own messages only.
type Error struct {
	Reason string
	err    error
}

func (e *Error) Error() string { return e.err.Error() }
func (e *Error) Unwrap() error { return e.err }

// Image is one exact image pin.
type Image struct {
	Ref, Digest string
}

func (i Image) pinned() (string, error) {
	separator := strings.LastIndex(i.Ref, ":")
	if separator <= strings.LastIndex(i.Ref, "/") || !strings.HasPrefix(i.Digest, "sha256:") {
		return "", fmt.Errorf("databasemigration: %q is no exact image pin", i.Ref)
	}
	return i.Ref[:separator] + "@" + i.Digest, nil
}

// Move is one guided move. The versions are what the images themselves report,
// since a catalog default can be a floating tag.
type Move struct {
	OperationID            string
	Product                resolvedplan.CompanionProduct
	From, To               Image
	FromVersion, ToVersion resolvedplan.CompanionVersion
	LiveVolume             string
}

// Supported reports the products a node moves. The other official images stay
// with their StackKits release.
func Supported(product resolvedplan.CompanionProduct) bool {
	_, ok := engines[product]
	return ok
}

// engines names the server of every supported product and how it reports its
// version.
var engines = map[resolvedplan.CompanionProduct]struct {
	binary  string
	version *regexp.Regexp
}{
	resolvedplan.CompanionMariaDB:    {"mariadbd", regexp.MustCompile(`Ver (\d+\.\d+\.\d+)-MariaDB`)},
	resolvedplan.CompanionPostgreSQL: {"postgres", regexp.MustCompile(`\(PostgreSQL\) (\d+\.\d+)(?:\s|$)`)},
	resolvedplan.CompanionRedis:      {"redis-server", regexp.MustCompile(`Redis server v=(\d+\.\d+\.\d+)(?:\s|$)`)},
	resolvedplan.CompanionValkey:     {"valkey-server", regexp.MustCompile(`Valkey server v=(\d+\.\d+\.\d+)(?:\s|$)`)},
}

// RequiresImport reports whether the prior data does not open under the new
// version and is exported and imported: another PostgreSQL major or another
// MariaDB series. It refuses a version that is not later.
func RequiresImport(product resolvedplan.CompanionProduct, from, to resolvedplan.CompanionVersion) (bool, error) {
	if !Supported(product) {
		return false, fmt.Errorf("databasemigration: %s is not moved on the node", product)
	}
	later := false
	for index := range 3 {
		if from.Part(index) != to.Part(index) {
			later = to.Part(index) > from.Part(index)
			break
		}
	}
	if !later {
		return false, fmt.Errorf("databasemigration: %s %s is not later than the running %s", product, versionText(to), versionText(from))
	}
	switch product {
	case resolvedplan.CompanionPostgreSQL:
		if from.Part(0) < 14 {
			return false, fmt.Errorf("databasemigration: PostgreSQL %d is too old for a guided move", from.Part(0))
		}
		return from.Part(0) != to.Part(0), nil
	case resolvedplan.CompanionMariaDB:
		if from.Part(0) < 10 || from.Part(0) == 10 && from.Part(1) < 6 {
			return false, fmt.Errorf("databasemigration: MariaDB %s is too old for a guided move", versionText(from))
		}
		return from.Part(0) != to.Part(0) || from.Part(1) != to.Part(1), nil
	default:
		return false, nil
	}
}

func versionText(version resolvedplan.CompanionVersion) string {
	parts := make([]string, len(version.Core))
	for index, part := range version.Core {
		parts[index] = strconv.Itoa(part)
	}
	return strings.Join(parts, ".")
}

// Docker runs the containers and the staging volume of a move on the node's
// local daemon.
type Docker struct {
	run func(ctx context.Context, args ...string) ([]byte, error)
}

// NewDocker returns the node's local Docker.
func NewDocker() *Docker { return &Docker{run: runDocker} }

func runDocker(ctx context.Context, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "docker", append([]string{"--host", "unix:///var/run/docker.sock"}, args...)...) // #nosec G204 -- every argument is fixed or a verified pin, volume or operation identity.
	command.WaitDelay = 10 * time.Second
	command.Env = []string{"PATH=" + os.Getenv("PATH")}
	// The daemon client reads its registry credentials from the home directory.
	if home := os.Getenv("HOME"); home != "" {
		command.Env = append(command.Env, "HOME="+home)
	}
	return command.CombinedOutput()
}

const operationLabel = "io.stackkit.database-migration.operation"

// Pull fetches an image before the application stops, so that no registry
// answer decides anything once it did.
func (d *Docker) Pull(ctx context.Context, image Image) error {
	pinned, err := image.pinned()
	if err != nil {
		return err
	}
	if output, err := d.run(ctx, "pull", "--quiet", pinned); err != nil {
		return fmt.Errorf("databasemigration: pull %s: %w", image.Ref, dockerError(output, err))
	}
	return nil
}

// Version asks an image on the node which version its server has.
func (d *Docker) Version(ctx context.Context, product resolvedplan.CompanionProduct, image Image) (resolvedplan.CompanionVersion, error) {
	engine, ok := engines[product]
	if !ok {
		return resolvedplan.CompanionVersion{}, fmt.Errorf("databasemigration: %s is not moved on the node", product)
	}
	pinned, err := image.pinned()
	if err != nil {
		return resolvedplan.CompanionVersion{}, err
	}
	output, err := d.run(ctx, "run", "--rm", "--pull", "never", "--network", "none", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--user", "65534:65534", "--entrypoint", engine.binary, pinned, "--version")
	if err != nil {
		return resolvedplan.CompanionVersion{}, fmt.Errorf("databasemigration: read the version of %s: %w", image.Ref, dockerError(output, err))
	}
	match := engine.version.FindSubmatch(output)
	if match == nil {
		return resolvedplan.CompanionVersion{}, fmt.Errorf("databasemigration: %s reports no stable %s version", image.Ref, product)
	}
	version, ok := resolvedplan.ParseCompanionVersion(string(match[1]))
	if !ok {
		return resolvedplan.CompanionVersion{}, fmt.Errorf("databasemigration: %s reports no stable %s version", image.Ref, product)
	}
	return version, nil
}

var (
	//go:embed scripts/lib.sh
	libScript string
	//go:embed scripts/postgres-lib.sh
	postgresLib string
	//go:embed scripts/postgres-export.sh
	postgresExport string
	//go:embed scripts/postgres-import.sh
	postgresImport string
	//go:embed scripts/mariadb-lib.sh
	mariadbLib string
	//go:embed scripts/mariadb-export.sh
	mariadbExport string
	//go:embed scripts/mariadb-import.sh
	mariadbImport string
	//go:embed scripts/promote.sh
	promoteScript string
)

// scripts returns the export and the import of a product and their versions.
func (m Move) scripts() (export, load string, environment []string, err error) {
	switch m.Product {
	case resolvedplan.CompanionPostgreSQL:
		return libScript + postgresLib + postgresExport, libScript + postgresLib + postgresImport,
			[]string{"OLD_MAJOR=" + strconv.Itoa(m.FromVersion.Part(0)), "NEW_MAJOR=" + strconv.Itoa(m.ToVersion.Part(0))}, nil
	case resolvedplan.CompanionMariaDB:
		series := func(version resolvedplan.CompanionVersion) string {
			return strconv.Itoa(version.Part(0)) + "." + strconv.Itoa(version.Part(1))
		}
		return libScript + mariadbLib + mariadbExport, libScript + mariadbLib + mariadbImport,
			[]string{"OLD_SERIES=" + series(m.FromVersion), "NEW_SERIES=" + series(m.ToVersion)}, nil
	default:
		return "", "", nil, fmt.Errorf("databasemigration: %s data is not imported", m.Product)
	}
}

// stagingVolume is the one volume a move writes before its data is proven.
func stagingVolume(operation string) string {
	sum := sha256.Sum256([]byte(operation))
	return "stackkit-database-move-" + hex.EncodeToString(sum[:8])
}

// Import exports the live data read-only with the prior image and imports it
// into a fresh staging volume with the new one. On success the staging volume
// holds the complete new database and the result says what was compared; on any
// failure it is removed and the live volume is as it was.
func (d *Docker) Import(ctx context.Context, move Move) (applicationrelease.DatabaseVerification, error) {
	var none applicationrelease.DatabaseVerification
	verification, err := d.load(ctx, move)
	if err == nil {
		return verification, nil
	}
	// The cleanup outlives an exhausted or cancelled step.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return none, errors.Join(err, d.Discard(cleanup, move.OperationID))
}

const cleanupTimeout = 2 * time.Minute

func (d *Docker) load(ctx context.Context, move Move) (applicationrelease.DatabaseVerification, error) {
	var none applicationrelease.DatabaseVerification
	failed := func(reason string, err error) (applicationrelease.DatabaseVerification, error) {
		return none, &Error{Reason: reason, err: err}
	}
	export, load, environment, err := move.scripts()
	if err != nil {
		return failed(ReasonExportFailed, err)
	}
	if err := d.requireIdle(ctx, move.LiveVolume); err != nil {
		return failed(ReasonExportFailed, err)
	}
	if err := d.Discard(ctx, move.OperationID); err != nil {
		return failed(ReasonExportFailed, err)
	}
	stage := stagingVolume(move.OperationID)
	if output, err := d.run(ctx, "volume", "create", "--driver", "local", "--label", operationLabel+"="+move.OperationID, stage); err != nil {
		return failed(ReasonExportFailed, fmt.Errorf("databasemigration: create the staging volume: %w", dockerError(output, err)))
	}
	if _, err := d.requireStage(ctx, move.OperationID); err != nil {
		return failed(ReasonExportFailed, err)
	}
	mounts := []string{"type=volume,src=" + move.LiveVolume + ",dst=/stackkit/old,readonly", "type=volume,src=" + stage + ",dst=/stackkit/new"}
	if _, _, err := d.step(ctx, move.OperationID, "export", move.From, mounts, environment, export); err != nil {
		return failed(ReasonExportFailed, err)
	}
	answer, code, err := d.step(ctx, move.OperationID, "import", move.To, mounts[1:], environment, load)
	if err != nil {
		if code == exitMismatch {
			return failed(ReasonVerifyMismatch, err)
		}
		return failed(ReasonImportFailed, err)
	}
	verification, err := parseResult(answer)
	if err != nil {
		return failed(ReasonVerifyMismatch, err)
	}
	return verification, nil
}

// Promote replaces the content of the live volume with the proven staging
// volume, reads both back as one tree digest and removes the staging volume.
// From its first byte on only the caller's checkpoint holds the prior data.
func (d *Docker) Promote(ctx context.Context, move Move) error {
	failed := func(err error) error { return &Error{Reason: ReasonImportFailed, err: err} }
	stage, err := d.requireStage(ctx, move.OperationID)
	if err != nil {
		return failed(err)
	}
	if err := d.requireIdle(ctx, move.LiveVolume); err != nil {
		return failed(err)
	}
	mounts := []string{"type=volume,src=" + stage + ",dst=/stackkit/old,readonly", "type=volume,src=" + move.LiveVolume + ",dst=/stackkit/new"}
	if _, _, err := d.step(ctx, move.OperationID, "promote", move.To, mounts, nil, promoteScript); err != nil {
		return failed(err)
	}
	if err := d.Discard(ctx, move.OperationID); err != nil {
		return failed(err)
	}
	return nil
}

// Discard removes every container and the staging volume of a move. It is
// repeated safely and never touches a volume of another operation.
func (d *Docker) Discard(ctx context.Context, operation string) error {
	output, err := d.run(ctx, "ps", "--all", "--quiet", "--no-trunc", "--filter", "label="+operationLabel+"="+operation)
	if err != nil {
		return fmt.Errorf("databasemigration: find containers of the move: %w", dockerError(output, err))
	}
	if ids := strings.Fields(string(output)); len(ids) != 0 {
		if output, err := d.run(ctx, append([]string{"rm", "--force", "--volumes"}, ids...)...); err != nil {
			return fmt.Errorf("databasemigration: remove containers of the move: %w", dockerError(output, err))
		}
	}
	output, err = d.run(ctx, "volume", "ls", "--quiet", "--filter", "label="+operationLabel+"="+operation)
	if err != nil {
		return fmt.Errorf("databasemigration: find the staging volume: %w", dockerError(output, err))
	}
	for _, name := range strings.Fields(string(output)) {
		if name != stagingVolume(operation) {
			return fmt.Errorf("databasemigration: volume %s names this move and is not its staging volume", name)
		}
		if output, err := d.run(ctx, "volume", "rm", name); err != nil {
			return fmt.Errorf("databasemigration: remove the staging volume: %w", dockerError(output, err))
		}
	}
	return nil
}

// requireStage proves that the staging volume belongs to this move: Docker
// answers "volume create" for an existing name without changing it.
func (d *Docker) requireStage(ctx context.Context, operation string) (string, error) {
	name := stagingVolume(operation)
	output, err := d.run(ctx, "volume", "inspect", name)
	if err != nil {
		return "", fmt.Errorf("databasemigration: inspect the staging volume: %w", dockerError(output, err))
	}
	var volumes []struct {
		Name   string            `json:"Name"`
		Driver string            `json:"Driver"`
		Labels map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(output, &volumes); err != nil || len(volumes) != 1 || volumes[0].Name != name || volumes[0].Driver != "local" || volumes[0].Labels[operationLabel] != operation {
		return "", errors.New("databasemigration: the staging volume belongs to another operation")
	}
	return name, nil
}

// requireIdle proves that no container runs on a volume.
func (d *Docker) requireIdle(ctx context.Context, volume string) error {
	output, err := d.run(ctx, "ps", "--quiet", "--no-trunc", "--filter", "volume="+volume)
	if err != nil {
		return fmt.Errorf("databasemigration: find containers of the database volume: %w", dockerError(output, err))
	}
	if len(strings.Fields(string(output))) != 0 {
		return errors.New("databasemigration: a container still runs on the database volume")
	}
	if output, err := d.run(ctx, "volume", "inspect", "--format", "{{.Name}}", volume); err != nil || strings.TrimSpace(string(output)) != volume {
		return errors.New("databasemigration: the database volume does not exist")
	}
	return nil
}

const (
	answerPrefix = "stackkit-db: "
	resultPrefix = "result "
	// exitMismatch is the exit code of a finished comparison that differs.
	exitMismatch = 20
)

// step runs one script of a move as root in a container without network and
// returns the messages it answered with.
func (d *Docker) step(ctx context.Context, operation, name string, image Image, mounts, environment []string, script string) ([]string, int, error) {
	pinned, err := image.pinned()
	if err != nil {
		return nil, 0, err
	}
	args := []string{"run", "--rm", "--pull", "never", "--name", stagingVolume(operation) + "-" + name, "--label", operationLabel + "=" + operation,
		"--network", "none", "--no-healthcheck", "--user", "0:0", "--shm-size", "256m",
		"--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--cap-add", "SETGID", "--cap-add", "SETUID",
		"--security-opt", "no-new-privileges"}
	for _, mount := range mounts {
		args = append(args, "--mount", mount)
	}
	for _, variable := range environment {
		args = append(args, "--env", variable)
	}
	output, err := d.run(ctx, append(args, "--entrypoint", "bash", pinned, "-euo", "pipefail", "-c", script)...)
	var answers []string
	for _, line := range strings.Split(string(output), "\n") {
		if answer, ok := strings.CutPrefix(line, answerPrefix); ok {
			answers = append(answers, strings.TrimSpace(answer))
		}
	}
	if err == nil {
		return answers, 0, nil
	}
	if ctx.Err() != nil {
		return nil, 0, fmt.Errorf("databasemigration: %s did not finish: %w", name, ctx.Err())
	}
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	}
	if len(answers) == 0 {
		return nil, code, fmt.Errorf("databasemigration: %s: %w", name, dockerError(output, err))
	}
	return nil, code, fmt.Errorf("databasemigration: %s: %s", name, strings.Join(answers[max(0, len(answers)-2):], "; "))
}

// parseResult reads the counts of the equal comparison.
func parseResult(answers []string) (applicationrelease.DatabaseVerification, error) {
	var verification applicationrelease.DatabaseVerification
	for _, answer := range answers {
		counts, ok := strings.CutPrefix(answer, resultPrefix)
		if !ok {
			continue
		}
		if read, err := fmt.Sscanf(counts, "databases=%d tables=%d rows=%d", &verification.Databases, &verification.Tables, &verification.Rows); err != nil || read != 3 || verification.Databases < 1 {
			break
		}
		verification.Summary = fmt.Sprintf("%d databases, %d tables and %d rows are equal to the export", verification.Databases, verification.Tables, verification.Rows)
		return verification, nil
	}
	return verification, errors.New("databasemigration: the import reported no comparison")
}

// dockerError adds what the Docker client said.
func dockerError(output []byte, err error) error {
	detail := strings.TrimSpace(string(output))
	if len(detail) > 600 {
		detail = detail[len(detail)-600:]
	}
	if detail == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, detail)
}
