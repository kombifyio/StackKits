package architecturev2renderer

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"
	"sort"
)

// governedConfigFilesDigest binds a renderer contract to its exact governed
// read-only files, so any edit to them changes the CUE-declared contract hash.
func governedConfigFilesDigest(files []selectedPaaSConfigFile) string {
	digest := sha256.New()
	for _, file := range files {
		digest.Write([]byte(file.Path + "\x00" + file.Body + "\x00"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// governedComponentGraph declaratively admits an exact unordered set of
// runtime components. Every field of selectedPaaSRuntimeComponent is compared
// strictly after normalizing nil vs empty maps/slices and sorting volumes by ID.
type governedComponentGraph struct {
	moduleID string
	name     string
	release  string
	// components is the closed set of governed components.
	components []selectedPaaSRuntimeComponent
	// allowAnyResources skips comparing Resources when the expected component
	// leaves Resources nil (for contracts that do not pin per-container limits).
	allowAnyResources bool
	// forbidAccelerator refuses any non-nil accelerator grant on every component.
	forbidAccelerator bool
	// unorderedDependsOn compares DependsOn as sets instead of ordered slices.
	unorderedDependsOn bool
	// ignoreCompanionDecls clears catalog companion declarations before comparing
	// (used only when build validates components before materializeCompanionEnvironment
	// strips them; parse still rejects unmaterialized companion declarations in rendered).
	ignoreCompanionDecls bool
}

func (g governedComponentGraph) validate(components []selectedPaaSRuntimeComponent, path string) error {
	if len(components) != len(g.components) {
		return fail(ErrInvalidPlan, path, "%s runtime graph differs from the closed %s contract", g.name, g.release)
	}
	wantByID := make(map[string]selectedPaaSRuntimeComponent, len(g.components))
	for _, want := range g.components {
		wantByID[want.ID] = want
	}
	seen := make(map[string]bool, len(g.components))
	for _, actual := range components {
		want, ok := wantByID[actual.ID]
		if !ok || seen[actual.ID] {
			return fail(ErrInvalidPlan, path, "%s runtime graph differs from the closed %s contract", g.name, g.release)
		}
		seen[actual.ID] = true
		compPath := path + "." + actual.ID
		if g.forbidAccelerator && actual.Accelerator != nil {
			return fail(ErrInvalidPlan, compPath+".accelerator", "%s admits no accelerator grant", g.name)
		}
		if g.moduleID != "" {
			if err := validateSandboxRuntime(g.moduleID, actual, compPath); err != nil {
				return err
			}
			if err := validateHostKernelCapabilities(g.moduleID, actual, compPath); err != nil {
				return err
			}
			if err := validateStopBehavior(g.moduleID, actual, compPath); err != nil {
				return err
			}
			if err := validatePeerNetworks(g.moduleID, actual, compPath); err != nil {
				return err
			}
		}
		got := normalizeGovernedComponent(actual, want, g)
		expected := normalizeGovernedComponent(want, want, g)
		if !reflect.DeepEqual(got, expected) {
			return fail(ErrInvalidPlan, compPath, "%s component %q differs from the closed %s contract in %s", g.name, actual.ID, g.release, firstDifferingField(got, expected))
		}
	}
	return nil
}

// firstDifferingField names the first component field that differs, so a
// catalog drift is located without printing configuration values.
func firstDifferingField(got, want selectedPaaSRuntimeComponent) string {
	gotValue, wantValue := reflect.ValueOf(got), reflect.ValueOf(want)
	for index := 0; index < gotValue.NumField(); index++ {
		if !reflect.DeepEqual(gotValue.Field(index).Interface(), wantValue.Field(index).Interface()) {
			return gotValue.Type().Field(index).Name
		}
	}
	return "an unknown field"
}

func normalizeGovernedComponent(c, want selectedPaaSRuntimeComponent, g governedComponentGraph) selectedPaaSRuntimeComponent {
	if len(c.Volumes) > 0 {
		c.Volumes = slices.Clone(c.Volumes)
		sort.Slice(c.Volumes, func(i, j int) bool { return c.Volumes[i].ID < c.Volumes[j].ID })
	}
	if g.unorderedDependsOn && len(c.DependsOn) > 1 {
		c.DependsOn = slices.Clone(c.DependsOn)
		sort.Strings(c.DependsOn)
	}
	if g.allowAnyResources && want.Resources == nil {
		c.Resources = nil
	}
	if g.ignoreCompanionDecls {
		c.CompanionEnvironment = nil
		c.CompanionSecretEnvironment = nil
	}
	if len(c.Health.Command) == 0 {
		c.Health.Command = nil
	}
	if c.PocketIDClient != nil {
		p := *c.PocketIDClient
		if len(p.CallbackURLs) == 0 {
			p.CallbackURLs = nil
		}
		if len(p.Environment) == 0 {
			p.Environment = nil
		}
		c.PocketIDClient = &p
	}
	value := reflect.ValueOf(&c).Elem()
	for index := 0; index < value.NumField(); index++ {
		field := value.Field(index)
		if (field.Kind() == reflect.Slice || field.Kind() == reflect.Map) && field.Len() == 0 {
			field.Set(reflect.Zero(field.Type()))
		}
	}
	return c
}

func governedVolume(id, target string, backup bool) selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{ID: id, Target: target, Class: "persistent", Backup: backup}
}

func governedCacheVolume(id, target string) selectedPaaSRuntimeVolume {
	return selectedPaaSRuntimeVolume{ID: id, Target: target, Class: "cache"}
}

type postgresSidecarSpec struct {
	id, network, imageRef, imageDigest string
	db, user, dataTarget               string
	secretFiles                        []selectedPaaSSecretFile
	healthCommand                      []string
	resources                          *selectedPaaSRuntimeLimits
}

// governedPostgresComponent declares a standard internal PostgreSQL sidecar
// (egress=false, persistent backed-up database volume, pg_isready probe).
func governedPostgresComponent(spec postgresSidecarSpec) selectedPaaSRuntimeComponent {
	dataTarget := spec.dataTarget
	if dataTarget == "" {
		dataTarget = "/var/lib/postgresql"
	}
	healthCmd := spec.healthCommand
	if len(healthCmd) == 0 {
		healthCmd = []string{"pg_isready", "-U", spec.user, "-d", spec.db}
	}
	c := selectedPaaSRuntimeComponent{
		ID:          spec.id,
		Role:        "database",
		Lifecycle:   "daemon",
		Image:       selectedPaaSRuntimeImage{Ref: spec.imageRef, Digest: spec.imageDigest},
		NetworkRefs: []string{spec.network},
		Environment: map[string]string{"POSTGRES_DB": spec.db, "POSTGRES_USER": spec.user},
		Volumes:     []selectedPaaSRuntimeVolume{governedVolume("database", dataTarget, true)},
		Health:      selectedPaaSRuntimeHealth{Kind: "command", Command: healthCmd},
		Resources:   spec.resources,
	}
	if len(spec.secretFiles) > 0 {
		c.SecretFiles = slices.Clone(spec.secretFiles)
	} else {
		c.SecretEnvironment = map[string]string{"POSTGRES_PASSWORD": "database-password"}
	}
	return c
}

// governedValkeyComponent declares a standard internal Valkey cache sidecar
// (egress=false, unbacked cache volume, valkey-cli ping probe).
func governedValkeyComponent(id, network, imageRef, imageDigest string, resources *selectedPaaSRuntimeLimits) selectedPaaSRuntimeComponent {
	return selectedPaaSRuntimeComponent{
		ID:          id,
		Role:        "cache",
		Lifecycle:   "daemon",
		Image:       selectedPaaSRuntimeImage{Ref: imageRef, Digest: imageDigest},
		NetworkRefs: []string{network},
		Command:     []string{"valkey-server"},
		Volumes:     []selectedPaaSRuntimeVolume{governedCacheVolume("cache", "/data")},
		Health:      selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"valkey-cli", "ping"}},
		Resources:   resources,
	}
}

// governedMariaDBComponent declares a standard internal MariaDB sidecar
// (egress=false, persistent backed-up database volume, healthcheck.sh probe).
func governedMariaDBComponent(id, network, imageRef, imageDigest, db, user string, resources *selectedPaaSRuntimeLimits) selectedPaaSRuntimeComponent {
	return selectedPaaSRuntimeComponent{
		ID:          id,
		Role:        "database",
		Lifecycle:   "daemon",
		Image:       selectedPaaSRuntimeImage{Ref: imageRef, Digest: imageDigest},
		NetworkRefs: []string{network},
		Environment: map[string]string{"MARIADB_DATABASE": db, "MARIADB_USER": user},
		SecretEnvironment: map[string]string{
			"MARIADB_PASSWORD":      "database-password",
			"MARIADB_ROOT_PASSWORD": "database-root-password",
		},
		Volumes:   []selectedPaaSRuntimeVolume{governedVolume("database", "/var/lib/mysql", true)},
		Health:    selectedPaaSRuntimeHealth{Kind: "command", Command: []string{"healthcheck.sh", "--connect", "--innodb_initialized"}},
		Resources: resources,
	}
}
