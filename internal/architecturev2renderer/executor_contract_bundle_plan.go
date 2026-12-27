package architecturev2renderer

import "strings"

type executorBundleKit struct {
	Slug           string `json:"slug"`
	Version        string `json:"version"`
	DefinitionHash string `json:"definitionHash"`
}

type executorBundleSite struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"`
	FailureDomain string `json:"failureDomain"`
}

type executorBundleControlPlane struct {
	Mode             string   `json:"mode"`
	AuthoritySiteRef string   `json:"authoritySiteRef"`
	Members          []string `json:"members"`
}

type executorBundleCapability struct {
	ID           string `json:"id"`
	ContractHash string `json:"contractHash"`
}

type executorBundleHardware struct {
	Arch           string `json:"arch"`
	Profile        string `json:"profile"`
	Virtualization string `json:"virtualization,omitempty"`
	CPUCores       int    `json:"cpuCores,omitempty"`
	RAMGB          int    `json:"ramGB,omitempty"`
	StorageGB      int    `json:"storageGB,omitempty"`
}

type executorBundleTarget struct {
	ID               string                 `json:"id"`
	SiteRef          string                 `json:"siteRef"`
	Roles            []string               `json:"roles"`
	FailureDomain    string                 `json:"failureDomain"`
	DeclaredHardware executorBundleHardware `json:"declaredHardware"`
}

type executorBundleSetupPolicy struct {
	Platform string `json:"platform"`
}

type executorBundlePlatform struct {
	Management      string                    `json:"management"`
	FallbackAllowed bool                      `json:"fallbackAllowed"`
	SetupPolicy     executorBundleSetupPolicy `json:"setupPolicy"`
}

type executorBundleInstallPolicy struct {
	Mode           string                 `json:"mode"`
	Runtime        string                 `json:"runtime"`
	BootstrapLevel string                 `json:"bootstrapLevel"`
	Platform       executorBundlePlatform `json:"platform"`
}

type executorBundleHostPolicy struct {
	Timezone           string `json:"timezone"`
	Locale             string `json:"locale"`
	Swap               string `json:"swap"`
	SwapSizeMB         int    `json:"swapSizeMB,omitempty"`
	UnattendedUpgrades string `json:"unattendedUpgrades"`
}

type executorBundleContainerPolicy struct {
	Engine        string `json:"engine"`
	Rootless      bool   `json:"rootless"`
	LiveRestore   bool   `json:"liveRestore"`
	StorageDriver string `json:"storageDriver,omitempty"`
	DataRoot      string `json:"dataRoot"`
	LogDriver     string `json:"logDriver"`
}

type executorBundleHostRuntimePolicy struct {
	Install   executorBundleInstallPolicy    `json:"install"`
	Host      executorBundleHostPolicy       `json:"host"`
	Container *executorBundleContainerPolicy `json:"container,omitempty"`
}

type executorBundleExternalStorage struct {
	DeviceRef  string `json:"deviceRef,omitempty"`
	MountPoint string `json:"mountPoint"`
}

type executorBundleStoragePolicy struct {
	DataRoot     string                         `json:"dataRoot"`
	BackupRoot   string                         `json:"backupRoot"`
	StacksRoot   string                         `json:"stacksRoot"`
	MediaRoot    string                         `json:"mediaRoot,omitempty"`
	VolumeDriver string                         `json:"volumeDriver"`
	External     *executorBundleExternalStorage `json:"external,omitempty"`
}

type executorBundleDomainPolicy struct {
	Base            string `json:"base"`
	SubdomainPrefix string `json:"subdomainPrefix,omitempty"`
}

type executorBundleTransportPolicy struct {
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway,omitempty"`
	MTU     int    `json:"mtu"`
	IPv6    bool   `json:"ipv6"`
}

type executorBundleDNSPolicy struct {
	Servers       []string `json:"servers"`
	SearchDomains []string `json:"searchDomains"`
}

type executorBundleTLSPolicy struct {
	DefaultMode string `json:"defaultMode"`
	MinVersion  string `json:"minVersion"`
}

type executorBundleNetworkPolicy struct {
	Mode      string                        `json:"mode"`
	Domain    executorBundleDomainPolicy    `json:"domain"`
	Transport executorBundleTransportPolicy `json:"transport"`
	DNS       executorBundleDNSPolicy       `json:"dns"`
	TLS       executorBundleTLSPolicy       `json:"tls"`
}

type executorBundleIdentity struct {
	HumanAuthoritySiteRef   string                   `json:"humanAuthoritySiteRef"`
	DeviceAuthoritySiteRef  string                   `json:"deviceAuthoritySiteRef,omitempty"`
	EdgeVerifierSiteRefs    []string                 `json:"edgeVerifierSiteRefs,omitempty"`
	DeviceEnrollment        *homelabDeviceEnrollment `json:"deviceEnrollment,omitempty"`
	PossessionBoundSessions bool                     `json:"possessionBoundSessions"`
	LANLocationIsIdentity   bool                     `json:"lanLocationIsIdentity"`
	Origin                  homelabIdentityOrigin    `json:"origin"`
}

type executorBundleCloudCopyPolicy struct {
	PolicyRef      string   `json:"policyRef"`
	AllowedClasses []string `json:"allowedClasses"`
	AllowPrimary   bool     `json:"allowPrimary"`
	AllowReplicas  bool     `json:"allowReplicas"`
}

type executorBundleDataBinding struct {
	Classes          []string                       `json:"classes"`
	PrimarySiteRef   string                         `json:"primarySiteRef"`
	ReplicaSiteRefs  []string                       `json:"replicaSiteRefs,omitempty"`
	CloudCopyAllowed bool                           `json:"cloudCopyAllowed"`
	CloudCopyPolicy  *executorBundleCloudCopyPolicy `json:"cloudCopyPolicy,omitempty"`
}

type executorBundleData struct {
	DefaultAuthority string                               `json:"defaultAuthority"`
	Bindings         map[string]executorBundleDataBinding `json:"bindings,omitempty"`
}

type executorBundleFailurePolicy struct {
	OnCloudLoss                     string `json:"onCloudLoss"`
	OnLinkLoss                      string `json:"onLinkLoss"`
	CloudEdge                       string `json:"cloudEdge"`
	LocalIdentityAuthorityAvailable bool   `json:"localIdentityAuthorityAvailable"`
	MaxStaleVerificationSeconds     int    `json:"maxStaleVerificationSeconds"`
	DenyNewCrossSiteSessions        bool   `json:"denyNewCrossSiteSessions"`
	IssuedSessions                  string `json:"issuedSessions"`
	NewSessions                     string `json:"newSessions"`
}

type coreRuntimeExecutorPlan struct {
	StackID            string                          `json:"stackId"`
	Kit                executorBundleKit               `json:"kit"`
	Sites              []executorBundleSite            `json:"sites"`
	ModuleTargets      []executorBundleTarget          `json:"moduleTargets"`
	ModuleCapabilities []executorBundleCapability      `json:"moduleCapabilities"`
	ControlPlane       executorBundleControlPlane      `json:"controlPlane"`
	HostRuntimePolicy  executorBundleHostRuntimePolicy `json:"hostRuntimePolicy"`
	StoragePolicy      executorBundleStoragePolicy     `json:"storagePolicy"`
	Identity           executorBundleIdentity          `json:"identity"`
	Data               executorBundleData              `json:"data"`
	FailurePolicy      executorBundleFailurePolicy     `json:"failurePolicy"`
}

func (coreRuntimeExecutorPlan) executorContractPlanMarker() {}

func decodeCoreRuntimeExecutorPlan(raw []byte, path string, spec executorContractBundleSpec) (executorContractPlan, error) {
	var plan coreRuntimeExecutorPlan
	if err := decodeStrict(raw, &plan); err != nil {
		return nil, wrap(ErrInvalidPlan, path, "decode exact Core executor contract", err)
	}
	if err := validateExecutorContractPlanCommon(plan.StackID, plan.Kit, plan.Sites, plan.ModuleTargets, plan.ModuleCapabilities, plan.ControlPlane, spec, path); err != nil {
		return nil, err
	}
	if err := validateHostRuntimePolicy(plan.HostRuntimePolicy, path+".hostRuntimePolicy"); err != nil {
		return nil, err
	}
	if err := validateStoragePolicy(plan.StoragePolicy, path+".storagePolicy"); err != nil {
		return nil, err
	}
	if err := validateExecutorBundleIdentity(plan.Identity, plan.Sites, path+".identity"); err != nil {
		return nil, err
	}
	if err := validateExecutorBundleData(plan.Data, plan.Sites, path+".data"); err != nil {
		return nil, err
	}
	if err := validateExecutorBundleFailurePolicy(plan.FailurePolicy, path+".failurePolicy"); err != nil {
		return nil, err
	}
	return plan, nil
}

func validOpaqueSHA256Ref(value, scheme string) bool {
	prefix := scheme + "://sha256/"
	if !strings.HasPrefix(value, prefix) || len(value) != len(prefix)+64 {
		return false
	}
	for _, character := range value[len(prefix):] {
		if character < '0' || character > '9' {
			if character < 'a' || character > 'f' {
				return false
			}
		}
	}
	return true
}
