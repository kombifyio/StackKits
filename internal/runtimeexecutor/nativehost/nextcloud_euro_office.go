package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/kombifyio/stackkits/internal/appsetup"
)

const nextcloudWorkloadModuleRef = "stackkits-nextcloud-runtime"

var nextcloudTrustedDomainPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}(:[0-9]{1,5})?$`)

// StandaloneComposeNextcloud runs the closed Nextcloud `occ` and custom
// app archive operations for Office and Pocket ID inside the admitted
// standalone Compose `files=nextcloud` deployment. Every call verifies
// persisted Compose custody; secret material travels only over stdin and never
// enters command arguments, logs, or returned diagnostics.
type StandaloneComposeNextcloud struct {
	operations *osStandaloneComposeWorkloadOperations
	project    standaloneComposeProject
}

// NewStandaloneComposeNextcloud admits the exact Nextcloud deployment
// with its persisted Compose custody intact.
func NewStandaloneComposeNextcloud(ctx context.Context, workspace string, deployment SelectedPaaSWorkloadDeployment) (*StandaloneComposeNextcloud, error) {
	if deployment.ModuleRef != nextcloudWorkloadModuleRef {
		return nil, errors.New("Nextcloud setup belongs only to the Nextcloud Files workload")
	}
	operations, err := NewOSStandaloneComposeWorkloadOperations(workspace)
	if err != nil {
		return nil, err
	}
	o, ok := operations.(*osStandaloneComposeWorkloadOperations)
	if !ok {
		return nil, errors.New("standalone Compose operations have an unexpected implementation")
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return nil, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return nil, err
	}
	if _, found := standaloneComposeComponent(project.bundle.Components, "nextcloud"); !found || project.bundle.ModuleRef != nextcloudWorkloadModuleRef {
		return nil, errors.New("the Nextcloud bundle has no nextcloud component")
	}
	return &StandaloneComposeNextcloud{operations: o, project: project}, nil
}

// Status reads `occ status --output=json` inside the Nextcloud container.
func (h *StandaloneComposeNextcloud) Status(ctx context.Context) (appsetup.NextcloudStatus, error) {
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "status", "--output=json")
	if err != nil {
		return appsetup.NextcloudStatus{}, fmt.Errorf("run Nextcloud occ status: %w", err)
	}
	var status appsetup.NextcloudStatus
	if err := json.Unmarshal(bytes.TrimSpace(raw), &status); err != nil {
		return appsetup.NextcloudStatus{}, errors.New("Nextcloud occ status returned invalid JSON")
	}
	return status, nil
}

// AppList reads `occ app:list --output=json` inside the Nextcloud container.
func (h *StandaloneComposeNextcloud) AppList(ctx context.Context) (appsetup.NextcloudAppList, error) {
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "app:list", "--output=json")
	if err != nil {
		return appsetup.NextcloudAppList{}, fmt.Errorf("run Nextcloud occ app:list: %w", err)
	}
	var list appsetup.NextcloudAppList
	if err := json.Unmarshal(bytes.TrimSpace(raw), &list); err != nil {
		return appsetup.NextcloudAppList{}, errors.New("Nextcloud occ app:list returned invalid JSON")
	}
	return list, nil
}

// InstallConnectorArchive validates the pinned eurooffice release tarball in
// memory, streams it over stdin into /var/www/html/custom_apps as www-data,
// and enables the eurooffice app.
func (h *StandaloneComposeNextcloud) InstallConnectorArchive(ctx context.Context, archive []byte) error {
	if err := appsetup.ValidateEuroOfficeConnectorArchive(archive); err != nil {
		return err
	}
	if _, err := h.execWWWData(ctx, bytes.NewReader(archive), "tar", "-xzf", "-", "-C", "/var/www/html/custom_apps"); err != nil {
		return fmt.Errorf("extract pinned eurooffice connector into Nextcloud custom_apps: %w", err)
	}
	return h.EnableConnectorApp(ctx)
}

// EnableConnectorApp runs `occ app:enable eurooffice`.
func (h *StandaloneComposeNextcloud) EnableConnectorApp(ctx context.Context) error {
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "app:enable", appsetup.EuroOfficeConnectorAppID); err != nil {
		return fmt.Errorf("enable Nextcloud %s app: %w", appsetup.EuroOfficeConnectorAppID, err)
	}
	return nil
}

// EnsureTrustedDomains preserves all existing trusted_domains entries and
// appends any missing required hostnames at unused numeric indices.
func (h *StandaloneComposeNextcloud) EnsureTrustedDomains(ctx context.Context, domains ...string) error {
	for _, domain := range domains {
		if !nextcloudTrustedDomainPattern.MatchString(domain) {
			return fmt.Errorf("trusted domain %q has an invalid hostname syntax", domain)
		}
	}
	existing := map[string]bool{}
	nextIndex := 0
	// Never guess index zero if the read failed or returned an unexpected
	// shape. Sparse config arrays are JSON objects in PHP.
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:get", "trusted_domains", "--output=json")
	if err != nil {
		return fmt.Errorf("read existing Nextcloud trusted domains: %w", err)
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil && list != nil {
		for _, entry := range list {
			existing[strings.ToLower(strings.TrimSpace(entry))] = true
		}
		nextIndex = len(list)
	} else {
		var indexed map[string]string
		if err := json.Unmarshal(raw, &indexed); err != nil || indexed == nil {
			return errors.New("Nextcloud trusted domains are unreadable")
		}
		for key, entry := range indexed {
			n, err := strconv.ParseUint(key, 10, 31)
			if err != nil {
				return errors.New("Nextcloud trusted domain index is invalid")
			}
			existing[strings.ToLower(strings.TrimSpace(entry))] = true
			nextIndex = max(nextIndex, int(n)+1)
		}
	}
	for _, domain := range domains {
		if existing[strings.ToLower(domain)] {
			continue
		}
		if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:set", "trusted_domains", strconv.Itoa(nextIndex), "--value="+domain); err != nil {
			return fmt.Errorf("append trusted domain %q: %w", domain, err)
		}
		existing[strings.ToLower(domain)] = true
		nextIndex++
	}
	return nil
}

// SetOverwriteCLIURL sets Nextcloud's overwrite.cli.url to the validated HTTPS origin.
func (h *StandaloneComposeNextcloud) SetOverwriteCLIURL(ctx context.Context, origin string) error {
	if !strings.HasPrefix(origin, "https://") || strings.ContainsAny(origin, " \t\r\n") {
		return errors.New("overwrite.cli.url must be a clean HTTPS origin")
	}
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:system:set", "overwrite.cli.url", "--value="+origin); err != nil {
		return fmt.Errorf("set Nextcloud overwrite.cli.url: %w", err)
	}
	return nil
}

// ImportConnectorConfig pipes the closed eurooffice app configuration JSON
// (including jwt_secret) over stdin to `occ config:import`, zeroes the buffer,
// and marks jwt_secret sensitive without passing any secret in arguments.
func (h *StandaloneComposeNextcloud) ImportConnectorConfig(ctx context.Context, cfg appsetup.NextcloudEuroOfficeConfig, jwtSecret []byte) error {
	if len(jwtSecret) < appsetup.EuroOfficeJWTSecretMinLen {
		return errors.New("Euro-Office JWT secret is shorter than the upstream 32-character minimum")
	}
	payload, err := json.Marshal(map[string]any{
		"apps": map[string]any{
			appsetup.EuroOfficeConnectorAppID: map[string]string{
				"DocumentServerUrl":         cfg.DocumentServerURL,
				"DocumentServerInternalUrl": cfg.DocumentServerInternalURL,
				"StorageUrl":                cfg.StorageURL,
				"jwt_header":                cfg.JWTHeader,
				"jwt_secret":                string(jwtSecret),
			},
		},
	})
	if err != nil {
		return errors.New("cannot encode Nextcloud eurooffice configuration")
	}
	defer clear(payload)
	if _, err := h.execWWWData(ctx, bytes.NewReader(payload), "php", "/var/www/html/occ", "config:import"); err != nil {
		// Never include raw command output here so no secret bytes can ever leak.
		return errors.New("Nextcloud occ config:import failed while configuring eurooffice")
	}
	if _, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:app:set", appsetup.EuroOfficeConnectorAppID, "jwt_secret", "--sensitive", "--no-interaction"); err != nil {
		return errors.New("Nextcloud could not mark eurooffice jwt_secret as sensitive")
	}
	return nil
}

// ReadbackConnectorConfig reads back ONLY non-secret eurooffice configuration
// keys and the enabled app version (never jwt_secret).
func (h *StandaloneComposeNextcloud) ReadbackConnectorConfig(ctx context.Context) (appsetup.NextcloudEuroOfficeReadback, error) {
	apps, err := h.AppList(ctx)
	if err != nil {
		return appsetup.NextcloudEuroOfficeReadback{}, err
	}
	version, enabled := apps.Enabled[appsetup.EuroOfficeConnectorAppID]
	getAppConfig := func(key string) (string, error) {
		raw, getErr := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "config:app:get", appsetup.EuroOfficeConnectorAppID, key)
		if getErr != nil {
			return "", fmt.Errorf("read Nextcloud %s setting %s: %w", appsetup.EuroOfficeConnectorAppID, key, getErr)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	docURL, err := getAppConfig("DocumentServerUrl")
	if err != nil {
		return appsetup.NextcloudEuroOfficeReadback{}, err
	}
	docInternalURL, err := getAppConfig("DocumentServerInternalUrl")
	if err != nil {
		return appsetup.NextcloudEuroOfficeReadback{}, err
	}
	storageURL, err := getAppConfig("StorageUrl")
	if err != nil {
		return appsetup.NextcloudEuroOfficeReadback{}, err
	}
	jwtHeader, err := getAppConfig("jwt_header")
	if err != nil {
		return appsetup.NextcloudEuroOfficeReadback{}, err
	}
	return appsetup.NextcloudEuroOfficeReadback{
		Enabled:                   enabled,
		Version:                   version,
		DocumentServerURL:         docURL,
		DocumentServerInternalURL: docInternalURL,
		StorageURL:                storageURL,
		JWTHeader:                 jwtHeader,
	}, nil
}

// CheckDocumentServer runs the upstream `occ eurooffice:documentserver --check`
// live round-trip verification (healthcheck + JWT version + callback/convert).
func (h *StandaloneComposeNextcloud) CheckDocumentServer(ctx context.Context) (appsetup.NextcloudEuroOfficeCheckResult, error) {
	raw, err := h.execWWWData(ctx, nil, "php", "/var/www/html/occ", "eurooffice:documentserver", "--check")
	if err != nil {
		return appsetup.NextcloudEuroOfficeCheckResult{}, fmt.Errorf("occ eurooffice:documentserver --check failed: %w", err)
	}
	return appsetup.ParseEuroOfficeDocumentServerCheckOutput(string(raw))
}

func (h *StandaloneComposeNextcloud) execWWWData(ctx context.Context, stdin io.Reader, command ...string) ([]byte, error) {
	if err := h.operations.verifyPersisted(h.project); err != nil {
		return nil, err
	}
	args := []string{
		"compose", "--project-name", h.project.name, "--env-file", filepath.Join(h.project.directory, ".env"),
		"-f", filepath.Join(h.project.directory, "compose.yaml"),
		"exec", "-T", "-u", "www-data", "nextcloud",
	}
	args = append(args, command...)
	if stdin != nil {
		inputRunner, ok := h.operations.runner.(interface {
			RunWithInput(context.Context, []string, string, io.Reader) ([]byte, error)
		})
		if !ok {
			return nil, errors.New("standalone Compose runner does not support stdin secret piping")
		}
		return inputRunner.RunWithInput(ctx, args, h.project.directory, stdin)
	}
	return h.operations.runner.Run(ctx, args, h.project.directory)
}
