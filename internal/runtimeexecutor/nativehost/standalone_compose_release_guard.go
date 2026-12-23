package nativehost

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	applicationReleaseDowngradeUnrestored = "application_release_downgrade_unrestored"
	applicationReleaseUnknown             = "application_release_unknown"
	applicationReleaseOperationOpen       = "application_release_operation_open"
	applicationDatabaseMajorUnmoved       = "application_database_major_unmoved"
)

// ApplicationReleaseSafetyError refuses an Apply that would start an earlier
// release of an application on data a later release may already have migrated.
type ApplicationReleaseSafetyError struct {
	reason, workload, from, to string
	// component is the companion database or cache whose version is refused;
	// empty for the application itself.
	component string
	// choice reports a workload whose catalog admits a release selection.
	choice bool
}

// subject names what the refused release belongs to.
func (e *ApplicationReleaseSafetyError) subject() string {
	if e.component != "" {
		return e.component + " of " + e.workload
	}
	return e.workload
}

func (e *ApplicationReleaseSafetyError) Error() string {
	if e.reason == applicationDatabaseMajorUnmoved {
		return "Apply refused to start " + e.subject() + " " + e.to + " on data of " + e.from + " without the guided database move"
	}
	if e.reason == applicationReleaseOperationOpen {
		return "Apply refused " + e.subject() + " " + e.to + " while release operation " + e.from + " governs it"
	}
	if e.reason == applicationReleaseDowngradeUnrestored {
		return "Apply refused to start " + e.subject() + " " + e.to + " on data of " + e.from + " without the scoped release rollback"
	}
	return "Apply cannot establish the release of the existing " + e.workload + " data"
}

func (e *ApplicationReleaseSafetyError) ActionableError() actionableerror.Contract {
	if e.reason == applicationDatabaseMajorUnmoved {
		return actionableerror.New("stackkit_command_denied", e.reason,
			"StackKits blocked "+e.subject()+" "+e.to+" before changing runtime files or containers: its data is still the format of "+e.from+", which that version does not open.",
			[]string{
				"Move the data first with the earlier StackKits release: stackkit use-cases upgrade " + e.workload + " --component " + e.component + " --to <version> --digest <sha256:...> --owner-approve, then generate and apply.",
			}, false)
	}
	if e.reason == applicationReleaseOperationOpen {
		return actionableerror.New("stackkit_command_denied", e.reason,
			"Release operation "+e.from+" governs "+e.subject()+"; Apply starts only the release it expects.",
			[]string{
				"Read it: stackkit use-cases upgrade --status " + e.from + ".",
				"Complete it (generate and apply its selected release), roll it back (--rollback), resume it (--operation-id) or finalize it (--finalize), then change the release.",
			}, false)
	}
	if e.reason == applicationReleaseDowngradeUnrestored {
		guidance := []string{"Keep " + e.from + "; an earlier release opens this data only after a restore of data taken under that release."}
		if e.component != "" {
			guidance = []string{
				"Return to the earlier version with its data: stackkit use-cases upgrade --rollback <operation-id> --owner-approve, then stackkit generate and stackkit apply.",
				"To stay on " + e.from + ", keep its componentReleases entry in the StackSpec.",
			}
		} else if e.choice {
			guidance = []string{
				"Return to the earlier release with its data: stackkit use-cases upgrade --rollback <operation-id> --owner-approve, then stackkit generate and stackkit apply.",
				"To stay on " + e.from + ", select it again (stackkit use-cases upgrade " + e.workload + " --to " + e.from + " --owner-approve, with --digest and --accept-untested for an untested release).",
			}
		}
		return actionableerror.New("stackkit_command_denied", e.reason,
			"StackKits blocked an earlier "+e.subject()+" release before changing runtime files or containers. The application keeps "+e.from+".",
			guidance, false)
	}
	return actionableerror.New("stackkit_command_denied", e.reason,
		"StackKits found existing "+e.workload+" runtime custody but cannot read its release.",
		[]string{"Restore the matching StackKits workspace and runtime custody for this application, then retry."}, false)
}

// requireApplicationReleaseTransition keeps an earlier release from opening
// data a later release may have migrated. While a scoped release operation is
// open for the project, Apply starts only the release that operation expects:
// the target of a completed checkpoint, the prior release after its data was
// restored, and nothing while a checkpoint or rollback is incomplete. Without
// an open operation any move of applied runtime custody to an earlier release
// is refused, and a release-choice workload with data but no custody is refused.
// A StackKits release that supersedes the override of a completed checkpoint
// moves forward past its target and is admitted.
func (o *osStandaloneComposeWorkloadOperations) requireApplicationReleaseTransition(
	ctx context.Context,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
) error {
	unknown := &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: bundle.WorkloadRef}
	target, ok := standaloneComposeComponent(bundle.Components, bundle.EntryComponent)
	if !ok {
		return unknown
	}
	to := componentImageTag(target.ImageRef)
	project := "stackkit-" + bundle.WorkloadRef + "-" + bundle.NodeRef
	// Every workload may move its entry release (`stackkit use-cases
	// upgrade`), so its release operations are always consulted. A workload
	// with tested releases or a running override is a release choice whose
	// data without custody is refused below.
	_, atDefault, known := architecturev2renderer.WorkloadEntryImageRelease(bundle.ModuleRef, target.ImageRef, target.ImageDigest)
	choice := len(architecturev2renderer.AdmittedWorkloadReleases(bundle.ModuleRef)) > 1 || (known && !atDefault)
	record, open, err := applicationrelease.OpenFor(o.workspaceRoot, bundle.WorkloadRef)
	if err != nil {
		return unknown
	}
	choice = choice || open || runsCompanionRelease(bundle)
	governs := open && record.ComposeProject == project
	if governs && record.State != applicationrelease.StateCheckpointed && record.State != applicationrelease.StateRolledBack {
		return &ApplicationReleaseSafetyError{reason: applicationReleaseOperationOpen, workload: bundle.WorkloadRef, component: record.ComponentRef, from: record.OperationID, to: to}
	}
	images, persisted, err := persistedApplicationImages(o.workspaceRoot, project)
	if err != nil {
		return unknown
	}
	if governs && record.ComponentRef == "" {
		expected := record.TargetRelease
		if record.State == applicationrelease.StateRolledBack {
			expected = record.PriorRelease
		}
		if to != expected {
			// A StackKits release whose default supersedes the override of a
			// completed checkpoint moves the application further forward; the
			// retained data stays the checkpoint of the prior release.
			if later, comparable := releaseIsLater(to, record.TargetRelease); record.State != applicationrelease.StateCheckpointed || !comparable || !later {
				return &ApplicationReleaseSafetyError{reason: applicationReleaseOperationOpen, workload: bundle.WorkloadRef, from: record.OperationID, to: to}
			}
		}
	}
	if !persisted {
		// Without custody nothing runs that could be earlier, but an open
		// database move still names the one version its data belongs to.
		if governs && record.ComponentRef != "" {
			return requireCompanionReleaseTransitions(bundle, images, record, governs)
		}
		if !choice || governs {
			return nil
		}
		raw, err := o.runner.Run(ctx, applicationReleaseVolumeDiscoveryArgs(project), o.workspaceRoot)
		if err != nil || len(bytes.TrimSpace(raw)) > 0 {
			return unknown
		}
		return nil
	}
	if !governs || record.ComponentRef != "" {
		image := images[bundle.EntryComponent]
		if image == "" {
			return unknown
		}
		from := persistedImageTag(image)
		if later, comparable := releaseIsLater(from, to); comparable && later {
			return &ApplicationReleaseSafetyError{reason: applicationReleaseDowngradeUnrestored, workload: bundle.WorkloadRef, from: from, to: to, choice: choice}
		}
	}
	return requireCompanionReleaseTransitions(bundle, images, record, governs)
}

// requireCompanionReleaseTransitions keeps every movable companion database and
// cache of a catalog module from opening data a later version may have
// written, and a PostgreSQL major or MariaDB series from starting on data the
// guided move did not bring over. The open operation that moves one of them
// replaces what its persisted container says: the data already belongs to the
// version that operation expects, and only a later version of the same image
// variant that opens the same data may supersede it.
func requireCompanionReleaseTransitions(
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	persisted map[string]string,
	record applicationrelease.Record,
	governs bool,
) error {
	governed := !governs || record.ComponentRef == ""
	movable := architecturev2renderer.WorkloadCompanionDefaults(bundle.ModuleRef)
	for _, component := range bundle.Components {
		if _, found := movable[component.ID]; !found {
			continue
		}
		to := componentImageTag(component.ImageRef)
		repository, from := strings.TrimSuffix(component.ImageRef, ":"+to), ""
		if governs && component.ID == record.ComponentRef {
			governed = true
			if record.State == applicationrelease.StateRolledBack {
				if to != record.PriorRelease {
					return &ApplicationReleaseSafetyError{reason: applicationReleaseOperationOpen, workload: bundle.WorkloadRef, component: component.ID, from: record.OperationID, to: to}
				}
				continue
			}
			from = record.TargetRelease
			if later, comparable := resolvedplan.CompanionReleaseLater(to, from); to != from && (!comparable || !later || !companionDataShared(component.ImageRef, from, to)) {
				return &ApplicationReleaseSafetyError{reason: applicationReleaseOperationOpen, workload: bundle.WorkloadRef, component: component.ID, from: record.OperationID, to: to}
			}
		} else {
			image, running := persisted[component.ID]
			if !running {
				continue
			}
			ref, _, _ := strings.Cut(image, "@")
			from = componentImageTag(ref)
			// Another image is another product, which no version order governs.
			if strings.TrimSuffix(ref, ":"+from) != repository {
				continue
			}
		}
		before, beforeOK := resolvedplan.ParseCompanionVersion(from)
		after, afterOK := resolvedplan.ParseCompanionVersion(to)
		if !beforeOK || !afterOK {
			return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: bundle.WorkloadRef, component: component.ID}
		}
		if companionVersionLater(before, after) {
			return &ApplicationReleaseSafetyError{reason: applicationReleaseDowngradeUnrestored, workload: bundle.WorkloadRef, component: component.ID, from: from, to: to}
		}
		if product, _ := resolvedplan.CompanionImageProduct(component.ImageRef); product == resolvedplan.CompanionMariaDB && (len(before.Core) < 2 || len(after.Core) < 2) {
			// A tag without its series does not say which data it opens.
			return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: bundle.WorkloadRef, component: component.ID}
		}
		if !companionDataShared(component.ImageRef, from, to) {
			return &ApplicationReleaseSafetyError{reason: applicationDatabaseMajorUnmoved, workload: bundle.WorkloadRef, component: component.ID, from: from, to: to}
		}
	}
	if !governed {
		return &ApplicationReleaseSafetyError{reason: applicationReleaseUnknown, workload: bundle.WorkloadRef, component: record.ComponentRef}
	}
	return nil
}

// companionDataShared reports whether two versions of one official image open
// the same data files: a PostgreSQL major and a MariaDB release series each
// have their own, and only the guided move brings data from one to the other.
func companionDataShared(ref, from, to string) bool {
	before, beforeOK := resolvedplan.ParseCompanionVersion(from)
	after, afterOK := resolvedplan.ParseCompanionVersion(to)
	if !beforeOK || !afterOK {
		return false
	}
	switch product, _ := resolvedplan.CompanionImageProduct(ref); product {
	case resolvedplan.CompanionPostgreSQL:
		return before.Part(0) == after.Part(0)
	case resolvedplan.CompanionMariaDB:
		return before.Part(0) == after.Part(0) && before.Part(1) == after.Part(1)
	}
	return true
}

// runsCompanionRelease reports a companion that runs another version than the
// catalog default.
func runsCompanionRelease(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) bool {
	defaults := architecturev2renderer.WorkloadCompanionDefaults(bundle.ModuleRef)
	for _, component := range bundle.Components {
		if pin, movable := defaults[component.ID]; movable && (pin.Ref != component.ImageRef || pin.Digest != component.ImageDigest) {
			return true
		}
	}
	return false
}

// companionVersionLater orders two versions of one image whatever variant they
// name: an Alpine image does not make earlier data readable either.
func companionVersionLater(candidate, current resolvedplan.CompanionVersion) bool {
	for index := range 3 {
		// A floating candidate says nothing about the numbers it does not
		// name. A floating current may be any of them, so data of an exact
		// version counts as later than it.
		if index >= len(candidate.Core) {
			return false
		}
		if candidate.Part(index) != current.Part(index) {
			return candidate.Part(index) > current.Part(index)
		}
	}
	return false
}

func persistedImageTag(image string) string {
	ref, _, _ := strings.Cut(image, "@")
	return componentImageTag(ref)
}

// releaseIsLater orders two release tags on one release line (the same
// prefix and variant suffix); comparable is false otherwise.
func releaseIsLater(candidate, current string) (later, comparable bool) {
	return resolvedplan.ComponentReleaseLater(candidate, current)
}

func componentImageTag(ref string) string {
	separator := strings.LastIndex(ref, ":")
	if separator <= strings.LastIndex(ref, "/") {
		return ""
	}
	return ref[separator+1:]
}

// PersistedApplicationEntryImage reads the entry image of one applied
// standalone Compose project; found is false before its first Apply.
func PersistedApplicationEntryImage(workspaceRoot, project, entry string) (string, bool, error) {
	if project == marketplaceProject {
		return persistedMarketplaceEntryImage(workspaceRoot, entry)
	}
	return readPersistedEntryImage(applicationRuntimeDirectory(workspaceRoot, project), project, entry)
}

func applicationRuntimeDirectory(workspaceRoot, project string) string {
	return filepath.Join(workspaceRoot, ".stackkit", "runtime", "applications", project)
}

// persistedApplicationImages reads every service image of one applied
// standalone Compose project.
func persistedApplicationImages(workspaceRoot, project string) (map[string]string, bool, error) {
	return readPersistedImages(applicationRuntimeDirectory(workspaceRoot, project), project)
}

// readPersistedEntryImage reads the entry service image of the project's
// persisted Compose custody; persisted is false for a project never applied.
func readPersistedEntryImage(directory, project, entry string) (string, bool, error) {
	images, persisted, err := readPersistedImages(directory, project)
	if err != nil || !persisted {
		return "", false, err
	}
	if images[entry] == "" {
		return "", false, errors.New("application Compose custody lacks its entry service")
	}
	return images[entry], true, nil
}

func readPersistedImages(directory, project string) (map[string]string, bool, error) {
	info, err := os.Lstat(directory)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, false, errors.New("application runtime custody is unavailable")
	}
	if standaloneComposeRuntimeCustodyAbsent(directory) {
		return nil, false, nil
	}
	root, err := confinedfs.Open(directory)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = root.Close() }()
	tx, err := root.BeginTransaction()
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Close() }()
	compose, composeInfo, err := tx.ReadStableBounded("compose.yaml", standaloneComposeOutputMax)
	if err != nil || composeInfo == nil || !composeInfo.Mode().IsRegular() {
		return nil, false, errors.New("application Compose custody is unavailable")
	}
	var document standaloneComposeDocument
	decoder := yaml.NewDecoder(bytes.NewReader(compose))
	decoder.KnownFields(true)
	if err := decoder.Decode(&document); err != nil || document.Name != project {
		return nil, false, errors.New("application Compose custody differs from its project identity")
	}
	images := make(map[string]string, len(document.Services))
	for name, service := range document.Services {
		images[name] = service.Image
	}
	return images, true, nil
}

func applicationReleaseVolumeDiscoveryArgs(project string) []string {
	return []string{"volume", "ls", "--filter", "label=com.docker.compose.project=" + project, "--format", "{{.Name}}"}
}

// validApplicationReleaseDiscoveryQuery admits only the read-only volume
// listing of one standalone application project to the closed runner.
func validApplicationReleaseDiscoveryQuery(args []string) bool {
	if len(args) != 6 || args[0] != "volume" || args[1] != "ls" || args[2] != "--filter" || args[4] != "--format" || args[5] != "{{.Name}}" {
		return false
	}
	project, ok := strings.CutPrefix(args[3], "label=com.docker.compose.project=stackkit-")
	return ok && applicationReleaseProjectPattern.MatchString(project)
}

var applicationReleaseProjectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
