package architecturev2renderer

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"reflect"
)

//go:embed assets/opencloud/start.sh
var opencloudStartupScript string

func opencloudWorkloadRendererSchema() string {
	sum := sha256.Sum256([]byte(opencloudStartupScript))
	return "stackkit.workload-bundle/v2|OpencloudWorkloadBundle|application-adapter|route:authority-bound-module-route-v1|provider-lifecycle:not-owned|components:opencloud|bootstrap:node-owned-private-env|startup:sha256:" + hex.EncodeToString(sum[:]) + "|secret-material:not-included"
}

func validateOpencloudRuntimeComponents(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != 1 {
		return fail(ErrInvalidPlan, path, "requires the single governed OpenCloud service")
	}
	expected := selectedPaaSRuntimeComponent{ID: "opencloud", Role: "application", Lifecycle: "daemon", Image: selectedPaaSRuntimeImage{Ref: opencloudImageRef, Digest: opencloudImageDigest}, DependsOn: []string{}, NetworkRefs: []string{"opencloud-internal"}, Environment: map[string]string{"OC_CONFIG_DIR": "/etc/opencloud", "OC_BASE_DATA_PATH": "/var/lib/opencloud", "OC_INSECURE": "false", "PROXY_TLS": "false", "IDM_CREATE_DEMO_USERS": "false", "PROXY_ENABLE_BASIC_AUTH": "false"}, SecretEnvironment: map[string]string{"IDM_ADMIN_PASSWORD": "owner-password"}, Volumes: []selectedPaaSRuntimeVolume{{ID: "config", Target: "/etc/opencloud", Class: "persistent", Backup: true}, {ID: "data", Target: "/var/lib/opencloud", Class: "persistent", Backup: true}}, Health: selectedPaaSRuntimeHealth{Kind: "http", Path: "/", Port: 9200}, Resources: &selectedPaaSRuntimeLimits{MemoryLimit: "2g", MemoryReservation: "1g", CPUs: 1}}
	if !reflect.DeepEqual(components[0], expected) {
		return fail(ErrInvalidPlan, path, "OpenCloud image, graph, custody, mounts or network differs from its authority")
	}
	return nil
}

func opencloudWorkload() governedWorkload {
	startup := []string{"/bin/sh", "-ec", opencloudStartupScript}
	return governedWorkload{
		kind: "OpencloudWorkloadBundle", name: "Opencloud", slug: "opencloud", workloadRef: "files",
		release: "8.1.0", imageRef: opencloudImageRef, imageDigest: opencloudImageDigest, schema: opencloudWorkloadRendererSchema(),
		templateRef: "builtin://workloads/opencloud/bundle/v1.json", version: "1.0.0",
		endpoint: governedWorkloadEndpoint{port: 9200, dataClasses: []string{"personal"}, protocols: []string{"https"},
			exposures: []string{"local", "remote-private"}},
		secretSlots: []string{"owner-password"},
		originEnv:   "OC_URL", originOptional: true,
		components: validateOpencloudRuntimeComponents,
		materialize: func(_ RenderUnit, _ governedWorkloadInputs, bundle *selectedPaaSWorkloadBundle, _ string) error {
			bundle.Components[0].Entrypoint = startup
			return nil
		},
		describe: func(bundle selectedPaaSWorkloadBundle, descriptor *WorkloadBundleDescriptor) {
			descriptor.OwnerPasswordRef = bundle.SecretRefs["owner-password"]
		},
		rendered: func(_ *selectedPaaSWorkloadBundle, components []selectedPaaSRuntimeComponent, path string) error {
			for index := range components {
				if !reflect.DeepEqual(components[index].Entrypoint, startup) {
					return fail(ErrInvalidPlan, path, "startup differs from the governed bootstrap")
				}
				components[index].Entrypoint = nil
			}
			return nil
		},
	}.closed()
}

func init() { registerGovernedApplication(opencloudWorkload) }
