package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/config"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/releaseindex"
	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"
)

// inspectAttestedCurrentGeneration uses the installed source release to read
// the generation it authored. A newer compiler must not reinterpret an older
// ResolvedPlan, even when the surrounding catalog did not change.
func inspectAttestedCurrentGeneration(
	ctx context.Context,
	workspace, requestedSpec, kit string,
	target releaseindex.Resolution,
	allowSourceInstall bool,
	freezeSourceInventory bool,
) (publicUpgradeBridge, error) {
	if target.Asset.Kit != kit || target.Asset.Channel != releaseindex.ChannelStable ||
		target.Asset.Platform != currentReleasePlatform() {
		return publicUpgradeBridge{}, nil
	}
	// A home already on the target has no older source. Asking the release it
	// came from would bind its OpenTofu roots to that release's providers, and
	// verify refuses such a root afterwards.
	if tag, err := currentGenerationSourceHint(workspace, requestedSpec); err == nil && tag == target.Asset.Version {
		return publicUpgradeBridge{}, nil
	}
	if allowSourceInstall {
		if err := installAttestedSourceForCurrentGeneration(
			ctx, workspace, requestedSpec, kit, target,
		); err != nil {
			return publicUpgradeBridge{}, err
		}
	}
	releasesRoot := filepath.Join(workspace, ".stackkit", "releases", kit)
	entries, err := os.ReadDir(releasesRoot)
	if errors.Is(err, os.ErrNotExist) {
		return publicUpgradeBridge{}, nil
	}
	if err != nil {
		return publicUpgradeBridge{}, fmt.Errorf("read installed source releases: %w", err)
	}
	var matched publicUpgradeBridge
	var candidateErrors []error
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			return publicUpgradeBridge{}, errors.New("installed source release path is a symlink")
		}
		tag := entry.Name()
		if !entry.IsDir() || !semver.IsValid(tag) ||
			semver.Compare(tag, target.Asset.Version) >= 0 {
			continue
		}
		installDir := filepath.Join(releasesRoot, tag,
			target.Asset.Platform.OS+"-"+target.Asset.Platform.Arch)
		var receipt releaseindex.Receipt
		err := (releaseindex.Installer{
			Attestations: newPublicAttestationVerifier(),
		}).InspectInstalled(ctx, installDir, func(proof releaseindex.VerifiedInstallation) error {
			return proof.Inspect(func(
				current releaseindex.Receipt, _ releaseindex.Asset, _ io.Reader,
			) error {
				if current.SchemaVersion != releaseindex.ReceiptSchemaVersion ||
					current.Channel != releaseindex.ChannelStable ||
					filepath.Clean(current.InstallDir) != filepath.Clean(installDir) {
					return errors.New("installed source receipt is outside stable release custody")
				}
				if err := validateExpectedCurrentReleaseReceipt(
					current, kit, tag, target.Asset.Platform,
				); err != nil {
					return err
				}
				receipt = current
				return nil
			})
		})
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			candidateErrors = append(candidateErrors, fmt.Errorf("verify installed source %s: %w", tag, err))
			continue
		}
		bridge, err := inspectAttestedSourceRelease(ctx, workspace, requestedSpec, receipt, freezeSourceInventory)
		if err != nil {
			candidateErrors = append(candidateErrors, fmt.Errorf("inspect attested source %s: %w", tag, err))
			continue
		}
		if matched.Enabled {
			return publicUpgradeBridge{}, errors.New("more than one installed source release proves the current generation")
		}
		matched = bridge
	}
	if !matched.Enabled && len(candidateErrors) > 0 {
		return publicUpgradeBridge{}, errors.Join(candidateErrors...)
	}
	return matched, nil
}

func inspectAttestedSourceRelease(
	ctx context.Context,
	workspace, requestedSpec string,
	receipt releaseindex.Receipt,
	freezeSourceInventory bool,
) (publicUpgradeBridge, error) {
	return inspectAttestedSourceAuthority(ctx, workspace, requestedSpec, receipt, freezeSourceInventory, false)
}

// sourceOnly retains the source's exact generation and signed offline Owner /
// Apply proof. Only the full upgrade bridge additionally admits live recovery.
func inspectAttestedSourceAuthority(
	ctx context.Context,
	workspace, requestedSpec string,
	receipt releaseindex.Receipt,
	freezeSourceInventory, sourceOnly bool,
) (publicUpgradeBridge, error) {
	bridge := publicUpgradeBridge{Receipt: receipt}
	inspectionSpec := requestedSpec
	if sourceOnly {
		var remove func()
		var err error
		inspectionSpec, bridge.SourceContext, remove, err = materializeHistoricalCloudSourceSpec(workspace, requestedSpec)
		if err != nil {
			return publicUpgradeBridge{}, err
		}
		defer remove()
	}
	inventoryPath, cleanup, err := materializeAttestedSourceInventory(
		workspace, inspectionSpec, receipt.Version, freezeSourceInventory,
	)
	if err != nil {
		return publicUpgradeBridge{}, err
	}
	defer cleanup()
	err = withPublicUpgradeInstalledExecutable(ctx, receipt, func(binary string) error {
		runner := newUpgradeInspectionRunner()
		if runner == nil {
			return errors.New("attested source inspection runner is unavailable")
		}
		common := publicUpgradeCommandPrefix(workspace, inspectionSpec)
		withInventory := func(args ...string) []string {
			command := append(append([]string(nil), common...), args...)
			if inventoryPath != "" {
				command = append(command, "--inventory", inventoryPath)
			}
			return command
		}
		rawPlan, err := runner.Run(ctx, binary, withInventory("plan", "--json"), workspace)
		if err != nil {
			return fmt.Errorf("run attested source plan proof: %w", err)
		}
		if sourceOnly && len(rawPlan) > maxSourceGenerationInspectionBytes {
			return errors.New("source generation Plan proof exceeds its bound")
		}
		if err := decodeUpgradeExactJSON(rawPlan, &bridge.Current); err != nil {
			return fmt.Errorf("decode attested source plan proof: %w", err)
		}
		if err := validateUpgradePlanInspection(bridge.Current, "attested source"); err != nil {
			return err
		}
		sourceVersion := strings.TrimPrefix(receipt.Version, "v")
		if bridge.Current.Binding.CompilerVersion != "stackkits-resolver/"+sourceVersion ||
			bridge.Current.Binding.Renderer.Version != sourceVersion {
			return errors.New("attested source compiler does not match its installed release")
		}
		rawVerify, err := runner.Run(
			ctx, binary, withInventory("verify", "--offline", "--json"), workspace,
		)
		if err != nil {
			return fmt.Errorf("run attested source offline verification: %w", err)
		}
		if sourceOnly && len(rawVerify) > maxSourceGenerationInspectionBytes {
			return errors.New("source generation Owner/Apply proof exceeds its bound")
		}
		bridge.Verify, err = validatePublishedStableVerifyResult(
			rawVerify, bridge.Current, receipt,
		)
		if err != nil && sourceOnly && bridge.SourceContext != nil {
			bridge.Verify, err = validateHistoricalCloudSourceVerify(workspace, rawVerify, bridge.Current, receipt, bridge.SourceContext)
		}
		if err != nil {
			return err
		}
		if sourceOnly {
			return nil
		}
		rawLive, err := runner.Run(
			ctx, binary, withInventory("verify", "--json"), workspace,
		)
		if err != nil {
			return fmt.Errorf("run attested source live verification: %w", err)
		}
		bridge.LiveVerify, err = decodeAndValidateUpgradeVerify(
			rawLive, bridge.Current.Binding.PlanHash, receipt,
			bridge.Verify.Owner.OwnerRef, bridge.Verify.Owner.OwnerBindingDigest,
		)
		return err
	})
	if err != nil {
		return publicUpgradeBridge{}, err
	}
	if sourceOnly && bridge.SourceContext != nil {
		if err := verifyHistoricalCloudSourceContext(workspace, bridge.SourceContext); err != nil {
			return publicUpgradeBridge{}, err
		}
	}
	bridge.Enabled = true
	return bridge, nil
}

// legacyInventoryFacts are node facts a later release first admitted, each
// with the release that can read it. An older installed compiler cannot read a
// later fact, even when its own persisted Plan never used it, so the input to
// the attested source CLI is projected without the facts it predates. The
// shadow inspection, target execution, and sealed checkpoint keep their full
// verified Inventory.
var legacyInventoryFacts = []struct{ fact, since string }{
	{fact: "accelerators", since: "v0.47.5"},
	{fact: "containerRuntimes", since: "v0.47.10"},
	{fact: "hostKernelCapabilities", since: "v0.66.0"},
}

func legacyInventoryProjectionNeeded(sourceVersion string) bool {
	for _, fact := range legacyInventoryFacts {
		if semver.Compare(sourceVersion, fact.since) < 0 {
			return true
		}
	}
	return false
}

func materializeAttestedSourceInventory(
	workspace, requestedSpec, sourceVersion string, freeze bool,
) (string, func(), error) {
	cleanup := func() {}
	var inventory []byte
	var historicalPath string
	if freeze {
		path, remove, err := materializeHistoricalPlanInventory(workspace, requestedSpec)
		if err != nil {
			return "", nil, err
		}
		historicalPath = path
		cleanup = remove
		if !legacyInventoryProjectionNeeded(sourceVersion) {
			return path, cleanup, nil
		}
		inventory, err = os.ReadFile(path) // #nosec G304 -- This reads the inventory retained by the admitted local generation.
		if err != nil {
			cleanup()
			return "", nil, fmt.Errorf("read historical source Inventory: %w", err)
		}
	} else {
		if !legacyInventoryProjectionNeeded(sourceVersion) {
			return "", cleanup, nil
		}
		var err error
		inventory, _, err = locateArchitectureV2Inventory(workspace, "")
		if err != nil {
			return "", nil, err
		}
		if len(inventory) == 0 {
			return "", cleanup, nil
		}
	}
	projected, changed, err := projectLegacySourceInventory(inventory, sourceVersion)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	if !changed {
		if freeze {
			return historicalPath, cleanup, nil
		}
		return "", cleanup, nil
	}
	path, remove, err := writePrivateInventoryDocument(projected)
	cleanup()
	return path, remove, err
}

func projectLegacySourceInventory(inventory []byte, sourceVersion string) ([]byte, bool, error) {
	document, err := decodeInventoryDocument(inventory)
	if err != nil {
		return nil, false, err
	}
	nodes, _ := document["nodes"].(map[string]any)
	changed := false
	for _, raw := range nodes {
		node, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, fact := range legacyInventoryFacts {
			if _, present := node[fact.fact]; present && semver.Compare(sourceVersion, fact.since) < 0 {
				delete(node, fact.fact)
				changed = true
			}
		}
	}
	if !changed {
		return inventory, false, nil
	}
	projected, err := json.Marshal(document)
	return projected, err == nil, err
}

func inspectAttestedCurrentBackupAuthority(
	ctx context.Context,
	workspace, requestedSpec, kit string,
	target releaseindex.Resolution,
	freezeSourceInventory bool,
) (nativeV2BackupAuthority, error) {
	bridge, err := inspectAttestedCurrentGeneration(
		ctx, workspace, requestedSpec, kit, target, true, freezeSourceInventory,
	)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	if !bridge.Enabled {
		return nativeV2BackupAuthority{}, errors.New("no attested installed source release proves the current generation")
	}
	state, err := readPublishedV08CheckpointState(workspace, bridge)
	if err != nil {
		return nativeV2BackupAuthority{}, err
	}
	return state.authority, nil
}

// A public installer may put the source CLI on PATH without putting its
// verified release receipt in this workspace. The persisted generation receipt
// is only a version hint; the signed index, installed archive and source CLI's
// complete current-state proof establish authority before it is used.
func installAttestedSourceForCurrentGeneration(
	ctx context.Context,
	workspace, requestedSpec, kit string,
	target releaseindex.Resolution,
) error {
	return installAttestedSourceForGeneration(ctx, workspace, requestedSpec, kit, target.Asset.Version, target.Asset.Platform)
}

// Cache preparation reuses the same authenticated installer without requiring
// an Upgrade transaction or constructing a synthetic target Resolution.
func installAttestedSourceForGeneration(
	ctx context.Context,
	workspace, requestedSpec, kit, currentTag string,
	platform releaseindex.Platform,
) error {
	tag, err := currentGenerationSourceHint(workspace, requestedSpec)
	if err != nil || tag == "" {
		return err
	}
	if semver.Compare(tag, currentTag) >= 0 {
		return nil
	}
	installDir := filepath.Join(workspace, ".stackkit", "releases", kit,
		tag, platform.OS+"-"+platform.Arch)
	if _, err := os.Stat(filepath.Join(installDir, releaseindex.ReleaseReceiptName)); err == nil {
		return nil // InspectInstalled below still verifies the cached release.
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect source release receipt: %w", err)
	}
	source := newPublicReleaseSource()
	attestations := newPublicAttestationVerifier()
	resolved, err := (releaseindex.Resolver{
		Source: source, Attestations: attestations,
	}).Resolve(ctx, releaseindex.ResolveRequest{
		Kit: kit, Target: tag,
		OS: platform.OS, Arch: platform.Arch,
	})
	if err != nil {
		return fmt.Errorf("resolve attested source release %s: %w", tag, err)
	}
	_, err = (releaseindex.Installer{
		Source: source, Attestations: attestations,
	}).Install(ctx, resolved, workspace)
	if err != nil {
		return fmt.Errorf("install attested source release %s: %w", tag, err)
	}
	return nil
}

func currentGenerationSourceHint(workspace, requestedSpec string) (string, error) {
	outputRoot, err := historicalGenerationOutputRoot(workspace, requestedSpec)
	if err != nil || outputRoot == "" {
		return "", err
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", err
	}
	defer transaction.Close()
	relative := filepath.ToSlash(filepath.Join(outputRoot, ".stackkit", "generation-receipt.json"))
	raw, info, err := transaction.ReadStable(relative)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read generation release hint: %w", err)
	}
	if !info.Mode().IsRegular() || len(raw) == 0 || len(raw) > 1<<20 {
		return "", errors.New("generation release hint is not a bounded regular file")
	}
	var receipt struct {
		Binding struct {
			CompilerVersion string `json:"compilerVersion"`
		} `json:"binding"`
	}
	if err := json.Unmarshal(raw, &receipt); err != nil {
		return "", fmt.Errorf("decode generation release hint: %w", err)
	}
	version, found := strings.CutPrefix(receipt.Binding.CompilerVersion, "stackkits-resolver/")
	tag := "v" + version
	if !found || !semver.IsValid(tag) {
		return "", errors.New("generation compiler does not identify a stable source release")
	}
	return tag, nil
}

func historicalGenerationOutputRoot(workspace, requestedSpec string) (string, error) {
	loaded, err := config.NewLoader(workspace).ReadStackSpecDocument(requestedSpec)
	if err != nil {
		return "", fmt.Errorf("read current StackSpec for release hint: %w", err)
	}
	if !loaded.Document.Version.IsV2() {
		return "", nil
	}
	var spec struct {
		Generation struct {
			OutputRoot string `yaml:"outputRoot"`
		} `yaml:"generation"`
	}
	if err := yaml.Unmarshal(loaded.Document.Raw, &spec); err != nil {
		return "", fmt.Errorf("decode generation output root for release hint: %w", err)
	}
	outputRoot := spec.Generation.OutputRoot
	if outputRoot == "" {
		outputRoot = "deploy"
	}
	if filepath.IsAbs(outputRoot) || filepath.Clean(outputRoot) != outputRoot ||
		outputRoot == ".." || strings.HasPrefix(outputRoot, "../") ||
		strings.Contains(outputRoot, "\\") {
		return "", errors.New("generation output root is not a confined release hint path")
	}
	return outputRoot, nil
}

// The source release must re-resolve its persisted Plan with the exact
// Inventory document that produced it. A later live free-space probe can
// change the conventional Inventory file without changing that Plan.
func materializeHistoricalPlanInventory(
	workspace, requestedSpec string,
) (string, func(), error) {
	outputRoot, err := historicalGenerationOutputRoot(workspace, requestedSpec)
	if err != nil {
		return "", nil, err
	}
	if outputRoot == "" {
		return "", nil, errors.New("historical Plan requires a v2 StackSpec output root")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return "", nil, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return "", nil, err
	}
	defer transaction.Close()
	planPath := filepath.ToSlash(filepath.Join(outputRoot, ".stackkit", "resolved-plan.json"))
	raw, info, err := transaction.ReadStableBounded(planPath, 16<<20)
	if err != nil {
		return "", nil, fmt.Errorf("read historical resolved Plan Inventory: %w", err)
	}
	if !info.Mode().IsRegular() || len(raw) == 0 {
		return "", nil, errors.New("historical resolved Plan is not a bounded regular file")
	}
	path, cleanup, err := materializePlanInventory(raw)
	if err != nil {
		return "", nil, fmt.Errorf("decode historical Plan Inventory projection: %w", err)
	}
	if path == "" {
		return "", nil, errors.New("historical Plan has no valid Inventory document")
	}
	return path, cleanup, nil
}
