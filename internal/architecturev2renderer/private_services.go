package architecturev2renderer

import (
	"fmt"
	"maps"
	"slices"
)

// PrivateService identifies one single-container alternative. Source and
// execution admission are independent: a new CUE recipe cannot by itself
// grant a component a listener, credential, or additional host authority.
// CloudSite admits the application on the Cloud site of a Modern Homelab
// (any authority site, single-site origin, public route); it mirrors the CUE
// recipe's cloudSite switch and is set by this closed list only.
type PrivateService struct {
	Slug, Name, Workload string
	CloudSite            bool
}

func PrivateServices() []PrivateService {
	return []PrivateService{
		{"dokuwiki", "DokuWiki", "wiki", true},
		{"pihole", "Pi-hole", "network", false},
		{"openhab", "openHAB", "smart-home", false},
		{"papra", "Papra", "documents", false},
		{"snappymail", "SnappyMail", "mail", false},
	}
}

func (app PrivateService) ModuleID() string { return "stackkits-" + app.Slug + "-runtime" }

// PrivateServiceBySlug resolves one admitted single-container alternative by
// its catalog slug.
func PrivateServiceBySlug(slug string) (PrivateService, bool) {
	for _, app := range PrivateServices() {
		if app.Slug == slug {
			return app, true
		}
	}
	return PrivateService{}, false
}

func (app PrivateService) recipe() (singleContainerWorkload, error) {
	id := app.ModuleID()
	path := "privateServices." + id
	pins := AdmittedWorkloadReleases(id)
	var c selectedPaaSRuntimeComponent
	if len(pins) == 0 || !slices.Contains(PrivateServices(), app) {
		return singleContainerWorkload{}, fail(ErrInvalidPlan, path, "requires a registered application and its pinned release")
	}
	if err := decodeStrict([]byte(serviceComponents[id]), &c); err != nil {
		return singleContainerWorkload{}, wrap(ErrInvalidPlan, path, "decode catalog service", err)
	}
	pin := pins[0]
	if c.ID != app.Slug || c.Role != "application" || c.Lifecycle != "daemon" ||
		c.Image.Ref != pin.Ref || c.Image.Digest != pin.Digest || c.Health.Kind != "http" || c.Health.Port == 0 ||
		len(c.Volumes) == 0 || c.HostNetwork || len(c.PublishedPorts) != 0 || c.DockerLifecycleOwner != nil ||
		len(c.PeerNetworks) != 0 || len(c.Devices) != 0 || c.DevicePassthrough != nil {
		return singleContainerWorkload{}, fail(ErrInvalidPlan, path, "expected one private, stateful HTTP application")
	}
	if err := validateDeclaredLANRights(id, c, path); err != nil {
		return singleContainerWorkload{}, err
	}
	w := singleContainerWorkload{
		kind: "PrivateServiceWorkloadBundle", name: app.Name, moduleID: id, unitID: app.Slug,
		workloadRef: app.Workload, alternativeRef: app.Slug, release: pin.Release,
		imageRef: pin.Ref, imageDigest: pin.Digest, port: c.Health.Port, component: c,
		dataBinding: app.Workload, requiredPrivilege: "user", ingressAuth: "forward-auth",
		serviceSchema: fmt.Sprintf("stackkit.private-service/v1|%s|%s|%s|%s", app.Workload, app.Slug, pin.Release, pin.Digest),
		cloudSite:     app.CloudSite,
	}
	if app.CloudSite {
		w.serviceSchema += "|cloud-site"
	}
	switch app.Slug {
	case "pihole":
		w.requiredPrivilege = "admin"
		w.secretRefs = []string{"owner-password"}
		if len(c.SecretEnvironment) != 0 || len(c.LANListeners) != 2 || !slices.Equal(c.SecretFiles, []selectedPaaSSecretFile{custodyFile("owner-password", "STACKKITS_DNS_PASSWORD_FILE")}) {
			return singleContainerWorkload{}, fail(ErrInvalidPlan, path, "DNS requires both opt-in listeners and the administrator custody file")
		}
	case "papra":
		w.secretRefs = []string{"session-key"}
		w.routeOriginEnv = "APP_BASE_URL"
		if !maps.Equal(c.SecretEnvironment, map[string]string{"AUTH_SECRET": "session-key"}) || len(c.SecretFiles) != 0 || len(c.LANListeners) != 0 {
			return singleContainerWorkload{}, fail(ErrInvalidPlan, path, "Papra admits only AUTH_SECRET custody and no LAN listener or secret file")
		}
	default:
		if len(c.SecretEnvironment) != 0 || len(c.SecretFiles) != 0 || len(c.LANListeners) != 0 {
			return singleContainerWorkload{}, fail(ErrInvalidPlan, path, "this application admits no LAN listener, secret environment or credential file")
		}
	}
	return w, nil
}

// RendererContract and Parse use the same frozen component as generation.
func (app PrivateService) RendererContract() (RendererContract, error) {
	w, err := app.recipe()
	if err != nil {
		return RendererContract{}, err
	}
	return w.contract(), nil
}

func (app PrivateService) Parse(data []byte) (SingleContainerWorkloadBundleDescriptor, error) {
	w, err := app.recipe()
	if err != nil {
		return SingleContainerWorkloadBundleDescriptor{}, err
	}
	return w.parse(data)
}

func init() {
	applicationSources = append(applicationSources, func() []Application {
		services := PrivateServices()
		applications := make([]Application, len(services))
		for index, service := range services {
			workload, err := service.recipe()
			if err != nil {
				// Without a contract the registry refuses the application.
				applications[index] = Application{
					Slug: service.Slug, Name: service.Name, WorkloadRef: service.Workload,
					parse: func([]byte) (WorkloadBundleDescriptor, error) { return WorkloadBundleDescriptor{}, err },
				}
				continue
			}
			applications[index] = singleContainerApplication(service.Name, workload)
		}
		return applications
	})
}
