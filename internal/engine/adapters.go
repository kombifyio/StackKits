package engine

import (
	"sort"
	"strings"
)

// AdapterKind is the namespace of an adapter reference.
type AdapterKind string

const (
	// AdapterSetup is an owner-triggered application setup action (the
	// optional tier of the two-tier lifecycle).
	AdapterSetup AdapterKind = "setup"
	// AdapterPersonalize is a post-apply personalization action.
	AdapterPersonalize AdapterKind = "personalize"
	// AdapterHook is a backup or restore hook around a snapshot.
	AdapterHook AdapterKind = "hook"
	// AdapterProbe is a readiness or consistency probe.
	AdapterProbe AdapterKind = "probe"
)

// Adapter is one entry of the closed adapter registry. Owner names the
// package that executes it today; the engine only admits the reference.
type Adapter struct {
	Ref   string
	Kind  AdapterKind
	Owner string
}

// adapters is the closed AdapterRegistry. An #AppModuleV3 may reference only
// these; a new adapter is added here together with its executing owner.
// Tier-2b personalize/* adapters register here only when their executing owner
// ships (fail-closed admission; ADR-0055 / D-2026-12-02-07).
var adapters = map[string]Adapter{
	"setup/cloudreve-owner-bootstrap":      {Ref: "setup/cloudreve-owner-bootstrap", Kind: AdapterSetup, Owner: "internal/appsetup (cloudreve_owner.go)"},
	"setup/immich-owner-bootstrap":         {Ref: "setup/immich-owner-bootstrap", Kind: AdapterSetup, Owner: "internal/appsetup (immich_owner.go)"},
	"setup/jellyfin-owner-bootstrap":       {Ref: "setup/jellyfin-owner-bootstrap", Kind: AdapterSetup, Owner: "internal/appsetup (jellyfin_owner.go)"},
	"setup/home-assistant-owner-bootstrap": {Ref: "setup/home-assistant-owner-bootstrap", Kind: AdapterSetup, Owner: "internal/appsetup (home_assistant_owner.go)"},
	// Native v2 backups stop the workload's containers, snapshot the volumes
	// crash-consistently and start them again (internal/backupexec).
	"hook/quiesce-stop": {Ref: "hook/quiesce-stop", Kind: AdapterHook, Owner: "internal/backupexec"},
	// The route health gate's HTTP status probe through the loopback health
	// port (internal/runtimeexecutor/nativehost readiness).
	"probe/http-status": {Ref: "probe/http-status", Kind: AdapterProbe, Owner: "internal/runtimeexecutor/nativehost"},
	// Tier-2b managed-fragment executors (personalize_adapters.go): atomic,
	// idempotent writes with verified readback and ordered cleanup; Homepage
	// never touches the /etc/stackkit/homepage/custom overlay (A0.1, B5).
	PersonalizeBaseHubBranding:     {Ref: PersonalizeBaseHubBranding, Kind: AdapterPersonalize, Owner: personalizeAdapterOwner},
	PersonalizeTinyAuthBranding:    {Ref: PersonalizeTinyAuthBranding, Kind: AdapterPersonalize, Owner: personalizeAdapterOwner},
	PersonalizeHomepageTailoring:   {Ref: PersonalizeHomepageTailoring, Kind: AdapterPersonalize, Owner: personalizeAdapterOwner},
	PersonalizeUptimeKumaTailoring: {Ref: PersonalizeUptimeKumaTailoring, Kind: AdapterPersonalize, Owner: personalizeAdapterOwner},
	PersonalizeHomarrTailoring:     {Ref: PersonalizeHomarrTailoring, Kind: AdapterPersonalize, Owner: personalizeAdapterOwner},
	// Writes the household's look through Pocket ID's admin API: serialized,
	// secret-preserving and only on the Authority.
	PersonalizePocketIDBranding: {Ref: PersonalizePocketIDBranding, Kind: AdapterPersonalize, Owner: "internal/identity (pocketid_branding.go)"},
	// Executes the tailoring declaration of any application module through the
	// application's own API.
	PersonalizeApplicationSettings: {Ref: PersonalizeApplicationSettings, Kind: AdapterPersonalize, Owner: "internal/appsetup (tailoring.go)"},
}

const personalizeAdapterOwner = "internal/engine (personalize_adapters.go)"

// LookupAdapter returns the registered adapter for ref and verifies its
// namespace.
func LookupAdapter(kind AdapterKind, ref string) (Adapter, bool) {
	adapter, ok := adapters[ref]
	if !ok || adapter.Kind != kind || !strings.HasPrefix(ref, string(kind)+"/") {
		return Adapter{}, false
	}
	return adapter, true
}

// AdapterRefs lists the closed registry in order.
func AdapterRefs() []string {
	refs := make([]string, 0, len(adapters))
	for ref := range adapters {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs
}
