package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

// releaseWorkload is the one selected application of a use case whose catalog
// admits a release choice, read from the applied plan.
type releaseWorkload struct {
	workload, module, entry string
	current                 architecturev2renderer.WorkloadRelease
	choice                  resolvedplan.ComponentReleaseChoice
}

func selectReleaseWorkload(plan generationartifact.VerifiedPlan, workloads []string) (releaseWorkload, error) {
	var document struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
		} `json:"workloads"`
		Modules []struct {
			ID      string `json:"id"`
			Runtime struct {
				EntryComponentRef string `json:"entryComponentRef"`
				Image             struct {
					Ref    string `json:"ref"`
					Digest string `json:"digest"`
				} `json:"image"`
				Components []struct {
					ID    string `json:"id"`
					Image struct {
						Ref    string `json:"ref"`
						Digest string `json:"digest"`
					} `json:"image"`
				} `json:"components"`
			} `json:"runtime"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(plan.Canonical(), &document); err != nil {
		return releaseWorkload{}, err
	}
	var found []releaseWorkload
	for _, workload := range document.Workloads {
		if !containsString(workloads, workload.ID) {
			continue
		}
		choice, ok := architecturev2renderer.WorkloadReleaseChoice(workload.Alternative.ModuleRef)
		if !ok {
			continue
		}
		for _, module := range document.Modules {
			if module.ID != workload.Alternative.ModuleRef {
				continue
			}
			// A native host installation (the Marketplace Coolify) declares no
			// runtime image; its entry component carries the pin.
			image := module.Runtime.Image
			if image.Ref == "" {
				for _, component := range module.Runtime.Components {
					if component.ID == module.Runtime.EntryComponentRef {
						image = component.Image
					}
				}
			}
			release, ok := architecturev2renderer.AdmittedWorkloadReleaseForImage(module.ID, image.Ref, image.Digest)
			if !ok {
				release = imageReleaseTag(image.Ref)
				if !architecturev2renderer.WorkloadReleaseInTrack(module.ID, release) {
					return releaseWorkload{}, fmt.Errorf("%s runs an image outside its admitted releases and track", workload.ID)
				}
			}
			current := architecturev2renderer.WorkloadRelease{Release: release, Ref: image.Ref, Digest: image.Digest}
			found = append(found, releaseWorkload{workload: workload.ID, module: module.ID, entry: module.Runtime.EntryComponentRef, current: current, choice: choice})
		}
	}
	if len(found) != 1 {
		return releaseWorkload{}, errors.New("the use case selects no single application with a release choice")
	}
	return found[0], nil
}

func imageReleaseTag(ref string) string {
	separator := strings.LastIndex(ref, ":")
	if separator <= strings.LastIndex(ref, "/") || strings.Contains(ref, "@") {
		return ""
	}
	return ref[separator+1:]
}

// Reason codes of a refused application update.
const (
	updateRefusedNoReleaseChoice   = "no_release_choice"
	updateRefusedUntestedNoDigest  = "untested_requires_digest"
	updateRefusedNotAccepted       = "untested_not_accepted"
	updateRefusedInvalidRelease    = "release_invalid"
	updateRefusedOutOfTrack        = "release_outside_track"
	updateRefusedSuperseded        = "release_not_after_default"
	updateRefusedNotNewer          = "release_not_newer"
	updateRefusedDigestMismatch    = "digest_mismatch"
	updateRefusedRegistry          = "registry_unresolved"
	updateRefusedOperationOpen     = "release_operation_open"
	updateRefusedIntent            = "intent_refused"
	updateRefusedDomainChangeOpen  = "domain_change_open"
	updateFailedGenerate           = "generate_failed"
	updateFailedApply              = "apply_failed"
	updateFailedVerify             = "verify_failed"
	updateFailedCheckpoint         = "checkpoint_failed"
	updateFailedRollback           = "rollback_failed"
	updateRefusedRollback          = "rollback_refused"
	updateRollbackRequested        = "rollback_requested"
	updateTestFaultInjected        = "test_fault_injected"
	updateOutcomeUpdated           = "updated"
	updateOutcomeRolledBack        = "rolled_back"
	updateOutcomeRollbackFailed    = "rollback_failed"
	updateOutcomeRefused           = "refused"
	applicationUpdateResultVersion = "stackkit.application-update-result/v1"
)

// applicationUpdateRefusal refuses an update before any runtime change. open
// is the release operation that still governs the application, when that is
// the reason, so the caller can roll it back or finalize it.
type applicationUpdateRefusal struct {
	reason string
	open   *applicationrelease.Record
	err    error
}

func (r *applicationUpdateRefusal) Error() string { return r.err.Error() }
func (r *applicationUpdateRefusal) Unwrap() error { return r.err }

func refuseUpdate(reason string, format string, args ...any) error {
	return &applicationUpdateRefusal{reason: reason, err: fmt.Errorf(format, args...)}
}

// releaseUpdateTarget resolves --to and --digest into the exact override the
// catalog authority admits for this workload.
func releaseUpdateTarget(selected releaseWorkload, o useCaseUpgradeOptions) (resolvedplan.ComponentReleaseOverride, error) {
	var target *resolvedplan.ComponentReleaseOverride
	for _, image := range selected.choice.Admitted {
		if image.Release != o.to {
			continue
		}
		if o.digest != "" && o.digest != image.Digest {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedDigestMismatch, "tested release %s is admitted with digest %s, not %s", o.to, image.Digest, o.digest)
		}
		target = &resolvedplan.ComponentReleaseOverride{Version: image.Release, Ref: image.Ref, Digest: image.Digest, Tested: true}
	}
	if target == nil {
		names := make([]string, len(selected.choice.Admitted))
		for index, image := range selected.choice.Admitted {
			names[index] = image.Release
		}
		if o.digest == "" {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedUntestedNoDigest, "release %q is not a tested release of %s (tested: %s); an untested release needs --digest sha256:... and --accept-untested", o.to, selected.workload, strings.Join(names, ", "))
		}
		if !o.acceptUntested {
			return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotAccepted, "release %s of %s is untested (tested: %s); pass --accept-untested to accept it", o.to, selected.workload, strings.Join(names, ", "))
		}
		defaultRef := selected.choice.Admitted[0].Ref
		target = &resolvedplan.ComponentReleaseOverride{Version: o.to, Ref: defaultRef[:strings.LastIndex(defaultRef, ":")] + ":" + o.to, Digest: o.digest}
	}
	state, err := resolvedplan.EvaluateComponentRelease(selected.choice, *target)
	if err != nil {
		reason := updateRefusedInvalidRelease
		if resolvedplan.StableComponentRelease(target.Version) && !resolvedplan.ComponentReleaseInTrack(selected.choice.Track, selected.choice.Admitted[0].Release, target.Version) {
			reason = updateRefusedOutOfTrack
		}
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(reason, "%s: %v", selected.workload, err)
	}
	if state != resolvedplan.ComponentReleaseApplied {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedSuperseded, "release %s is not after the StackKits default %s of %s", target.Version, selected.choice.Admitted[0].Release, selected.workload)
	}
	// A catalog can test releases on both sides of a major boundary.
	// Refuse here, before the scoped command opens a rollback checkpoint
	// that neither Generate nor Apply could use for a Kit migration.
	before, beforeOK := resolvedplan.ComponentReleaseCore(selected.current.Release)
	after, afterOK := resolvedplan.ComponentReleaseCore(target.Version)
	if beforeOK && afterOK && !resolvedplan.SameReleaseMajor(before[0], after[0]) {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedOutOfTrack, "%s cannot move from %s to %s in a scoped update; review a supported StackKits release with stackkit upgrade", selected.workload, selected.current.Release, target.Version)
	}
	if o.automatic && !resolvedplan.ComponentReleaseInTrack(selected.choice.Track, selected.current.Release, target.Version) {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedOutOfTrack, "automatic update to %s leaves the installed release track of %s", target.Version, selected.current.Release)
	}
	if target.Version == selected.current.Release {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotNewer, "%s already runs release %s", selected.workload, target.Version)
	}
	if later, comparable := releaseOrder(target.Version, selected.current.Release); !comparable || !later {
		return resolvedplan.ComponentReleaseOverride{}, refuseUpdate(updateRefusedNotNewer, "%s is earlier than the running %s; return with stackkit use-cases upgrade --rollback <operation-id> of the change that left it", target.Version, selected.current.Release)
	}
	return *target, nil
}
