package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/hostconformance"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/netmove"
	"github.com/kombifyio/stackkits/internal/productkits"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
	"github.com/kombifyio/stackkits/internal/upgradelifecycle"
)

// A server gets more memory or another address, and the plan it runs no longer
// describes it. Nobody has to decide anything then: the setup, the applications,
// the images and the open ports the owner approved with the last Apply stay. This
// file makes that one new plan, and refuses as soon as anything else changed.

const (
	reasonHostFactsChanged        = "host_facts_changed"
	reasonHostIdentityUnconfirmed = "host_identity_unconfirmed"
	reasonHostTooSmall            = "host_too_small_for_plan"
	reasonHostDeviceMissing       = "host_device_missing"
)

// errNotMeasuredFacts is every difference a new plan from measured facts alone
// does not settle. The caller answers with its own refusal.
var errNotMeasuredFacts = errors.New("more than the measured hardware and address of this server changed since its last Apply")

type measuredFactsResult struct {
	PreviousPlanHash string   `json:"previousPlanHash"`
	PlanHash         string   `json:"planHash"`
	Changed          []string `json:"changed"`
}

// approvedPlan returns the plan of the last Apply the owner signed.
func approvedPlan(ctx context.Context, wd string, authority architectureV2ExecutionAuthority, admitsModern bool) (generationartifact.VerifiedPlan, error) {
	last, err := loadRetainedApplyAuthority(ctx, wd, admitsModern)
	if err != nil {
		return generationartifact.VerifiedPlan{}, err
	}
	if last.retained.apply.KitSlug == productkits.Modern && !admitsModern {
		return generationartifact.VerifiedPlan{}, errNotMeasuredFacts
	}
	canonical, err := retainedResolvedPlanBytes(last.retained.apply)
	if err != nil {
		return generationartifact.VerifiedPlan{}, err
	}
	return authority.VerifyCanonicalPlan(canonical)
}

// requireSameDockerEngine refuses on another server than the one the last Apply
// ran on. An address proves nothing about a server; its Docker engine stays with it.
func requireSameDockerEngine(ctx context.Context, approved generationartifact.VerifiedPlan, nodeRef string) error {
	sealed, err := sealedPlanInventory(approved.Canonical())
	if err != nil {
		return err
	}
	another := &generationartifact.Error{Code: generationartifact.ErrBindingMismatch, Path: "resolvedPlan", Message: "this server does not have the Docker engine of its last Apply"}
	switch engine, known := hostconformance.LocalDockerEngine(ctx), sealedDockerEngine(sealed, nodeRef); {
	case known == "":
		return errors.Join(errNotMeasuredFacts, another)
	case engine == "":
		return actionableerror.WithDiagnostic(reasonHostIdentityUnconfirmed, errors.New("the Docker engine of this server did not answer"))
	case engine != known:
		return errors.Join(errNotMeasuredFacts, another)
	}
	return nil
}

// admitMeasuredFacts returns which measured facts next has other than approved.
// Everything else is the same, it is the same server, and its applications fit.
// saved is the plan next takes the place of. It may differ from the last Apply,
// so next is admitted as a change also when only saved has other facts.
func admitMeasuredFacts(ctx context.Context, approved, saved, next generationartifact.VerifiedPlan, nodeRef string) ([]string, error) {
	changed, err := approved.MeasuredFactsChanged(next, nodeRef)
	if err != nil {
		return nil, errors.Join(errNotMeasuredFacts, err)
	}
	replaced, err := saved.MeasuredFactsChanged(next, nodeRef)
	if err != nil {
		return nil, errors.Join(errNotMeasuredFacts, err)
	}
	if generationartifact.OnlyFreeSpace(changed) && generationartifact.OnlyFreeSpace(replaced) {
		return nil, nil
	}
	if err := requireSameDockerEngine(ctx, approved, nodeRef); err != nil {
		return nil, err
	}
	if err := next.RequireReady(generationartifact.ExecutionPhaseApply); err != nil {
		var blocked *generationartifact.Error
		if !errors.As(err, &blocked) || len(blocked.Blockers) == 0 || slices.ContainsFunc(blocked.Blockers, func(blocker generationartifact.ReadinessBlocker) bool {
			return blocker.Code != "runtime-capacity-unsatisfied"
		}) {
			return nil, err
		}
		detail := next.CapacityDetail()
		if detail == "" {
			// Processors, memory and storage suffice, so a device or a feature of
			// the processor an application needs is gone.
			if lost := approved.LostHostFeatures(next, nodeRef); len(lost) != 0 {
				return nil, actionableerror.WithObservedDiagnostic(reasonHostDeviceMissing, "Missing: "+strings.Join(lost, ", ")+".",
					"Connect the device again or turn the feature on again, or remove the application that needs it, then repeat the command.", err)
			}
			return nil, actionableerror.WithDiagnostic(reasonHostDeviceMissing, err)
		}
		return nil, actionableerror.WithObservedDiagnostic(reasonHostTooSmall, detail+".",
			"Give the server its processors, memory or storage back, or remove an application, then repeat the command.", err)
	}
	return changed, nil
}

// changedHostRefusal says why the saved plan no longer fits when nothing but the
// measured facts of this server changed since the owner's last Apply. It names
// the saved plan, so that exactly this one is planned again. Every other
// difference keeps the original refusal. It changes nothing.
func changedHostRefusal(ctx context.Context, wd string, authority architectureV2ExecutionAuthority, persisted generationartifact.VerifiedPlan, current []byte, refusal error) error {
	custody, err := localevidence.LoadOwnerCustody(wd)
	if err != nil {
		return refusal
	}
	next, err := authority.VerifyCanonicalPlan(current)
	if err != nil {
		return refusal
	}
	if _, err := persisted.MeasuredFactsChanged(next, custody.Binding.NodeRef); err != nil {
		return refusal
	}
	approved, err := approvedPlan(ctx, wd, authority, false)
	if err != nil {
		return refusal
	}
	if _, err := admitMeasuredFacts(ctx, approved, persisted, next, custody.Binding.NodeRef); err != nil {
		if _, named := actionableerror.FromError(err); named {
			return err
		}
		return refusal
	}
	return actionableerror.WithPlanHash(actionableerror.WithDiagnostic(reasonHostFactsChanged, refusal), persisted.Binding().PlanHash)
}

// measuredFactsNotApplied reports a saved plan that already holds newer measured
// facts than the last Apply, because the Apply after it did not run or finish.
func measuredFactsNotApplied(ctx context.Context, wd string, saved generationartifact.VerifiedPlan) bool {
	custody, err := localevidence.LoadOwnerCustody(wd)
	if err != nil {
		return false
	}
	authority, err := newArchitectureV2ExecutionGate().newAuthority()
	if err != nil {
		return false
	}
	if closer, ok := authority.(interface{ Close() error }); ok {
		defer func() { _ = closer.Close() }()
	}
	approved, err := approvedPlan(ctx, wd, authority, false)
	if err != nil || approved.Binding().PlanHash == saved.Binding().PlanHash {
		return false
	}
	changed, err := approved.MeasuredFactsChanged(saved, custody.Binding.NodeRef)
	return err == nil && !generationartifact.OnlyFreeSpace(changed)
}

// renewMeasuredFacts plans this home again from what its server measures now,
// under the same lock as every other change. The new plan and its files are
// built beside the old ones and take their place together; until then, and after
// any refusal, the old ones stand. It never writes the setup.
//
// expectedPlanHash names the saved plan the caller saw. The address watcher names
// none: it compares with the last Apply alone, so a plan file that a power cut
// damaged is replaced too.
func renewMeasuredFacts(ctx context.Context, wd, expectedPlanHash string, watcher bool) (result measuredFactsResult, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	err = withLifecycleMutation(wd, "generate", func() (returnErr error) {
		// Everything below reads the signed records of this home.
		finished := localevidence.BasementLANRebindOpen(wd)
		if err := localevidence.FinishBasementLANRebind(wd); err != nil {
			return fmt.Errorf("the broken-off signing of the name service's address is not finished: %w", err)
		}
		custody, err := localevidence.LoadOwnerCustody(wd)
		if err != nil {
			return err
		}
		nodeRef := custody.Binding.NodeRef
		specPath, _, _, err := config.NewLoader(wd).ResolveStackSpecPathForRead(specFile)
		if err != nil {
			return err
		}
		spec, err := os.ReadFile(specPath) // #nosec G304 -- This reads the active StackSpec selected by the local CLI workspace loader.
		if err != nil {
			return err
		}
		gate := newArchitectureV2ExecutionGate()
		options := architectureV2ExecutionCLIOptions{context: ctx, requireAppliedTarget: true}
		authority, err := gate.openV2Authority(wd, architectureV2Generate, options)
		if err != nil {
			return err
		}
		if closer, ok := authority.(interface{ Close() error }); ok {
			defer func() { returnErr = errors.Join(returnErr, closer.Close()) }()
		}
		approved, err := approvedPlan(ctx, wd, authority, watcher)
		if err != nil {
			return err
		}
		planPath, _, _ := approved.MetadataPaths(wd)
		savedBytes, _ := os.ReadFile(planPath) // #nosec G304 -- This is the governed plan path of the local workspace.
		base := approved
		if saved, err := authority.ReadCanonicalPlan(planPath); err == nil {
			if _, err := approved.MeasuredFactsChanged(saved, nodeRef); err != nil {
				return errors.Join(errNotMeasuredFacts, err)
			}
			base = saved
		} else if !watcher {
			return storedPlanRefusal(planPath, err)
		}
		if !watcher {
			if err := base.RequireExpectedPlanHash(expectedPlanHash); err != nil {
				return err
			}
		}
		recorded, inventoryPath, err := locateArchitectureV2Inventory(wd, "")
		if err != nil {
			return err
		}
		measured, persistPath, err := attestLocalInventoryFacts(ctx, wd, spec, recorded, inventoryPath, options, observeLocalInventory)
		if err != nil {
			return err
		}
		stable, _, err := inventoryForGeneratedPlan(wd, spec, measured, options, base)
		if err != nil {
			return err
		}
		current, err := authority.ResolveCurrent(architecturev2.ResolveInput{StackSpec: spec, Inventory: stable})
		if err != nil {
			return err
		}
		resolved, err := current.Result()
		if err != nil {
			return err
		}
		next, err := authority.VerifyCanonicalPlan(resolved.CanonicalPlan)
		if err != nil {
			return err
		}
		if _, err := admitMeasuredFacts(ctx, approved, base, next, nodeRef); err != nil {
			return err
		}
		changed, err := base.MeasuredFactsChanged(next, nodeRef)
		if err != nil {
			return errors.Join(errNotMeasuredFacts, err)
		}
		result = measuredFactsResult{PreviousPlanHash: base.Binding().PlanHash, PlanHash: base.Binding().PlanHash, Changed: []string{}}
		finish := func() error {
			if persistPath != "" {
				if err := persistInventoryDocument(persistPath, measured); err != nil {
					return err
				}
			}
			return persistGeneratedEmergencyExportContract(wd, next.OutputRoot())
		}
		savedStands := len(savedBytes) != 0 && base.Binding().PlanHash != "" && bytes.Equal(savedBytes, base.Canonical())
		if savedStands && generationartifact.OnlyFreeSpace(changed) {
			// An earlier step may have signed another address for the name service
			// and then stopped before it replaced the plan.
			if err := signPlannedAddress(ctx, wd, approved, next, nodeRef, finished); err != nil {
				return err
			}
			return finish()
		}
		rendered, err := renderMeasuredFacts(ctx, wd, gate, authority, current, next)
		if err != nil {
			return err
		}
		if err := requireUnchangedInputs(map[string][]byte{specPath: spec, inventoryPath: recorded, planPath: savedBytes}); err != nil {
			return err
		}
		if err := signPlannedAddress(ctx, wd, approved, next, nodeRef, finished); err != nil {
			return err
		}
		if err := gate.installV2GenerationWithPlan(wd, authority, current, func(authorization architecturev2.GenerationAuthorization, options architecturev2renderer.InstallOptions) error {
			_, err := authorization.Install(rendered, options)
			return err
		}); err != nil {
			return err
		}
		result.PlanHash, result.Changed = next.Binding().PlanHash, changed
		return finish()
	})
	return result, err
}

func renderMeasuredFacts(ctx context.Context, wd string, gate architectureV2ExecutionGate, authority architectureV2ExecutionAuthority, current architecturev2.CurrentResolution, next generationartifact.VerifiedPlan) (architecturev2renderer.RenderResult, error) {
	fail := func(err error) (architecturev2renderer.RenderResult, error) {
		return architecturev2renderer.RenderResult{}, err
	}
	target, err := upgradelifecycle.GenerationTargetForPlan(next)
	if err != nil {
		return fail(err)
	}
	if err := opentofu.RequireAppliedGenerationTarget(target); err != nil {
		return fail(err)
	}
	if err := next.VerifyCompatibility(gate.versions); err != nil {
		return fail(err)
	}
	if err := next.RequireReady(generationartifact.ExecutionPhaseGeneration); err != nil {
		return fail(err)
	}
	if err := nativehost.RequireApplicationReleaseGeneration(ctx, wd, next, standaloneApplicationReleaseAuthority(wd, "generate")); err != nil {
		return fail(err)
	}
	registry, err := gate.newRegistry()
	if err != nil {
		return fail(err)
	}
	rendered, err := architecturev2renderer.RenderVerifiedPlan(ctx, next, registry)
	if err != nil {
		return fail(err)
	}
	if _, err := architecturev2renderer.ValidateManagedOutput(next, rendered); err != nil {
		return fail(err)
	}
	return rendered, nil
}

// requireUnchangedInputs refuses when a file the new plan was made from is no
// longer what was read.
func requireUnchangedInputs(read map[string][]byte) error {
	for path, before := range read {
		if path == "" {
			continue
		}
		now, err := os.ReadFile(path) // #nosec G304 -- These are the governed workspace files read a moment ago.
		if err != nil && !(errors.Is(err, os.ErrNotExist) && len(before) == 0) || !bytes.Equal(now, before) {
			return fmt.Errorf("%s changed while the new plan was made; nothing was changed, repeat the command", filepath.Base(path))
		}
	}
	return nil
}

// signNameServiceAddress leaves the record of this home's own name service signed
// for address and reads it back, or says that it did not. A signing that was
// broken off is finished first. admit is asked only before another address is
// signed. A home without such a record has none to renew.
func signNameServiceAddress(wd, address string, admit func() error) error {
	if err := localevidence.FinishBasementLANRebind(wd); err != nil {
		return fmt.Errorf("the broken-off signing of the name service's address is not finished: %w", err)
	}
	recorded, err := localevidence.BasementLANRecord(wd)
	if err != nil {
		return fmt.Errorf("the record of the name service was not renewed, because it cannot be read: %w", err)
	}
	if recorded == "" || sameAddress(recorded, address) {
		return nil
	}
	current, err := netip.ParseAddr(address)
	if err != nil {
		return fmt.Errorf("the record of the name service names %s and was not renewed, because this server has no address now: %w", recorded, err)
	}
	if admit != nil {
		if err := admit(); err != nil {
			return err
		}
	}
	if _, _, err := localevidence.RebindBasementLANAddress(wd, current); err != nil {
		return fmt.Errorf("re-issue the LAN resolver record: %w", err)
	}
	signed, err := localevidence.BasementLANRecord(wd)
	if err != nil {
		return fmt.Errorf("read the LAN resolver record back: %w", err)
	}
	if !sameAddress(signed, address) {
		return fmt.Errorf("the LAN resolver record names %s after it was signed for %s", signed, address)
	}
	return nil
}

func sameAddress(one, other string) bool {
	first, firstErr := netip.ParseAddr(one)
	second, secondErr := netip.ParseAddr(other)
	return firstErr == nil && secondErr == nil && first.Unmap() == second.Unmap()
}

// signPlannedAddress signs the record of the name service for the address of the
// new plan, which this server must have now. finished says that this step ended a
// broken-off signing, whose address still has to be compared.
func signPlannedAddress(ctx context.Context, wd string, approved, next generationartifact.VerifiedPlan, nodeRef string, finished bool) error {
	current := netmove.Observe(ctx, netmove.DefaultSys()).Address
	planned := plannedSiteAddress(next.Canonical(), nodeRef)
	if planned != "" && !sameAddress(planned, current) {
		recorded, err := localevidence.BasementLANRecord(wd)
		if err != nil {
			return fmt.Errorf("the record of the name service cannot be read: %w", err)
		}
		if recorded == "" || sameAddress(recorded, planned) || sameAddress(recorded, current) {
			return nil
		}
		return fmt.Errorf("the record of the name service names %s and the new plan %s, but this server has the address %s now; nothing was signed, repeat the command when its address stays", recorded, planned, orDash(current))
	}
	if current == "" && !finished {
		return nil // Neither the plan nor the server names an address to compare.
	}
	return signNameServiceAddress(wd, current, func() error { return requireSameDockerEngine(ctx, approved, nodeRef) })
}

type sealedNode struct {
	SiteAddress    string `json:"siteAddress"`
	RuntimeDaemons map[string]struct {
		InstanceRef string `json:"instanceRef"`
	} `json:"runtimeDaemons"`
}

func sealedInventoryNode(inventory []byte, nodeRef string) sealedNode {
	var document struct {
		Nodes map[string]sealedNode `json:"nodes"`
	}
	if json.Unmarshal(inventory, &document) != nil {
		return sealedNode{}
	}
	return document.Nodes[nodeRef]
}

// sealedDockerEngine is the Docker engine the node had when the plan was made.
func sealedDockerEngine(inventory []byte, nodeRef string) string {
	return sealedInventoryNode(inventory, nodeRef).RuntimeDaemons["docker-default"].InstanceRef
}

func plannedSiteAddress(canonical []byte, nodeRef string) string {
	inventory, err := sealedPlanInventory(canonical)
	if err != nil {
		return ""
	}
	return sealedInventoryNode(inventory, nodeRef).SiteAddress
}

// runGenerateMeasuredFacts answers on stdout only with the machine-readable
// result, so the caller can apply exactly the plan it names.
func runGenerateMeasuredFacts(cmd *cobra.Command, expectedPlanHash string) error {
	expectedPlanHash = strings.TrimSpace(expectedPlanHash)
	if !nativeV2BackupDigestPattern.MatchString(expectedPlanHash) {
		return writeMachineCommandFailure(cmd, errors.New("--measured-facts requires --expected-plan-hash with the sha256 digest of the saved plan"))
	}
	result, err := renewMeasuredFacts(cmd.Context(), getWorkDir(), expectedPlanHash, false)
	if err != nil {
		return writeMachineCommandFailure(cmd, err)
	}
	return writeCommandResult(cmd, cmd.CommandPath(), result)
}
