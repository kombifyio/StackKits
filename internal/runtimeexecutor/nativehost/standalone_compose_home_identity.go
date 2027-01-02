package nativehost

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/originca"
)

// hostPublicRootBundles are the Linux system CA bundle locations Go itself
// consults; the first readable one keeps public TLS working next to the home
// CA inside the container.
var hostPublicRootBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/tls/cacert.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

// hostPublicRoots are the public roots this server trusts now.
func hostPublicRoots() []byte {
	for _, path := range hostPublicRootBundles {
		raw, err := os.ReadFile(path) // #nosec G304 -- fixed system CA bundle locations.
		if err == nil && len(raw) > 0 {
			if !bytes.HasSuffix(raw, []byte("\n")) {
				raw = append(raw, '\n')
			}
			return raw
		}
	}
	return nil
}

// homeCABundle splits a bundle made now into the public roots and the home's
// own. Any other file answers false.
func homeCABundle(content []byte) (home []byte, bundle bool) {
	public := hostPublicRoots()
	if len(public) == 0 {
		return nil, false
	}
	return bytes.CutPrefix(content, public)
}

// installedRootsRecord names the digest of the CA bundle StackKits installed
// beside it. The system updates its public roots by itself between two Applies;
// with the record a bundle of older public roots is told from a changed one.
func installedRootsRecord(name string) string { return name + ".sha256" }

func installedRootsDigest(content []byte) []byte {
	sum := sha256.Sum256(content)
	return []byte(hex.EncodeToString(sum[:]))
}

// olderPublicRoots reports that installed is exactly the bundle StackKits wrote
// and differs from the expected one in the public roots only.
func olderPublicRoots(installed, recorded, expected []byte) bool {
	home, bundle := homeCABundle(expected)
	return bundle && bytes.HasSuffix(installed, home) && bytes.Equal(recorded, installedRootsDigest(installed))
}

// homeIdentityCABundle concatenates the host's public roots with the home CA
// root (Basement). A Cloud node has no home CA: its identity route uses public
// TLS, or, on a managed kombify.me home, the delivered Cloudflare origin
// certificate. No public root signs that one, and an application reaches the
// identity route inside the server, so it needs that root as well (ADR-0047).
func homeIdentityCABundle(workspace string) ([]byte, error) {
	var bundle bytes.Buffer
	bundle.Write(hostPublicRoots())
	root, _, err := localevidence.BasementStepCARootCAPEM(workspace)
	switch {
	case err == nil:
		bundle.Write(root)
	case errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing):
	default:
		return nil, fmt.Errorf("read the home CA root for application trust: %w", err)
	}
	if originca.Installed(workspace) {
		bundle.Write(originca.RootPEM())
	}
	if bundle.Len() == 0 {
		return nil, errors.New("no public or home CA roots are available for application trust")
	}
	return bundle.Bytes(), nil
}

// Home is a joined Cloud member's identity authority: the member holds no
// Owner custody, Pocket ID or identity address to hand a workload.
var errJoinedCoreHomeIdentity = errors.New("home-identity workload refused: Cloud identity access is not available on a joined Cloud core")

// refuseJoinedCoreHomeIdentity refuses, before any custody read, a workload on
// the joined Cloud core that needs the local identity provider: home identity
// access, a Pocket ID client or the Home Assistant OIDC extension. An
// application with a password of its own runs there without the home sign-in.
func refuseJoinedCoreHomeIdentity(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) error {
	if bundle.Route.CoreModuleRef != cloudJoinedCoreModuleRef || bundle.SignInBesideOwnLogin() {
		return nil
	}
	for _, component := range bundle.Components {
		if component.HomeIdentityAccess != nil || component.PocketIDClient != nil || component.HomeAssistantOIDC != nil {
			return errJoinedCoreHomeIdentity
		}
	}
	return nil
}

// HomeIdentityAccessReady says why an application of this server cannot reach
// the home sign-in, or nil when it can. applyHomeIdentityAccess needs the same.
func HomeIdentityAccessReady(workspace string) error {
	if _, err := localowner.ApplicationSignInIssuer(workspace); err != nil {
		return fmt.Errorf("the address of the home sign-in is unknown: %w", err)
	}
	if _, err := homeIdentityCABundle(workspace); err != nil {
		return fmt.Errorf("the home's certificates cannot be read: %w", err)
	}
	return nil
}

// applyHomeIdentityAccess mounts the CA bundle and preserves the canonical
// Pocket ID issuer. Cloud resolves that host to the router's network alias;
// Basement retains the host gateway path to its published router, and a joined
// Basement server reaches the Authority's issuer at its Owner-signed LAN address.
func applyHomeIdentityAccess(
	workspace string,
	coreModuleRef string,
	routingNetwork standaloneComposeNetwork,
	access *architecturev2renderer.ApplicationDeliveryHomeIdentityAccess,
	service *standaloneComposeService,
	configFiles map[string][]byte,
) error {
	if access == nil {
		return nil
	}
	if coreModuleRef == cloudJoinedCoreModuleRef {
		return errJoinedCoreHomeIdentity
	}
	signIn, err := localowner.ApplicationSignInIssuer(workspace)
	if err != nil {
		return fmt.Errorf("resolve the home identity provider host: %w", err)
	}
	bundle, err := homeIdentityCABundle(workspace)
	if err != nil {
		return err
	}
	switch coreModuleRef {
	case cloudStandaloneCoreModuleRef:
		// The caller selects this external network from the plan-bound core
		// owner. Never shadow its canonical issuer alias with host-gateway:
		// that would send same-node identity traffic through host ingress.
		expected, err := standaloneComposeCoreNetwork(coreModuleRef)
		if err != nil || !routingNetwork.External || routingNetwork.Name != expected || !slices.Contains(service.Networks, "stackkit-routing") {
			return errors.New("Cloud identity access requires the plan-bound core routing network")
		}
	default:
		service.ExtraHosts = append(service.ExtraHosts, signIn.Hosts...)
	}
	// The bundle persists beside the other owner-only config files.
	rel := architecturev2renderer.StandaloneComposeConfigRelPath(access.CABundleTarget)
	configFiles[rel] = bundle
	service.Volumes = append(service.Volumes, "./"+rel+":"+access.CABundleTarget+":ro")
	for _, name := range access.CABundleEnvironment {
		service.Environment[name] = access.CABundleTarget
	}
	return nil
}

const devCIFabricTrustCABundleTarget = "/etc/stackkit/ca-bundle.pem"

// applyDevCIFabricTrust wires bidirectional Basement Step-CA TLS trust and
// sibling host-gateway routing between self-hosted Dev CI (Woodpecker server +
// agent) and the sibling Git forge (Gitea or Forgejo) on Home cores so OAuth
// token exchange, API calls, Git smart HTTP checkout, and outgoing forge
// webhooks verify the private Home CA and reach the node's Traefik router.
func applyDevCIFabricTrust(
	workspace string,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
	configFiles map[string][]byte,
) error {
	if !standaloneComposeHomeCore(bundle.Route.CoreModuleRef) {
		return nil
	}
	switch bundle.ModuleRef {
	case "stackkits-woodpecker-runtime":
		if component.ID != "woodpecker-server" && component.ID != "woodpecker-agent" {
			return nil
		}
		if err := mountDevCIFabricCABundle(workspace, service, configFiles, component.ID == "woodpecker-agent"); err != nil {
			return err
		}
		// Only map the sibling local forge (dev.<domain>) to host-gateway;
		// external custom forge URLs (e.g. https://git.custom.example) must
		// resolve via normal DNS rather than pointing back at this host.
		if forgeHost := woodpeckerForgeHostname(bundle); forgeHost != "" && forgeHost == siblingDevForgeHostname(bundle.Route.Host) {
			service.ExtraHosts = append(service.ExtraHosts, forgeHost+":host-gateway")
		}
	case "stackkits-gitea-runtime", "stackkits-forgejo-runtime":
		if component.ID != "gitea" && component.ID != "forgejo" {
			return nil
		}
		// Without the home's CA the forge still runs; only its webhooks to the
		// sibling CI and its home sign-in have to wait for the next Apply.
		if err := mountDevCIFabricCABundle(workspace, service, configFiles, false); err != nil && !bundle.SignInBesideOwnLogin() {
			return err
		}
		if ciHost := siblingDevCIHostname(bundle.Route.Host); ciHost != "" {
			service.ExtraHosts = append(service.ExtraHosts, ciHost+":host-gateway")
			if service.Environment == nil {
				service.Environment = map[string]string{}
			}
			if bundle.ModuleRef == "stackkits-gitea-runtime" {
				service.Environment["GITEA__webhook__ALLOWED_HOST_LIST"] = "external," + ciHost
			} else {
				service.Environment["FORGEJO__webhook__ALLOWED_HOST_LIST"] = "external," + ciHost
			}
		}
	}
	return nil
}

func mountDevCIFabricCABundle(
	workspace string,
	service *standaloneComposeService,
	configFiles map[string][]byte,
	includeGitCA bool,
) error {
	caBundle, err := homeIdentityCABundle(workspace)
	if err != nil {
		return err
	}
	rel := architecturev2renderer.StandaloneComposeConfigRelPath(devCIFabricTrustCABundleTarget)
	configFiles[rel] = caBundle
	mount := "./" + rel + ":" + devCIFabricTrustCABundleTarget + ":ro"
	if !slices.ContainsFunc(service.Volumes, func(v any) bool { return fmt.Sprint(v) == mount }) {
		service.Volumes = append(service.Volumes, mount)
	}
	if service.Environment == nil {
		service.Environment = map[string]string{}
	}
	service.Environment["SSL_CERT_FILE"] = devCIFabricTrustCABundleTarget
	if includeGitCA {
		service.Environment["GIT_SSL_CAINFO"] = devCIFabricTrustCABundleTarget
	}
	return nil
}

func woodpeckerForgeHostname(bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) string {
	for _, c := range bundle.Components {
		if c.ID != "woodpecker-server" {
			continue
		}
		for _, key := range []string{"WOODPECKER_GITEA_URL", "WOODPECKER_FORGEJO_URL"} {
			if raw := strings.TrimSpace(c.Environment[key]); raw != "" {
				if parsed, err := url.Parse(raw); err == nil && parsed.Hostname() != "" {
					return parsed.Hostname()
				}
			}
		}
	}
	return ""
}

func siblingDevForgeHostname(routeHost string) string {
	dot := strings.IndexByte(routeHost, '.')
	if dot <= 0 || dot >= len(routeHost)-1 {
		return ""
	}
	return "dev" + routeHost[dot:]
}

func siblingDevCIHostname(routeHost string) string {
	dot := strings.IndexByte(routeHost, '.')
	if dot <= 0 || dot >= len(routeHost)-1 {
		return ""
	}
	return "dev-ci" + routeHost[dot:]
}

// applyPocketIDClientEnvironment renders the component's sign-in settings
// from its templates. Values holding the client secret go to the owner-only
// environment file; the others stay in the Compose file.
func applyPocketIDClientEnvironment(
	workspace string,
	bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor,
	component architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	service *standaloneComposeService,
	secretValues map[string]string,
	configFiles map[string][]byte,
) error {
	client := component.PocketIDClient
	if client == nil || client.BesideOwnLogin {
		return nil
	}
	if bundle.Route.CoreModuleRef == cloudJoinedCoreModuleRef {
		return errJoinedCoreHomeIdentity
	}
	signIn, err := localowner.ResolveApplicationSignIn(workspace, bundle.WorkloadRef)
	if err != nil {
		return fmt.Errorf("resolve the home identity provider issuer: %w", err)
	}
	var secret []byte
	if !client.Public {
		secret, err = localevidence.ResolveLocalSecretMaterial(workspace, localowner.ApplicationOIDCClientSecretRef(bundle.WorkloadRef))
		if err != nil {
			return fmt.Errorf("resolve the application's Pocket ID client secret: %w", err)
		}
		defer clear(secret)
	}
	replacer := strings.NewReplacer(
		"{{issuer}}", signIn.Issuer,
		"{{clientId}}", signIn.ClientID,
		"{{clientSecret}}", string(secret),
		"{{origin}}", pocketIDRouteOrigin(bundle.Route),
	)
	for name, template := range client.Environment {
		value := replacer.Replace(template)
		if strings.Contains(template, "{{clientSecret}}") {
			variable := standaloneComposeSecretVariable(component.ID, name)
			secretValues[variable] = value
			service.Environment[name] = "${" + variable + ":?required}"
			continue
		}
		service.Environment[name] = strings.ReplaceAll(value, "$", "$$")
	}
	if configuration := client.Configuration; configuration != nil {
		value := replacer.Replace(configuration.Body)
		rel := architecturev2renderer.StandaloneComposeConfigRelPath(configuration.Target)
		if _, exists := configFiles[rel]; exists {
			return errors.New("Pocket ID client configuration shadows another runtime file")
		}
		configFiles[rel] = []byte(value)
		service.Volumes = append(service.Volumes, "./"+rel+":"+configuration.Target+":ro")
		digest := sha256.Sum256([]byte(configuration.Target + "\x00" + value))
		addServiceConfigDigest(service, "sha256:"+hex.EncodeToString(digest[:]))
	}
	return nil
}

func pocketIDRouteOrigin(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) string {
	host := route.Host
	if route.Port != 0 && route.Port != 443 {
		host = net.JoinHostPort(host, strconv.Itoa(route.Port))
	}
	return "https://" + host
}

// ensurePocketIDClients registers or converges the Pocket ID client of every
// component that declares one, before its environment is rendered.
func (o *osStandaloneComposeWorkloadOperations) ensurePocketIDClients(ctx context.Context, bundle architecturev2renderer.ApplicationDeliveryBundleDescriptor) error {
	if err := refuseJoinedCoreHomeIdentity(bundle); err != nil {
		return err
	}
	if bundle.SignInBesideOwnLogin() {
		return nil // Its setup registers the client once the application runs.
	}
	// A joined Basement server runs no Pocket ID either: the Authority registered
	// the client, and it is bound here for exactly these addresses or not at all.
	if joined, err := localowner.RequireJoinedApplicationSignIn(o.workspaceRoot, bundle); joined || err != nil {
		return err
	}
	ensure := o.ensureOIDCClient
	if ensure == nil {
		ensure = ensureApplicationOIDCClientWithLocalOwner
	}
	for _, request := range localowner.ApplicationSignInRequests(bundle) {
		if err := ensure(ctx, o.workspaceRoot, request); err != nil {
			return fmt.Errorf("register the %s Pocket ID client: %w", bundle.WorkloadRef, err)
		}
	}
	return nil
}

func ensureApplicationOIDCClientWithLocalOwner(ctx context.Context, workspace string, request localowner.ApplicationOIDCClientRequest) error {
	service, err := localowner.NewService(workspace)
	if err != nil {
		return err
	}
	_, err = service.EnsureApplicationOIDCClient(ctx, request)
	if err == nil && request.ClientID == localowner.ApplicationOIDCClientID("photos") {
		return service.EnsureImmichUserClaims(ctx)
	}
	return err
}
