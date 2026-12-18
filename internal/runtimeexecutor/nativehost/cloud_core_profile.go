package nativehost

import (
	"path"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
)

const (
	cloudStandaloneCoreModuleRef = "stackkits-cloud-core-standalone-runtime"
	cloudJoinedCoreModuleRef     = "stackkits-cloud-core-joined-runtime"
	// The Cloud core units under the opentofu and terramate generation
	// targets: an OpenTofu root main.tf that embeds the Compose artifact.
	cloudCoreOpenTofuUnitRef  = "opentofu"
	cloudCoreTerramateUnitRef = "terramate"
)

// cloudCoreVariant is the closed set of Cloud core modules: the full Cloud
// Kit core (Coolify), the standalone Cloud Kit core and the joined core of a
// Modern Homelab's Cloud member (brief M2b).
type cloudCoreVariant int

const (
	cloudCoreFull cloudCoreVariant = iota
	cloudCoreStandalone
	cloudCoreJoined
)

// The closed profile selects immutable contracts, never a second lifecycle.
// unit is empty for the compose unit the Cloud core executor applies; Verify
// also accepts the OpenTofu and Terramate units the OpenTofu executor applies.
type cloudCoreExecutionProfile struct {
	variant cloudCoreVariant
	unit    string
}

func cloudCoreProfileForModule(module string) (cloudCoreExecutionProfile, bool) {
	switch module {
	case cloudCoreModuleRef:
		return cloudCoreExecutionProfile{variant: cloudCoreFull}, true
	case cloudStandaloneCoreModuleRef:
		return cloudCoreExecutionProfile{variant: cloudCoreStandalone}, true
	case cloudJoinedCoreModuleRef:
		return cloudCoreExecutionProfile{variant: cloudCoreJoined}, true
	}
	return cloudCoreExecutionProfile{}, false
}

func (p cloudCoreExecutionProfile) moduleRef() string {
	switch p.variant {
	case cloudCoreStandalone:
		return cloudStandaloneCoreModuleRef
	case cloudCoreJoined:
		return cloudJoinedCoreModuleRef
	}
	return cloudCoreModuleRef
}

func (p cloudCoreExecutionProfile) artifactPrefix() string {
	switch p.variant {
	case cloudCoreStandalone:
		return "cloud-core-standalone-compose-instance-"
	case cloudCoreJoined:
		return "cloud-core-joined-compose-instance-"
	}
	return cloudCoreArtifactPrefix
}

func (p cloudCoreExecutionProfile) outputRef() string {
	switch p.variant {
	case cloudCoreStandalone:
		return "platform/cloud-core-standalone/compose.yaml"
	case cloudCoreJoined:
		return "platform/cloud-core-joined/compose.yaml"
	}
	return cloudCoreOutputRef
}

func (p cloudCoreExecutionProfile) image() (string, string) {
	switch p.variant {
	case cloudCoreStandalone:
		return "docker.io/library/nginx:alpine", "sha256:4a73073bd557c65b759505da037898b61f1be6cbcc3c2c3aeac22d2a470c1752"
	case cloudCoreJoined:
		return architecturev2renderer.CloudJoinedCoreRuntimeImage()
	}
	return cloudCoreImageRef, cloudCoreImageDigest
}

func (p cloudCoreExecutionProfile) unitRef() string {
	if p.unit == "" {
		return cloudCoreUnitRef
	}
	return p.unit
}

func (p cloudCoreExecutionProfile) openTofu() bool {
	return p.unit == cloudCoreOpenTofuUnitRef || p.unit == cloudCoreTerramateUnitRef
}

// coreOutputRef is the governed Core artifact: the Compose artifact, or the
// OpenTofu root main.tf beside it under the OpenTofu units.
func (p cloudCoreExecutionProfile) coreOutputRef() string {
	if p.openTofu() {
		return path.Join(path.Dir(p.outputRef()), "main.tf")
	}
	return p.outputRef()
}

func (p cloudCoreExecutionProfile) contract() architecturev2renderer.RendererContract {
	switch p.variant {
	case cloudCoreStandalone:
		switch p.unit {
		case cloudCoreOpenTofuUnitRef:
			return architecturev2renderer.CloudStandaloneCoreOpenTofuRendererContract()
		case cloudCoreTerramateUnitRef:
			return architecturev2renderer.CloudStandaloneCoreTerramateRendererContract()
		}
		return architecturev2renderer.CloudStandaloneCoreComposeRendererContract()
	case cloudCoreJoined:
		switch p.unit {
		case cloudCoreOpenTofuUnitRef:
			return architecturev2renderer.CloudJoinedCoreOpenTofuRendererContract()
		case cloudCoreTerramateUnitRef:
			return architecturev2renderer.CloudJoinedCoreTerramateRendererContract()
		}
		return architecturev2renderer.CloudJoinedCoreComposeRendererContract()
	}
	switch p.unit {
	case cloudCoreOpenTofuUnitRef:
		return architecturev2renderer.CloudCoreOpenTofuRendererContract()
	case cloudCoreTerramateUnitRef:
		return architecturev2renderer.CloudCoreTerramateRendererContract()
	}
	return architecturev2renderer.CloudCoreComposeRendererContract()
}

func (p cloudCoreExecutionProfile) validArtifact(content []byte) bool {
	switch p.variant {
	case cloudCoreStandalone:
		return architecturev2renderer.ValidateCloudStandaloneCoreComposeArtifact(content)
	case cloudCoreJoined:
		return architecturev2renderer.ValidateCloudJoinedCoreComposeArtifact(content)
	}
	return architecturev2renderer.ValidateCloudCoreComposeArtifact(content)
}

func (p cloudCoreExecutionProfile) services() []architecturev2renderer.BasementCoreServiceContract {
	switch p.variant {
	case cloudCoreStandalone:
		return architecturev2renderer.CloudStandaloneCoreServiceContracts()
	case cloudCoreJoined:
		return architecturev2renderer.CloudJoinedCoreServiceContracts()
	}
	return architecturev2renderer.CloudCoreServiceContracts()
}

// healthSpecs are the module probes the variant's CUE health contracts
// declare: the standalone core drops Coolify; the joined core keeps only the
// router and stackkit-server (_architectureV2CloudJoinedHealthContracts).
func (p cloudCoreExecutionProfile) healthSpecs() []basementCoreHealthSpec {
	if p.variant == cloudCoreFull {
		return cloudCoreHealthSpecs
	}
	var specs []basementCoreHealthSpec
	for _, spec := range cloudCoreHealthSpecs {
		switch {
		case p.variant == cloudCoreStandalone && spec.source == "cloud-coolify-http":
			continue
		case p.variant == cloudCoreJoined && spec.source != "cloud-router-http" && spec.source != "cloud-stackkit-server-http":
			continue
		}
		spec.targetRef = p.moduleRef()
		specs = append(specs, spec)
	}
	return specs
}

func (p cloudCoreExecutionProfile) healthSpec(source string) (basementCoreHealthSpec, bool) {
	for _, spec := range p.healthSpecs() {
		if spec.source == source {
			return spec, true
		}
	}
	return basementCoreHealthSpec{}, false
}

// LocalCoreRecoveryProfile is the finite identity of a local Core runtime that
// owns a local Kopia source and can therefore carry an executor-state
// recovery checkpoint: Basement Full-Core, CoreLite, or the Cloud standalone
// core. It carries no endpoints, credentials, or caller-controlled paths.
type LocalCoreRecoveryProfile struct {
	ProviderRef string
	ModuleRef   string
	UnitRef     string
	WorkloadRef string
	// OutputRef is the governed Core Compose artifact output.
	OutputRef string
	// RuntimeComposePath is the workspace-relative Compose file Apply writes
	// and runs under the compose target.
	RuntimeComposePath string
}

// LocalCoreRecoveryProfileForModule returns the recovery profile of one known
// local Core module. The Coolify Cloud core has no local Kopia source and is
// rejected, as is every unknown module.
func LocalCoreRecoveryProfileForModule(moduleRef string) (LocalCoreRecoveryProfile, bool) {
	runtimeDir, _, ok := NativeComposeProject(moduleRef)
	if !ok {
		return LocalCoreRecoveryProfile{}, false
	}
	runtimeCompose := path.Join(".stackkit", "runtime", runtimeDir, "compose.yaml")
	if basement, ok := BasementCoreRuntimeProfileForModule(moduleRef); ok {
		return LocalCoreRecoveryProfile{
			ProviderRef: basement.ProviderRef, ModuleRef: basement.ModuleRef,
			UnitRef: basement.UnitRef, WorkloadRef: basement.WorkloadRef,
			OutputRef: basement.OutputRef, RuntimeComposePath: runtimeCompose,
		}, true
	}
	if moduleRef != cloudStandaloneCoreModuleRef {
		return LocalCoreRecoveryProfile{}, false
	}
	cloud := cloudCoreExecutionProfile{variant: cloudCoreStandalone}
	return LocalCoreRecoveryProfile{
		ProviderRef: cloudCoreProviderRef, ModuleRef: cloud.moduleRef(),
		UnitRef: cloud.unitRef(), WorkloadRef: cloudCoreWorkloadRef,
		OutputRef: cloud.outputRef(), RuntimeComposePath: runtimeCompose,
	}, true
}
