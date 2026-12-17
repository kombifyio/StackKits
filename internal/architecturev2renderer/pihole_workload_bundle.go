package architecturev2renderer

import (
	"strconv"
)

// PiholeWorkloadBundleDescriptor is the credential-free installed intent of the
// Pi-hole alternative: the opaque owner-password custody ref, the pinned
// release and the DNS/web facts the applied bundle renders. Setup observes the
// running application against exactly these values and never rewrites them.
type PiholeWorkloadBundleDescriptor struct {
	OwnerPasswordRef string
	WorkloadRef      string
	ModuleRef        string
	Release          string
	SiteRef          string
	NodeRef          string
	InstanceRef      string
	// DNSPort is the resolver port the plan renders (FTLCONF_dns_port).
	DNSPort int
	// WebPort is the webserver port string the plan renders
	// (FTLCONF_webserver_port).
	WebPort string
	// LANListeners are the owner-enabled DNS listeners of this render; empty
	// means DNS stays inside the application network.
	LANListeners []ApplicationDeliveryLANListener
}

// ParsePiholeWorkloadBundle reads one rendered Pi-hole workload bundle through
// the closed private-service recipe and then exposes only the facts a
// read-only setup observation needs.
func ParsePiholeWorkloadBundle(data []byte) (PiholeWorkloadBundleDescriptor, error) {
	const path = "piholeWorkloadBundle"
	app, ok := PrivateServiceBySlug("pihole")
	if !ok {
		return PiholeWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path, "Pi-hole is not registered")
	}
	identity, err := app.Parse(data)
	if err != nil {
		return PiholeWorkloadBundleDescriptor{}, err
	}
	var bundle selectedPaaSWorkloadBundle
	if err := decodeStrict(data, &bundle); err != nil {
		return PiholeWorkloadBundleDescriptor{}, wrap(ErrInvalidPlan, path, "decode closed Pi-hole workload bundle", err)
	}
	if len(bundle.SecretRefs) != 1 || !validSecretReference(bundle.SecretRefs["owner-password"]) {
		return PiholeWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".secretRefs", "Pi-hole requires only the opaque owner password reference")
	}
	if len(bundle.Components) != 1 {
		return PiholeWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".components", "Pi-hole requires exactly one application component")
	}
	component := bundle.Components[0]
	listeners, _, err := parseLANRights(component, app.ModuleID(), path+".components[0]")
	if err != nil {
		return PiholeWorkloadBundleDescriptor{}, err
	}
	dnsPort, err := strconv.Atoi(component.Environment["FTLCONF_dns_port"])
	if err != nil || dnsPort <= 0 || dnsPort > 65535 {
		return PiholeWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".components[0].environment", "Pi-hole requires an explicit resolver port")
	}
	webPort := component.Environment["FTLCONF_webserver_port"]
	if webPort == "" {
		return PiholeWorkloadBundleDescriptor{}, fail(ErrInvalidPlan, path+".components[0].environment", "Pi-hole requires an explicit webserver port")
	}
	return PiholeWorkloadBundleDescriptor{
		OwnerPasswordRef: bundle.SecretRefs["owner-password"],
		WorkloadRef:      identity.WorkloadRef, ModuleRef: identity.ModuleRef, Release: identity.Release,
		SiteRef: identity.SiteRef, NodeRef: identity.NodeRef, InstanceRef: identity.InstanceRef,
		DNSPort: dnsPort, WebPort: webPort, LANListeners: listeners,
	}, nil
}
