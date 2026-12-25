package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/stackspecmigration"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const maxInitCandidateBytes = 2 << 20

// The candidate is desired intent, never a generated plan or runtime evidence.
// Only StackKits validates and persists it; the normal init custody path follows.
func readArchitectureV2InitCandidate(cmd *cobra.Command, service *architecturev2.Service, profile stackspecmigration.KitProfile, wd string) (architecturev2.StackSpecValidation, error) {
	var reader io.Reader = os.Stdin
	if cmd != nil {
		reader = cmd.InOrStdin()
	}
	path := strings.TrimSpace(initCandidateSpec)
	if path != "-" {
		if !filepath.IsAbs(path) {
			path = filepath.Join(wd, path)
		}
		file, err := os.Open(filepath.Clean(path))
		if err != nil {
			return architecturev2.StackSpecValidation{}, fmt.Errorf("open init candidate: %w", err)
		}
		defer func() { _ = file.Close() }()
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return architecturev2.StackSpecValidation{}, fmt.Errorf("init candidate must be a regular file")
		}
		reader = file
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxInitCandidateBytes+1))
	if err != nil {
		return architecturev2.StackSpecValidation{}, fmt.Errorf("read init candidate: %w", err)
	}
	if len(raw) == 0 || len(raw) > maxInitCandidateBytes {
		return architecturev2.StackSpecValidation{}, fmt.Errorf("init candidate must contain a StackSpec within %d bytes", maxInitCandidateBytes)
	}
	validation, err := service.ValidateStackSpec(raw)
	if err != nil {
		return architecturev2.StackSpecValidation{}, fmt.Errorf("validate init candidate: %w", err)
	}
	if validation.KitProfile != profile {
		return architecturev2.StackSpecValidation{}, fmt.Errorf("init candidate does not match selected StackKit %q", profile)
	}
	return validation, nil
}

// initCandidateKeepingHome gives a candidate what belongs to this home and not
// to whoever wrote the candidate: the sign-in key of the setup it replaces and,
// on a home reached from outside, its applications away from home. An access
// policy the candidate closes is recorded as the Owner's decision, so that no
// later generation or update opens it.
func initCandidateKeepingHome(service *architecturev2.Service, wd string, current []byte, candidate architecturev2.StackSpecValidation) (architecturev2.StackSpecValidation, error) {
	kept := candidate.CanonicalStackSpec
	var err error
	if len(current) > 0 {
		if kept, err = candidateKeepingSignInKey(current, kept); err != nil {
			return candidate, err
		}
		closed, err := policiesClosedBy(current, kept)
		if err == nil && len(closed) > 0 {
			err = identity.KeepPoliciesHome(wd, closed)
		}
		if err != nil {
			return candidate, fmt.Errorf("record what stays on the home network: %w", err)
		}
		validation, err := service.ValidateStackSpec(kept)
		if err != nil {
			return candidate, fmt.Errorf("validate init candidate: %w", err)
		}
		// A candidate that repeats the current setup changes nothing, and one
		// for a setup this release refuses may only settle what it refuses. The
		// next generation opens the applications.
		if held, err := service.ValidateStackSpec(current); err != nil || held.SpecHash == validation.SpecHash {
			return validation, nil
		}
	}
	if kept, err = candidateServedAwayFromHome(service, wd, current, kept); err != nil {
		return candidate, err
	}
	validation, err := service.ValidateStackSpec(kept)
	if err != nil {
		return candidate, fmt.Errorf("validate init candidate: %w", err)
	}
	return validation, nil
}

// candidateKeepingSignInKey copies identity.signInOwnerKey of the current setup
// into a candidate. Init writes the key once and the passkeys are bound to the
// address it names, so no later setup takes it away or replaces it: a Homelab
// that does not know the key would otherwise lock the owner out.
func candidateKeepingSignInKey(current, candidate []byte) ([]byte, error) {
	var held struct {
		Identity struct {
			SignInOwnerKey string `yaml:"signInOwnerKey"`
		} `yaml:"identity"`
	}
	if err := yaml.Unmarshal(current, &held); err != nil {
		return nil, fmt.Errorf("read the current setup's sign-in key: %w", err)
	}
	if held.Identity.SignInOwnerKey == "" {
		return candidate, nil
	}
	var document map[string]any
	if err := yaml.Unmarshal(candidate, &document); err != nil {
		return nil, fmt.Errorf("read the candidate's sign-in key: %w", err)
	}
	identity, _ := document["identity"].(map[string]any)
	if named, _ := identity["signInOwnerKey"].(string); named == held.Identity.SignInOwnerKey {
		return candidate, nil
	}
	if identity == nil {
		identity = map[string]any{}
	}
	delete(identity, "signInDomainOverride")
	identity["signInOwnerKey"] = held.Identity.SignInOwnerKey
	document["identity"] = identity
	return json.Marshal(document)
}

func validateInitCandidateFlags(cmd *cobra.Command) error {
	if strings.TrimSpace(initCandidateSpec) == "" {
		return nil
	}
	for _, flag := range []string{"api-version", "catalog-defaults", "name", "domain", "sign-in-origin", "address-zone", "local-only", "bootstrap-level", "timezone", "locale", "platform", "platform-service", "use-case", "use-case-alternative", "use-case-capability", "data-capacity", "workload-site", "cloud-data", "compute-tier", "module-compute-profile", "module-storage-profile", "module-accelerator-profile", "hardware-profile", "enable"} {
		if commandFlagChanged(cmd, flag) {
			return fmt.Errorf("--candidate-spec cannot be combined with authoring override --%s", flag)
		}
	}
	if initCatalogDefaults || initName != "" || initDomain != "" || initAddressZone != "" || initLocalOnly || initBootstrapLevel != "" || initTimezone != "" || initLocale != "" || initPlatform != "" || initComputeTier != "" || initHardwareProfile != "" ||
		len(initDataCapacity)+len(initUseCases)+len(initUseCaseAlternatives)+len(initUseCaseCapabilities)+len(initPlatformServices)+len(initModuleComputeProfiles)+len(initModuleStorageProfiles)+len(initModuleAcceleratorProfiles)+len(initEnableCapabilities)+len(initWorkloadSites)+len(initCloudDataConsent) > 0 {
		return fmt.Errorf("--candidate-spec cannot be combined with authoring overrides")
	}
	return nil
}
