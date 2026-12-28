package commands

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/contracts/runtimeexecutor"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applyledger"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/runtimeobservation"
	"github.com/kombifyio/stackkits/internal/runtimeprofile"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
	"github.com/kombifyio/stackkits/internal/stackblueprint"
	"path/filepath"
	"strings"
	"time"
)

func (g architectureV2ExecutionGate) verifyV2Generation(wd string, mode architectureV2ExecutionMode, options architectureV2ExecutionCLIOptions, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, persisted generationartifact.VerifiedPlan, currentCanonical []byte, defaultManifestPath, defaultReceiptPath string, transaction *confinedfs.Transaction, outputLock *confinedfs.OutputLock) (returnErr error) {
	if options.verifiedPlanSink != nil {
		if err := options.verifiedPlanSink(persisted); err != nil {
			return err
		}
	}
	manifestPath, err := architectureV2CanonicalMetadataPath(wd, options.manifestPath, defaultManifestPath, "artifact manifest")
	if err != nil {
		return err
	}
	receiptPath, err := architectureV2CanonicalMetadataPath(wd, options.receiptPath, defaultReceiptPath, "generation receipt")
	if err != nil {
		return err
	}
	manifest, err := generationartifact.ReadManifest(manifestPath)
	if err != nil {
		return err
	}
	receipt, err := generationartifact.ReadReceipt(receiptPath)
	if err != nil {
		return err
	}
	input := generationartifact.ExecutionGateInput{
		CurrentCanonical: currentCanonical,
		Plan:             persisted,
		Phase:            architectureV2ReadinessPhase(mode),
		Versions:         g.versions,
		Root:             wd,
		Manifest:         manifest,
		Receipt:          receipt,
	}
	if mode == architectureV2Plan {
		inspection, err := generationartifact.InspectExecution(input)
		if err != nil {
			return err
		}
		bound, scope, err := architectureV2ExecutionChannelBinder(wd, options, time.Now().UTC())
		if err != nil {
			return err
		}
		inspection = inspection.WithApplyBlockers(persisted.ExecutionChannelBlockers(scope, bound))
		if options.inspectionSink != nil {
			return options.inspectionSink(inspection)
		}
		return nil
	}
	if err := generationartifact.VerifyExecution(input); err != nil {
		return err
	}
	if mode == architectureV2Remove {
		return g.removeV2Workload(
			wd, options, authority, persisted, manifest, receipt, transaction,
		)
	}
	if mode == architectureV2Verify {
		if g.newVerifyAuthority == nil {
			return generationartifact.VerifierNotImplemented(persisted.Binding().Renderer)
		}
		rawVerifyAuthority, err := g.newVerifyAuthority(wd, options)
		if err != nil {
			return err
		}
		if closer, ok := rawVerifyAuthority.(interface{ Close() error }); ok {
			defer func() { _ = closer.Close() }()
		}
		verifyAuthority, ok := rawVerifyAuthority.(architectureV2ProductVerifyAuthority)
		if !ok {
			return generationartifact.VerifierNotImplemented(persisted.Binding().Renderer)
		}
		result, err := readCurrentArchitectureV2ApplyResult(wd, persisted.Binding(), func(data []byte) (architecturev2.VerifiedApplyResult, error) {
			return verifyAuthority.VerifyProductApplyResult(architecturev2.ProductApplyResultVerificationInput{
				Plan: persisted, Manifest: manifest, Receipt: receipt, Versions: g.versions, Result: data,
			})
		})
		if err != nil {
			return err
		}
		if expected := strings.TrimSpace(options.expectedPlanHash); expected != "" && result.Summary().PlanHash != expected {
			return errors.New("verify: applied result does not match expected plan hash")
		}
		verifyContext := options.context
		if verifyContext == nil {
			verifyContext = context.Background()
		}
		configuredRuntime, processRuntime, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
		if err != nil {
			return err
		}
		owner, runtime, localOwners, err := verifyArchitectureV2HostState(
			verifyContext, wd, persisted, manifest, options.verifyOffline, processRuntime, result.Summary(),
			func() (runtimeexecutor.ExecutionRequest, error) {
				custody, ok := rawVerifyAuthority.(architectureV2AppliedRuntimeCustody)
				if !ok {
					return runtimeexecutor.ExecutionRequest{}, errors.New("Architecture v2 local Verify requires applied runtime request custody")
				}
				requestDigest, digestErr := architectureV2SharedRequestDigest(result)
				if digestErr != nil {
					return runtimeexecutor.ExecutionRequest{}, digestErr
				}
				if requestDigest == "" {
					return runtimeexecutor.ExecutionRequest{}, errors.New("verified Product Apply result has no applied runtime request custody")
				}
				return custody.LoadAppliedRuntimeRequest(verifyContext, requestDigest)
			},
		)
		var appliedCustodyErr *architectureV2AppliedRequestError
		if errors.As(err, &appliedCustodyErr) {
			return appliedCustodyErr.err
		}
		verifyLocal, custodyErr := loadArchitectureV2LocalExecution(wd, time.Now())
		if custodyErr != nil {
			return localApplyCustodyError(custodyErr)
		}
		if verifyLocal.member != nil && !processRuntime && !localOwners {
			return errors.New("member Verify requires the shared Inventory execution channels the Home owner admitted")
		}
		verifyObservedAt, verifyObservationRunID := historicalRuntimeObservationIdentity(result.Summary().AppliedAt)
		observationSource, observationLive := runtimeobservation.SourceVerifiedApplyEvidence, false
		var cloudVerify *nativehost.CloudCoreVerifyObservation
		var linkVerify *nativehost.FederationLinkVerification
		if runtime != nil && runtime.cloud != nil {
			now := time.Now
			if g.now != nil {
				now = g.now
			}
			verifyObservedAt = now().UTC()
			verifyObservationRunID = runtimeObservationRunID(verifyObservedAt)
			observationSource, observationLive, cloudVerify = runtimeobservation.SourceLocalRuntime, true, runtime.cloud
			linkVerify = runtime.FederationLink
		}
		access, accessErr := readArchitectureV2AccessSummary(wd, persisted, result.Summary())
		if accessErr != nil {
			return accessErr
		}
		observations, observationErr := buildArchitectureV2RuntimeObservations(architectureV2RuntimeObservationInput{
			Plan: persisted, Access: access, Phase: runtimeobservation.PhaseVerify,
			Source: observationSource, Live: observationLive,
			ObservedAt: verifyObservedAt, RunID: verifyObservationRunID,
			Apply: result.Summary(), Outcomes: result.ObservationSummary(),
			FallbackSiteRef: verifyLocal.binding.SiteRef, FallbackNodeRef: verifyLocal.binding.NodeRef,
			FallbackChannelRef: verifyLocal.binding.ChannelRef,
			RolloutEvidence:    rolloutRecorder != nil || deployLog != nil,
			AccessEvidence:     access != nil,
			CloudVerify:        cloudVerify,
			LinkVerify:         linkVerify,
			ConfiguredRuntime:  configuredRuntime,
			Context:            verifyContext,
			HTTPProbe:          options.httpProbe,
			HTTPClient:         httpProbeClientForWorkspace(wd),
		})
		if observationErr != nil {
			return observationErr
		}
		if processRuntime && !localOwners && runtime != nil {
			runtime.ServiceCount, runtime.ProbeCount = runtimeObservationCounts(observations)
			runtime.ExecutionMode = runtimeObservationExecutionMode(observations, runtimeObservationProcessChannelRefs(configuredRuntime))
		}
		report := architectureV2VerifyReport{
			SchemaVersion: "stackkit.verify-result/v1", Offline: options.verifyOffline,
			PlanHash: persisted.Binding().PlanHash, Apply: result.Summary(),
			Owner: owner, Runtime: runtime, Observations: observations,
		}
		if err != nil {
			var drift architectureV2DriftCarrier
			if options.driftObservation && errors.As(err, &drift) {
				return &architectureV2DriftDetectedError{
					Verification: report,
					Differences: []architectureV2DriftDifference{{
						Subject: drift.DriftSubject(), Code: drift.DriftCode(),
						ProjectRef: drift.DriftProjectRef(),
					}},
				}
			}
			return err
		}
		statePlan := persisted
		if architectureV2ModernPlan(persisted) {
			// A Modern plan spans hosts; this one holds only its own roots.
			if statePlan, err = verifyLocal.scopedPlan(persisted); err != nil {
				return err
			}
		}
		openTofuState, stateErr := verifyArchitectureV2OpenTofuState(
			verifyContext, wd, statePlan, runtime, options.verifyOffline,
		)
		if stateErr != nil {
			return stateErr
		}
		report.OpenTofuState = openTofuState
		if !options.verifyOffline && options.httpProbe && options.verifySink != nil &&
			!architectureV2ModernPlan(persisted) && !architectureV2HTTPProbeFailed(report.Observations) && architectureV2ModernVerifyFailure(report) == nil {
			if plan, decodeErr := resolvedplan.DecodeCanonicalPlan(persisted.Canonical()); decodeErr == nil {
				report.BlueprintConfiguration = stackblueprint.VerifiedConfiguration(plan, version)
			}
		}
		if options.verifySink != nil {
			if err := options.verifySink(report); err != nil {
				return err
			}
		}
		// Every caller gets the failure; one that shows the complete report
		// matches *architectureV2VerifyIncompleteError.
		return architectureV2ModernVerifyFailure(report)
	}
	if mode != architectureV2Apply {
		return generationartifact.ExecutorNotImplemented(persisted.Binding().Renderer)
	}
	if transaction == nil || outputLock == nil {
		return fmt.Errorf("architecture v2 Apply requires the held workspace transaction and output lock")
	}
	applyAuthority, ok := authority.(architectureV2ProductApplyAuthority)
	if !ok {
		return generationartifact.ExecutorNotImplemented(persisted.Binding().Renderer)
	}
	executionContext := options.context
	if executionContext == nil {
		executionContext = context.Background()
	}
	executionContext = applyOwnerProgressContext(executionContext)
	now := time.Now
	if g.now != nil {
		now = g.now
	}
	local, err := loadArchitectureV2LocalExecution(wd, now().UTC())
	if err != nil {
		return localApplyCustodyError(err)
	}
	scopedPersisted, err := local.scopedPlan(persisted)
	if err != nil {
		return err
	}
	// Admit the complete selected local ordinary batch before manager custody,
	// lifecycle Begin or dispatch. Children borrow this exact lease. Platform
	// owners retain their own admission, and unrelated roots are not discovered.
	roots, err := architectureV2SelectedLocalGenericApplyRoots(scopedPersisted, local.binding)
	if err != nil {
		return err
	}
	executionContext, releaseAdmission, err := opentofu.AdmitSelectedGenericOperation(executionContext, wd, roots)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, releaseAdmission()) }()
	if err := requireAppliedWorkloadManagers(wd, scopedPersisted, local.binding); err != nil {
		return err
	}
	options.executionScope = local.scope
	checkpoint, err := openApplyCheckpoint(wd, transaction, persisted.Binding().PlanHash, roots, local.binding.NodeRef)
	if err != nil {
		return err
	}
	if err := checkpoint.bindReleaseProgress(persisted); err != nil {
		return err
	}
	if checkpoint, err = checkpoint.restartIfExpired(executionContext, now().UTC()); err != nil {
		return err
	}
	executionContext = checkpoint.context(executionContext)
	applyInput := architecturev2.ProductApplyInput{
		Current: current, Workspace: transaction, OutputLock: outputLock, Versions: g.versions,
	}
	lifecycleStartedAt := now().UTC()
	var lifecycleRuns []architectureV2ApplicationLifecycleRun
	if strings.TrimSpace(lifecycleJoinOperation) == "" {
		lifecycleRuns, err = beginArchitectureV2HostApplicationLifecycles(
			wd, persisted, scopedPersisted, "install", "stackkit.apply", lifecycleStartedAt,
			holdsExclusiveApplyLocks(transaction, outputLock, persisted.OutputRoot()),
		)
		if err != nil {
			return err
		}
	}
	canonicalPlan, err := resolvedplan.DecodeCanonicalPlan(persisted.Canonical())
	if err != nil {
		return fmt.Errorf("decode verified canonical plan: %w", err)
	}
	stopProgress := startApplyProgressHeartbeat(0)
	defer stopProgress()
	if err := runtimeprofile.InvalidateRILAuthority(); err != nil {
		return fmt.Errorf("invalidate RIL applied-profile authority before Product Apply: %w", err)
	}
	var result architecturev2.VerifiedApplyResult
	if len(checkpoint.previous) > 0 {
		result, err = applyAuthority.ReconcileProductApply(executionContext, architecturev2.ProductApplyReconcileInput{Current: current, Workspace: transaction, OutputLock: outputLock, Versions: g.versions, RequestDigest: checkpoint.RequestDigest})
		err = explainProviderApplyFailure(err)
	} else {
		result, err = executeArchitectureV2ProductApply(
			executionContext,
			applyAuthority,
			applyInput,
			architecturev2.ResolveInput{StackSpec: options.stackSpecData, Inventory: options.inventoryData},
		)
	}
	if err != nil {
		// The durable journal knows which units ran, which failed, and which
		// were never attempted. Report that instead of one opaque error, so an
		// operator is not left guessing what is running on the host.
		ledger := reportApplyLedgerForFailure(wd, options, persisted, err, now().UTC())
		if proofErr := checkpoint.retainFailedReleaseApply(executionContext, persisted, err, ledger); proofErr != nil {
			err = errors.Join(err, fmt.Errorf("retain failed release apply: %w", proofErr))
		}
		// A home whose core runs goes on to its Cloud server although one
		// application is unfinished: the names there must not wait for it.
		if local.member == nil && ledger != nil && ledger.Overall == applyledger.OverallCompletedDegraded {
			if namesErr := publishCloudServerNames(executionContext, wd, persisted.Canonical()); namesErr != nil {
				err = errors.Join(err, namesErr)
			}
		}
		return failArchitectureV2ApplicationLifecycles(
			wd, lifecycleRuns, "Product Apply failed before owner evidence was persisted", now().UTC(), err,
		)
	}
	persistedResult, err := persistArchitectureV2ApplyResult(transaction, result, local)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns,
			"Product Apply completed but its owner evidence could not be persisted",
			"urn:stackkit:apply-result:"+result.ResultHash(), now().UTC(), err,
		)
	}
	access, err := buildArchitectureV2AccessSummary(persisted, result.Summary())
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its service access manifest could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	attachAccessClientTrust(wd, access)
	attachAccessSignInSite(wd, access)
	if err := writeAccessSummary(wd, access); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its service access manifest could not be persisted",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	defaultServicePlanPath, _, _ := persisted.MetadataPaths(wd)
	servicePlanPath := architectureV2MetadataPath(wd, options.planPath, defaultServicePlanPath)
	serviceController, err := servicecontrol.NewOSController(wd, servicePlanPath, persisted)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but service desired-state authority was unavailable",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	if err := bindAppliedCoolifySources(executionContext, wd, transaction, persisted, manifest, result, serviceController); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(wd, lifecycleRuns, "Product Apply completed but its Coolify source binding was unavailable", persistedResult.ResultPath, now().UTC(), err)
	}
	if err := serviceController.ReconcileAfterApply(executionContext); err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but durable service desired state could not be reconciled",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	localBinding := local.binding
	configuredRuntime, _, err := architectureV2ConfiguredStandardRuntimeFromInventory(options)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its configured runtime could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	observations, err := buildArchitectureV2RuntimeObservations(architectureV2RuntimeObservationInput{
		Plan: persisted, Access: access, Phase: runtimeobservation.PhaseApply,
		Source: runtimeobservation.SourceLocalRuntime, Live: true, ObservedAt: result.Summary().AppliedAt,
		RunID: runtimeObservationRunID(result.Summary().AppliedAt), Apply: result.Summary(),
		Outcomes:        result.ObservationSummary(),
		FallbackSiteRef: localBinding.SiteRef, FallbackNodeRef: localBinding.NodeRef,
		FallbackChannelRef: localBinding.ChannelRef,
		RolloutEvidence:    rolloutRecorder != nil || deployLog != nil,
		AccessEvidence:     true,
		ProcessChannelRefs: runtimeObservationProcessChannelRefs(configuredRuntime),
		ConfiguredRuntime:  configuredRuntime,
	})
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply completed but its versioned runtime observation could not be projected",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	defaultPlanPath, _, _ := persisted.MetadataPaths(wd)
	planPath := architectureV2MetadataPath(wd, options.planPath, defaultPlanPath)
	planRef, err := architectureV2WorkspaceEvidenceRef(wd, planPath)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Product Apply evidence is outside owner workspace custody",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	generationReceiptRef, err := architectureV2WorkspaceEvidenceRef(wd, receiptPath)
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Generation receipt evidence is outside owner workspace custody",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	generationReceiptHash, err := receipt.Hash()
	if err != nil {
		return requireArchitectureV2ApplicationLifecycleRecovery(
			wd, lifecycleRuns, "Generation receipt evidence could not be content-addressed",
			persistedResult.ResultPath, now().UTC(), err,
		)
	}
	if err := succeedArchitectureV2ApplicationLifecycles(
		wd,
		lifecycleRuns,
		[]applicationlifecycle.Evidence{
			{Kind: "resolved-plan", Ref: planRef, Digest: persisted.Binding().PlanHash},
			{Kind: "generation-receipt", Ref: generationReceiptRef, Digest: generationReceiptHash},
			{Kind: "apply-result", Ref: persistedResult.ResultPath, Digest: result.ResultHash()},
			{
				Kind: "owner-observation", Ref: persistedResult.OwnerReceiptPath,
				Digest: persistedResult.OwnerReceiptDigest,
			},
		},
		now().UTC(),
	); err != nil {
		return err
	}
	rolloutEvent("architecture_v2.apply", "succeeded", "native Architecture v2 Apply result persisted", map[string]string{
		"result_hash": result.ResultHash(), "result_path": persistedResult.ResultPath,
	})
	ledger := scopeApplyLedger(options, applyledger.Applied(persisted.ApplyRequirements(), persisted.Binding().PlanHash, result.Summary().AppliedAt))
	ledger.ApplyResultHash = result.ResultHash()
	if options.afterApply != nil {
		managed := checkpoint.Release != nil || applyDeferFollowUp || strings.TrimSpace(lifecycleJoinOperation) != ""
		ledger = pendingPostApply(ledger, managed)
	}
	ledger, err = storeNewApplyLedger(wd, ledger)
	if err != nil {
		return fmt.Errorf("record converged Apply outcome: %w", err)
	}
	if options.applyLedgerSink != nil {
		options.applyLedgerSink(ledger)
	}
	if local.member == nil && planServesAwayFromHome(persisted.Canonical()) {
		if err := identity.RecordHomeServedAway(wd, now()); err != nil {
			printWarning("The Hub cannot tell that the applications now open away from home too: %v", err)
		}
	}
	if local.member == nil {
		if err := publishCloudServerNames(executionContext, wd, persisted.Canonical()); err != nil {
			return err
		}
	}
	receiptKind := "owner-apply-result-receipt"
	if local.member != nil {
		receiptKind = "member-apply-result-receipt"
	}
	applyOutput := architectureV2ApplyCommandResult{
		SchemaVersion: "stackkit.apply-result/v2", Status: string(ledger.Overall), Apply: result.Summary(), Observations: observations,
		EvidenceLinks: []runtimeobservation.EvidenceLink{
			{Kind: "apply-result", Ref: persistedResult.ResultPath, Digest: result.ResultHash()},
			{Kind: receiptKind, Ref: persistedResult.OwnerReceiptPath, Digest: persistedResult.OwnerReceiptDigest},
		},
		Outcomes:       &ledger,
		ExecutionScope: local.scope,
	}
	if runtimeprofile.RILCanonicalWorkspace(wd) {
		if err := g.publishRILAppliedProfile(wd, options, canonicalPlan, persisted, manifest, receipt, result, persistedResult, planPath, manifestPath, receiptPath); err != nil {
			return fmt.Errorf("publish RIL applied-profile authority: %w", err)
		}
	}
	if options.appliedAuthoritySink != nil && strings.TrimSpace(lifecycleJoinOperation) == "" {
		if appliedAuthority, authErr := buildNativeV2AppliedAuthorityFromConvergedApply(
			executionContext, wd, options.requestedSpecPath, transaction, persisted, manifest, receipt, result,
		); authErr == nil {
			options.appliedAuthoritySink(appliedAuthority)
		}
	}
	if options.applySink != nil {
		applyOutput.Checkpoint = checkpoint.resumeReport()
		if err := options.applySink(applyOutput); err != nil {
			return err
		}
		return checkpoint.finish(options.afterApply)
	}
	if ledger.Overall == applyledger.OverallPendingPostApply {
		printInfo("Architecture v2 runtime converged. Post-apply setup is pending: %s", result.ResultHash())
	} else {
		printSuccess("Architecture v2 Apply completed: %s", result.ResultHash())
	}
	if access.SecondDevice != nil {
		fmt.Printf("Second device (same home network): %s\nOpen this setup page first; it needs no DNS or CA setup. Follow its device-specific DNS and certificate steps. Compare Owner CA %s before approving trust.\n", access.SecondDevice.SetupURL, access.ClientTrust.CAFingerprint)
		fmt.Printf("Linux adapter SHA-256 (compare the downloaded file before sudo): %s\n", access.ClientTrust.LinuxProfileSHA256)
	}
	if access.ClientTrust != nil && access.ClientTrust.LinuxProfilePath != "" {
		fmt.Printf("Client trust: copy %s to a Linux NetworkManager client, review CA %s, then run sudo sh enroll-linux.sh --approve.\n", filepath.Join(wd, access.ClientTrust.LinuxProfilePath), access.ClientTrust.CAFingerprint)
	}
	if local.member != nil {
		printArchitectureV2MemberSignIn(wd, local.member.Custody)
	} else {
		printStackKitsMCPAccess(wd, access)
	}
	return checkpoint.finish(options.afterApply)
}
