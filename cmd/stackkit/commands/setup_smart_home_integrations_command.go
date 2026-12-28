package commands

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/actionableerror"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/homegraph"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

const (
	defaultLoxoneCredentialPath = ".stackkit/loxone-credential.json"
	loxoneCredentialSchema      = "stackkit.loxone-credential/v1" // #nosec G101 -- This is a credential document schema identifier, not a credential.

	smartHomeIntegrationInvalid      = "smart_home_integration_request_invalid"
	smartHomeIntegrationUnavailable  = "smart_home_integration_connector_unavailable"
	smartHomeIntegrationConfigFailed = "smart_home_integration_configure_failed"
	smartHomeIntegrationDirectOnly   = "smart_home_integration_direct_read_only"
)

// loxoneCredentialDocument is the on-node Miniserver access. It is read from a
// private workspace file and never leaves the node. It is omitted from results
// and from all error messages. CAPEM optionally pins the Miniserver's
// self-signed certificate.
type loxoneCredentialDocument struct {
	SchemaVersion string `json:"schemaVersion"`
	BaseURL       string `json:"baseUrl"`
	User          string `json:"user"`
	Password      string `json:"password"`
	CAPEM         string `json:"caPem,omitempty"`
}

type smartHomeIntegrationFailure struct {
	reason   string
	message  string
	guidance string
	retry    bool
}

func (e *smartHomeIntegrationFailure) Error() string { return e.reason + ": " + e.message }

func (e *smartHomeIntegrationFailure) ActionableError() actionableerror.Contract {
	return actionableerror.New("stackkit_command_failed", e.reason, e.message, []string{e.guidance}, e.retry)
}

func (e *smartHomeIntegrationFailure) ActionableStatus() string { return "failed" }

func newSmartHomeIntegrationsCommand(dependencies *homeAssistantConnectorDependencies) *cobra.Command {
	command := &cobra.Command{
		Use:         "smart-home-integrations",
		Short:       "Inspect and configure Smart Home ecosystem integrations alongside Home Assistant",
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		Long:        "Inspect live per-ecosystem state and run owner-approved native Home Assistant configuration for Samsung SmartThings, Loxone, KNX, Google Home (exposure, Assistant SDK, Nest), Apple HomeKit (Bridge vs Device) and Matter. Reuses the verified Home Assistant connector custody or a standalone local owner credentials file; reads a Loxone Miniserver directly and read-only.",
	}
	command.AddCommand(
		newSmartHomeIntegrationsInspectCommand(dependencies),
		newSmartHomeIntegrationsConfigureCommand(dependencies),
	)
	return command
}

func newSmartHomeIntegrationsInspectCommand(dependencies *homeAssistantConnectorDependencies) *cobra.Command {
	var workload, ecosystem, requestFile, operationID, credentialsFile, loxoneCredentialFile string
	var probeLoxone, outputJSON bool
	command := &cobra.Command{
		Use:         "inspect",
		Short:       "Read verified per-ecosystem integration state, prerequisites and active flows (read-only)",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if workload != "smart-home" || !outputJSON {
				return errors.New("smart-home-integrations inspect requires --workload smart-home and --json")
			}
			filter, err := appsetup.ValidateSmartHomeEcosystemFilter(ecosystem)
			if err != nil {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  err.Error(),
					guidance: "Use --ecosystem all or one of: smartthings, loxone, knx, google-home, apple-homekit, matter.",
				})
			}
			useConnector := requestFile != "" || operationID != ""
			useOwnerFile := credentialsFile != ""
			if useConnector && useOwnerFile {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "select either the verified connector (--request-file + --operation-id) or --credentials-file, not both",
					guidance: "Pass --request-file and --operation-id for connector custody, or --credentials-file for standalone owner access.",
				})
			}
			if useConnector && (requestFile == "" || operationID == "") {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "connector custody requires both --request-file and --operation-id",
					guidance: "Provide the ensure request and operation ID of the active Home Assistant connector.",
				})
			}
			if !useConnector && !useOwnerFile && filter != appsetup.EcosystemLoxone {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "inspecting Home Assistant integrations requires connector custody (--request-file + --operation-id) or --credentials-file",
					guidance: "Provide the active Home Assistant connector request + operation ID, or standalone owner credentials file (only --ecosystem loxone can inspect direct Miniserver custody without Home Assistant).",
				})
			}
			workspace := getWorkDir()
			ctx, cancel := context.WithTimeout(commandContext(cmd), 3*time.Minute)
			defer cancel()

			var loxoneObs *appsetup.LoxoneDirectObservation
			if filter == "all" || filter == appsetup.EcosystemLoxone {
				loxPath := strings.TrimSpace(loxoneCredentialFile)
				if loxPath == "" {
					loxPath = defaultLoxoneCredentialPath
				}
				obs := observeDirectLoxoneCustody(ctx, workspace, loxPath, probeLoxone)
				loxoneObs = &obs
			}

			if !useConnector && !useOwnerFile && filter == appsetup.EcosystemLoxone {
				result := appsetup.BuildDirectLoxoneInspectResult(loxoneObs)
				return writeCommandResult(cmd, cmd.CommandPath(), result)
			}

			var result appsetup.SmartHomeIntegrationsInspectResult
			err = withSmartHomeAssistantSession(ctx, workspace, workload, requestFile, operationID, credentialsFile, dependencies, func(client *http.Client, origin, token, version string, target appsetup.HomeAssistantIntegrationTarget) error {
				observed, inspectErr := appsetup.InspectHomeAssistantIntegrations(ctx, client, origin, token, version, target, filter, loxoneObs)
				if inspectErr != nil {
					return &smartHomeIntegrationFailure{
						reason:   smartHomeIntegrationUnavailable,
						message:  inspectErr.Error(),
						guidance: "Verify that Home Assistant is running and the connector or owner session is valid, then retry.",
						retry:    true,
					}
				}
				observed.AuthSource = target.AuthSource
				result = observed
				return nil
			})
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			return writeCommandResult(cmd, cmd.CommandPath(), result)
		},
	}
	command.Flags().StringVar(&workload, "workload", "smart-home", "Exact local workload; only smart-home is admitted")
	command.Flags().StringVar(&ecosystem, "ecosystem", "all", "Ecosystem to inspect: all, smartthings, loxone, knx, google-home, apple-homekit, or matter")
	command.Flags().StringVar(&requestFile, "request-file", "", "Workspace-relative private metadata-only Home Assistant connector ensure request JSON")
	command.Flags().StringVar(&operationID, "operation-id", "", "Exact stable connector setup operation identity paired with --request-file")
	command.Flags().StringVar(&credentialsFile, "credentials-file", "", "Standalone Standard Mode private Home Assistant owner credentials JSON (mutually exclusive with --request-file)")
	command.Flags().StringVar(&loxoneCredentialFile, "loxone-credential-file", "", "Workspace-relative private stackkit.loxone-credential/v1 JSON (defaults to .stackkit/loxone-credential.json)")
	command.Flags().BoolVar(&probeLoxone, "probe-loxone", false, "Perform an explicit read-only HTTPS GET /data/LoxAPP3.json structure count check against the Loxone Miniserver")
	command.Flags().BoolVar(&outputJSON, "json", false, "Emit the stackkit.smart-home-integrations-result/v1 result")
	return command
}

func newSmartHomeIntegrationsConfigureCommand(dependencies *homeAssistantConnectorDependencies) *cobra.Command {
	var workload, requestFile, operationID, credentialsFile, integrationFile string
	var ownerApproved, outputJSON bool
	command := &cobra.Command{
		Use:         "configure",
		Short:       "Run an owner-approved native Home Assistant integration setup step and verify per-ecosystem readback",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noDeployObservabilityAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !ownerApproved {
				return errors.New("smart-home-integrations configure requires --owner-approve")
			}
			if workload != "smart-home" || integrationFile == "" || !outputJSON {
				return errors.New("smart-home-integrations configure requires --workload smart-home, --integration-file, --owner-approve and --json")
			}
			useConnector := requestFile != "" || operationID != ""
			useOwnerFile := credentialsFile != ""
			if useConnector == useOwnerFile {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "configure requires either verified connector custody (--request-file + --operation-id) or --credentials-file",
					guidance: "Provide --request-file and --operation-id for connector custody, or --credentials-file for standalone owner access.",
				})
			}
			if useConnector && (requestFile == "" || operationID == "") {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "connector custody requires both --request-file and --operation-id",
					guidance: "Provide the ensure request and operation ID of the active Home Assistant connector.",
				})
			}
			workspace := getWorkDir()
			var req appsetup.SmartHomeIntegrationConfigureRequest
			if err := readNativeSetupCredentialJSON(workspace, integrationFile, &req); err != nil {
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationInvalid,
					message:  "integration request file is not readable as a private closed JSON object",
					guidance: "Provide a workspace-relative mode-0600 " + appsetup.SmartHomeIntegrationRequestSchema + " file.",
				})
			}
			defer req.Zero()
			if err := appsetup.ValidateSmartHomeIntegrationConfigureRequest(req); err != nil {
				reason := smartHomeIntegrationInvalid
				if req.Ecosystem == appsetup.EcosystemLoxone {
					reason = smartHomeIntegrationDirectOnly
				}
				return machineAwareCommandError(cmd, &smartHomeIntegrationFailure{
					reason:   reason,
					message:  err.Error(),
					guidance: "Review the ecosystem path, prerequisites and least-privilege inputs in the Smart Home ecosystem-integrations skill.",
				})
			}
			ctx, cancel := context.WithTimeout(commandContext(cmd), 3*time.Minute)
			defer cancel()

			var result appsetup.SmartHomeIntegrationsInspectResult
			err := withSmartHomeAssistantSession(ctx, workspace, workload, requestFile, operationID, credentialsFile, dependencies, func(client *http.Client, origin, token, version string, target appsetup.HomeAssistantIntegrationTarget) error {
				configured, configErr := appsetup.ConfigureHomeAssistantIntegration(ctx, client, origin, token, version, target, req)
				if configErr != nil {
					return &smartHomeIntegrationFailure{
						reason:   smartHomeIntegrationConfigFailed,
						message:  configErr.Error(),
						guidance: "Run stackkit setup smart-home-integrations inspect --json with the same connector or owner file. Check the reported prerequisites before retrying.",
						retry:    true,
					}
				}
				configured.AuthSource = target.AuthSource
				result = configured
				return nil
			})
			if err != nil {
				return machineAwareCommandError(cmd, err)
			}
			return writeCommandResult(cmd, cmd.CommandPath(), result)
		},
	}
	command.Flags().StringVar(&workload, "workload", "smart-home", "Exact local workload; only smart-home is admitted")
	command.Flags().StringVar(&integrationFile, "integration-file", "", "Workspace-relative private stackkit.smart-home-integration-request/v1 JSON (mode 0600)")
	command.Flags().StringVar(&requestFile, "request-file", "", "Workspace-relative private metadata-only Home Assistant connector ensure request JSON")
	command.Flags().StringVar(&operationID, "operation-id", "", "Exact stable connector setup operation identity paired with --request-file")
	command.Flags().StringVar(&credentialsFile, "credentials-file", "", "Standalone Standard Mode private Home Assistant owner credentials JSON (mutually exclusive with --request-file)")
	command.Flags().BoolVar(&ownerApproved, "owner-approve", false, "Approve this Plan-bound Smart Home integration configuration step")
	command.Flags().BoolVar(&outputJSON, "json", false, "Emit the stackkit.smart-home-integrations-result/v1 result")
	return command
}

// withSmartHomeAssistantSession authenticates to the exact applied Home
// Assistant deployment via either the verified Guard-bound connector custody
// (preferred) or an explicit standalone local owner credentials file. No
// credential or token ever leaves this callback.
func withSmartHomeAssistantSession(
	ctx context.Context,
	workspace, workload, requestFile, operationID, credentialsFile string,
	dependencies *homeAssistantConnectorDependencies,
	body func(client *http.Client, origin, token, version string, target appsetup.HomeAssistantIntegrationTarget) error,
) error {
	// Both routes below verify the managed Home Assistant Container.
	// Its bridge network does not offer a host mDNS or HAP listener unless the
	// opt-in private homekit-bridge-lan companion is materialized in the bundle.
	target := func(d nativehost.SelectedPaaSWorkloadDeployment, source string) appsetup.HomeAssistantIntegrationTarget {
		homeKitBridgeIP := ""
		if parsed, parseErr := architecturev2renderer.ParseHomeAssistantWorkloadBundle(d.Bundle); parseErr == nil {
			homeKitBridgeIP = parsed.HomeKitBridgeIP
		}
		return appsetup.HomeAssistantIntegrationTarget{
			Workspace: workspace, InstanceRef: d.InstanceRef,
			ArtifactDigest: d.ArtifactDigest, AuthSource: source,
			ConnectorOperationID: operationID, ManagedBridge: true,
			HomeKitBridgeLANIP: homeKitBridgeIP,
		}
	}
	if requestFile != "" {
		var document homeAssistantConnectorDocument
		if err := readNativeSetupCredentialJSON(workspace, requestFile, &document); err != nil {
			return &smartHomeIntegrationFailure{
				reason:   smartHomeIntegrationInvalid,
				message:  "connector request is not readable",
				guidance: "Provide the workspace-relative private connector ensure request used for the connector setup.",
			}
		}
		if document.SchemaVersion != homeAssistantConnectorRequestSchema || document.Connector.Action != "ensure" {
			return &smartHomeIntegrationFailure{
				reason:   smartHomeIntegrationInvalid,
				message:  "connector request must be an ensure request",
				guidance: "Provide the connector ensure request of the active Home Assistant connector.",
			}
		}
		raw, err := json.Marshal(document)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(raw)
		intent := "sha256:" + hex.EncodeToString(digest[:])
		var callbackErr error
		_, err = runVerifiedHomeAssistantConnector(ctx, workspace, workload, operationID, intent, document.Connector, dependencies, func(v verifiedHomeAssistantConnector) error {
			if !v.active {
				return &smartHomeIntegrationFailure{
					reason:   smartHomeIntegrationUnavailable,
					message:  "the Home Assistant connector is not active",
					guidance: "Set up and verify the Home Assistant connector first.",
					retry:    true,
				}
			}
			return v.withHTTP(ctx, workspace, v.deployment, func(client *http.Client, origin string) error {
				return appsetup.WithHomeAssistantConnectorCredential(ctx, client, v.request, origin, v.deployment.Release, func(token string) error {
					callbackErr = body(client, origin, token, v.deployment.Release, target(v.deployment, "home-assistant-connector"))
					return callbackErr
				})
			})
		})
		if callbackErr != nil {
			return callbackErr
		}
		if err != nil {
			var failure *smartHomeIntegrationFailure
			if errors.As(err, &failure) {
				return err
			}
			return &smartHomeIntegrationFailure{
				reason:   smartHomeIntegrationUnavailable,
				message:  "the verified Home Assistant connector could not be used",
				guidance: "Verify the Home Assistant connector and retry.",
				retry:    true,
			}
		}
		return nil
	}

	// Standalone Standard Mode owner credentials file path.
	var credentials homeAssistantSetupCredentials
	if err := readNativeSetupCredentialJSON(workspace, credentialsFile, &credentials); err != nil {
		return &smartHomeIntegrationFailure{
			reason:   smartHomeIntegrationInvalid,
			message:  "Home Assistant owner credentials file is not readable",
			guidance: "Provide the workspace-relative private .stackkit/setup/home-assistant-owner.json file.",
		}
	}
	defer func() { credentials.Password = "" }()

	initial, err := inspectNativeV2AppliedAuthority(ctx, workspace, specFile)
	if err != nil {
		return &smartHomeIntegrationFailure{
			reason:   smartHomeIntegrationUnavailable,
			message:  "applied StackKit authority is unavailable",
			guidance: "Apply and set up the smart-home workload first.",
		}
	}
	return withArchitectureV2OutputLock(workspace, initial.OutputRoot, func(_ *confinedfs.Transaction, _ *confinedfs.OutputLock) error {
		current, err := inspectNativeV2AppliedAuthority(ctx, workspace, specFile)
		if err != nil {
			return err
		}
		if initial.Plan.Binding() != current.Plan.Binding() || initial.Lineage != current.Lineage {
			return errors.New("Smart Home setup authority changed while acquiring the output lock")
		}
		deployment, err := nativeAppliedWorkloadDeployment(current, workload)
		if err != nil {
			return err
		}
		if _, err := architecturev2renderer.ParseHomeAssistantWorkloadBundle(deployment.Bundle); err != nil || deployment.ModuleRef != "stackkits-home-assistant-runtime" {
			return &smartHomeIntegrationFailure{
				reason:   smartHomeIntegrationUnavailable,
				message:  "Standalone integration setup requires an applied Home Assistant Container workload.",
				guidance: "For openHAB use Main UI to configure Things and bindings. For an external hub use its authorized connection.",
			}
		}
		if _, err := nativeApplicationSetupAdapter(deployment); err != nil {
			return err
		}
		withHTTP := nativehost.WithStandaloneComposeReadOnlyHTTP
		if dependencies != nil && dependencies.withHTTP != nil {
			withHTTP = dependencies.withHTTP
		}
		return withHTTP(ctx, workspace, deployment, func(client *http.Client, origin string) error {
			return appsetup.WithHomeAssistantOwnerSession(ctx, client, origin, credentials.Username, credentials.Password, deployment.Release, func(token, observedVersion string) error {
				return body(client, origin, token, observedVersion, target(deployment, "home-assistant-owner-file"))
			})
		})
	})
}

// observeDirectLoxoneCustody inspects the node-local Loxone credential file
// without ever leaking its contents, and optionally probes `/data/LoxAPP3.json`
// read-only when probe is explicitly true.
func observeDirectLoxoneCustody(ctx context.Context, workspace, relPath string, probe bool) appsetup.LoxoneDirectObservation {
	obs := appsetup.LoxoneDirectObservation{
		CredentialFilePath: filepath.ToSlash(relPath),
		Probed:             probe,
	}
	if !filepath.IsLocal(relPath) {
		obs.Diagnostic = "Loxone credential path must be workspace-relative"
		return obs
	}
	if _, err := os.Lstat(filepath.Join(workspace, filepath.FromSlash(relPath))); errors.Is(err, os.ErrNotExist) {
		return obs
	} else if err != nil {
		obs.Diagnostic = "Loxone credential file could not be stat'd"
		return obs
	}
	obs.CredentialFilePresent = true
	var cred loxoneCredentialDocument
	if err := readNativeSetupCredentialJSON(workspace, relPath, &cred); err != nil {
		obs.Diagnostic = "Loxone credential file is not a valid private mode-0600 JSON object"
		return obs
	}
	defer func() { cred.Password = "" }()
	if cred.SchemaVersion != loxoneCredentialSchema || strings.TrimSpace(cred.BaseURL) == "" || strings.TrimSpace(cred.User) == "" || strings.TrimSpace(cred.Password) == "" {
		obs.Diagnostic = "Loxone credential file requires schemaVersion " + loxoneCredentialSchema + ", baseUrl, user and password"
		return obs
	}
	obs.HTTPSBaseURL = strings.HasPrefix(strings.ToLower(strings.TrimSpace(cred.BaseURL)), "https://")
	obs.CAPinned = strings.TrimSpace(cred.CAPEM) != ""
	if !obs.HTTPSBaseURL {
		obs.Diagnostic = "Loxone baseUrl must use https://"
		return obs
	}
	client, err := loxoneHTTPClient(cred.CAPEM)
	if err != nil {
		obs.Diagnostic = "caPem in Loxone credential file is not a valid PEM certificate"
		return obs
	}
	obs.CredentialFileValid = true
	if !probe {
		return obs
	}
	raw, err := homegraph.FetchLoxoneStructure(ctx, client, cred.BaseURL, cred.User, cred.Password)
	if err != nil {
		obs.Diagnostic = "Read-only Loxone /data/LoxAPP3.json probe failed"
		return obs
	}
	counts, err := homegraph.ParseLoxoneStructure(raw)
	if err != nil {
		obs.Diagnostic = fmt.Sprintf("Loxone structure file could not be parsed: %v", err)
		return obs
	}
	obs.ProbeSucceeded = true
	obs.RoomsObserved = counts.Rooms
	obs.ControlsObserved = counts.Controls
	return obs
}

// loxoneHTTPClient returns nil (default TLS 1.2+ client) without a pinned
// certificate, or a client that trusts exactly the supplied PEM certificate.
func loxoneHTTPClient(caPEM string) (*http.Client, error) {
	if caPEM == "" {
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(caPEM)) {
		return nil, errors.New("invalid certificate")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: 30 * time.Second, Transport: transport}, nil
}
