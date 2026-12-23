package architecturev2renderer

import (
	"net/http"
	"slices"
	"strings"
	"sync"
)

// Application is one closed application workload: its catalog identity, its
// bundle renderer and its bundle parser. The renderer registry, the native
// executor and the product runtime owners all read this one list; request
// data can never select an entry or a parser.
type Application struct {
	Slug        string
	Name        string
	WorkloadRef string
	// The catalog references below default to the slug.
	ModuleRef   string
	UnitRef     string
	ArtifactRef string
	HealthRef   string
	// EntryComponent names the routed component when it is not the unit.
	EntryComponent string
	// HealthKind is the module postcondition; an unrouted device workload
	// (Redroid ADB) uses "tcp" and expects no HTTP status.
	HealthKind       string
	ExpectedStatuses []int
	// DockerLifecycleOwner marks a Game platform whose unit is bound to the
	// approved docker-default daemon (ADR-0043, ADR-0048).
	DockerLifecycleOwner bool
	// AdmitsEarlierContract lets the executor run a bundle whose unit contract
	// an earlier release compiled; it then requires the default, a tested or an
	// in-track release of the entry image instead.
	AdmitsEarlierContract bool
	// HealthPin is set where the bundle parser leaves the health of the
	// component graph to the catalog.
	HealthPin *ApplicationHealthPin
	// MaxBundleBytes defaults to 128 KiB.
	MaxBundleBytes int

	contract RendererContract
	renderer UnitRenderer
	parse    func([]byte) (WorkloadBundleDescriptor, error)
}

// ApplicationHealthPin is the exact HTTP probe of the entry component. With
// Blocking no component may be declared as degradable.
type ApplicationHealthPin struct {
	Port     int
	Path     string
	Blocking bool
}

func (a Application) ProviderRef() string { return "stackkits-" + a.Slug }
func (a Application) OutputRef() string   { return "workloads/" + a.Slug + "/bundle.json" }

// RendererContract is the exact contract of the application's bundle renderer.
func (a Application) RendererContract() RendererContract { return a.contract }

// Parse validates one closed bundle against the application's own contract.
func (a Application) Parse(data []byte) (WorkloadBundleDescriptor, error) { return a.parse(data) }

// WorkloadBundleDescriptor is the closed, credential-free runtime identity of
// one application bundle. The fields after Route belong to single
// applications; secret fields are opaque references.
type WorkloadBundleDescriptor struct {
	WorkloadRef string
	ModuleRef   string
	Release     string
	SiteRef     string
	NodeRef     string
	InstanceRef string
	Components  []SelectedPaaSWorkloadComponentDescriptor
	Route       ApplicationDeliveryRouteDescriptor

	OwnerPasswordRef string
	AdminPasswordRef string
	AdminTokenRef    string
	JWTSecretRef     string
	SecretRef        string
	EntryComponent   SelectedPaaSWorkloadComponentDescriptor
	// AdGuard Home resolver policy.
	DNSPolicy   AdguardHomeDNSPolicy
	LocalDomain string
	// Pi-hole resolver: the ports the plan renders and the owner-enabled DNS
	// listeners; no listener means DNS stays inside the application network.
	DNSPort      int
	WebPort      string
	LANListeners []ApplicationDeliveryLANListener
	// Ente Photos, Home Assistant and Stalwart.
	DisableRegistration bool
	HomeKitBridgeIP     string
	MailHost            string
}

// applicationSources builds the admitted applications on first use: a source
// may read release pins that are complete only after package initialization.
var applicationSources []func() []Application

func registerSingleContainerApplication(name string, workload func() singleContainerWorkload) {
	registerApplication(func() Application { return singleContainerApplication(name, workload()) })
}

func singleContainerApplication(name string, workload singleContainerWorkload) Application {
	renderer := newSingleContainerWorkloadBundleRenderer(workload)
	return Application{
		Slug: workload.unitID, Name: name, WorkloadRef: workload.workloadRef,
		contract: renderer.contract, renderer: renderer, parse: workload.parse,
	}
}

func registerApplication(source func() Application) {
	applicationSources = append(applicationSources, func() []Application { return []Application{source()} })
}

// Applications returns every admitted application, sorted by slug.
func Applications() []Application { return slices.Clone(admittedApplications()) }

var admittedApplications = sync.OnceValue(func() []Application {
	applications := []Application{}
	for _, source := range applicationSources {
		for _, application := range source() {
			if application.ModuleRef == "" {
				application.ModuleRef = "stackkits-" + application.Slug + "-runtime"
			}
			if application.ArtifactRef == "" {
				application.ArtifactRef = application.Slug + "-workload-bundle"
			}
			if application.UnitRef == "" {
				application.UnitRef = application.Slug
			}
			if application.HealthRef == "" {
				application.HealthRef = application.Slug + "-http"
			}
			if application.EntryComponent == "" {
				application.EntryComponent = application.UnitRef
			}
			if application.HealthKind == "" {
				application.HealthKind = "http"
			}
			if application.ExpectedStatuses == nil && application.HealthKind == "http" {
				application.ExpectedStatuses = []int{http.StatusOK}
			}
			if application.MaxBundleBytes == 0 {
				application.MaxBundleBytes = 128 << 10
			}
			applications = append(applications, application)
		}
	}
	slices.SortFunc(applications, func(a, b Application) int { return strings.Compare(a.Slug, b.Slug) })
	return applications
})

// ApplicationBySlug returns one admitted application.
func ApplicationBySlug(slug string) (Application, bool) {
	return findApplication(func(application Application) bool { return application.Slug == slug })
}

// ApplicationByModule returns the admitted application of one runtime module.
func ApplicationByModule(moduleRef string) (Application, bool) {
	return findApplication(func(application Application) bool { return application.ModuleRef == moduleRef })
}

func findApplication(match func(Application) bool) (Application, bool) {
	applications := admittedApplications()
	index := slices.IndexFunc(applications, match)
	if index < 0 {
		return Application{}, false
	}
	return applications[index], true
}
