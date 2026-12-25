package architecturev2renderer

import (
	"net/url"
	"reflect"
	"strings"
)

// Schema identity is independent of the upstream release; exact images come
// from the generated catalog projection.
const nextcloudWorkloadRendererSchema = `stackkit.workload-bundle/v2|NextcloudWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|companions:workload-companion-list-v1|overwrite-cli-url:route-origin|provider-lifecycle:not-owned|components:nextcloud,postgres,valkey|health:http-status-80|secret-material:not-included|upstream-cron:5m|identity:pocketid-oidc-native|ingress-auth:native|oidc-login:3.4.0+pkce-s256|php:home-ca-curl|startup:healthy-postgres-tcp-valkey`

func validateNextcloudRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 3 {
		return fail(ErrInvalidPlan, path, "requires Nextcloud, PostgreSQL and Valkey")
	}
	seen := map[string]bool{}
	for _, c := range components {
		if seen[c.ID] || c.Lifecycle != "daemon" || c.Egress || (c.ID != "nextcloud" && len(c.Entrypoint) != 0) || len(c.OwnerEnvironment) != 0 || !exactStringList(c.NetworkRefs, []string{"nextcloud-internal"}) {
			return fail(ErrInvalidPlan, path, "component identity, lifecycle or network differs")
		}
		seen[c.ID] = true
		if c.ID != "nextcloud" && (c.HomeIdentityAccess != nil || c.PocketIDClient != nil) {
			return fail(ErrInvalidPlan, path, "only the Nextcloud application signs in through Pocket ID")
		}
		switch c.ID {
		case "nextcloud":
			expected := map[string]string{
				"POSTGRES_HOST": "nextcloud-postgres", "POSTGRES_DB": "nextcloud", "POSTGRES_USER": "nextcloud",
				"REDIS_HOST": "nextcloud-valkey", "NEXTCLOUD_ADMIN_USER": "owner", "OVERWRITEPROTOCOL": "https",
				"TRUSTED_PROXIES": "10.0.0.0/8 172.16.0.0/12 192.168.0.0/16",
			}
			envMatches := reflect.DeepEqual(c.Environment, expected)
			if c.Role != "application" || !exactStringList(c.Entrypoint, []string{"/bin/sh", "-ec", nextcloudStartup}) || len(c.Command) != 0 || c.Image.Ref != nextcloudImageRef || c.Image.Digest != nextcloudImageDigest ||
				!exactStringList(c.DependsOn, []string{"nextcloud-postgres", "nextcloud-valkey"}) || !envMatches ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password", "NEXTCLOUD_ADMIN_PASSWORD": "owner-password"}) ||
				c.Health.Kind != "http" || c.Health.Path != "/status.php" || c.Health.Port != 80 || len(c.Health.Command) != 0 ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "html", "/var/www/html", true) {
				return fail(ErrInvalidPlan, path, "Nextcloud image, owner bootstrap, database, domain or persistence differs")
			}
			if !reflect.DeepEqual(c.HomeIdentityAccess, nextcloudHomeIdentityAccess) || !reflect.DeepEqual(c.PocketIDClient, nextcloudPocketIDClient) {
				return fail(ErrInvalidPlan, path, "Nextcloud Pocket ID sign-in differs from the closed contract")
			}
		case "nextcloud-postgres":
			if c.Role != "database" || len(c.Command) != 0 || c.Image.Ref != nextcloudPostgresImageRef || c.Image.Digest != nextcloudPostgresImageDigest || len(c.DependsOn) != 0 ||
				!reflect.DeepEqual(c.Environment, map[string]string{"POSTGRES_DB": "nextcloud", "POSTGRES_USER": "nextcloud"}) ||
				!reflect.DeepEqual(c.SecretEnvironment, map[string]string{"POSTGRES_PASSWORD": "database-password"}) ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"pg_isready", "-h", "127.0.0.1", "-U", "nextcloud", "-d", "nextcloud"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "database", "/var/lib/postgresql", true) {
				return fail(ErrInvalidPlan, path, "PostgreSQL image, credentials or persistent data differs")
			}
		case "nextcloud-valkey":
			if c.Role != "cache" || c.Image.Ref != nextcloudValkeyImageRef || c.Image.Digest != nextcloudValkeyImageDigest || len(c.DependsOn) != 0 ||
				!exactStringList(c.Command, []string{"valkey-server"}) || len(c.Environment) != 0 || len(c.SecretEnvironment) != 0 ||
				c.Health.Kind != "command" || !exactStringList(c.Health.Command, []string{"valkey-cli", "ping"}) ||
				len(c.Volumes) != 1 || !volumeMatches(c.Volumes[0], "cache", "/data", false) {
				return fail(ErrInvalidPlan, path, "Valkey cache contract differs")
			}
		default:
			return fail(ErrInvalidPlan, path, "unknown Nextcloud component")
		}
	}
	return nil
}

// nextcloudRouteHost is the host[:port] Nextcloud trusts and writes into its
// generated links; it comes only from the validated delivery route.
// nextcloudTrustedDomains lists the primary host first, then every additional
// address, so Nextcloud answers on each active service origin.
func nextcloudTrustedDomains(primaryOrigin string, additionalOrigins []string) (string, error) {
	hosts := make([]string, 0, 1+len(additionalOrigins))
	for _, origin := range append([]string{primaryOrigin}, additionalOrigins...) {
		host, err := nextcloudRouteHost(origin)
		if err != nil {
			return "", err
		}
		hosts = append(hosts, host)
	}
	return strings.Join(hosts, " "), nil
}

func nextcloudRouteHost(origin string) (string, error) {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return "", fail(ErrInvalidPlan, "nextcloud.deliveryRoute", "route origin has no host")
	}
	return parsed.Host, nil
}

// Nextcloud signs in natively through Pocket ID with oidc_login (v3.4.0);
// OVERWRITECLIURL is bound here from the validated route origin while the
// custodied client secret is wired only via stdin during owner setup.
var (
	nextcloudHomeIdentityAccess = &selectedPaaSHomeIdentityAccess{
		CABundleTarget:      "/etc/stackkit/ca-bundle.pem",
		CABundleEnvironment: []string{"SSL_CERT_FILE", "CURL_CA_BUNDLE"},
	}
	nextcloudPocketIDClient = &selectedPaaSPocketIDClient{
		CallbackURLs: []string{
			"{{origin}}/apps/oidc_login/oidc",
			"{{origin}}/index.php/apps/oidc_login/oidc",
		},
		Environment: map[string]string{
			"OVERWRITECLIURL": "{{origin}}",
		},
	}
)

func validateNextcloudOIDC(moduleRef string, component selectedPaaSRuntimeComponent, path string) error {
	if moduleRef != nextcloudWorkloadModuleID || (component.HomeIdentityAccess == nil && component.PocketIDClient == nil) {
		return nil
	}
	if component.ID != "nextcloud" || !reflect.DeepEqual(component.HomeIdentityAccess, nextcloudHomeIdentityAccess) || !reflect.DeepEqual(component.PocketIDClient, nextcloudPocketIDClient) {
		return fail(ErrInvalidPlan, path, "Nextcloud identity rights differ from its governed Pocket ID client")
	}
	return nil
}

func nextcloudHasEuroOfficeCompanion(companions []workloadCompanion) bool {
	for _, companion := range companions {
		if companion.WorkloadRef == "files-office" && companion.AlternativeRef == "euro-office" {
			return true
		}
	}
	return false
}

const (
	// The first two commands let the answers to Nextcloud's own apps carry the
	// personal server address they came in with; links to share stay without it.
	nextcloudStartup          = "echo '<?php $a=$_SERVER[\"HTTP_X_FORWARDED_PREFIX\"]??\"\"; $u=strtok($_SERVER[\"REQUEST_URI\"]??\"\",\"?\"); if(preg_match(\"~^/stackkit-app/[A-Za-z0-9_-]+$~D\",$a)&&!str_contains($u,\"/files_sharing/\")){putenv(\"NC_overwritewebroot=$a\"); if(str_ends_with($u,\"/login/v2/poll\")){unset($_SERVER[\"HTTP_ACCEPT_ENCODING\"]); ob_start(function($o)use($a){$d=json_decode($o); if(!isset($d->server))return $o; header_remove(\"Content-Length\"); $d->server.=$a; return json_encode($d);});}}' > /usr/local/etc/php/app-address.php; echo auto_prepend_file=/usr/local/etc/php/app-address.php > /usr/local/etc/php/conf.d/zz-stackkit.ini; if test -s /etc/stackkit/ca-bundle.pem; then echo curl.cainfo=/etc/stackkit/ca-bundle.pem >> /usr/local/etc/php/conf.d/zz-stackkit.ini || exit 1; fi; busybox crond -L /dev/stdout && exec /entrypoint.sh apache2-foreground"
	nextcloudWorkloadModuleID = "stackkits-nextcloud-runtime"
)

func nextcloudWorkload() governedWorkload {
	w := governedWorkload{
		kind: "NextcloudWorkloadBundle", name: "Nextcloud", slug: "nextcloud", workloadRef: "files",
		release: nextcloudRelease, imageRef: nextcloudImageRef, imageDigest: nextcloudImageDigest, schema: nextcloudWorkloadRendererSchema,
		endpoint:      governedWorkloadEndpoint{port: 80, dataClasses: []string{"personal"}, protocols: []string{"https"}, ingressAuth: "native"},
		secretSlots:   []string{"database-password", "owner-password"},
		routeRequired: true,
		routeRule: func(route *applicationDeliveryRoute, path string) error {
			if route.IngressAuth != "native" {
				return fail(ErrInvalidPlan, path+".ingressAuth", "Nextcloud requires native ingress auth for OIDC and desktop/mobile WebDAV clients")
			}
			return nil
		},
		inputs:     governedCompanionInputs(),
		components: validateNextcloudRuntimeComponents,
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
	}.closed()
	w.materialize = func(_ RenderUnit, inputs governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, path string) error {
		for index := range bundle.Components {
			if err := materializeCompanionEnvironment(w.moduleID, &bundle.Components[index], inputs.companions, path+".runtime.components"); err != nil {
				return err
			}
		}
		host, trusted, err := nextcloudRouteDomains(inputs.route)
		if err != nil {
			return err
		}
		// Euro-Office on the same node calls back on the internal service name.
		if nextcloudHasEuroOfficeCompanion(inputs.companions) {
			trusted += " nextcloud"
		}
		entry := w.entryIn(bundle.Components)
		entry.Environment["NEXTCLOUD_TRUSTED_DOMAINS"], entry.Environment["OVERWRITEHOST"] = trusted, host
		return nil
	}
	w.rendered = func(bundle *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
		host, trusted, err := nextcloudRouteDomains(bundle.DeliveryRoute)
		if err != nil {
			return err
		}
		entry := w.entryIn(components)
		if entry == nil || entry.Environment["OVERWRITEHOST"] != host ||
			(entry.Environment["NEXTCLOUD_TRUSTED_DOMAINS"] != trusted && entry.Environment["NEXTCLOUD_TRUSTED_DOMAINS"] != trusted+" nextcloud") {
			return fail(ErrInvalidPlan, path+".components", "Nextcloud domains differ from its delivery route")
		}
		delete(entry.Environment, "OVERWRITEHOST")
		delete(entry.Environment, "NEXTCLOUD_TRUSTED_DOMAINS")
		return nil
	}
	return w
}

func ParseNextcloudWorkloadBundle(data []byte) (WorkloadBundleDescriptor, error) {
	return nextcloudWorkload().parse(data)
}

// nextcloudRouteDomains derives the overwrite host and the trusted domains
// from the validated delivery route only.
func nextcloudRouteDomains(route *applicationDeliveryRoute) (host, trusted string, err error) {
	origin, err := applicationHTTPSRootURL(route)
	if err == nil {
		host, err = nextcloudRouteHost(origin)
	}
	if err == nil {
		trusted, err = nextcloudTrustedDomains(origin, additionalRouteOrigins(route))
	}
	return host, trusted, err
}

func init() { registerGovernedApplication(nextcloudWorkload) }
