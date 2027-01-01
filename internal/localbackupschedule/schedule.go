// Package localbackupschedule lowers the CUE-governed UTC backup cadence to a
// bounded pair of local systemd units. It owns no plan or owner authority and
// never invokes the backup runtime directly.
package localbackupschedule

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/hostconformance"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

const (
	defaultUnitDirectory = "/etc/systemd/system"
	serviceUnitSuffix    = ".service"
	timerUnitSuffix      = ".timer"
	backupUnitPrefix     = "stackkit-local-backup-"
	// serviceTimeoutSec leaves room for a run that first takes back or finishes
	// an interrupted change, whose own limits add up to eight and a half hours,
	// and that waited up to two hours for a running one before.
	// The backup itself ends after runLimit. A longer limit that is asked for only
	// when needed (sd_notify) does not hold: such a change reloads systemd, and
	// that resets it.
	serviceTimeoutSec = 11 * 60 * 60
	// runLimit bounds the backup of one timer run.
	runLimit = 14 * time.Minute
	// timerFirstRunDelaySec is the one extra run after the timer starts. It
	// takes the first snapshot of a new server and repairs a schedule that did
	// not follow an Apply; without either it finds nothing due and ends.
	timerFirstRunDelaySec = 10 * 60
	unitOwnershipVersion  = "stackkit-local-backup-schedule/v1"
)

var (
	ErrSystemdUnavailable = errors.New("local backup scheduling requires an active local systemd manager")
	ErrUnitNotInstalled   = errors.New("local backup schedule units are not installed")
)

// LimitRun ends this process when the backup of a timer run is not done after
// runLimit. The unit then ends whatever it started, and starts again.
func LimitRun() {
	time.AfterFunc(runLimit, func() {
		_, _ = fmt.Fprintf(os.Stderr, "the scheduled backup did not finish within %s and was ended\n", runLimit)
		os.Exit(1)
	})
}

// Runner is the narrow command boundary for systemctl. Implementations must
// execute argv directly without a shell; the production runner applies its
// own short timeout and the package never sends backup-runtime commands here.
type Runner interface {
	Run(context.Context, []string) ([]byte, error)
}

// InitObserver is the shared hostconformance observation boundary. Production
// callers should leave it nil so the package observes the local host through
// hostconformance.ObserveInitSystem; tests may inject a deterministic fact.
type InitObserver func(context.Context) hostconformance.InitSystemFacts

// ProcessUID resolves the effective UID that will be written to systemd's
// User=. Production uses the numeric effective UID and never a caller supplied
// username.
type ProcessUID func() (string, error)

// Options configures the local command and filesystem boundaries. Unit names
// remain package-owned; UnitDirectory is intended for an injected test root
// and defaults to the system unit directory in production.
type Options struct {
	Runner        Runner
	ObserveInit   InitObserver
	CurrentUID    ProcessUID
	UnitDirectory string
}

// Scheduler renders and controls one workspace-bound local backup timer.
// Owner approval and signed plan state are deliberately outside this package.
type Scheduler struct {
	runner        Runner
	observeInit   InitObserver
	currentUID    ProcessUID
	unitDirectory string
}

// RenderRequest contains already resolved, owner-independent inputs. The
// schedule is the shared localbackuppolicy value; this package does not add
// defaults or parse arbitrary cron expressions.
type RenderRequest struct {
	WorkspacePath string
	SpecPath      string
	Schedule      localbackuppolicy.Schedule
	CLI           interface {
		Path() string
		Verify() error
	}
}

// UnitNames identifies the fixed service/timer pair derived from a workspace.
// The workspace digest prevents two local stacks from silently sharing a
// timer while keeping the unit identity independent of mutable plan fields.
type UnitNames struct {
	Service string `json:"service"`
	Timer   string `json:"timer"`
}

// RenderedUnits is the complete canonical unit pair and its confined paths.
// Unit bytes contain only paths, a process user, and the resolved UTC cadence;
// no credentials or owner material are included.
type RenderedUnits struct {
	Names         UnitNames
	ServicePath   string
	TimerPath     string
	ServiceBytes  []byte
	TimerBytes    []byte
	WorkspacePath string
	SpecPath      string
	// ProcessUID is the numeric effective UID used by User=.
	ProcessUID string
}

// UnitStatus is a read-only systemd status snapshot for one workspace timer.
// State values are normalized closed vocabulary; command diagnostics are not
// copied into the result.
type UnitStatus struct {
	Names        UnitNames `json:"names"`
	EnabledState string    `json:"enabledState"`
	ActiveState  string    `json:"activeState"`
	Enabled      bool      `json:"enabled"`
	Active       bool      `json:"active"`
}

// Digest returns the secret-free digest of both rendered unit files. The
// separator keeps the pair boundary unambiguous and lets an authority bind
// the exact service/timer bytes as one artifact.
func (units RenderedUnits) Digest() string {
	hasher := sha256.New()
	_, _ = hasher.Write(units.ServiceBytes)
	_, _ = hasher.Write([]byte{0})
	_, _ = hasher.Write(units.TimerBytes)
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil))
}

// New creates a scheduler with the shared host fact and direct command
// boundaries. It performs no observation, file write, or systemd mutation.
func New(options Options) *Scheduler {
	runner := options.Runner
	if runner == nil {
		runner = ExecRunner{}
	}
	observeInit := options.ObserveInit
	if observeInit == nil {
		observeInit = func(ctx context.Context) hostconformance.InitSystemFacts {
			return hostconformance.ObserveInitSystem(ctx, nil)
		}
	}
	currentUID := options.CurrentUID
	if currentUID == nil {
		currentUID = currentProcessUID
	}
	unitDirectory := options.UnitDirectory
	if unitDirectory == "" {
		unitDirectory = defaultUnitDirectory
	}
	return &Scheduler{
		runner: runner, observeInit: observeInit, currentUID: currentUID,
		unitDirectory: unitDirectory,
	}
}

func (s *Scheduler) requireSystemd(ctx context.Context) error {
	if s == nil || s.observeInit == nil {
		return ErrSystemdUnavailable
	}
	facts := s.observeInit(ctx)
	if !facts.SystemdActive() {
		return fmt.Errorf("%w: name=%s pid1=%s managerState=%s", ErrSystemdUnavailable, facts.Name, facts.PID1, facts.ManagerState)
	}
	return nil
}

// Available reports whether this host can run the timer at all, without
// writing or enabling anything.
func (s *Scheduler) Available(ctx context.Context) error { return s.requireSystemd(ctx) }

func (s *Scheduler) run(ctx context.Context, args ...string) ([]byte, error) {
	if len(args) == 0 {
		return nil, errors.New("systemd command is empty")
	}
	return s.runner.Run(ctx, args)
}

func (s *Scheduler) unitPaths(workspace string) (UnitNames, string, string, error) {
	names, err := UnitNamesForWorkspace(workspace)
	if err != nil {
		return UnitNames{}, "", "", err
	}
	directory, err := absolutePath(s.unitDirectory, "systemd unit directory")
	if err != nil {
		return UnitNames{}, "", "", err
	}
	return names, filepath.Join(directory, names.Service), filepath.Join(directory, names.Timer), nil
}
