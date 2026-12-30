package ownapplication

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// APIVersionV5 is the superset of v2 and v3 for applications a person already
// knows: one or several services, each with its own start command, several
// named volumes and small configuration files, several web addresses, paths an
// application signs in itself, and the reviewed outbound Internet of v2 for
// the whole project. Everything it adds is refused in v1 to v4.
const APIVersionV5 = "homelab.own-application/v5"

// Bounds of homelab.own-application/v5. MaxEncodedV5 keeps the canonical JSON
// of a document, together with its installation and image custody, below the
// 64 KiB bound of Decode, however its text escapes.
const (
	MaxRoutes            = 8
	MaxSignInExceptions  = 32
	MaxServiceVolumes    = 8
	MaxProjectVolumes    = 32
	MaxServiceFiles      = 8
	MaxConfigFileBytes   = 16 << 10
	MaxConfigFilesBytes  = 32 << 10
	MaxCommandArguments  = 64
	MaxCommandBytes      = 16 << 10
	MaxEncodedV5         = 48 << 10
	maxExceptionLength   = 120
	maxContainerPathSize = 200
)

// Route is one web address of a homelab.own-application/v5 application. It
// names the service and container port behind it, and its hostname:
// own-<name>.<domain> for exactly one route, own-<name>-<suffix>.<domain> for
// every other. The Homelab sign-in protects each route unless signIn is false.
type Route struct {
	Service  string `json:"service"`
	Port     int    `json:"port"`
	Hostname string `json:"hostname"`
	SignIn   *bool  `json:"signIn,omitempty"`
	// SignInExceptions are path prefixes of this address the application signs
	// people in to itself, for its phone apps and webhooks. The home network
	// reaches them without the Homelab sign-in; away from home that sign-in
	// stays required. A prefix covers itself and everything below it.
	SignInExceptions []string `json:"signInExceptions,omitempty"`
}

// Protected reports whether the Homelab sign-in protects the route.
func (r Route) Protected() bool { return r.SignIn == nil || *r.SignIn }

// Label is the first DNS label of the route's hostname and its identity in
// the router and the Access Gate: own-<name> or own-<name>-<suffix>.
func (r Route) Label() string {
	label, _, _ := strings.Cut(r.Hostname, ".")
	return label
}

// NamedVolume is one storage location of a v5 service: a Docker volume
// StackKits owns, backs up and removes, never a host path.
type NamedVolume struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
}

// ConfigFile is one small text file a v5 service reads at an exact path. It is
// part of the reviewed document, so it never contains a secret: it refers to
// one of its service's secretRefs as {{secret:<VARIABLE>}}, and the node
// inserts the value from its own custody when it writes the file.
type ConfigFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

var configSecret = regexp.MustCompile(`\{\{secret:([A-Za-z_][A-Za-z0-9_]{0,127})\}\}`)
var privateKeyBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`)

// SecretKeys lists the secret variables the file refers to, each once.
func (f ConfigFile) SecretKeys() []string {
	keys := []string{}
	for _, match := range configSecret.FindAllStringSubmatch(f.Content, -1) {
		if !slices.Contains(keys, match[1]) {
			keys = append(keys, match[1])
		}
	}
	return keys
}

// Render inserts the value of every secret the file refers to.
func (f ConfigFile) Render(value func(variable string) (string, error)) (string, error) {
	var failed error
	rendered := configSecret.ReplaceAllStringFunc(f.Content, func(reference string) string {
		resolved, err := value(configSecret.FindStringSubmatch(reference)[1])
		if err != nil && failed == nil {
			failed = err
		}
		return resolved
	})
	if failed != nil {
		return "", failed
	}
	return rendered, nil
}

// v5ApplicationFields and v5ServiceFields exist in v5 only; the others are the
// one-container and single-route fields v5 replaces.
var (
	v5ApplicationFields     = []string{"routes", "generatedSecrets"}
	v5ServiceFields         = []string{"command", "entrypoint", "volumes", "configFiles", "secretValues"}
	replacedApplicationInV5 = []string{"image", "httpPort", "signIn", "environment", "secretRefs", "volume", "adoptedFrom", "publishedPorts", "localBuild"}
	replacedServiceInV5     = []string{"httpPort", "volume"}
)

// closeV5Fields keeps every version's wire shape closed. A field another
// version owns is refused by its presence, whatever its value.
func closeV5Fields(version string, fields map[string]json.RawMessage) error {
	isNull := func(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }
	for _, field := range v5ApplicationFields {
		if raw, present := fields[field]; present && (version != APIVersionV5 || isNull(raw)) {
			return fmt.Errorf("%s is a field of homelab.own-application/v5 only", field)
		}
	}
	if version == APIVersionV5 {
		for _, field := range replacedApplicationInV5 {
			if _, present := fields[field]; present {
				return fmt.Errorf("%s is not a field of homelab.own-application/v5: it declares containers in services and web addresses in routes", field)
			}
		}
	}
	raw, present := fields["services"]
	if !present || isNull(raw) {
		return nil
	}
	var services []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &services); err != nil {
		return err
	}
	for _, service := range services {
		for _, field := range v5ServiceFields {
			if raw, present := service[field]; present && (version != APIVersionV5 || isNull(raw)) {
				return fmt.Errorf("service field %s belongs to homelab.own-application/v5 only", field)
			}
		}
		if version != APIVersionV5 {
			continue
		}
		for _, field := range replacedServiceInV5 {
			if _, present := service[field]; present {
				return fmt.Errorf("service field %s is not part of homelab.own-application/v5: use volumes and routes", field)
			}
		}
	}
	return nil
}

// refuseV5Fields refuses the additions of v5 in a v1 to v4 value that never
// passed through JSON.
func (a Application) refuseV5Fields() error {
	if len(a.Routes) != 0 || a.GeneratedSecrets != nil {
		return errors.New("routes and generatedSecrets belong to homelab.own-application/v5 only")
	}
	for _, s := range a.Services {
		if s.Command != nil || s.Entrypoint != nil || s.Volumes != nil || s.ConfigFiles != nil || s.SecretValues != nil {
			return errors.New("command, entrypoint, volumes, configFiles and secretValues belong to homelab.own-application/v5 only")
		}
	}
	return nil
}

// validateV5 admits what v5 adds to the shared service rules.
func (a Application) validateV5() error {
	if a.SignIn != nil || a.LocalBuild != nil {
		return errors.New("homelab.own-application/v5 declares signIn per route and runs registry images only")
	}
	if err := validateServices(a, true); err != nil {
		return err
	}
	volumes, fileBytes := map[string]string{}, 0
	for _, s := range a.Services {
		if s.HTTPPort != 0 || s.Volume != nil {
			return fmt.Errorf("service %s: homelab.own-application/v5 uses routes and volumes instead of httpPort and volume", s.Name)
		}
		for field, arguments := range map[string][]string{"command": s.Command, "entrypoint": s.Entrypoint} {
			if err := validateArguments(arguments); err != nil {
				return fmt.Errorf("service %s %s: %w", s.Name, field, err)
			}
		}
		if err := s.validateVolumes(volumes); err != nil {
			return fmt.Errorf("service %s: %w", s.Name, err)
		}
		bytes, err := s.validateConfigFiles()
		if err != nil {
			return fmt.Errorf("service %s: %w", s.Name, err)
		}
		fileBytes += bytes
	}
	if len(volumes) > MaxProjectVolumes {
		return fmt.Errorf("an own application declares at most %d volumes", MaxProjectVolumes)
	}
	if fileBytes > MaxConfigFilesBytes {
		return fmt.Errorf("the configuration files of an own application hold at most %d bytes together", MaxConfigFilesBytes)
	}
	if err := a.validateGeneratedSecrets(); err != nil {
		return err
	}
	if err := a.validateRoutes(); err != nil {
		return err
	}
	encoded, err := json.Marshal(a)
	if err != nil || len(encoded) > MaxEncodedV5 {
		return fmt.Errorf("the encoded own application document must stay below %d bytes", MaxEncodedV5)
	}
	return nil
}

// validateArguments admits an argument array. Every entry reaches the program
// as it is: nothing splits, expands or interprets it before the container.
func validateArguments(arguments []string) error {
	if arguments == nil {
		return nil
	}
	if len(arguments) == 0 || len(arguments) > MaxCommandArguments || arguments[0] == "" {
		return fmt.Errorf("must be an array of 1..%d arguments that starts with a program or first argument", MaxCommandArguments)
	}
	total := 0
	for _, argument := range arguments {
		total += len(argument)
		if !plainText(argument) {
			return errors.New("arguments must be plain text")
		}
		if strings.Contains(argument, "{{secret:") || strings.Contains(argument, "{{generated:") {
			return errors.New("an argument is visible to every process and never carries a secret; read the variable of secretRefs instead")
		}
	}
	if total > MaxCommandBytes {
		return fmt.Errorf("arguments hold at most %d bytes together", MaxCommandBytes)
	}
	return nil
}

// plainText reports valid UTF-8 without control characters other than line
// breaks and tabs.
func plainText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool {
		return r != '\n' && r != '\t' && r != '\r' && (r < 0x20 || r >= 0x7f && r < 0xa0)
	})
}

// validateVolumes admits the named volumes of one service. seen carries the
// Compose volume identities of the whole project, <service>-<volume>, so two
// services can never address the same storage by accident.
func (s Service) validateVolumes(seen map[string]string) error {
	if s.Volumes != nil && len(s.Volumes) == 0 || len(s.Volumes) > MaxServiceVolumes {
		return fmt.Errorf("volumes lists 1..%d named volumes when present", MaxServiceVolumes)
	}
	mounts := map[string]bool{}
	for _, volume := range s.Volumes {
		if !ValidServiceName(volume.Name) {
			return errors.New("volume name must be 1..40 lowercase DNS characters; host paths are forbidden")
		}
		if err := validateVolumePath(volume.MountPath); err != nil {
			return err
		}
		if mounts[volume.MountPath] {
			return fmt.Errorf("two volumes share the mountPath %s", volume.MountPath)
		}
		mounts[volume.MountPath] = true
		identity := s.Name + "-" + volume.Name
		if owner, taken := seen[identity]; taken {
			return fmt.Errorf("volume %s of service %s has the same storage name as a volume of service %s", volume.Name, s.Name, owner)
		}
		seen[identity] = s.Name
	}
	return nil
}

func (s Service) validateConfigFiles() (int, error) {
	if s.ConfigFiles != nil && len(s.ConfigFiles) == 0 || len(s.ConfigFiles) > MaxServiceFiles {
		return 0, fmt.Errorf("configFiles lists 1..%d files when present", MaxServiceFiles)
	}
	total := 0
	for index, file := range s.ConfigFiles {
		if err := validateConfigPath(file.Path); err != nil {
			return 0, err
		}
		for _, other := range s.ConfigFiles[:index] {
			if other.Path == file.Path || strings.HasPrefix(other.Path, file.Path+"/") || strings.HasPrefix(file.Path, other.Path+"/") {
				return 0, fmt.Errorf("configuration file %s collides with another file", file.Path)
			}
		}
		// A file inside a volume is fine; a volume at or below a file is not.
		for _, volume := range s.Volumes {
			if volume.MountPath == file.Path || strings.HasPrefix(volume.MountPath, file.Path+"/") {
				return 0, fmt.Errorf("configuration file %s collides with a volume", file.Path)
			}
		}
		if file.Content == "" || len(file.Content) > MaxConfigFileBytes {
			return 0, fmt.Errorf("configuration file %s must hold 1..%d bytes", file.Path, MaxConfigFileBytes)
		}
		if !plainText(file.Content) {
			return 0, fmt.Errorf("configuration file %s must be plain text", file.Path)
		}
		if privateKeyBlock.MatchString(file.Content) {
			return 0, fmt.Errorf("configuration file %s contains a private key; secrets belong to secretRefs", file.Path)
		}
		if strings.Contains(configSecret.ReplaceAllString(file.Content, ""), "{{secret") {
			return 0, fmt.Errorf("configuration file %s has a malformed secret reference; write {{secret:<VARIABLE>}}", file.Path)
		}
		for _, key := range file.SecretKeys() {
			if _, declared := s.SecretRefs[key]; !declared {
				return 0, fmt.Errorf("configuration file %s refers to secret %s, which secretRefs does not declare", file.Path, key)
			}
		}
		total += len(file.Content)
	}
	return total, nil
}

// systemConfigFiles are the files directly below /etc that Docker or the C
// library own inside a container.
var systemConfigFiles = []string{"hosts", "hostname", "resolv.conf", "mtab", "passwd", "shadow", "group", "gshadow", "sudoers", "nsswitch.conf", "ld.so.preload", "ld.so.conf", "ld.so.cache"}

// validateConfigPath admits the exact container path of a configuration file.
// Unlike a volume it may live below /etc, where most programs read theirs.
func validateConfigPath(p string) error {
	if len(p) > maxContainerPathSize || !strings.HasPrefix(p, "/") || p == "/" || path.Clean(p) != p || strings.ContainsAny(p, ":\\$") || !plainText(p) || strings.ContainsAny(p, "\r\n\t") {
		return errors.New("configuration file path must be a clean absolute container path")
	}
	for _, forbidden := range []string{"/run", "/var/run", "/proc", "/sys", "/dev"} {
		if p == forbidden || strings.HasPrefix(p, forbidden+"/") {
			return errors.New("configuration file path must not cover a system path or Docker socket")
		}
	}
	if p == "/etc" || p == "/var" || path.Dir(p) == "/etc" && slices.Contains(systemConfigFiles, path.Base(p)) {
		return errors.New("configuration file path must not replace a system file")
	}
	return nil
}

// validateRoutes admits the web addresses: one on the application's hostname
// and every other on a hostname of the same application and domain.
func (a Application) validateRoutes() error {
	if len(a.Routes) == 0 || len(a.Routes) > MaxRoutes {
		return fmt.Errorf("homelab.own-application/v5 declares 1..%d routes", MaxRoutes)
	}
	_, domain, _ := strings.Cut(a.Hostname, ".")
	seen := map[string]bool{}
	for _, r := range a.Routes {
		if err := validateRouteHostname(r.Hostname, a.WorkloadRef(), domain); err != nil {
			return err
		}
		if _, ok := a.Service(r.Service); !ok {
			return fmt.Errorf("route %s names a service the application does not declare", r.Label())
		}
		if r.Port < 1 || r.Port > 65535 {
			return fmt.Errorf("route %s port must be 1..65535", r.Label())
		}
		if seen[r.Hostname] {
			return fmt.Errorf("two routes share the hostname %s", r.Hostname)
		}
		seen[r.Hostname] = true
		if r.SignInExceptions != nil && !r.Protected() {
			return errors.New("signInExceptions need the Homelab sign-in; a route with signIn false has nothing to except")
		}
		if err := ValidateSignInExceptions(r.SignInExceptions); err != nil {
			return fmt.Errorf("route %s: %w", r.Label(), err)
		}
	}
	if !seen[a.Hostname] {
		return errors.New("exactly one route serves the application's own hostname")
	}
	return nil
}

func validateRouteHostname(hostname, workload, domain string) error {
	first, rest, _ := strings.Cut(hostname, ".")
	suffix, ok := strings.CutPrefix(first, workload)
	if rest != domain || len(first) > 63 || len(hostname) > 253 || !ok {
		return errors.New("route hostname must be own-<name>.<installation-domain> or own-<name>-<suffix>.<installation-domain>")
	}
	if suffix == "" {
		return nil
	}
	suffix, ok = strings.CutPrefix(suffix, "-")
	if !ok || !label.MatchString(suffix) {
		return errors.New("route hostname suffix must be lowercase DNS characters and start with a letter")
	}
	// The router names of an address end in -gate and -remote.
	if last := suffix[strings.LastIndex(suffix, "-")+1:]; last == "gate" || last == "remote" {
		return errors.New("route hostname suffix must not end in gate or remote")
	}
	return nil
}

// reservedPathPrefixes belong to the Access Gate on every host.
var reservedPathPrefixes = []string{"/.well-known/stackkit", "/stackkit-app"}

// ValidateSignInExceptions admits path prefixes in the one spelling the Access
// Gate compares: absolute, without a closing slash, encoding, dot segments or
// repeated slashes, never the whole address and never a path of the gate.
func ValidateSignInExceptions(prefixes []string) error {
	if prefixes == nil {
		return nil
	}
	if len(prefixes) == 0 || len(prefixes) > MaxSignInExceptions {
		return fmt.Errorf("signInExceptions lists 1..%d path prefixes when present", MaxSignInExceptions)
	}
	for index, prefix := range prefixes {
		if prefix == "/" || prefix == "" {
			return errors.New("a sign-in exception must name a path; use signIn false for a whole address")
		}
		if len(prefix) > maxExceptionLength || !strings.HasPrefix(prefix, "/") || path.Clean(prefix) != prefix ||
			strings.ContainsFunc(prefix, func(r rune) bool {
				return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("/._~@+=,!-", r)
			}) {
			return errors.New("a sign-in exception must be a clean absolute path without a closing slash, encoding or special characters")
		}
		for _, segment := range strings.Split(prefix[1:], "/") {
			if strings.Trim(segment, ".") == "" {
				return errors.New("a sign-in exception must not contain a dot segment")
			}
		}
		for _, reserved := range reservedPathPrefixes {
			if CoversPath(prefix, reserved) || CoversPath(reserved, prefix) {
				return errors.New("a sign-in exception must not cover a path of the Homelab sign-in itself")
			}
		}
		for _, other := range prefixes[:index] {
			if CoversPath(other, prefix) || CoversPath(prefix, other) {
				return fmt.Errorf("sign-in exceptions %s and %s overlap", other, prefix)
			}
		}
	}
	return nil
}

// CoversPath reports whether requestPath is prefix itself or below it.
func CoversPath(prefix, requestPath string) bool {
	return requestPath == prefix || strings.HasPrefix(requestPath, prefix+"/")
}

// RouteList returns every web address of the application, its own hostname
// first. The one-address versions yield the address their fields describe.
func (a Application) RouteList() []Route {
	if a.APIVersion != APIVersionV5 {
		route := Route{Service: "app", Port: a.HTTPPort, Hostname: a.Hostname, SignIn: a.SignIn}
		if routed, ok := a.RoutedService(); ok {
			route.Service, route.Port = routed.Name, routed.HTTPPort
		}
		return []Route{route}
	}
	routes := slices.Clone(a.Routes)
	slices.SortStableFunc(routes, func(left, right Route) int {
		switch {
		case left.Hostname == a.Hostname:
			return -1
		case right.Hostname == a.Hostname:
			return 1
		}
		return strings.Compare(left.Hostname, right.Hostname)
	})
	return routes
}

// VolumeList returns the named volumes of a service in every version; the one
// volume of a v3 service carries the name data.
func (s Service) VolumeList() []NamedVolume {
	if s.Volume != nil {
		return []NamedVolume{{Name: "data", MountPath: s.Volume.MountPath}}
	}
	return s.Volumes
}
