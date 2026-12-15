package accessgate

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/kombifyio/stackkits/internal/accessgatetable"
)

const (
	// MinimumAdmittedCaddyVersion is the lowest Caddy v2 release whose
	// forward_auth copy_headers unconditionally deletes every listed header
	// before setting the Gate's value (GHSA-7r4p-vjf4-gxv4 / CVE-2026-30851,
	// patched in Caddy v2.11.2; 2.10.0-2.11.1 leave omitted client headers intact).
	MinimumAdmittedCaddyVersion = "2.11.2"

	ProxyRefusalCaddyConfigInvalid      ProxyRefusalCode = "caddy_config_invalid"
	ProxyRefusalCaddyVersionUnsupported ProxyRefusalCode = "caddy_version_unsupported"
	ProxyRefusalGateHeaderNotCopied     ProxyRefusalCode = "gate_header_not_copied"
)

type CaddyAppRoute struct {
	Host          string
	Upstream      string
	LANOnly       bool
	RemoteEnabled bool
}

type CaddyGateSpec struct {
	Domain           string
	GateUpstream     string
	LANBind          string
	RemoteBind       string
	AppRoutes        []CaddyAppRoute
	IncludeHubRoutes bool
	ReachTransport   ReachTransportKind
	// CaddyVersion optionally declares the target Caddy binary version (e.g.
	// "2.11.2" or "v2.11.9"). When empty it defaults to MinimumAdmittedCaddyVersion;
	// any version below 2.11.2 fails closed (CVE-2026-30851).
	CaddyVersion string
}

type CaddyGateBundle struct {
	Caddyfile          string
	Profile            ProxyEnforcementProfile
	MinCaddyVersion    string
	LANBind            string
	RemoteBind         string
	LANListenerPath    string
	RemoteListenerPath string
	StrippedHeaders    []string
}

// AdmitCaddyVersion fails closed unless version is a Caddy v2 semver >= 2.11.2
// (GHSA-7r4p-vjf4-gxv4 / CVE-2026-30851).
func AdmitCaddyVersion(version string) error {
	raw := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if idx := strings.IndexAny(raw, "-+"); idx >= 0 {
		raw = raw[:idx]
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return caddyRefusal(ProxyRefusalCaddyVersionUnsupported, "Caddy version must be semver >= "+MinimumAdmittedCaddyVersion+" (CVE-2026-30851)")
	}
	nums := make([]int, 3)
	for i, part := range parts {
		if part == "" || strings.ContainsFunc(part, func(r rune) bool { return r < '0' || r > '9' }) {
			return caddyRefusal(ProxyRefusalCaddyVersionUnsupported, "Caddy version must be semver >= "+MinimumAdmittedCaddyVersion+" (CVE-2026-30851)")
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return caddyRefusal(ProxyRefusalCaddyVersionUnsupported, "Caddy version must be semver >= "+MinimumAdmittedCaddyVersion+" (CVE-2026-30851)")
		}
		nums[i] = n
	}
	if nums[0] != 2 || nums[1] < 11 || (nums[1] == 11 && nums[2] < 2) {
		return caddyRefusal(ProxyRefusalCaddyVersionUnsupported, "Caddy "+version+" is vulnerable to CVE-2026-30851; require Caddy >= "+MinimumAdmittedCaddyVersion)
	}
	return nil
}

// RenderCaddyGateBundle emits an intentionally restricted Caddyfile grammar
// targeting Caddy >= v2.11.2 (where forward_auth copy_headers unconditionally
// deletes every listed header from the incoming request before setting the
// Gate's approved value, fixing GHSA-7r4p-vjf4-gxv4 / CVE-2026-30851 and
// matching Traefik's authResponseHeaders semantics).
//
// Gate-output-only identity headers (and edge headers on the remote listener)
// are stripped before forward_auth via request_header -<H>. Client-input auth
// headers (Authorization, DPoP, Stackkit-App-Pass, Stackkit-App-OIDC) remain
// unmodified on the Gate subrequest so omitted headers stay absent (preserving
// remote 302 browser launch) and duplicate headers remain visible to Gate
// validation, then copy_headers deletes any client-supplied value not echoed
// by the Gate before reverse_proxy.
//
// Caddy's forward_auth relays non-2xx responses (including 302 Location,
// Set-Cookie and Referrer-Policy: no-referrer) without a handle_response block.
func RenderCaddyGateBundle(spec CaddyGateSpec) (CaddyGateBundle, error) {
	if spec.CaddyVersion == "" {
		spec.CaddyVersion = MinimumAdmittedCaddyVersion
	}
	if err := AdmitCaddyVersion(spec.CaddyVersion); err != nil {
		return CaddyGateBundle{}, err
	}
	if spec.GateUpstream == "" {
		spec.GateUpstream = "http://stackkit-server:8083"
	}
	if spec.LANBind == "" {
		spec.LANBind = ":443"
	}
	if spec.RemoteBind == "" {
		spec.RemoteBind = ":8443"
	}
	if spec.ReachTransport == "" {
		spec.ReachTransport = ReachTransportDirect
	}
	invalid := func(message string) (CaddyGateBundle, error) {
		return CaddyGateBundle{}, caddyRefusal(ProxyRefusalCaddyConfigInvalid, message)
	}
	if !validCaddyHost(spec.Domain) {
		return invalid("domain must be a lowercase DNS name")
	}
	if !validCaddyUpstream(spec.GateUpstream, true) {
		return invalid("Gate upstream must be an HTTP(S) origin on a loopback or internal host")
	}
	lanPort, lanOK := caddyBindPort(spec.LANBind)
	remotePort, remoteOK := caddyBindPort(spec.RemoteBind)
	if !lanOK || !remoteOK || lanPort == remotePort {
		return invalid("LAN and remote binds must use distinct valid ports")
	}
	routes := slices.Clone(spec.AppRoutes)
	slices.SortFunc(routes, func(a, b CaddyAppRoute) int { return strings.Compare(a.Host, b.Host) })
	for i, app := range routes {
		if !validCaddyHost(app.Host) || !validCaddyUpstream(app.Upstream, false) {
			return invalid("application host or upstream is invalid")
		}
		if app.LANOnly && app.RemoteEnabled {
			return invalid("LAN-only application cannot enable remote access")
		}
		if i > 0 && routes[i-1].Host == app.Host {
			return invalid("duplicate application host")
		}
		if spec.IncludeHubRoutes && app.Host == "base."+spec.Domain {
			return invalid("application host collides with Hub")
		}
	}
	var out strings.Builder
	for _, listener := range []struct {
		bind, path string
		remote     bool
	}{
		{spec.LANBind, "/v1/gate/lan", false}, {spec.RemoteBind, "/v1/gate/remote", true},
	} {
		host, port, _ := net.SplitHostPort(listener.bind)
		fmt.Fprintf(&out, "https://:%s {\n", port)
		if host != "" {
			fmt.Fprintf(&out, "\tbind %s\n", host)
		}
		out.WriteString("\troute {\n")
		for _, header := range caddyPreStripHeaders() {
			fmt.Fprintf(&out, "\t\trequest_header -%s\n", header)
		}
		if listener.remote {
			for _, header := range RequiredEdgeHeaders {
				fmt.Fprintf(&out, "\t\trequest_header -%s\n", header)
			}
		}
		fmt.Fprintf(&out, "\t\tforward_auth %s {\n\t\t\turi %s\n", strings.TrimSuffix(spec.GateUpstream, "/"), listener.path)
		out.WriteString("\t\t\theader_up X-Forwarded-Method {http.request.method}\n\t\t\theader_up X-Forwarded-Host {http.request.host}\n\t\t\theader_up X-Forwarded-Uri {http.request.uri}\n\t\t\theader_up X-Forwarded-Proto https\n")
		fmt.Fprintf(&out, "\t\t\tcopy_headers %s\n\t\t}\n", strings.Join(accessgatetable.ResponseHeaders, " "))
		if spec.IncludeHubRoutes {
			fmt.Fprintf(&out, "\t\t@hub {\n\t\t\thost base.%s\n\t\t\tpath /device/* /api/v1/identity/*\n\t\t}\n", spec.Domain)
			renderCaddyApp(&out, "@hub", "http://stackkit-server:8084")
		}
		for i, app := range routes {
			if listener.remote && (!app.RemoteEnabled || app.LANOnly) {
				continue
			}
			matcher := fmt.Sprintf("@app%d", i)
			fmt.Fprintf(&out, "\t\t%s host %s\n", matcher, app.Host)
			renderCaddyApp(&out, matcher, app.Upstream)
		}
		out.WriteString("\t\trespond 404\n\t}\n}\n\n")
	}
	config := out.String()
	profile, err := ValidateCaddyGateBundleForBinds(config, spec.ReachTransport, spec.LANBind, spec.RemoteBind)
	if err != nil {
		return CaddyGateBundle{}, err
	}
	return CaddyGateBundle{
		Caddyfile:          config,
		Profile:            profile,
		MinCaddyVersion:    MinimumAdmittedCaddyVersion,
		LANBind:            spec.LANBind,
		RemoteBind:         spec.RemoteBind,
		LANListenerPath:    PathLAN,
		RemoteListenerPath: PathRemote,
		StrippedHeaders:    requiredStrippedHeadersCopy(),
	}, nil
}

// caddyClientAuthInputHeaders lists the headers in accessgatetable.ResponseHeaders
// that are also legitimate client authentication inputs to the Gate. They must
// reach forward_auth unmodified (absent when omitted, preserving remote 302
// launch; multi-value intact for duplicate rejection) and are stripped/replaced
// by Caddy >= v2.11.2 forward_auth copy_headers (CVE-2026-30851) before
// upstream dispatch.
func caddyClientAuthInputHeaders() []string {
	return []string{
		accessgatetable.HeaderAuthorization,
		accessgatetable.HeaderDPoP,
		accessgatetable.HeaderAppPass,
		accessgatetable.HeaderAppOIDC,
	}
}

// caddyPreStripHeaders lists every Gate-output-only header in
// accessgatetable.ResponseHeaders that must be stripped before forward_auth.
func caddyPreStripHeaders() []string {
	inputs := caddyClientAuthInputHeaders()
	headers := make([]string, 0, len(accessgatetable.ResponseHeaders))
	for _, header := range accessgatetable.ResponseHeaders {
		if !slices.Contains(inputs, header) {
			headers = append(headers, header)
		}
	}
	return headers
}

func renderCaddyApp(out *strings.Builder, matcher, upstream string) {
	fmt.Fprintf(out, "\t\thandle %s {\n\t\t\treverse_proxy %s {\n\t\t\t\theader_up Host {http.request.host}\n\t\t\t\theader_up X-Forwarded-Proto https\n\t\t\t}\n\t\t}\n", matcher, strings.TrimSuffix(upstream, "/"))
}

func validCaddyHost(host string) bool {
	return len(host) <= 253 && accessgatetable.HostPattern.MatchString(host)
}

func safeCaddyToken(value string) bool {
	return value != "" && !strings.ContainsAny(value, "{}#\"'`\\;,$") && !strings.ContainsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
}

// Validate origins rather than arbitrary proxy addresses, preventing Caddyfile
// interpolation, URL credentials, path rewrites and non-HTTP transports.
func validCaddyUpstream(value string, internal bool) bool {
	if !safeCaddyToken(value) {
		return false
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(value, "#") || (u.Path != "" && u.Path != "/") || u.RawPath != "" {
		return false
	}
	host := u.Hostname()
	if host == "" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	addr, ip := netip.ParseAddr(host)
	if ip == nil {
		return !internal || addr.IsLoopback() || addr.IsPrivate()
	}
	if host != "localhost" && !validCaddyHost(host) && !validInternalLabel(host) {
		return false
	}
	return !internal || host == "localhost" || validInternalLabel(host) || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")
}

func validInternalLabel(host string) bool {
	return !strings.Contains(host, ".") && validCaddyHost(host+".internal")
}

func caddyBindPort(bind string) (string, bool) {
	if !safeCaddyToken(bind) {
		return "", false
	}
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return "", false
	}
	if host != "" {
		if _, err := netip.ParseAddr(host); err != nil {
			return "", false
		}
	}
	if port == "" || strings.ContainsFunc(port, func(r rune) bool { return r < '0' || r > '9' }) {
		return "", false
	}
	n, err := strconv.Atoi(port)
	return strconv.Itoa(n), err == nil && n > 0 && n <= 65535
}

func caddyRefusal(code ProxyRefusalCode, message string) error {
	return &ProxyAdmissionError{Violations: []ProxyViolation{{Code: code, Message: message}}}
}

type caddyNode struct {
	words    []string
	block    bool
	children []caddyNode
}

// Parse only complete, line-delimited directives and explicit blocks. Unknown
// syntax is refused by the semantic pass, never ignored or searched as text.
func parseCaddyNodes(config string) ([]caddyNode, error) {
	if strings.ContainsFunc(config, func(r rune) bool { return r > 126 || (r < 32 && r != '\n' && r != '\r' && r != '\t') }) {
		return nil, fmt.Errorf("unsupported Caddyfile characters")
	}
	var roots []caddyNode
	stack := []*[]caddyNode{&roots}
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if line == "}" {
			if len(stack) == 1 {
				return nil, fmt.Errorf("unmatched closing block")
			}
			stack = stack[:len(stack)-1]
			continue
		}
		block := strings.HasSuffix(line, " {")
		if block {
			line = strings.TrimSuffix(line, " {")
		}
		words := strings.Fields(line)
		if len(words) == 0 {
			return nil, fmt.Errorf("empty directive")
		}
		parent := stack[len(stack)-1]
		*parent = append(*parent, caddyNode{words: words, block: block})
		if block {
			stack = append(stack, &(*parent)[len(*parent)-1].children)
		}
	}
	if len(stack) != 1 {
		return nil, fmt.Errorf("unclosed block")
	}
	return roots, nil
}

func validCaddyAppMatcher(name string) bool {
	if !strings.HasPrefix(name, "@app") || len(name) == 4 {
		return false
	}
	return !strings.ContainsFunc(name[4:], func(r rune) bool { return r < '0' || r > '9' })
}

func caddyLine(n caddyNode, words ...string) bool { return !n.block && slices.Equal(n.words, words) }

// ValidateCaddyGateBundle admits only the supported renderer grammar in
// canonical listener order (Site 0 = LAN /v1/gate/lan, Site 1 = Remote
// /v1/gate/remote). Deployed-config admission MUST use
// ValidateCaddyGateBundleForBinds (plus AdmitCaddyVersion for the target
// Caddy binary >= v2.11.2) so socket-to-listener-class pairing is enforced.
// This is deliberately not a general Caddy parser: imports, snippets,
// rewrites, extra sites and unknown directives could bypass enforcement and
// are refused.
func ValidateCaddyGateBundle(config string, reach ReachTransportKind) (ProxyEnforcementProfile, error) {
	return validateCaddyGateBundle(config, reach, "", "")
}

// ValidateCaddyGateBundleForBinds validates the bundle and additionally
// enforces that the LAN listener binds expectedLANBind and the remote listener
// binds expectedRemoteBind, preventing inverted socket-to-listener-class pairing.
func ValidateCaddyGateBundleForBinds(config string, reach ReachTransportKind, expectedLANBind, expectedRemoteBind string) (ProxyEnforcementProfile, error) {
	if _, ok := caddyBindPort(expectedLANBind); !ok {
		return ProxyEnforcementProfile{}, caddyRefusal(ProxyRefusalListenersNotSeparated, "expected LAN bind must be valid")
	}
	if _, ok := caddyBindPort(expectedRemoteBind); !ok {
		return ProxyEnforcementProfile{}, caddyRefusal(ProxyRefusalListenersNotSeparated, "expected remote bind must be valid")
	}
	return validateCaddyGateBundle(config, reach, canonicalCaddyBind(expectedLANBind), canonicalCaddyBind(expectedRemoteBind))
}

func canonicalCaddyBind(bind string) string {
	host, port, err := net.SplitHostPort(bind)
	if err != nil {
		return bind
	}
	if host != "" {
		if addr, err := netip.ParseAddr(host); err == nil {
			host = addr.String()
		}
	}
	if n, err := strconv.Atoi(port); err == nil {
		port = strconv.Itoa(n)
	}
	return net.JoinHostPort(host, port)
}

func validateCaddyGateBundle(config string, reach ReachTransportKind, expectedLANBind, expectedRemoteBind string) (ProxyEnforcementProfile, error) {
	fail := func(code ProxyRefusalCode, message string) (ProxyEnforcementProfile, error) {
		return ProxyEnforcementProfile{}, caddyRefusal(code, message)
	}
	lower := strings.ToLower(config)
	if strings.Contains(lower, "trusted_proxies") || strings.Contains(lower, "trust_forward_header") {
		return fail(ProxyRefusalForwardedHeadersTrusted, "forwarded-header trust directives are forbidden anywhere")
	}
	if strings.Contains(lower, "handle_response") {
		return fail(ProxyRefusalLaunchResponseNotRelayed, "custom auth response handling can swallow launch status and headers")
	}
	sites, err := parseCaddyNodes(config)
	if err != nil {
		return fail(ProxyRefusalCaddyConfigInvalid, err.Error())
	}
	if len(sites) != 2 {
		return fail(ProxyRefusalListenersNotSeparated, "exactly two distinct listener blocks are required")
	}
	ports := map[string]bool{}
	expectedPaths := []string{PathLAN, PathRemote}
	expectedBinds := []string{expectedLANBind, expectedRemoteBind}
	preStripHeaders := caddyPreStripHeaders()
	gateOrigin := ""
	for siteIdx, site := range sites {
		if !site.block || len(site.words) != 1 || !strings.HasPrefix(site.words[0], "https://") {
			return fail(ProxyRefusalListenersNotSeparated, "listener must bind one explicit HTTPS address")
		}
		address := strings.TrimPrefix(site.words[0], "https://")
		port, ok := caddyBindPort(address)
		if !strings.HasPrefix(address, ":") {
			return fail(ProxyRefusalListenersNotSeparated, "socket addresses must use bind, not a public Host matcher")
		}
		if !ok || ports[port] {
			return fail(ProxyRefusalListenersNotSeparated, "LAN and remote require distinct valid listener ports")
		}
		ports[port] = true
		bindHost := ""
		siteBody := site.children
		if len(siteBody) == 2 {
			binding := siteBody[0]
			if binding.block || len(binding.words) != 2 || binding.words[0] != "bind" {
				return fail(ProxyRefusalCaddyConfigInvalid, "listener bind must select one IP address")
			}
			addr, err := netip.ParseAddr(binding.words[1])
			if err != nil {
				return fail(ProxyRefusalCaddyConfigInvalid, "invalid socket bind address")
			}
			bindHost = addr.String()
			siteBody = siteBody[1:]
		}
		actualBind := net.JoinHostPort(bindHost, port)
		if expectedBinds[siteIdx] != "" && actualBind != expectedBinds[siteIdx] {
			return fail(ProxyRefusalListenersNotSeparated, "listener socket bind does not match expected listener class")
		}
		if len(siteBody) != 1 || !siteBody[0].block || !slices.Equal(siteBody[0].words, []string{"route"}) {
			return fail(ProxyRefusalCaddyConfigInvalid, "each listener must contain one ordered route block")
		}
		body := siteBody[0].children
		strips := map[string]bool{}
		i := 0
		for i < len(body) && len(body[i].words) == 2 && body[i].words[0] == "request_header" && !body[i].block && strings.HasPrefix(body[i].words[1], "-") {
			header := strings.TrimPrefix(body[i].words[1], "-")
			if !slices.Contains(preStripHeaders, header) && !slices.Contains(RequiredEdgeHeaders, header) {
				return fail(ProxyRefusalCaddyConfigInvalid, "unsupported pre-auth request header operation")
			}
			strips[strings.ToLower(header)] = true
			i++
		}
		if i >= len(body) || !body[i].block || len(body[i].words) != 2 || body[i].words[0] != "forward_auth" || !validCaddyUpstream(body[i].words[1], true) {
			return fail(ProxyRefusalCaddyConfigInvalid, "stripping must precede one internal forward_auth call")
		}
		gate := body[i]
		if gateOrigin != "" && gateOrigin != gate.words[1] {
			return fail(ProxyRefusalCaddyConfigInvalid, "listeners must use the same Gate authority")
		}
		gateOrigin = gate.words[1]
		if len(gate.children) != 6 || len(gate.children[0].words) != 2 || gate.children[0].words[0] != "uri" || gate.children[0].block {
			return fail(ProxyRefusalCaddyConfigInvalid, "invalid forward_auth directives")
		}
		path := gate.children[0].words[1]
		if path != expectedPaths[siteIdx] {
			return fail(ProxyRefusalListenersNotSeparated, "listener site must bind canonical Gate path "+expectedPaths[siteIdx])
		}
		for j, words := range [][]string{
			{"header_up", "X-Forwarded-Method", "{http.request.method}"},
			{"header_up", "X-Forwarded-Host", "{http.request.host}"},
			{"header_up", "X-Forwarded-Uri", "{http.request.uri}"},
			{"header_up", "X-Forwarded-Proto", "https"},
		} {
			if !caddyLine(gate.children[j+1], words...) {
				return fail(ProxyRefusalForwardedHeadersTrusted, "derive forwarded request fields from raw request and force HTTPS")
			}
		}
		copied := gate.children[5]
		if copied.block || len(copied.words) == 0 || copied.words[0] != "copy_headers" {
			return fail(ProxyRefusalGateHeaderNotCopied, "forward_auth must copy Gate response headers")
		}
		var violations []ProxyViolation
		for _, header := range preStripHeaders {
			if !strips[strings.ToLower(header)] {
				violations = append(violations, ProxyViolation{Code: ProxyRefusalRequestHeaderNotStripped, Header: header, Message: "strip " + header + " before forward_auth on " + path})
			}
		}
		for _, header := range accessgatetable.ResponseHeaders {
			if !slices.Contains(copied.words[1:], header) {
				violations = append(violations, ProxyViolation{Code: ProxyRefusalGateHeaderNotCopied, Header: header, Message: "copy Gate-approved " + header + " on " + path})
			}
		}
		for _, header := range copied.words[1:] {
			if !slices.Contains(accessgatetable.ResponseHeaders, header) {
				return fail(ProxyRefusalCaddyConfigInvalid, "only Gate-owned headers may be copied")
			}
		}
		if siteIdx == 0 {
			for _, header := range RequiredEdgeHeaders {
				if strips[strings.ToLower(header)] {
					return fail(ProxyRefusalCaddyConfigInvalid, "remote edge header "+header+" must only be stripped on the remote listener")
				}
			}
		} else {
			for _, header := range RequiredEdgeHeaders {
				if !strips[strings.ToLower(header)] {
					violations = append(violations, ProxyViolation{Code: ProxyRefusalEdgeHeadersNotStripped, Header: header, Message: "strip remote edge header " + header})
				}
			}
		}
		if len(violations) > 0 {
			return ProxyEnforcementProfile{}, &ProxyAdmissionError{Violations: violations}
		}
		i++
		hosts := map[string]bool{}
		matchers := map[string]bool{}
		for i+1 < len(body) && len(body[i].words) > 0 && strings.HasPrefix(body[i].words[0], "@") {
			matcher := body[i]
			name := matcher.words[0]
			if matchers[name] {
				return fail(ProxyRefusalCaddyConfigInvalid, "duplicate route matcher")
			}
			matchers[name] = true
			host := ""
			if matcher.block {
				if !slices.Equal(matcher.words, []string{"@hub"}) || len(matcher.children) != 2 || len(matcher.children[0].words) != 2 || matcher.children[0].words[0] != "host" || matcher.children[0].block || !caddyLine(matcher.children[1], "path", "/device/*", "/api/v1/identity/*") {
					return fail(ProxyRefusalCaddyConfigInvalid, "unsupported Hub matcher")
				}
				host = matcher.children[0].words[1]
				if !strings.HasPrefix(host, "base.") {
					return fail(ProxyRefusalCaddyConfigInvalid, "Hub requires base host")
				}
			} else {
				if len(matcher.words) != 3 || matcher.words[1] != "host" || !validCaddyAppMatcher(name) {
					return fail(ProxyRefusalCaddyConfigInvalid, "application requires exact host matcher")
				}
				host = matcher.words[2]
			}
			if !validCaddyHost(host) || hosts[host] {
				return fail(ProxyRefusalCaddyConfigInvalid, "invalid or duplicate application host")
			}
			hosts[host] = true
			handle := body[i+1]
			if !handle.block || !slices.Equal(handle.words, []string{"handle", name}) || len(handle.children) != 1 {
				return fail(ProxyRefusalDirectAppBypassPossible, "each host must dispatch only after forward_auth")
			}
			proxy := handle.children[0]
			if !proxy.block || len(proxy.words) != 2 || proxy.words[0] != "reverse_proxy" || !validCaddyUpstream(proxy.words[1], false) || len(proxy.children) != 2 || !caddyLine(proxy.children[0], "header_up", "Host", "{http.request.host}") || !caddyLine(proxy.children[1], "header_up", "X-Forwarded-Proto", "https") {
				return fail(ProxyRefusalPublicOriginNotPreserved, "application proxy must preserve exact public Host and HTTPS without rewrites")
			}
			i += 2
		}
		if i != len(body)-1 || !caddyLine(body[i], "respond", "404") {
			return fail(ProxyRefusalCaddyConfigInvalid, "unknown directive or ungated fallback route")
		}
	}
	p := CaddyForwardAuthProfile()
	p.ReachTransport = reach
	p.AdmissionClass = ingressAdmissionClass(reach)
	if err := AdmitProxyProfile(p); err != nil {
		return ProxyEnforcementProfile{}, err
	}
	return p, nil
}
