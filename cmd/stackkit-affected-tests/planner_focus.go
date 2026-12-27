package main

import (
	"path"
	"sort"
	"strings"
)

// Cross-package owners use the same explicit file-to-test selection, with the
// public test's package retained instead of assuming it lives beside the source.
var filePublicTestBoundaries = map[string]struct {
	Package string
	Tests   []string
	Tags    []string
}{
	// Documentation adapters execute their CUE-derived flow through the catalog
	// owner and deterministic CLI parity below; unrelated CLI journeys stay outside it.
	"cmd/stackkit/commands/federation_control_runtime.go": {
		Package: "cmd/stackkit/commands", Tests: []string{"TestFederationControlCLISignsExactHomeAction"},
	},
	"internal/architecturev2/federation_action.go": {
		Package: "cmd/stackkit/commands", Tests: []string{"TestFederationControlCLISignsExactHomeAction"},
	},
	"internal/resolvedplan/federation_action.go": {
		Package: "cmd/stackkit/commands", Tests: []string{"TestFederationControlCLISignsExactHomeAction"},
	},
	"internal/localevidence/remote_action_signature.go": {
		Package: "cmd/stackkit/commands", Tests: []string{"TestFederationControlCLISignsExactHomeAction"},
	},
	// OpenTofu workload roots (P1.1 follow-up W): the native standalone
	// Compose halves and the wrapper renderer are exercised through the
	// OpenTofu executor's public boundary.
}

var historicalSourceInspectionTests = []string{
	"TestHistoricalCloudSourceRequiresSignedApply",
	"TestMarketplaceUpgradeRequiresSignedApplyCheckpoint",
}

// fileFocusedTests keeps focused production and shared-fixture slices explicit
// for packages whose historical full test suite is not a useful beta feedback
// gate. Adding or renaming a test in one of these slices must update this
// reviewable binding.
var fileFocusedTests = map[string][]string{
	"cmd/stackkit/commands/address.go":         {},
	"cmd/stackkit/commands/address_session.go": {},
	"cmd/stackkit/commands/module_scaffold.go": {},
	"internal/usecasecatalog/truth_table.go":   {},
	// Capacity extraction changes only profile demand and numeric admission.
	// The unrelated historical full compiler suite exceeds the bounded gate
	// while repeatedly evaluating Modern topology policies under CUE.
	"internal/resolvedplan/module_profiles.go": {
		"TestNativeModuleProfileRejectsUnsupportedNodeArchitecture",
		"TestNativeComputeProfileRejectsUnmaterializedComponentGraph",
		"TestCatalogRejectsProfileResourceWithoutProvenance",
		"TestNativeUnrealizedProfilesCannotInheritModuleExecution",
		"TestNativeModuleReservationsBlockOvercommittedNode",
		"TestNativePartialAxisProfileKeepsModuleUnverified",
		"TestCatalogRejectsAxisProfilesWithoutComputeRealization",
		"TestModuleProfileDemandBindingRejectsRehashedTampering",
	},
	"internal/resolvedplan/modules.go": {
		"TestMissingInventoryFactsBlockApplyNotGeneration",
		"TestUndersizedInventoryFactsBlockApply",
		"TestAttestedInventoryFactsKeepApplyReady",
		"TestModuleRequiredInventoryFactsBlockUntilObserved",
		"TestCanonicalPlanRejectsForgedRuntimeAdmission",
	},
	"cmd/stackkit/commands/capacity.go":                        {},
	"cmd/stackkit/commands/machine_output.go":                  {},
	"cmd/stackkit/commands/apply_progress.go":                  {},
	"cmd/stackkit/commands/application_lifecycle_execution.go": {},
	// Source preparation owns public cache admission and historical Owner
	// inspection; recovery consumes that same verified cache and executable.
	"cmd/stackkit/commands/source_generation.go": {},
	// These seams authenticate immutable source data; full upgrade execution
	// remains in its own owners. Keep the shared bridge type's additive source
	// context on the same cache/Owner/Inventory/signature regression boundary.
	"cmd/stackkit/commands/cloud_session_source.go":      historicalSourceInspectionTests,
	"cmd/stackkit/commands/upgrade_attested_current.go":  historicalSourceInspectionTests,
	"cmd/stackkit/commands/upgrade_historical_bridge.go": historicalSourceInspectionTests,
	// These reviewed setup consumers exercise the shared native admission and
	// Files/automatic callers plus the complete HA custody journey. They do not
	// qualify other native application branches or cover unrelated CLI sources.
	"cmd/stackkit/commands/setup_native.go":                           {},
	"cmd/stackkit/commands/setup_native_actions.go":                   {},
	"cmd/stackkit/commands/setup_home_assistant_connector.go":         {},
	"cmd/stackkit/commands/setup_home_assistant_connector_command.go": {},
	"cmd/stackkit/commands/setup_automatic.go":                        {},
	"cmd/stackkit/commands/use_cases_add.go":                          {},
	"internal/architecturev2/addons.go": {
		"TestListSupportedAddOnsUsesEmbeddedCatalogOutsideCheckout",
		"TestSupportedAddOnCatalogEntriesFiltersAndSortsDeterministically",
		"TestListSupportedAddOnsRejectsInvalidProfile",
		"TestListSupportedAddOnsRejectsNonEmbeddedAuthority",
		"TestSupportedAddOnCatalogEntriesRejectsMalformedAuthority",
	},
	"internal/backuplifecycle/snapshot_anchor_store.go": {},
	"internal/backupcustody/permissions_other.go": {
		"TestRequirePrivatePathAcceptsOnlyExpectedPrivateTypeAndMode",
	},
	"cmd/stackkit/commands/backup.go":                    {},
	"cmd/stackkit/commands/backup_emergency.go":          {},
	"cmd/stackkit/commands/architecture_v2_execution.go": {},
	"cmd/stackkit/commands/root.go":                      {},
	"cmd/stackkit/commands/banner.go":                    {},
	"cmd/stackkit/commands/apply.go":                     {},
	"cmd/stackkit/commands/generate.go":                  {},
	"internal/backuplifecycle/emergency_contract.go":     {},
	"internal/backupplan/plan.go":                        {},
	"internal/backupexec/hooks.go":                       {},
	"cmd/stackkit/commands/backup_native_v2.go":          {},
	"cmd/stackkit/commands/backup_selected_runtime.go":   {},
	"cmd/stackkit/commands/backup_native_v2_runtime.go":  {},
	"cmd/stackkit/commands/backup_activation.go":         {},
	"cmd/stackkit/commands/game_server_hold.go":          {},
	"cmd/stackkit/commands/init.go":                      {},
	"cmd/stackkit/commands/init_placement.go":            {},
	"cmd/stackkit/commands/init_architecture_v2.go":      {},
	"cmd/stackkit/commands/wizard.go":                    {},
	"internal/resolvedplan/identity_trust.go": {
		"TestBuildResolvedIdentityTrustBindsGraphToStackAndExactSites",
		"TestBuildResolvedIdentityTrustLowersBasementWithoutCloudDistribution",
		"TestBuildResolvedIdentityTrustRejectsGraphAndAuthorityDrift",
		"TestBuildResolvedIdentityTrustSupportsExternalAuthorityWithoutExternalIssuance",
	},
	"internal/architecturev2/generation_execution_test.go": {
		"TestMaterializeInitialStackSpecUsesEmbeddedDefinitionAuthority",
	},
	"internal/architecturev2/output_transaction.go": {
		"TestRetiredOutputGCContractIsExplicitAndTwoPhase",
	},
	"internal/localevidence/executor_state_signature.go": {
		"TestOwnerExecutorStateSignatureIsDomainSeparatedAndOwnerBound",
	},
	"internal/localevidence/lifecycle_mutation_signature.go": {
		"TestOwnerLifecycleMutationSignatureRejectsTamper",
	},
	"internal/lifecyclemutation/journal.go":            {},
	"internal/lifecyclemutation/journal_begin.go":      {},
	"internal/lifecyclemutation/journal_history.go":    {},
	"internal/lifecyclemutation/journal_validation.go": {},
	"internal/lifecyclemutation/join.go":               {},
	"internal/lifecyclemutation/session.go":            {},
	"internal/stackspecintent/store.go": {
		"TestPersistUsesCanonicalExpectedHashCAS",
		"TestPersistRejectsMissingInvalidAndLegacyTargetsWithoutCandidateWrite",
		"TestPersistRejectsPathEscapeBeforeWrite",
		"TestPersistFailsFastOnSharedWriterLockWithoutTargetMutation",
		"TestPersistRejectsSymlinkTargetWithoutFollowingIt",
	},
	"internal/upgradelifecycle/executor_state.go": {
		"TestExecutorStateStoreCapturesVerifiableIdempotentComposeRecoveryClosure",
		"TestExecutorStateStoreRejectsRuntimeComposeDriftBeforePersistence",
		"TestExecutorStateStoreRejectsConflictingOperationAndUnsupportedTarget",
		"TestExecutorStateStoreRejectsUnverifiedInputsBeforeCommit",
		"TestExecutorStateStoreUsesOperationMarkerAsCommitPoint",
		"TestExecutorStateStoreFailsFastWhileStoreLockIsHeld",
		"TestExecutorStateStoreRejectsPreexistingTornNamedCASObject",
		"TestExecutorStateOpenTofuCheckpointRestoresCapturedStateOnRecover",
	},
	"internal/upgradelifecycle/recovery.go": {
		"TestExecutorStateStoreRecoverRestoresAuthorityAndInvokesExactExecutable",
		"TestExecutorStateStoreRecoverRejectsTamperBeforeWritesOrCallback",
		"TestExecutorStateOpenTofuCheckpointRestoresCapturedStateOnRecover",
	},
	"internal/architecturev2/product_opentofu_factory.go": {
		"TestProductRuntimeOwnerFactoriesConstructWithNonEmptySelectors",
	},
	"internal/architecturev2renderer/compose_payload_opentofu.go": {
		"TestComposePayloadOpenTofuEmbedsTheByteIdenticalComposeArtifact",
	},
	"internal/runtimeexecutor/nativehost/selected_paas_workload.go":      {},
	"internal/runtimeexecutor/nativehost/standalone_compose_workload.go": {},
	"internal/runtimeexecutor/nativehost/standalone_compose_halves.go":   {},
	"internal/runtimeexecutor/nativehost/generation_target.go":           {},
	"internal/upgradelifecycle/executor_state_opentofu.go": {
		"TestExecutorStateOpenTofuCheckpointRestoresCapturedStateOnRecover",
		"TestExecutorStateCheckpointRestoresWorkloadAndContractRootStates",
	},
	"internal/runtimeexecutor/nativehost/basement_core_os.go":        {},
	"internal/runtimeexecutor/nativehost/cloud_core_os.go":           {},
	"internal/runtimeexecutor/nativehost/native_compose_observer.go": {},
	"internal/backupexec/docker.go":                                  {},
	"internal/releaseindex/installed.go": {
		"TestInspectInstalledReturnsReverifiedCallbackScopedProof",
	},
	// The historical public-upgrade tests were removed. Keep these boundaries
	// explicitly compile-only instead of selecting nonexistent tests or falling
	// back to the unrelated command suite. Shared recovery policy has its own
	// lifecyclemutation behavior tests; compilation is not runtime evidence.
	"cmd/stackkit/commands/upgrade_transaction.go": {},
	"cmd/stackkit/commands/upgrade_checkpoint.go":  {},
	"cmd/stackkit/commands/upgrade_recover.go":     {},
	"cmd/stackkit/commands/lifecycle_mutation.go":  {},
	// This composition wrapper delegates capsule reads to Architecture-v2,
	// whose changed public custody tests cover the behavior. Its command tests
	// were retired; retain an explicit compile boundary for the thin adapter.
	"cmd/stackkit/commands/architecture_v2_product_runtime.go": {},
	"cmd/stackkit/commands/drift.go":                           {},
}

func focusedGoTests(files []string, changedTests map[string][]string) map[string][]string {
	result := make(map[string][]string, len(changedTests))
	for dir, names := range changedTests {
		result[dir] = append([]string(nil), names...)
	}
	for _, file := range files {
		tests, focused := fileFocusedTests[file]
		if !focused {
			continue
		}
		dir := path.Dir(file)
		result[dir] = append(result[dir], tests...)
	}
	for dir, names := range result {
		result[dir] = sortedUnique(names)
	}
	return result
}

func applyPublicTestBoundaries(files, inertFiles []string, selection *affectedGoSelection, focused map[string][]string, publisherOnly map[string][]string) []testCommand {
	// A registered boundary covers only its mapped production file. Unmapped
	// production must keep its independent package coverage, even when the same
	// diff also edits a test and has no registered public boundary.
	unmappedProduction := map[string]bool{}
	taggedTests := map[string][]string{}
	inertFiles = sortedUnique(inertFiles)
	for _, file := range files {
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") || isGeneratedGoProjection(file) || slicesContain(inertFiles, file) {
			continue
		}
		if _, registered := filePublicTestBoundaries[file]; registered {
			continue
		}
		if _, registered := fileFocusedTests[file]; !registered {
			unmappedProduction[path.Dir(file)] = true
		}
	}
	// The package slice replaces a dropped focused run. A package over the slice
	// budget skips slow tests in that slice, so it must still execute every test
	// the dropped focus or the boundary selected.
	fallBackToPackageSlice := func(dir string, tests []string) {
		if selection.Required == nil {
			selection.Required = map[string][]string{}
		}
		selection.Required[dir] = sortedUnique(append(append(selection.Required[dir], focused[dir]...), tests...))
		delete(focused, dir)
	}
	for _, file := range files {
		boundary, registered := filePublicTestBoundaries[file]
		if !registered {
			continue
		}
		source := path.Dir(file)
		if unmappedProduction[source] {
			fallBackToPackageSlice(source, nil)
		} else if _, alreadyFocused := focused[source]; !alreadyFocused {
			// Explicit empty selection compiles the source; the real behavior is
			// executed below through its public owner boundary.
			focused[source] = nil
		}
		if len(boundary.Tags) > 0 {
			// Mixed ordinary/publisher edits need separate real Go builds. The
			// metadata path already executes all tests for publisher-only edits.
			if _, covered := publisherOnly[boundary.Package]; !covered {
				key := boundary.Package + ":" + strings.Join(sortedUnique(boundary.Tags), ",")
				taggedTests[key] = append(taggedTests[key], boundary.Tests...)
			}
			continue
		}
		if unmappedProduction[boundary.Package] {
			fallBackToPackageSlice(boundary.Package, boundary.Tests)
		} else {
			focused[boundary.Package] = sortedUnique(append(focused[boundary.Package], boundary.Tests...))
		}
		target := packagePattern(boundary.Package)
		selection.Changed = sortedUnique(append(selection.Changed, target))
		selection.TestOnly = withoutString(selection.TestOnly, target)
		selection.CompileOnly = withoutString(selection.CompileOnly, target)
		selection.Reverse = withoutString(selection.Reverse, target)
	}
	for dir := range unmappedProduction {
		fallBackToPackageSlice(dir, nil)
	}
	commands := []testCommand{}
	keys := make([]string, 0, len(taggedTests))
	for key := range taggedTests {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		parts := strings.SplitN(key, ":", 2)
		commands = append(commands, testCommand{
			Kind: "go", Scope: "tagged-public-owner-boundary",
			Argv:   []string{"go", "test", "-count=1", goTestTimeoutArg, "-tags", parts[1], "-run", exactTestRegex(sortedUnique(taggedTests[key])), packagePattern(parts[0])},
			Reason: "execute the mapped owner behavior in its actual tagged build without substituting the ordinary build",
		})
	}
	return commands
}
