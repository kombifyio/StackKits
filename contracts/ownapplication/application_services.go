package ownapplication

import (
	"slices"
	"sort"
	"strings"
)

// egressVersion reports the versions that carry outboundInternet and
// egressAllowlist.
func egressVersion(version string) bool {
	return version == APIVersionV2 || version == APIVersionV4 || version == APIVersionV5
}

func (a Application) OutboundEnabled() bool {
	return egressVersion(a.APIVersion) && a.OutboundInternet != nil && *a.OutboundInternet
}

// Firewalled reports whether the application runs on its managed host
// firewall bridge instead of an internal-only network: it has outbound
// Internet, published host ports, explicit egress allowlist targets, or any
// combination of them. Docker publishes no port of a container attached only
// to an internal network, so published ports or allowlist-only egress use the
// same bridge with default-deny rules.
func (a Application) Firewalled() bool {
	return a.OutboundEnabled() || len(a.PublishedPorts) != 0 || len(a.EgressAllowlist) != 0
}

// IsAdopted reports whether StackKits rebuilt the application from an
// observed container it did not install.
func (a Application) IsAdopted() bool { return a.APIVersion == APIVersionV4 }

// Protected reports whether the Homelab sign-in protects any address of the
// application. Every version before v5 has exactly one.
func (a Application) Protected() bool {
	if a.APIVersion == APIVersionV5 {
		return slices.ContainsFunc(a.Routes, Route.Protected)
	}
	return a.SignIn == nil || *a.SignIn
}
func (a Application) WorkloadRef() string { return "own-" + a.Name }
func (a Application) Limits() Resources {
	r := a.Resources
	if r.MemoryMiB == 0 {
		r.MemoryMiB = 512
	}
	if r.CPUs == 0 {
		r.CPUs = 1
	}
	return r
}
func ValidName(name string) bool { return len(name) >= 1 && len(name) <= 40 && label.MatchString(name) }

// ValidServiceName reports whether name is a Compose service identity this
// contract admits: a lowercase DNS label of at most 40 characters.
func ValidServiceName(name string) bool {
	return len(name) >= 1 && len(name) <= 40 && label.MatchString(name)
}

// IsProject reports whether the application declares a Compose project rather
// than a single container.
func (a Application) IsProject() bool {
	return a.APIVersion == APIVersionV3 || a.APIVersion == APIVersionV5
}

// Service returns the declared project service with the given name.
func (a Application) Service(name string) (Service, bool) {
	for _, s := range a.Services {
		if s.Name == name {
			return s, true
		}
	}
	return Service{}, false
}

// RoutedService returns the project service that serves the application's own
// hostname. A project always declares exactly one.
func (a Application) RoutedService() (Service, bool) {
	for _, r := range a.Routes {
		if r.Hostname == a.Hostname {
			return a.Service(r.Service)
		}
	}
	for _, s := range a.Services {
		if s.HTTPPort != 0 {
			return s, true
		}
	}
	return Service{}, false
}

// HasVolume reports whether any declared container keeps a named volume.
func (a Application) HasVolume() bool {
	if a.Volume != nil {
		return true
	}
	for _, s := range a.Services {
		if len(s.VolumeList()) != 0 {
			return true
		}
	}
	return false
}

// SecretSlotKey is the flat input slot of one project secret. It keeps the
// private secrets file a flat object while the custody reference stays
// namespaced by the service that holds the variable.
func SecretSlotKey(service, key string) string { return service + "." + key }

// SecretSlots maps every declared secret to the flat input slot that carries
// its private material and to the custody reference that holds it.
func (a Application) SecretSlots() map[string]string {
	slots := map[string]string{}
	if a.IsProject() {
		for _, s := range a.Services {
			for key, ref := range s.SecretRefs {
				slots[SecretSlotKey(s.Name, key)] = ref
			}
		}
		return slots
	}
	for key, ref := range a.SecretRefs {
		slots[key] = ref
	}
	return slots
}

// SecretRefList returns every custody reference of the application in a
// stable order: its secret variables, then the generated values behind them.
func (a Application) SecretRefList() []string {
	slots := a.SecretSlots()
	keys := make([]string, 0, len(slots))
	for slot := range slots {
		keys = append(keys, slot)
	}
	sort.Strings(keys)
	refs := make([]string, 0, len(keys))
	seen := map[string]bool{}
	for _, slot := range keys {
		ref := slots[slot]
		if seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	for _, g := range a.GeneratedSecrets {
		refs = append(refs, a.GeneratedSecretRef(g.Name))
	}
	return refs
}

// ExpectedSecretRef returns the custody reference a declared secret slot must
// carry. It returns the empty string for a slot the application does not
// declare, so a caller can refuse foreign custody.
func (a Application) ExpectedSecretRef(slot string) string {
	ref, ok := a.SecretSlots()[slot]
	if !ok {
		return ""
	}
	if a.IsProject() {
		service, key, found := strings.Cut(slot, ".")
		if !found || ref != "secret://"+a.WorkloadRef()+"/"+service+"/"+key {
			return ""
		}
		return ref
	}
	if ref != "secret://"+a.WorkloadRef()+"/"+slot {
		return ""
	}
	return ref
}

// ServiceLimits returns the admitted limits of one project service.
func (s Service) Limits() Resources {
	r := s.Resources
	if r.MemoryMiB == 0 {
		r.MemoryMiB = 512
	}
	if r.CPUs == 0 {
		r.CPUs = 1
	}
	return r
}
