package foundation

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

//go:embed architecture_v2.cue
var architectureV2CUE []byte

var (
	// ManagedAddressParentDomain is the single Go parameter naming the managed
	// parent domain for automatic homelab addresses, loaded directly from
	// foundation/architecture_v2.cue (#ManagedAddressParentDomainV1).
	ManagedAddressParentDomain string

	// ManagedSignInParentDomain is the single Go parameter naming the dedicated
	// parent domain for managed homelab sign-in origins, loaded directly from
	// foundation/architecture_v2.cue (#ManagedSignInParentDomainV1).
	ManagedSignInParentDomain string

	// KombifyMeAPIBase is the single Go parameter naming the pinned kombify Me
	// API root, loaded directly from foundation/architecture_v2.cue
	// (#KombifyMeAPIBaseV1). It is deliberately independent of
	// ManagedAddressParentDomain.
	KombifyMeAPIBase string
)

func init() {
	ManagedAddressParentDomain = mustParseManagedDomainCUE("#ManagedAddressParentDomainV1")
	ManagedSignInParentDomain = mustParseManagedDomainCUE("#ManagedSignInParentDomainV1")
	KombifyMeAPIBase = mustParseManagedDomainCUE("#KombifyMeAPIBaseV1")
}

func mustParseManagedDomainCUE(defName string) string {
	pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(defName) + `:\s*"([^"]+)"\s*$`)
	match := pattern.FindSubmatch(architectureV2CUE)
	if len(match) != 2 || strings.TrimSpace(string(match[1])) == "" {
		panic(fmt.Sprintf("foundation: missing or invalid %s in embedded architecture_v2.cue", defName))
	}
	return strings.TrimSpace(string(match[1]))
}
