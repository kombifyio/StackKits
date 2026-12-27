package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kombifyio/stackkits/internal/docker"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/spf13/cobra"
)

// newBreakGlassResumeCommand only cleans up: it unpauses the containers a
// killed recovery command noted, and nothing else. Homelab's Guard runs it
// after such a command, so nobody waits for the next one to sign in.
func newBreakGlassResumeCommand() *cobra.Command {
	var asJSON bool
	command := &cobra.Command{
		Use:   "resume",
		Short: "Unpause the identity runtime after an interrupted recovery command",
		Long: `Unpause the identity runtime that a recovery command paused and could not
unpause because it was killed. Only the containers that command noted are
unpaused; without such a note nothing happens. Running it again is safe.`,
		Example: `  # After a recovery command was killed and nobody can sign in
  stackkit break-glass resume`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			root := getWorkDir()
			// Without a note there is nothing to clean up, whatever else runs on
			// this workspace. The lock below reads the note again.
			noted, err := identity.RecoveryPause(root)
			if err == nil && len(noted) > 0 {
				err = withLifecycleMutation(root, "break-glass resume", func() error { return resumeRecoveryRuntime(cmd.Context(), root) })
			}
			if err != nil {
				return fmt.Errorf("%w: %w", errIdentityRuntimePaused, err)
			}
			if asJSON {
				return writeCommandResult(cmd, cmd.CommandPath(), map[string]any{"resumed": len(noted) > 0})
			}
			if len(noted) == 0 {
				cmd.Println("No recovery command left the identity runtime paused.")
			} else {
				cmd.Println("The identity runtime runs again.")
			}
			return nil
		},
	}
	command.Flags().BoolVar(&asJSON, "json", false, "Print a JSON result")
	return command
}

// recoveryRuntimeVolumes finds the identity runtime's Docker volumes: the
// Pocket ID database of the one compose project that runs this workspace's
// identity runtime, and the step-ca database where the kit runs step-ca.
func recoveryRuntimeVolumes(ctx context.Context, root string) ([]identity.RecoveryVolumeSource, error) {
	// Basement runs Pocket ID and step-ca, and both databases are required;
	// the Cloud Kit runs Pocket ID only, under one of two project names.
	projects := []string{"stackkit-basement-core"}
	names := []string{identity.RecoveryVolumePocketID, identity.RecoveryVolumeStepCA}
	required := true
	if _, err := localevidence.LoadBasementRuntimeCustody(root); err != nil {
		projects, names, required = []string{"stackkit-cloud-core", "stackkit-cloud-core-standalone"}, []string{identity.RecoveryVolumePocketID}, false
	}
	client := docker.NewLocalClient()
	var volumes []identity.RecoveryVolumeSource
	for _, project := range projects {
		for _, name := range names {
			info, err := client.InspectVolume(ctx, project+"_"+name)
			if err != nil && required {
				return nil, fmt.Errorf("the identity runtime volume %s_%s is unavailable: %w", project, name, err)
			}
			if err != nil {
				continue
			}
			if info.Driver != "local" || info.Labels["com.docker.compose.project"] != project || info.Mountpoint == "" {
				return nil, fmt.Errorf("the identity runtime volume %s is not a local volume of %s", info.Name, project)
			}
			volumes = append(volumes, identity.RecoveryVolumeSource{Name: name, DockerVolume: info.Name, Dir: info.Mountpoint})
		}
	}
	found := map[string]bool{}
	for _, volume := range volumes {
		found[strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)] = true
	}
	if len(found) != 1 {
		return nil, errors.New("the Pocket ID database volume of exactly one identity runtime is required; run this on the Authority after apply")
	}
	return volumes, nil
}

// An Owner in the Homelab app waits 95 seconds for a setup or a new set
// (ownerRecoveryWait in Homelab), because a proxy in front of Homelab ends a
// request after about 100. The pause and the copy together take at most 65 of
// them; the other 30 are for the command to reach this server, for reading the
// set back and opening it, and for the answer.
const (
	// recoveryPauseLimit bounds how long the identity runtime stands still for
	// one set.
	recoveryPauseLimit = 45 * time.Second
	// recoveryCopyLimit bounds the optional copy to a bound backup target. The
	// local set is valid by then, and a copy that ran out of time is reported.
	recoveryCopyLimit = 20 * time.Second
)

// withRecoveryRuntimePaused freezes the Pocket ID and step-ca containers that
// write the given volumes while read runs, so the databases are copied in a
// crash-consistent state, and unfreezes them afterwards: also after the time
// limit, an interrupt or a termination. The containers are noted first, so a
// run that was killed outright is put right by break-glass resume and by the
// next recovery command (resumeRecoveryRuntime).
func withRecoveryRuntimePaused(ctx context.Context, root string, volumes []identity.RecoveryVolumeSource, read func(context.Context) error) (err error) {
	ctx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithTimeoutCause(ctx, recoveryPauseLimit, fmt.Errorf("reading the identity databases took longer than %s", recoveryPauseLimit))
	defer cancel()
	var running []string
	for _, volume := range volumes {
		project := strings.TrimSuffix(volume.DockerVolume, "_"+volume.Name)
		service := "pocketid"
		if volume.Name == identity.RecoveryVolumeStepCA {
			service = "step-ca"
		}
		out, err := recoveryDocker(ctx, "ps", "-q", "--no-trunc", "--filter", "status=running",
			"--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service="+service)
		if err != nil {
			return err
		}
		running = append(running, strings.Fields(string(out))...)
	}
	if len(running) > 0 {
		if err := identity.RecordRecoveryPause(root, running); err != nil {
			return err
		}
		// Registered first: a pause that fails part-way still unfreezes the
		// containers it froze.
		defer func() { err = errors.Join(err, resumeRecoveryRuntime(context.WithoutCancel(ctx), root)) }()
		if _, err := recoveryDocker(ctx, append([]string{"pause"}, running...)...); err != nil {
			return err
		}
	}
	return read(ctx)
}

// resumeRecoveryRuntime unfreezes the containers a recovery set write noted and
// that are still paused. The note stays until all of them run.
func resumeRecoveryRuntime(ctx context.Context, root string) error {
	noted, err := identity.RecoveryPause(root)
	if err != nil || len(noted) == 0 {
		return err
	}
	out, err := recoveryDocker(ctx, "ps", "-q", "--no-trunc", "--filter", "status=paused")
	if err != nil {
		return err
	}
	paused := strings.Fields(string(out))
	for _, id := range noted {
		if !slices.Contains(paused, id) {
			continue
		}
		if _, unpauseErr := recoveryDocker(ctx, "unpause", id); unpauseErr != nil {
			err = errors.Join(err, fmt.Errorf("container %s of the identity runtime is still paused: %w", id, unpauseErr))
		}
	}
	if err != nil {
		return err
	}
	return identity.ClearRecoveryPause(root)
}

// contextWriter ends a copy at its next write once ctx is done.
type contextWriter struct {
	ctx context.Context
	out io.Writer
}

func (w contextWriter) Write(data []byte) (int, error) {
	if w.ctx.Err() != nil {
		return 0, context.Cause(w.ctx)
	}
	return w.out.Write(data)
}

// recoveryDocker runs one closed docker command against the local daemon only.
func recoveryDocker(ctx context.Context, args ...string) ([]byte, error) {
	out, err := docker.NewLocalClient(docker.WithTimeout(time.Minute)).Output(ctx, args...)
	if err != nil {
		return nil, fmt.Errorf("docker %s failed", args[0])
	}
	return out, nil
}
