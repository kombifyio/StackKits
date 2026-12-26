package commands

import (
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/stackspecretired"
)

// materializeAdvancedCandidateSecrets creates the owner-signed local custody
// for every governed secret ref (secret://...) the Advanced candidate
// StackSpec declares, before the target generate and apply read them. A
// workload added by a change set (Vault's admin-token, Photos' database
// password) otherwise has no custody: only init and `stackkit secrets
// materialize` created it, and neither runs on a Homelab-managed host.
// Existing custody is reused, never regenerated, and no custody is created
// for a slot a later release retired. The candidate may be JSON (Homelab) or
// YAML (CLI); yaml.v3 decodes both. It returns the ordered refs so the result
// can name them without values.
func materializeAdvancedCandidateSecrets(workspace string, candidate []byte) ([]string, error) {
	var spec struct {
		Workloads map[string]struct {
			Alternative string            `yaml:"alternative"`
			SecretRefs  map[string]string `yaml:"secretRefs"`
		} `yaml:"workloads"`
	}
	if err := yaml.Unmarshal(candidate, &spec); err != nil {
		return nil, fmt.Errorf("decode Advanced candidate secret authority: %w", err)
	}
	refs := map[string]struct{}{}
	defaults := map[string][]byte{}
	for name, workload := range spec.Workloads {
		for slot, ref := range workload.SecretRefs {
			trimmed := strings.TrimSpace(ref)
			if externallyIssuedWorkloadSecret(name, slot) || stackspecretired.RetiredWorkloadSecretSlot(name, workload.Alternative, slot) || !strings.HasPrefix(trimmed, "secret://") {
				continue
			}
			refs[trimmed] = struct{}{}
			if material, ok := defaultIssuedWorkloadSecret(name, slot); ok {
				defaults[trimmed] = material
			}
		}
	}
	ordered := make([]string, 0, len(refs))
	for ref := range refs {
		ordered = append(ordered, ref)
	}
	sort.Strings(ordered)
	for _, ref := range ordered {
		var err error
		if material, ok := defaults[ref]; ok {
			err = localevidence.EnsureLocalIssuedSecret(workspace, ref, material)
		} else {
			err = localevidence.MaterializeLocalSecret(workspace, ref)
		}
		if err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

// externallyIssuedWorkloadSecrets names the workload secret slots whose value is
// issued outside StackKits and imported by an explicit setup or Wallet delivery
// command; generated custody never invents them, so a missing import stays a
// missing-custody refusal.
var externallyIssuedWorkloadSecrets = map[string]string{
	// Delivered through Wallet host delivery (stackkit host-delivery wallet-item import --wiki-registry-item).
	"wiki": "registry-auth",
}

func externallyIssuedWorkloadSecret(workload, slot string) bool {
	issued, ok := externallyIssuedWorkloadSecrets[workload]
	return ok && issued == slot
}

// defaultIssuedWorkloadSecret returns the structured initial custody value for
// slots that require a valid schema rather than random bytes when first created
// (for example, the empty JSON object `{}` that keeps local Wiki in writer mode
// until an account replica connection is explicitly configured).
func defaultIssuedWorkloadSecret(workload, slot string) ([]byte, bool) {
	if workload == "wiki" && slot == "connection" {
		return []byte("{}"), true
	}
	return nil, false
}
