package ownapplication

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

var label = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
var dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var variable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var repository = regexp.MustCompile(`^[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]{1,5})?/[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$`)
var tag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
var digest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
var secretRef = regexp.MustCompile(`^secret://[a-zA-Z0-9][a-zA-Z0-9/_-]{0,199}$`)

func (a Application) Validate() error {
	if a.APIVersion != APIVersion && a.APIVersion != APIVersionV2 && a.APIVersion != APIVersionV3 && a.APIVersion != APIVersionV4 && a.APIVersion != APIVersionV5 {
		return fmt.Errorf("unsupported own application apiVersion: %s", a.APIVersion)
	}
	if a.APIVersion != APIVersionV5 {
		if err := a.refuseV5Fields(); err != nil {
			return err
		}
	}
	if a.APIVersion == APIVersion && a.OutboundInternet != nil {
		return errors.New("outboundInternet requires homelab.own-application/v2; v1 always has no outbound Internet")
	}
	if err := a.validateAdoption(); err != nil {
		return err
	}
	if err := a.validateEgressAllowlist(); err != nil {
		return err
	}
	if !ValidName(a.Name) || strings.HasPrefix(a.Name, "kombify") || strings.HasPrefix(a.Name, "stackkit") {
		return errors.New("name must be 1..40 lowercase DNS characters and must not start with kombify or stackkit")
	}
	if a.APIVersion == APIVersionV3 {
		if err := a.validateProject(); err != nil {
			return err
		}
	} else if a.APIVersion != APIVersionV5 {
		if len(a.Services) != 0 {
			return errors.New("services belong to homelab.own-application/v3 and v5 only")
		}
		if a.LocalBuild != nil {
			if err := a.validateLocalBuild(); err != nil {
				return err
			}
		} else if _, _, err := SplitImage(a.Image); err != nil {
			return err
		}
		if a.HTTPPort < 1 || a.HTTPPort > 65535 {
			return errors.New("httpPort must be 1..65535")
		}
	}
	host := strings.Split(a.Hostname, ".")
	if len(host) < 2 || len(a.Hostname) > 253 || host[0] != a.WorkloadRef() {
		return errors.New("hostname must be own-<name>.<installation-domain>")
	}
	for _, part := range host {
		if len(part) > 63 || !dnsLabel.MatchString(part) {
			return errors.New("hostname must use lowercase DNS labels")
		}
	}
	if a.APIVersion == APIVersionV3 {
		return nil
	}
	if a.APIVersion == APIVersionV5 {
		// Its routes extend the hostname admitted above.
		return a.validateV5()
	}
	if len(a.Environment) > 64 || len(a.SecretRefs) > 64 {
		return errors.New("at most 64 environment variables and 64 secret references are allowed")
	}
	for key, value := range a.Environment {
		if !variable.MatchString(key) || len(key) > 128 || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
			return errors.New("environment names or values are invalid or unbounded")
		}
		if _, exists := a.SecretRefs[key]; exists {
			return fmt.Errorf("environment %s also names a secret", key)
		}
	}
	for key, ref := range a.SecretRefs {
		if !variable.MatchString(key) || len(key) > 128 || !secretRef.MatchString(ref) || ref != "secret://"+a.WorkloadRef()+"/"+key {
			return errors.New("secrets must map each variable to secret://own-<name>/<same-variable>; foreign custody is forbidden")
		}
	}
	if a.Volume != nil {
		if err := validateVolumePath(a.Volume.MountPath); err != nil {
			return err
		}
	}
	r := a.Limits()
	if r.MemoryMiB < 64 || r.MemoryMiB > 8192 || r.CPUs < 0.1 || r.CPUs > 4 {
		return errors.New("resources must be 64..8192 MiB and 0.1..4 CPUs; defaults are 512 MiB and 1 CPU")
	}
	return nil
}

// validateProject admits a Compose project: a closed set of containers that
// share the project's private network, exactly one of which serves the routed
// host. The same refusals as for one container apply to every service.
func (a Application) validateProject() error { return validateServices(a, false) }

// validateServices holds the rules v3 and v5 share. A v5 project names its
// web addresses in routes, so it counts no routed service here.
func validateServices(a Application, routes bool) error {
	version := a.APIVersion
	if a.Image != "" || a.HTTPPort != 0 {
		return errors.New(version + " declares its containers in services; image and httpPort belong to v1 and v2")
	}
	if len(a.Environment) != 0 || len(a.SecretRefs) != 0 || a.Volume != nil {
		return errors.New(version + " declares environment, secrets and volumes per service")
	}
	if a.Resources != (Resources{}) {
		return errors.New(version + " declares resources per service")
	}
	if len(a.Services) == 0 || len(a.Services) > 8 {
		return errors.New("an own application project declares 1..8 services")
	}
	names := map[string]bool{}
	routed := 0
	for _, s := range a.Services {
		if !ValidServiceName(s.Name) {
			return errors.New("service name must be 1..40 lowercase DNS characters")
		}
		if names[s.Name] {
			return fmt.Errorf("service %s is declared twice", s.Name)
		}
		names[s.Name] = true
		if _, _, err := SplitImage(s.Image); err != nil {
			return err
		}
		if s.SourceImage != "" && (s.SourceImage != strings.TrimSpace(s.SourceImage) || len(s.SourceImage) > 512 || strings.ContainsAny(s.SourceImage, "\x00\r\n")) {
			return fmt.Errorf("service %s sourceImage must be a bounded single-line image reference", s.Name)
		}
		if s.HTTPPort < 0 || s.HTTPPort > 65535 {
			return errors.New("httpPort must be 1..65535 when declared")
		}
		if s.HTTPPort != 0 {
			routed++
		}
		if len(s.Environment) > 64 || len(s.SecretRefs) > 64 {
			return fmt.Errorf("service %s declares at most 64 environment variables and 64 secret references", s.Name)
		}
		for key, value := range s.Environment {
			if !variable.MatchString(key) || len(key) > 128 || len(value) > 4096 || strings.ContainsAny(value, "\x00\r\n") {
				return fmt.Errorf("service %s has an invalid or unbounded environment entry", s.Name)
			}
			if _, exists := s.SecretRefs[key]; exists {
				return fmt.Errorf("service %s names %s as both an environment variable and a secret", s.Name, key)
			}
		}
		for key, ref := range s.SecretRefs {
			if !variable.MatchString(key) || len(key) > 128 || !secretRef.MatchString(ref) || ref != "secret://"+a.WorkloadRef()+"/"+s.Name+"/"+key {
				return fmt.Errorf("service %s must map each secret to secret://own-<name>/<service>/<same-variable>; foreign custody is forbidden", s.Name)
			}
		}
		if s.Volume != nil {
			if err := validateVolumePath(s.Volume.MountPath); err != nil {
				return fmt.Errorf("service %s: %w", s.Name, err)
			}
		}
		r := s.Limits()
		if r.MemoryMiB < 64 || r.MemoryMiB > 8192 || r.CPUs < 0.1 || r.CPUs > 4 {
			return fmt.Errorf("service %s resources must be 64..8192 MiB and 0.1..4 CPUs; defaults are 512 MiB and 1 CPU", s.Name)
		}
	}
	if !routes && routed != 1 {
		return errors.New("exactly one service must declare httpPort; it is the routed service of the project")
	}
	for _, s := range a.Services {
		for _, dependency := range s.DependsOn {
			if dependency == s.Name {
				return fmt.Errorf("service %s depends on itself", s.Name)
			}
			if !names[dependency] {
				return fmt.Errorf("service %s depends on unknown service %s", s.Name, dependency)
			}
		}
	}
	return validateProjectOrder(a.Services)
}

// validateVolumePath admits the container mount path of a named volume. It
// refuses host paths, system paths and the Docker socket.
func validateVolumePath(p string) error {
	if len(p) > 200 || !strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, ":\\$\x00\r\n") {
		return errors.New("volume mountPath must be a clean absolute container path")
	}
	for _, forbidden := range []string{"/", "/var", "/run", "/var/run", "/proc", "/sys", "/dev", "/etc"} {
		if p == forbidden || (forbidden != "/" && forbidden != "/var" && strings.HasPrefix(p, forbidden+"/")) {
			return errors.New("volume mountPath must not cover a system path or Docker socket")
		}
	}
	return nil
}

// validateProjectOrder refuses a dependency cycle before Compose sees it.
func validateProjectOrder(services []Service) error {
	const (
		visiting = 1
		visited  = 2
	)
	state := map[string]int{}
	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case visiting:
			return fmt.Errorf("service %s takes part in a dependency cycle", name)
		case visited:
			return nil
		}
		state[name] = visiting
		for _, s := range services {
			if s.Name != name {
				continue
			}
			for _, dependency := range s.DependsOn {
				if err := visit(dependency); err != nil {
					return err
				}
			}
		}
		state[name] = visited
		return nil
	}
	for _, s := range services {
		if err := visit(s.Name); err != nil {
			return err
		}
	}
	return nil
}
