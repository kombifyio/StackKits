package commands

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/spf13/cobra"
)

// applicationReleaseStanding is what an owner has to know about a release
// operation: whether the application runs, which release, and what goes on
// from here. Running is nil when Docker gave no answer.
type applicationReleaseStanding struct {
	Running *bool
	Release string
	Message string
	Next    []string
}

// applied reports whether the node runs the release the operation selects.
func (s applicationReleaseStanding) applied(record applicationrelease.Record) bool {
	if s.Running == nil || !*s.Running {
		return false
	}
	switch record.State {
	case applicationrelease.StateFinalized:
		return true
	case applicationrelease.StateCheckpointed:
		return s.Release == record.TargetRelease
	}
	return s.Release == record.PriorRelease
}

func runApplicationReleaseStatus(cmd *cobra.Command, o useCaseUpgradeOptions) error {
	record, err := applicationrelease.Read(getWorkDir(), strings.TrimSpace(o.status))
	if err != nil {
		return err
	}
	return writeApplicationReleaseResult(cmd, o, record, record.OperationID+" is "+string(record.State), nil)
}

// applicationReleaseReturnCommand returns the application to its prior release
// and data in one step, from every state of an open operation.
func applicationReleaseReturnCommand(record applicationrelease.Record) string {
	return "stackkit use-cases upgrade " + record.UseCaseRef + " --rollback " + record.OperationID + " --apply --owner-approve"
}

// applicationReleaseStandingOf reads the node, not only the record: an operation
// can be settled on paper while its application is still off.
func applicationReleaseStandingOf(ctx context.Context, record applicationrelease.Record) applicationReleaseStanding {
	// The command may be past its own deadline when it reports a failure.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	standing := applicationReleaseStanding{}
	docker := nativehost.NewOwnAdoptionDocker()
	_, running, err := docker.ApplicationContainer(ctx, record.ComposeProject, record.EntryComponent)
	if err == nil && record.ComposeProject != "" {
		standing.Running = &running
		if image, _, err := docker.ApplicationContainer(ctx, record.ComposeProject, record.ReleasedComponent()); err == nil {
			ref, _, _ := strings.Cut(image, "@")
			standing.Release = imageReleaseTag(ref)
		}
	}
	subject := record.WorkloadRef
	if record.ComponentRef != "" {
		subject = record.ComponentRef + " of " + record.WorkloadRef
	}
	switch {
	case standing.Running == nil:
		standing.Message = "Docker did not say whether " + record.WorkloadRef + " runs."
	case !running:
		standing.Message = record.WorkloadRef + " is off."
	case standing.Release == "":
		standing.Message = record.WorkloadRef + " runs."
	default:
		standing.Message = record.WorkloadRef + " runs with " + subject + " " + standing.Release + "."
		if record.ComponentRef == "" {
			standing.Message = record.WorkloadRef + " runs " + standing.Release + "."
		}
	}
	back := applicationReleaseReturnCommand(record)
	start := back + " (start " + subject + " " + record.PriorRelease + " with its data)"
	switch record.State {
	case applicationrelease.StateCheckpointStarted:
		if record.LiveDataChanging {
			standing.Message += " The move to " + record.TargetRelease + " ended while it replaced the data; the data of " + record.PriorRelease + " is retained."
		} else {
			standing.Message += " The change to " + record.TargetRelease + " ended before it replaced anything."
		}
		standing.Next = []string{start}
	case applicationrelease.StateCheckpointed:
		// Without an answer from Docker both ways are named; each checks the node itself.
		if standing.Running == nil || running && (standing.Release == "" || standing.Release == record.TargetRelease) {
			standing.Message += " The data of " + record.PriorRelease + " is retained until the change is finalized or rolled back."
			standing.Next = []string{
				"stackkit use-cases upgrade --finalize " + record.OperationID + " --owner-approve (accept " + record.TargetRelease + " and remove the retained data)",
				back + " (return to " + record.PriorRelease + " with its data)",
			}
			break
		}
		standing.Message += " " + record.TargetRelease + " is selected but does not run; the data of " + record.PriorRelease + " is retained."
		standing.Next = []string{start, "stackkit generate && stackkit apply (start " + subject + " " + record.TargetRelease + " instead)"}
	case applicationrelease.StateRollbackStarted:
		standing.Message += " The return to " + record.PriorRelease + " is not complete; its retained data is kept."
		standing.Next = []string{start}
	case applicationrelease.StateRolledBack:
		if running || standing.Running == nil {
			standing.Message += " The data of " + record.PriorRelease + " is back; the verification of the rollback is left."
			standing.Next = []string{back + " (verify the application and finish the rollback)"}
			break
		}
		standing.Message += " Its data and selection are back at " + record.PriorRelease + ", which has not started again."
		standing.Next = []string{start}
	}
	return standing
}

// resumePriorApplication starts the unchanged containers of the prior release
// as soon as their data is back. Preparing and applying the prior plan follows
// and can take minutes or fail; the application does not wait for either. A
// application container the target already replaced is left to that Apply.
// Moving a component replaces only that one: its container is created again from
// the restored Compose file.
func resumePriorApplication(ctx context.Context, wd string, record applicationrelease.Record) error {
	component := record.ComponentRef != ""
	if component && (len(record.RuntimeFiles) == 0 || os.Getenv(opentofu.NativeModulesEnv) != "") {
		return nil // Without the prior file, or with OpenTofu owning the containers, only Apply starts it.
	}
	return withLifecycleMutation(wd, "use-cases upgrade", func() error {
		current, err := applicationrelease.Read(wd, record.OperationID)
		if err != nil {
			return err
		}
		if current.State != applicationrelease.StateRolledBack {
			return fmt.Errorf("release operation %s changed to %s", current.OperationID, current.State)
		}
		if err := servicecontrol.RequireUpgradeStartAllowed(wd); err != nil {
			return err
		}
		pin := current.PriorImage.Ref + "@" + current.PriorImage.Digest
		applied, found, err := nativehost.PersistedApplicationEntryImage(wd, current.ComposeProject, current.ReleasedComponent())
		if err != nil || !found || applied != pin {
			return err
		}
		image, running, err := nativehost.NewOwnAdoptionDocker().ApplicationContainer(ctx, current.ComposeProject, current.EntryComponent)
		if err != nil || running {
			return err
		}
		if component {
			return restoreactivation.ReturnApplicationComponent(ctx, wd, current.ComposeProject)
		}
		if image != pin {
			return nil
		}
		return restoreactivation.ResumeApplicationProject(ctx, wd, current.ComposeProject)
	})
}
