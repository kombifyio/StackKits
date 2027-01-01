package architecturev2renderer

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
)

// OwnApplicationDescriptor adapts the closed user contract to the same graph
// the catalog supplies. Safety and naming admission live in the wire contract.
func OwnApplicationDescriptor(raw []byte) (ApplicationDeliveryBundleDescriptor, error) {
	var b ownapplication.Bundle
	if err := ownapplication.Decode(raw, &b); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	if err := b.Validate(); err != nil {
		return ApplicationDeliveryBundleDescriptor{}, err
	}
	if b.Application.IsProject() {
		return ownProjectDescriptor(b)
	}
	a, i := b.Application, b.Installation
	image := a.Image
	if b.ResolvedImage != "" {
		image = b.ResolvedImage
	}
	ref, d, _ := ownapplication.SplitImage(image)
	limits := a.Limits()
	c := ApplicationDeliveryComponentDescriptor{ID: "app", Role: "application", Lifecycle: "daemon", HealthFailure: "blocking", ImageID: b.ImageID, ImageRef: ref, ImageDigest: d, Egress: false, Environment: a.Environment, SecretEnvironment: map[string]string{}, HealthKind: "http", HealthPath: "/", HealthPort: a.HTTPPort, Resources: &ApplicationDeliveryResourcesDescriptor{MemoryLimit: fmt.Sprintf("%dm", limits.MemoryMiB), CPUs: limits.CPUs, PidsLimit: OwnApplicationPidsLimit}}
	for key := range a.SecretRefs {
		c.SecretEnvironment[key] = key
	}
	if a.Volume != nil {
		c.Volumes = []ApplicationDeliveryVolumeDescriptor{{ID: "data", Target: a.Volume.MountPath, Class: "persistent", Backup: true}}
	}
	var ports []ApplicationDeliveryOwnPublishedPort
	for _, p := range a.PublishedPorts {
		ports = append(ports, ApplicationDeliveryOwnPublishedPort{HostIP: p.HostIP, HostPort: p.HostPort, ContainerPort: p.ContainerPort, Protocol: p.Protocol})
	}
	return ApplicationDeliveryBundleDescriptor{OwnApplication: true, OwnApplicationFirewalled: a.Firewalled(), OwnApplicationOutbound: a.OutboundEnabled(), OwnApplicationPorts: ports, OwnApplicationEgressAllowlist: ownEgressTargets(a), WorkloadRef: a.WorkloadRef(), ModuleRef: ownapplication.ModuleRef, Release: image, EntryComponent: "app", SiteRef: i.SiteRef, NodeRef: i.NodeRef, InstanceRef: a.WorkloadRef() + "-" + i.NodeRef, SecretRefs: a.SecretRefs, Components: []ApplicationDeliveryComponentDescriptor{c}, Route: ownRouteDescriptor(a, i, a.RouteList()[0])}, nil
}

// ownProjectDescriptor adapts a project to the same delivery graph: one
// component per declared service, one route per web address, and every other
// service on the project's private network.
func ownProjectDescriptor(b ownapplication.Bundle) (ApplicationDeliveryBundleDescriptor, error) {
	a, i := b.Application, b.Installation
	routes := a.RouteList()
	entry := routes[0].Service
	components := make([]ApplicationDeliveryComponentDescriptor, 0, len(a.Services))
	secretRefs := map[string]string{}
	routed := false
	for _, s := range a.Services {
		image := s.Image
		if pinned := b.ResolvedImages[s.Name]; pinned != "" {
			image = pinned
		}
		ref, d, _ := ownapplication.SplitImage(image)
		limits := s.Limits()
		c := ApplicationDeliveryComponentDescriptor{ID: s.Name, Role: "application", Lifecycle: "daemon", HealthFailure: "blocking", ImageID: b.ImageIDs[s.Name], ImageRef: ref, ImageDigest: d, Egress: false, Command: s.Command, Entrypoint: s.Entrypoint, Environment: s.Environment, SecretEnvironment: map[string]string{}, HealthKind: "http", HealthPath: "/", Resources: &ApplicationDeliveryResourcesDescriptor{MemoryLimit: fmt.Sprintf("%dm", limits.MemoryMiB), CPUs: limits.CPUs, PidsLimit: OwnApplicationPidsLimit}, DependsOn: s.DependsOn, OwnConfigFiles: s.ConfigFiles}
		for key, secret := range s.SecretRefs {
			slot := ownapplication.SecretSlotKey(s.Name, key)
			c.SecretEnvironment[key] = slot
			secretRefs[slot] = secret
		}
		for _, volume := range s.VolumeList() {
			c.Volumes = append(c.Volumes, ApplicationDeliveryVolumeDescriptor{ID: volume.Name, Target: volume.MountPath, Class: "persistent", Backup: true})
		}
		if s.Name == entry {
			c.HealthPort, routed = routes[0].Port, true
		}
		components = append(components, c)
	}
	if !routed {
		return ApplicationDeliveryBundleDescriptor{}, errors.New("an own application project declares exactly one routed service")
	}
	var further []ApplicationDeliveryOwnRoute
	for _, route := range routes[1:] {
		further = append(further, ApplicationDeliveryOwnRoute{Component: route.Service, Route: ownRouteDescriptor(a, i, route)})
	}
	return ApplicationDeliveryBundleDescriptor{OwnApplication: true, OwnApplicationFirewalled: a.Firewalled(), OwnApplicationOutbound: a.OutboundEnabled(), OwnApplicationEgressAllowlist: ownEgressTargets(a), OwnApplicationProject: true, OwnApplicationRoutes: further, WorkloadRef: a.WorkloadRef(), ModuleRef: ownapplication.ModuleRef, Release: b.ProjectRelease(), EntryComponent: entry, SiteRef: i.SiteRef, NodeRef: i.NodeRef, InstanceRef: a.WorkloadRef() + "-" + i.NodeRef, SecretRefs: secretRefs, Components: components, Route: ownRouteDescriptor(a, i, routes[0])}, nil
}

// OwnApplicationPidsLimit bounds the processes of one own-application container.
const OwnApplicationPidsLimit = 256

// OwnApplicationCapabilities are what an own-application container keeps after
// ALL are dropped; each is part of Docker's own default set. Common images start
// as root, give their data directory to another user and drop to it. The next
// start finds that directory closed to root without DAC_OVERRIDE and FOWNER, and
// a supervisor cannot end the processes of its other users without KILL.
var OwnApplicationCapabilities = []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "KILL", "SETUID", "SETGID", "NET_BIND_SERVICE"}

// ownRouteDescriptor is the router contract of one web address. The first
// label of its hostname identifies it: own-<name> for the application itself.
func ownRouteDescriptor(a ownapplication.Application, i ownapplication.Installation, route ownapplication.Route) ApplicationDeliveryRouteDescriptor {
	auth := "none"
	if route.Protected() {
		auth = "forward-auth"
	}
	ref := route.Label()
	if !route.Protected() && a.APIVersion == ownapplication.APIVersionV5 {
		// Installation exposure covers the protected addresses beside it; this
		// one identifies nobody and gets no remote router (selectExposure keeps
		// a one-address application local as a whole).
		i.Exposure = accessgatetable.ExposureLocalOnly
	}
	return ApplicationDeliveryRouteDescriptor{CoreModuleRef: i.CoreModuleRef, ID: ref, ServiceRef: ref, ModuleRef: ownapplication.ModuleRef, Exposure: i.Exposure, Protocol: "https", UpstreamProtocol: "http", HealthGateRef: ref, BackendPoolRef: ref, Host: route.Hostname, Path: "/", Port: 443, TargetPort: route.Port, TLSRequired: true, TLSMode: "terminate", TLSMinVersion: "1.2", TLSProfileRef: i.TLSProfileRef, TLSIssuerRef: i.TLSIssuerRef, IngressAuth: auth, Embed: route.Protected() && ownRouteEmbeds(a, route)}
}

func ownEgressTargets(a ownapplication.Application) []ApplicationDeliveryOwnEgressTarget {
	var allowlist []ApplicationDeliveryOwnEgressTarget
	for _, t := range a.EgressAllowlist {
		allowlist = append(allowlist, ApplicationDeliveryOwnEgressTarget{Host: t.Host, Port: t.Port, Protocol: t.Protocol})
	}
	return allowlist
}

// OwnApplicationAccessRoutes are the Access Gate entries of every web address,
// the one on the application's own hostname first. They use the existing Hub's
// device-bound browser session on both listeners; no arbitrary image is trusted
// to authenticate. Without that sign-in nobody who opens the address is
// identified, so it answers on the home network only, whatever reach its bundle
// names.
func OwnApplicationAccessRoutes(b ownapplication.Bundle) []accessgatetable.Route {
	routes := []accessgatetable.Route{}
	for _, route := range b.Application.RouteList() {
		r := accessgatetable.Route{ID: route.Label(), Service: route.Label(), Host: route.Hostname, Path: "/", Exposure: b.Installation.Exposure, Privilege: accessgatetable.PrivilegeUser, Authentication: accessgatetable.AuthenticationNone, IngressAuth: accessgatetable.IngressNone}
		if route.Protected() {
			r.Authentication = accessgatetable.AuthenticationHumanDevice
			r.IngressAuth = accessgatetable.IngressNative
			r.Groups = []string{"owners", "admins", "household"}
			r.SignInExceptions = route.SignInExceptions
			r.FrameEmbed = ownRouteEmbeds(b.Application, route)
		} else {
			r.Exposure = accessgatetable.ExposureLocalOnly
		}
		routes = append(routes, r)
	}
	return routes
}

func OwnApplicationBackup(b ownapplication.Bundle) ([]localbackuppolicy.ApplicationVolume, []localbackuppolicy.ApplicationRuntime, error) {
	if err := b.Validate(); err != nil {
		return nil, nil, err
	}
	if b.Application.IsProject() {
		return ownProjectBackup(b)
	}
	if b.Application.Volume == nil {
		return nil, nil, nil
	}
	if b.ResolvedImage == "" {
		_, d, _ := ownapplication.SplitImage(b.Application.Image)
		if d == "" {
			return nil, nil, fmt.Errorf("backup membership requires node-resolved image custody")
		}
	}
	raw, _ := json.Marshal(b)
	d, err := OwnApplicationDescriptor(raw)
	if err != nil {
		return nil, nil, err
	}
	a, i := b.Application, b.Installation
	p := localbackuppolicy.StandaloneComposeProjectName(a.WorkloadRef(), i.NodeRef)
	v := localbackuppolicy.ApplicationVolume{WorkloadRef: a.WorkloadRef(), SiteRef: i.SiteRef, NodeRef: i.NodeRef, ComposeProject: p, ComponentRef: "app", VolumeRef: "data", LogicalName: "app-data", VolumeName: p + "_app-data", Target: a.Volume.MountPath, Class: "persistent", Backup: true, BackupDataClass: "user-content", DataClasses: []string{"sensitive"}, DataBindingRef: a.WorkloadRef() + "-data"}
	c := d.Components[0]
	r := localbackuppolicy.ApplicationRuntime{Firewalled: a.Firewalled(), OutboundInternet: a.OutboundEnabled(), RuntimeAdapterRef: "standalone-compose", WorkloadRef: a.WorkloadRef(), SiteRef: i.SiteRef, NodeRef: i.NodeRef, ComposeProject: p, Components: []localbackuppolicy.ApplicationRuntimeComponent{{ComponentRef: "app", Role: "application", Lifecycle: "daemon", ImageID: c.ImageID, ImageRef: c.ImageRef, ImageDigest: c.ImageDigest, DependsOn: []string{}}}}
	return []localbackuppolicy.ApplicationVolume{v}, []localbackuppolicy.ApplicationRuntime{r}, nil
}

// ownProjectBackup projects the declared volumes of every service of a project
// into the shared backup membership. The runtime records every service, so a
// restore knows the whole project it belongs to.
func ownProjectBackup(b ownapplication.Bundle) ([]localbackuppolicy.ApplicationVolume, []localbackuppolicy.ApplicationRuntime, error) {
	a, i := b.Application, b.Installation
	if !b.ImagesResolved() {
		return nil, nil, fmt.Errorf("backup membership requires node-resolved image custody")
	}
	raw, _ := json.Marshal(b)
	d, err := OwnApplicationDescriptor(raw)
	if err != nil {
		return nil, nil, err
	}
	p := localbackuppolicy.StandaloneComposeProjectName(a.WorkloadRef(), i.NodeRef)
	volumes := []localbackuppolicy.ApplicationVolume{}
	for _, s := range a.Services {
		for _, volume := range s.VolumeList() {
			volumes = append(volumes, localbackuppolicy.ApplicationVolume{WorkloadRef: a.WorkloadRef(), SiteRef: i.SiteRef, NodeRef: i.NodeRef, ComposeProject: p, ComponentRef: s.Name, VolumeRef: volume.Name, LogicalName: localbackuppolicy.StandaloneComposeLogicalVolumeName(s.Name, volume.Name), VolumeName: localbackuppolicy.StandaloneComposeVolumeName(a.WorkloadRef(), i.NodeRef, s.Name, volume.Name), Target: volume.MountPath, Class: "persistent", Backup: true, BackupDataClass: "user-content", DataClasses: []string{"sensitive"}, DataBindingRef: a.WorkloadRef() + "-" + s.Name + "-" + volume.Name})
		}
	}
	components := make([]localbackuppolicy.ApplicationRuntimeComponent, 0, len(d.Components))
	for _, c := range d.Components {
		components = append(components, localbackuppolicy.ApplicationRuntimeComponent{ComponentRef: c.ID, Role: c.Role, Lifecycle: c.Lifecycle, ImageID: c.ImageID, ImageRef: c.ImageRef, ImageDigest: c.ImageDigest, DependsOn: c.DependsOn})
	}
	r := localbackuppolicy.ApplicationRuntime{Firewalled: a.Firewalled(), OutboundInternet: a.OutboundEnabled(), RuntimeAdapterRef: "standalone-compose", WorkloadRef: a.WorkloadRef(), SiteRef: i.SiteRef, NodeRef: i.NodeRef, ComposeProject: p, Components: components}
	if len(volumes) == 0 {
		return nil, []localbackuppolicy.ApplicationRuntime{r}, nil
	}
	return volumes, []localbackuppolicy.ApplicationRuntime{r}, nil
}
