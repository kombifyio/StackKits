package applicationlifecycle

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/backupcustody"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
)

const (
	SetupResultAPIVersion = "stackkit.application-setup-result/v1"

	// VaultOwnerInviteActionRef is the sole action allowed to persist the
	// preparation facts below. They describe server-side invitation metadata;
	// neither fact proves personal login or client-side decryption.
	VaultOwnerInviteActionRef = resolvedplan.VaultOwnerInviteActionRef
	// ImmichAddOnAPIKeyActionRef issues an add-on API key through the verified
	// Immich administrator; its result records the issued key, not an account.
	ImmichAddOnAPIKeyActionRef   = "immich-add-on-api-key"
	ImmichAddOnAPIKeyPreparation = "immich-api-key-issued"
	// NextcloudEuroOfficeSetupActionRef installs/configures the pinned upstream
	// eurooffice Nextcloud connector app and verifies the live DocumentServer
	// connection; its receipt records only non-secret URLs, versions and check facts.
	NextcloudEuroOfficeSetupActionRef = "nextcloud-euro-office-setup"
	NextcloudEuroOfficePreparation    = "nextcloud-euro-office-connected"
	NtfyLiveDeliveryActionRef         = "ntfy-live-delivery-check"
	NtfyLiveDeliveryPreparation       = "ntfy-live-delivery-verified"
	WikiStarterSetupActionRef         = "wiki-starter-setup"
	WikiStarterSetupPreparation       = "wiki-starter-verified"
	AdguardHomePolicyActionRef        = "adguard-home-policy-check"
	AdguardHomePolicyPreparation      = "adguard-home-policy-verified"
	PiholeFilterListsActionRef        = "pihole-filter-lists-check"
	PiholeFilterListsPreparation      = "pihole-filter-lists-verified"
	// ComfyUIModelDownloadActionRef installs a reviewed model preset. ComfyUI
	// has no accounts, so no administrator login is verified; the result
	// records the preset (Preparation "model-preset-<id>").
	ComfyUIModelDownloadActionRef = "comfyui-model-download"
	ComfyUIModelPresetPreparation = "model-preset-"
	// OllamaModelsActionRef is the Private AI model manager. It has no
	// account; the result records the operation (Preparation
	// "ollama-models-<list|pull|remove>").
	OllamaModelsActionRef   = "ollama-models"
	OllamaModelsPreparation = "ollama-models-"
	// KombifyAIConnectorEnabledPreparation and KombifyAIConnectorDisabled-
	// Preparation report `stackkit setup ai-connect`. It changes the owner's
	// intent (connector token custody and the kombify-connector setting) ahead
	// of the next apply, so it observes no application and seals no setup
	// receipt; the next apply records the connector like any component.
	KombifyAIConnectorEnabledPreparation  = "kombify-ai-connector-enabled"
	KombifyAIConnectorDisabledPreparation = "kombify-ai-connector-disabled"
	VaultOwnerPreparationInvited          = "owner-invited"
	VaultOwnerPreparationRegistered       = "owner-registered"
	OwnerEmailVerificationPending         = "pending"
	OwnerEmailVerificationVerified        = "verified"
)

// HomeAssistantConnectorDeployment contains the local facts observed by the node.
// External resource/revision remain correlation in Issuer.RequestedBinding.
type HomeAssistantConnectorDeployment struct {
	Node        localevidence.LocalBinding `json:"node"`
	InstanceRef string                     `json:"instanceRef"`
	ContainerID string                     `json:"containerId"`
	ImageDigest string                     `json:"imageDigest"`
}
type HomeAssistantConnectorObservation struct {
	MCPSetup                string                                  `json:"mcpSetup,omitempty"`
	Issuer                  appsetup.HomeAssistantConnectorEvidence `json:"issuer"`
	VerifiedLocalDeployment HomeAssistantConnectorDeployment        `json:"verifiedLocalDeployment"`
}

// HomeAssistantMQTTObservation binds the upstream effect to the broker artifact
// admitted by the same Plan and signed Apply as the Home Assistant setup.
type HomeAssistantMQTTObservation struct {
	BrokerWorkloadRef    string                             `json:"brokerWorkloadRef"`
	BrokerArtifactDigest string                             `json:"brokerArtifactDigest"`
	Integration          appsetup.HomeAssistantMQTTEvidence `json:"integration"`
}

// EmbyOwnerObservation is the credential-free readback of the verified Emby
// administrator and library readiness. No password or access token enters it;
// it records only the observed library count and whether the owner-custodied
// read-only media folder is bound to a library. Playback is never claimed.
type EmbyOwnerObservation struct {
	LibraryCount     int  `json:"libraryCount"`
	MediaFolderBound bool `json:"mediaFolderBound"`
}

// NextcloudEuroOfficeObservation binds the verified upstream eurooffice
// connector configuration and live round-trip check to the Nextcloud artifact
// admitted by the same Plan and signed Apply as the files-office setup.
// No JWT secret or credential ever enters this structure.
type NextcloudEuroOfficeObservation struct {
	NextcloudWorkloadRef    string `json:"nextcloudWorkloadRef"`
	NextcloudArtifactDigest string `json:"nextcloudArtifactDigest"`
	ConnectorAppID          string `json:"connectorAppId"`
	ConnectorVersion        string `json:"connectorVersion"`
	DocumentServerURL       string `json:"documentServerUrl"`
	DocumentServerInternal  string `json:"documentServerInternalUrl"`
	StorageURL              string `json:"storageUrl"`
	JWTHeader               string `json:"jwtHeader"`
	DocumentServerVersion   string `json:"documentServerVersion"`
	InstalledFresh          bool   `json:"installedFresh"`
	ExistingPreserved       bool   `json:"existingPreserved"`
	ConnectionCheckVerified bool   `json:"connectionCheckVerified"`
}

// NextcloudOIDCObservation binds the verified upstream oidc_login provider
// setup, CA bundle path, and live PKCE login-initiation check to the applied
// files=nextcloud workload. No client secret ever enters this structure.
type NextcloudOIDCObservation struct {
	AppID              string `json:"appId"`
	AppVersion         string `json:"appVersion"`
	ProviderIdentifier string `json:"providerIdentifier"`
	ClientID           string `json:"clientId"`
	DiscoveryEndpoint  string `json:"discoveryEndpoint"`
	CallbackURL        string `json:"callbackUrl"`
	CABundlePath       string `json:"caBundlePath"`
	InstalledFresh     bool   `json:"installedFresh"`
	ExistingPreserved  bool   `json:"existingPreserved"`
	LoginFlowVerified  bool   `json:"loginFlowVerified"`
}

// SetupResult is a secret-free observation of the application API. It is
// evidence for the existing application lifecycle, not a second setup state.
type SetupResult struct {
	HomeAssistantMQTT      *HomeAssistantMQTTObservation      `json:"homeAssistantMqtt,omitempty"`
	HomeAssistantConnector *HomeAssistantConnectorObservation `json:"homeAssistantConnector,omitempty"`
	EmbyOwner              *EmbyOwnerObservation              `json:"embyOwner,omitempty"`
	NextcloudEuroOffice    *NextcloudEuroOfficeObservation    `json:"nextcloudEuroOffice,omitempty"`
	NextcloudOIDC          *NextcloudOIDCObservation          `json:"nextcloudOidc,omitempty"`
	APIVersion             string                             `json:"apiVersion"`
	Authority              Authority                          `json:"authority"`
	WorkloadRef            string                             `json:"workloadRef"`
	OperationID            string                             `json:"operationId"`
	ActionRef              string                             `json:"actionRef"`
	ApplyResultHash        string                             `json:"applyResultHash"`
	ArtifactDigest         string                             `json:"artifactDigest"`
	InstanceRef            string                             `json:"instanceRef"`
	ApplicationVersion     string                             `json:"applicationVersion"`
	AccountRef             string                             `json:"accountRef"`
	Initialized            bool                               `json:"initialized"`
	AdminLoginVerified     bool                               `json:"adminLoginVerified"`
	OnboardingComplete     bool                               `json:"onboardingComplete"`
	Preparation            string                             `json:"preparation,omitempty"`
	EmailVerification      string                             `json:"emailVerification,omitempty"`
	VerifiedAt             time.Time                          `json:"verifiedAt"`
}

type signedSetupResult struct {
	Result    SetupResult                                   `json:"result"`
	Signature localevidence.OwnerLifecycleMutationSignature `json:"signature"`
}

// SaveSetupResult seals one result before the existing lifecycle operation
// becomes terminal. A crash may leave an unreferenced immutable receipt; a
// retry re-observes the app and can safely finalize the same operation.
func (store Store) SaveSetupResult(contract Contract, result SetupResult) (Evidence, error) {
	if err := validateSetupResult(contract, result); err != nil {
		return Evidence{}, err
	}
	if err := store.verifySetupConnector(result.HomeAssistantConnector); err != nil {
		return Evidence{}, err
	}
	if result.ActionRef == VaultOwnerInviteActionRef && result.EmailVerification == "" {
		return Evidence{}, errors.New("Vaultwarden invitation setup result omitted owner email verification")
	}
	state, err := store.Load(contract)
	if err != nil {
		return Evidence{}, err
	}
	operation := currentOperation(state)
	if operation == nil || operation.ID != result.OperationID || operation.Stage != "setup" || operation.OperationRef != "stackkit.setup" || operation.Authority != result.Authority || operation.Status != StatusRunning {
		return Evidence{}, errors.New("setup result has no matching running application lifecycle operation")
	}
	raw, err := store.sealSetupResult(result)
	if err != nil {
		return Evidence{}, err
	}
	digest := setupDigest(raw)
	relative := setupResultPath(contract.WorkloadRef, digest)
	if err := store.persistSetupResult(relative, raw); err != nil {
		return Evidence{}, err
	}
	return Evidence{Kind: "setup-result", Ref: relative, Digest: digest}, nil
}

// verifySetupConnector verifies the owner policy signature of the connector
// observation a result carries.
func (store Store) verifySetupConnector(connector *HomeAssistantConnectorObservation) error {
	if connector == nil {
		return nil
	}
	issuer := connector.Issuer
	signature := issuer.Signature
	issuer.Signature = localevidence.OwnerPolicyStateSignature{}
	payload, _ := json.Marshal(issuer)
	return localevidence.VerifyOwnerPolicyState(store.Workspace, payload, signature)
}

// sealSetupResult returns the owner-signed envelope of one result.
func (store Store) sealSetupResult(result SetupResult) ([]byte, error) {
	payload, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	signature, err := localevidence.SignOwnerLifecycleMutation(store.Workspace, payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(signedSetupResult{Result: result, Signature: signature})
}

// persistSetupResult installs the immutable receipt in private custody and
// never replaces an existing one.
func (store Store) persistSetupResult(relative string, raw []byte) error {
	root, err := confinedfs.Open(store.Workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	defer transaction.Close()
	directory := filepath.ToSlash(filepath.Dir(relative))
	if err := transaction.MkdirAll(directory, 0700); err != nil {
		return err
	}
	if err := backupcustody.ProtectPrivatePath(filepath.Join(root.Name(), filepath.FromSlash(directory)), true); err != nil {
		return err
	}
	view, err := root.View(".")
	if err != nil {
		return err
	}
	written, err := view.WriteAtomic0600NoReplace(relative, raw)
	if err != nil || !written.Installed || !written.FileSynced {
		return fmt.Errorf("persist immutable setup result: %w", errors.Join(err, errors.New("setup result is not durably installed")))
	}
	return backupcustody.ProtectPrivatePath(filepath.Join(root.Name(), filepath.FromSlash(relative)), false)
}

// SetupRuns projects the existing journal. Only operations with the exact
// current lifecycle Authority enter the current setup axis. An operation may
// be current and failed/running without a terminal receipt; only a matching
// signed Apply-bound receipt gains a verified setup result.
func (store Store) SetupRuns(contract Contract, applyResultHash, actionRef string) ([]SetupRun, error) {
	state, err := store.Load(contract)
	if err != nil {
		return nil, err
	}
	var runs []SetupRun
	currentAuthority := authorityFromContract(contract)
	for _, operation := range state.Operations {
		if operation.Stage != "setup" || operation.OperationRef != "stackkit.setup" {
			continue
		}
		if operation.Authority != currentAuthority {
			// The lifecycle journal intentionally retains prior Plan history, but
			// it is not current setup evidence and must not block this Plan.
			continue
		}
		run := SetupRun{WorkloadRef: contract.WorkloadRef, DropName: actionRef, RunID: operation.ID,
			PlanHash: contract.PlanHash, Policy: "on-demand", Status: operation.Status,
			LastStarted: operation.StartedAt, LastFinished: operation.CompletedAt,
			Error: operation.LastError}
		if err := store.projectSetupOperation(&run, contract, operation, applyResultHash, actionRef); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
}

// projectSetupOperation fills one run from the terminal state of its operation.
func (store Store) projectSetupOperation(run *SetupRun, contract Contract, operation Operation, applyResultHash, actionRef string) error {
	switch operation.Status {
	case StatusBootstrapDegraded:
		run.Status = StatusBootstrapDegraded
		run.Phase = "degraded"
		run.Message = fmt.Sprintf(
			"Tier-2 automatic app personalization degraded; application remains private behind Access Gate. Retry with `stackkit retry-appsetup %s` or `stackkit setup %s --owner-approve`, or complete its first-run wizard behind Access Gate",
			contract.WorkloadRef, contract.WorkloadRef,
		)
	case StatusSkippedCleanRollout:
		run.Status = StatusSkippedCleanRollout
		run.Phase = "clean-rollout"
		run.Error = ""
		run.Message = operation.LastError
		if strings.TrimSpace(run.Message) == "" {
			run.Message = "Clean Rollout skipped Tier-2 automatic app personalization; application remains private behind Access Gate for its own first-run wizard"
		}
	case StatusRecoveryRequired:
		run.Status = StatusRecoveryRequired
		run.Phase = "recovery-required"
		run.Message = fmt.Sprintf(
			"Setup operation %s encountered an ambiguous effect and requires manual recovery (ref: %s)",
			operation.ID, operation.RecoveryRef,
		)
	case StatusSucceeded:
		run.Status, run.Phase = "completed", "verified"
		return store.projectSetupEvidence(run, contract, operation, applyResultHash, actionRef)
	}
	return nil
}

// projectSetupEvidence binds the verified receipts of a succeeded operation to
// its run.
func (store Store) projectSetupEvidence(run *SetupRun, contract Contract, operation Operation, applyResultHash, actionRef string) error {
	for _, evidence := range operation.Evidence {
		if evidence.Kind != "setup-result" {
			continue
		}
		result, err := store.readSetupResult(contract, operation, evidence)
		if err != nil {
			return err
		}
		if result.ActionRef != actionRef {
			return errors.New("setup result action differs from the current Plan")
		}
		run.DropName = result.ActionRef
		run.Evidence = append(run.Evidence, ExperienceEvidence(evidence))
		if result.ApplyResultHash == applyResultHash && result.Authority == authorityFromContract(contract) {
			run.PlanHash = contract.PlanHash
			run.authenticated = true
			run.HomeAssistantConnector = result.HomeAssistantConnector
			run.HomeAssistantMQTT = result.HomeAssistantMQTT
			run.NextcloudEuroOffice = result.NextcloudEuroOffice
			run.NextcloudOIDC = result.NextcloudOIDC
		} else {
			run.Message = "setup receipt belongs to an earlier Plan or Apply"
		}
		if run.authenticated && !result.OnboardingComplete {
			run.Status, run.Phase = "waiting", "configured"
			run.Message = waitingSetupMessage(result)
		}
	}
	return nil
}

// waitingSetupMessage names what the owner still completes in the application.
func waitingSetupMessage(result SetupResult) string {
	switch result.ActionRef {
	case VaultOwnerInviteActionRef:
		switch result.EmailVerification {
		case OwnerEmailVerificationPending:
			return "Vaultwarden owner invitation is prepared; the owner creates the encrypted account in the Web Vault with the invited email"
		case OwnerEmailVerificationVerified:
			return "Vaultwarden owner invitation and owner email confirmation are verified; the owner opens the vault with single sign-on or creates the encrypted account in the Web Vault"
		default:
			return "Vaultwarden owner invitation is prepared; owner email confirmation is not recorded"
		}
	case appsetup.OpenHABOwnerBootstrapAction:
		return "openHAB administrator login is verified; finish the regional, location and add-on wizard in Main UI, then re-run setup without allowFirstOwnerRegistration to verify completion"
	default:
		return "owner login is verified; app onboarding remains open"
	}
}

func (store Store) readSetupResult(contract Contract, operation Operation, evidence Evidence) (SetupResult, error) {
	result, _, err := store.readSetupResultBytes(contract, operation, evidence)
	return result, err
}

// ReadSetupOperationResult returns the verified setup-result receipt attached
// to one setup operation, or ok=false when the operation recorded no setup-result
// evidence (for example older synthetic or degraded operations).
func (store Store) ReadSetupOperationResult(contract Contract, operation Operation) (SetupResult, bool, error) {
	for _, evidence := range operation.Evidence {
		if evidence.Kind != "setup-result" {
			continue
		}
		result, err := store.readSetupResult(contract, operation, evidence)
		if err != nil {
			return SetupResult{}, false, err
		}
		return result, true, nil
	}
	return SetupResult{}, false, nil
}

// ExportSetupResult returns the exact immutable signed bytes after the same
// verification used by lifecycle projection. Historical or nonterminal results
// cannot become current dispatch evidence.
func (store Store) ExportSetupResult(contract Contract, operationID, applyResultHash string) (SetupResult, json.RawMessage, error) {
	state, err := store.Load(contract)
	if err != nil {
		return SetupResult{}, nil, err
	}
	for _, operation := range state.Operations {
		if operation.ID != operationID {
			continue
		}
		if operation.Stage != "setup" || operation.OperationRef != "stackkit.setup" || operation.Status != StatusSucceeded || operation.Authority != authorityFromContract(contract) {
			return SetupResult{}, nil, errors.New("setup receipt is not a current successful operation")
		}
		var result SetupResult
		var raw json.RawMessage
		for _, evidence := range operation.Evidence {
			if evidence.Kind != "setup-result" {
				continue
			}
			if raw != nil {
				return SetupResult{}, nil, errors.New("setup receipt is ambiguous")
			}
			result, raw, err = store.readSetupResultBytes(contract, operation, evidence)
			if err != nil {
				return SetupResult{}, nil, err
			}
		}
		if raw == nil || result.Authority != authorityFromContract(contract) || result.ApplyResultHash != applyResultHash {
			return SetupResult{}, nil, errors.New("setup receipt does not cover current Apply")
		}
		return result, raw, nil
	}
	return SetupResult{}, nil, errors.New("setup receipt is unavailable; do not repeat an uncertain effect")
}

func (store Store) readSetupResultBytes(contract Contract, operation Operation, evidence Evidence) (SetupResult, json.RawMessage, error) {
	if !digestPattern.MatchString(evidence.Digest) || evidence.Ref != setupResultPath(contract.WorkloadRef, evidence.Digest) {
		return SetupResult{}, nil, errors.New("setup evidence has an invalid immutable reference")
	}
	root, err := confinedfs.Open(store.Workspace)
	if err != nil {
		return SetupResult{}, nil, err
	}
	defer root.Close()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return SetupResult{}, nil, err
	}
	defer transaction.Close()
	if err := backupcustody.RequirePrivatePath(filepath.Join(root.Name(), filepath.FromSlash(evidence.Ref)), false); err != nil {
		return SetupResult{}, nil, err
	}
	raw, _, err := transaction.ReadStable(evidence.Ref)
	if err != nil {
		return SetupResult{}, nil, err
	}
	if setupDigest(raw) != evidence.Digest {
		return SetupResult{}, nil, errors.New("setup evidence digest differs from its receipt")
	}
	envelope, err := decodeSignedSetupResult(raw)
	if err != nil {
		return SetupResult{}, nil, err
	}
	payload, err := json.Marshal(envelope.Result)
	if err != nil {
		return SetupResult{}, nil, err
	}
	if err := localevidence.VerifyOwnerLifecycleMutation(store.Workspace, payload, envelope.Signature); err != nil {
		return SetupResult{}, nil, err
	}
	result := envelope.Result
	// Historical receipts stay readable as historical evidence; they never
	// inherit the current contract authority merely from a matching workload.
	historical := contract
	historical.PlanHash, historical.ContractHash, historical.Version, historical.PackageRef = result.Authority.PlanHash, result.Authority.LifecycleContractHash, result.Authority.LifecycleVersion, result.Authority.PackageRef
	if err := validateSetupResult(historical, result); err != nil {
		return SetupResult{}, nil, err
	}
	if result.OperationID != operation.ID || result.Authority != operation.Authority {
		return SetupResult{}, nil, errors.New("setup receipt differs from its lifecycle operation")
	}
	return result, append(json.RawMessage(nil), raw...), nil
}

// decodeSignedSetupResult accepts only the canonical bytes of an envelope.
func decodeSignedSetupResult(raw []byte) (signedSetupResult, error) {
	var envelope signedSetupResult
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return signedSetupResult{}, err
	}
	canonical, err := json.Marshal(envelope)
	if err != nil || !bytes.Equal(canonical, raw) {
		return signedSetupResult{}, errors.New("setup evidence is not canonical")
	}
	return envelope, nil
}

func setupDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:])
}
func setupResultPath(workload, digest string) string {
	return stateRoot + "/setup-results/" + workload + "/" + strings.TrimPrefix(digest, "sha256:") + ".json"
}
