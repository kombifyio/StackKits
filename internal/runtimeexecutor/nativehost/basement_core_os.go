package nativehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketidruntime"
	"github.com/kombifyio/stackkits/internal/rollout"
	"github.com/kombifyio/stackkits/internal/routerdiagnostics"
	"gopkg.in/yaml.v3"
)

const basementCoreProcessOutputLimit = 256 << 10

// Only an observed difference may advance an approved reconcile. Keep failed
// observations out of the drift carrier used by the command layer.
var errBasementCoreStatusUnavailable = errors.New("runtime-status-unavailable: check Docker Compose status and retry verification")

type basementCoreProcessRunner interface {
	Run(context.Context, []string, string, []string) ([]byte, error)
}

type basementCoreProber interface {
	Probe(context.Context, BasementCoreHealthExpectation) error
}

type BasementCoreObservationDriftError struct {
	subject, code, projectRef string
	cause                     error
}

func (err *BasementCoreObservationDriftError) Error() string {
	message := "verified Basement runtime differs from the authorized project: " + err.code
	var processErr *basementCoreProcessError
	if errors.As(err.cause, &processErr) {
		return message + " (" + processErr.Error() + ")"
	}
	var bounded *basementCoreBoundedDiagnostic
	if errors.As(err.cause, &bounded) && bounded.detail != "" {
		return message + " (" + bounded.detail + ")"
	}
	return message
}

// basementCoreBoundedDiagnostic carries operator-facing detail that already
// passed the bounded, redacted diagnostic helper. A drift message exposes only
// this kind and closed-contract process output; every other cause stays
// private, so an adapter cannot widen the diagnostic surface by accident.
type basementCoreBoundedDiagnostic struct {
	detail string
	cause  error
}

func (err *basementCoreBoundedDiagnostic) Error() string { return err.detail }

func (err *basementCoreBoundedDiagnostic) Unwrap() error { return err.cause }

func newBasementCoreBoundedDiagnostic(cause error, detail string) *basementCoreBoundedDiagnostic {
	return &basementCoreBoundedDiagnostic{
		detail: boundedBasementCoreProcessDiagnostic([]byte(detail)),
		cause:  cause,
	}
}

func (err *BasementCoreObservationDriftError) Unwrap() error { return err.cause }
func (err *BasementCoreObservationDriftError) DriftSubject() string {
	return err.subject
}
func (err *BasementCoreObservationDriftError) DriftCode() string { return err.code }
func (err *BasementCoreObservationDriftError) DriftProjectRef() string {
	return err.projectRef
}

func basementCoreObservationDrift(projectRef, code string, cause error) error {
	return &BasementCoreObservationDriftError{
		subject: "runtime-configuration", code: code, projectRef: projectRef, cause: cause,
	}
}

type osBasementCoreOperations struct {
	workspaceRoot string
	runner        basementCoreProcessRunner
	prober        basementCoreProber
	ownerIdentity basementOwnerIdentity
	serverBinary  stackKitServerBinarySource
}

type basementOwnerIdentity interface {
	Realize(context.Context) (localevidence.OwnerRuntimeBinding, error)
	Verify(context.Context) (localevidence.OwnerRuntimeBinding, error)
}

type localBasementOwnerIdentity struct {
	service       *localowner.Service
	workspaceRoot string
}

// NewOSBasementCoreOperations explicitly grants the local workspace's fixed
// Docker Compose capability. The workspace is construction-owned and all
// request-controlled paths, executables, endpoints, and credentials are
// excluded from the Operations boundary.
func NewOSBasementCoreOperations(workspaceRoot string) (BasementCoreOperations, error) {
	absolute, err := filepath.Abs(workspaceRoot)
	if err != nil || strings.TrimSpace(workspaceRoot) == "" {
		return nil, errors.New("Basement core operations require an absolute workspace root")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("Basement core operations require an existing plain workspace directory")
	}
	ownerIdentity, err := localowner.NewService(absolute)
	if err != nil {
		return nil, err
	}
	return &osBasementCoreOperations{
		workspaceRoot: filepath.Clean(absolute),
		runner:        osBasementCoreProcessRunner{},
		prober:        joinedAwareProber{workspaceRoot: filepath.Clean(absolute), local: osBasementCoreProber{}},
		ownerIdentity: localBasementOwnerIdentity{service: ownerIdentity, workspaceRoot: filepath.Clean(absolute)},
		serverBinary:  releaseStackKitServerBinary,
	}, nil
}

// basementApplyPreparation records the pre-Compose steps whose follow-up
// runs after the project is up.
type basementApplyPreparation struct {
	originReload    bool
	browserCAReload bool
	recreateServer  bool
}

// prepareSignInZones runs before the Compose `up` of a Basement core
// (platform-ko3uj5 slice 4). The LAN
// resolver answers the sign-in host, every owned zone and every other home-only
// host with this node, so
// step-ca issues their Owner CA certificates and LAN sign-in works offline;
// every owned-zone TinyAuth gets its required, self-contained custody
// environment (pending until realization binds the issued secret). A joined
// core has no local Pocket ID and fails closed on owned zones.
//
// The resolver reads its zone file only at start, so changed names restart it
// here. The router asks step-ca for a certificate as soon as a container
// carries a new host rule; a resolver that does not answer that name yet fails
// the challenge, and the router does not ask again for this configuration.
func (o *osBasementCoreOperations) prepareSignInZones(ctx context.Context, definition []byte, composePath string, environment []string) error {
	clients := architecturev2renderer.BasementCoreTinyAuthZoneClients(definition)
	if basementCoreJoined(o.workspaceRoot) {
		if len(clients) != 0 {
			return errors.New("a joined Basement core cannot serve owned-zone TinyAuth: it has no local Pocket ID")
		}
		return nil
	}
	if err := localevidence.PrepareTinyAuthZoneClientCustody(o.workspaceRoot, tinyAuthZoneCustodyClients(clients)); err != nil {
		return fmt.Errorf("prepare the owned-zone TinyAuth custody: %w", err)
	}
	domain, _, err := localevidence.BasementLANDNSSite(o.workspaceRoot)
	if err != nil {
		return fmt.Errorf("read the LAN resolver's own domain: %w", err)
	}
	names := architecturev2renderer.BasementCoreLANSignInNames(definition, domain)
	changed, err := localevidence.InstallBasementLANDNSSignInNames(o.workspaceRoot, names)
	if err != nil {
		return fmt.Errorf("install the LAN sign-in names: %w", err)
	}
	upstream, err := legacyBasementLANDNSUpstream(o.workspaceRoot)
	if err != nil {
		return fmt.Errorf("read LAN DNS upstream forwarders from stack spec: %w", err)
	}
	upstreamMigrated, err := localevidence.EnsureLegacyBasementLANDNSUpstream(o.workspaceRoot, upstream)
	if err != nil {
		return fmt.Errorf("migrate legacy LAN DNS upstream forwarders: %w", err)
	}
	changed = changed || upstreamMigrated
	// The signer already runs: root just rewrote runtime custody it reads.
	if err := handCoreCustodyToWorkspaceOwner(o.workspaceRoot); err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if _, err := os.Lstat(composePath); errors.Is(err, os.ErrNotExist) {
		return nil // A new core: its first start reads the new file.
	}
	if o.lanDNSFileIsForeign(ctx, composePath, environment) {
		return nil
	}
	if _, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "reload-lan-dns"), filepath.Dir(composePath), environment); err != nil {
		return fmt.Errorf("reload the LAN resolver with the sign-in names: %w", err)
	}
	return nil
}

// lanDNSFileIsForeign proves that the Compose file on disk does not define the
// resolver container that exists: Compose cannot read it as a definition, or
// both have a configuration hash and the two differ. An Apply that was broken
// off leaves such a file; reloading from it would fail or replace the resolver
// by another one, and the Apply that follows writes it whole. Whatever proves
// nothing (no container, several, no answer from Docker) is not foreign.
func (o *osBasementCoreOperations) lanDNSFileIsForeign(ctx context.Context, composePath string, environment []string) bool {
	directory := filepath.Dir(composePath)
	output, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "hash-lan-dns"), directory, environment)
	if err != nil {
		// Only Compose's own refusal says something about the file.
		var refused *exec.ExitError
		return ctx.Err() == nil && errors.As(err, &refused) && refused.ExitCode() > 0
	}
	defined, named := strings.CutPrefix(strings.TrimSpace(string(output)), "lan-dns ")
	if !named || !composeConfigHash.MatchString(defined) {
		return false
	}
	raw, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "ps"), directory, environment)
	if err != nil {
		return false
	}
	statuses, err := parseStandaloneComposeStatuses(raw)
	if err != nil {
		return false
	}
	for _, label := range strings.Split(statuses["lan-dns"].Labels, ",") {
		if running, isHash := strings.CutPrefix(label, "com.docker.compose.config-hash="); isHash {
			return composeConfigHash.MatchString(running) && running != defined
		}
	}
	return false
}

var composeConfigHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func tinyAuthZoneCustodyClients(clients []architecturev2renderer.TinyAuthZoneClient) []localevidence.TinyAuthZoneClient {
	result := make([]localevidence.TinyAuthZoneClient, 0, len(clients))
	for _, client := range clients {
		result = append(result, localevidence.TinyAuthZoneClient{SecretFile: client.SecretFile, ClientID: client.ClientID, CallbackURL: client.CallbackURL})
	}
	return result
}

// legacyBasementLANDNSUpstream returns the upstream DNS servers declared by
// the workspace's StackSpec (network.dns.servers) when present, falling back
// to DefaultLANDNSUpstream only when the spec declares none. This ensures an
// older non-FullLocal home with its own resolver (e.g. Pi-hole or ISP/corporate
// DNS) keeps that resolver on apply/upgrade instead of being rewritten to public
// defaults.
func legacyBasementLANDNSUpstream(workspaceRoot string) ([]string, error) {
	held, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	tx, err := held.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Close() }()
	for _, name := range []string{"stack-spec.yaml", "stack-spec.yml"} {
		raw, _, err := tx.ReadStable(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var doc struct {
			Network struct {
				DNS struct {
					Servers []string `yaml:"servers"`
				} `yaml:"dns"`
			} `yaml:"network"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse %s: %w", name, err)
		}
		if len(doc.Network.DNS.Servers) > 0 {
			return doc.Network.DNS.Servers, nil
		}
		return localevidence.DefaultLANDNSUpstream(), nil
	}
	return localevidence.DefaultLANDNSUpstream(), nil
}

// prepareApply runs the steps that must precede the Compose project: the
// custody-owned origin provisioner upgrade check and stackkit-server staging.
func (o *osBasementCoreOperations) prepareApply() (basementApplyPreparation, error) {
	if err := localevidence.ReplayBasementRuntimeRewrites(o.workspaceRoot); err != nil {
		return basementApplyPreparation{}, fmt.Errorf("finish an interrupted joined-core or homelab-zone custody rewrite: %w", err)
	}
	runtimeCustody, err := localevidence.LoadBasementRuntimeCustody(o.workspaceRoot)
	if err != nil && !errors.Is(err, localevidence.ErrBasementRuntimeCustodyMissing) {
		return basementApplyPreparation{}, fmt.Errorf("verify Basement runtime custody before apply: %w", err)
	}
	if err == nil {
		if err := localevidence.RequireJoinedCoreForLocalChildZone(o.workspaceRoot, runtimeCustody.Domain); err != nil {
			return basementApplyPreparation{}, err
		}
	}
	_, _, browserCAReload, err := localevidence.BasementBrowserCAMigrationChain(o.workspaceRoot)
	if err != nil {
		return basementApplyPreparation{}, fmt.Errorf("verify explicit browser CA transition: %w", err)
	}
	if err := prepareCoreControlTLS(o.workspaceRoot); err != nil {
		return basementApplyPreparation{}, fmt.Errorf("prepare Core-owned control TLS policy: %w", err)
	}
	originReload, err := localevidence.UpgradeBasementOriginProvisioner(o.workspaceRoot)
	if err != nil {
		return basementApplyPreparation{}, fmt.Errorf("verify local Basement runtime custody before Apply: %w", err)
	}
	serverBinary, err := resolveCoreStackKitServerBinary(o.serverBinary)
	if err != nil {
		return basementApplyPreparation{}, fmt.Errorf("resolve the Basement core stackkit-server: %w", err)
	}
	// Stage the server before compose.yaml names it, so a failure never
	// leaves a Compose project pointing at a missing ./stackkit-server.
	recreateServer, err := prepareCoreStackKitServer(o.workspaceRoot, filepath.Join(o.workspaceRoot, ".stackkit", "runtime", "basement-core"), serverBinary)
	if err != nil {
		return basementApplyPreparation{}, fmt.Errorf("prepare the Basement core stackkit-server: %w", err)
	}
	if err := prepareCoreIdentityCustody(o.workspaceRoot); err != nil {
		return basementApplyPreparation{}, err
	}
	// The Hub's LAN-only routes accept only what the router's LAN-gated Hub
	// router forwards; a server that started before the credential existed
	// is recreated so it reads it.
	hubCredentialMinted, err := prepareCoreHubLANListener(o.workspaceRoot, filepath.Join(o.workspaceRoot, ".stackkit", "runtime", "basement-core"))
	if err != nil {
		return basementApplyPreparation{}, fmt.Errorf("prepare the Hub LAN listener credential: %w", err)
	}
	recreateServer = recreateServer || hubCredentialMinted
	return basementApplyPreparation{originReload: originReload, browserCAReload: browserCAReload, recreateServer: recreateServer}, nil
}

// completeApply runs the steps that follow the first `up`: stackkit-server
// recreation, the step-ca reload after an origin upgrade, PocketID owner
// realization, and the reconciling `up` that binds TinyAuth to the owner.
func (o *osBasementCoreOperations) completeApply(ctx context.Context, composePath string, environment []string, preparation basementApplyPreparation) (localevidence.OwnerRuntimeBinding, error) {
	return o.completeApplyWithIdentity(ctx, composePath, environment, preparation, "realization", o.ownerIdentity.Realize)
}

// completeRestoredApply performs the same runtime side effects as Apply while
// requiring the restored PocketID owner and TinyAuth client to match existing
// custody. Verify is read-only, so restore activation cannot create a user,
// issue an enrollment, or rotate the TinyAuth credential.
func (o *osBasementCoreOperations) completeRestoredApply(ctx context.Context, composePath string, environment []string, preparation basementApplyPreparation) (localevidence.OwnerRuntimeBinding, error) {
	return o.completeApplyWithIdentity(ctx, composePath, environment, preparation, "verification", o.ownerIdentity.Verify)
}

func (o *osBasementCoreOperations) completeApplyWithIdentity(
	ctx context.Context,
	composePath string,
	environment []string,
	preparation basementApplyPreparation,
	identityAction string,
	completeIdentity func(context.Context) (localevidence.OwnerRuntimeBinding, error),
) (localevidence.OwnerRuntimeBinding, error) {
	binding, err := o.completeApplyRuntime(ctx, composePath, environment, preparation, identityAction, completeIdentity)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	// Only a core that runs this plan enrolls devices under its policy.
	if err := identity.RecordHomeEnrollmentPolicy(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("record the device enrollment policy of the plan: %w", err)
	}
	if err := identity.RecordHomeAddressHistory(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("record the addresses of the homelab for its device page: %w", err)
	}
	if err := identity.RecordHomeJoinedHubApps(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("record joined Cloud applications for the Homelab Hub: %w", err)
	}
	if !basementCoreJoined(o.workspaceRoot) {
		definition, err := (&osNativeComposeRuntime{workspaceRoot: o.workspaceRoot}).readComposeDefinition(composePath)
		if err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
		zones := []string{}
		for _, client := range architecturev2renderer.BasementCoreTinyAuthZoneClients(definition) {
			zones = append(zones, client.ClientID)
		}
		if err := identity.ReconcileHomeJoinedClients(ctx, o.workspaceRoot, zones); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("reconcile the sign-in clients of joined servers: %w", err)
		}
	}
	// Owner completion writes custody after prepareApply handed it over. An
	// Apply run with sudo but without the installer has no hand-back after it.
	if err := handCoreCustodyToWorkspaceOwner(o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	return binding, nil
}

func (o *osBasementCoreOperations) completeApplyRuntime(
	ctx context.Context,
	composePath string,
	environment []string,
	preparation basementApplyPreparation,
	identityAction string,
	completeIdentity func(context.Context) (localevidence.OwnerRuntimeBinding, error),
) (localevidence.OwnerRuntimeBinding, error) {
	definition, err := (&osNativeComposeRuntime{workspaceRoot: o.workspaceRoot}).readComposeDefinition(composePath)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	if preparation.browserCAReload {
		if _, err := o.runner.Run(ctx, []string{"compose", "--project-name", "stackkit-basement-core", "-f", composePath, "stop", "--timeout", "60", "router"}, filepath.Dir(composePath), environment); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("quiesce native router for the explicit CA transition: %w", err)
		}
		if _, err := o.runner.Run(ctx, []string{"compose", "--project-name", "stackkit-basement-core", "-f", composePath, "up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", "step-ca"}, filepath.Dir(composePath), environment); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("activate the browser CA issuer before ingress renewal: %w", err)
		}
		if err := localevidence.VerifyBasementOriginProvisioner(ctx, o.workspaceRoot); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("observe the browser CA issuer before ingress renewal: %w", err)
		}
		if err := RebindBasementBrowserCAIngress(ctx, o.workspaceRoot); err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
		// Every TinyAuth (primary and owned zones) trusts the browser CA.
		if _, err := o.runner.Run(ctx, basementCoreBrowserCARecreateArgs(composePath, definition), filepath.Dir(composePath), environment); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("activate the explicit browser CA in its native consumers: %w", err)
		}
	}
	if preparation.recreateServer {
		if _, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "recreate-server"), filepath.Dir(composePath), environment); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("recreate the local stackkit-server with its new release or token: %w", err)
		}
		if err := completeCoreStackKitServerRecreate(filepath.Dir(composePath)); err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
	}
	if preparation.originReload {
		args := []string{"compose", "--project-name", "stackkit-basement-core", "-f", composePath, "up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", "step-ca"}
		if !preparation.browserCAReload {
			if _, err := o.runner.Run(ctx, args, filepath.Dir(composePath), environment); err != nil {
				return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("reload upgraded local step-ca: %w", err)
			}
		}
		if err := localevidence.VerifyBasementOriginProvisioner(ctx, o.workspaceRoot); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("observe reloaded local step-ca: %w", err)
		}
		if err := localevidence.CompleteBasementOriginProvisionerUpgrade(o.workspaceRoot); err != nil {
			return localevidence.OwnerRuntimeBinding{}, err
		}
	}
	// Start what the PocketID drain removed before the owner identity waits on
	// it: the OpenTofu executor runs no Compose `up` when its root is unchanged.
	if _, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "up"), filepath.Dir(composePath), environment); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("start the local Basement core before PocketID owner %s: %w", identityAction, err)
	}
	if err := reconnectOwnApplicationNetworks(ctx, o.workspaceRoot); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	binding, err := completeIdentity(ctx)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("local PocketID owner %s did not complete: %w", identityAction, err)
	}
	if basementCoreJoined(o.workspaceRoot) {
		// A joined core is no Authority: it writes no public Authority record
		// and has no local Pocket ID incarnation to complete.
		if _, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "up"), filepath.Dir(composePath), environment); err != nil {
			return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("the joined core's TinyAuth binding did not complete: %w", err)
		}
		return binding, nil
	}
	// The core verifies the Home trust against the bound Owner subject.
	if _, err := localevidence.WriteHomeAuthorityPublic(o.workspaceRoot, time.Now()); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("write the public Authority record after the owner %s: %w", identityAction, err)
	}
	// Every owned-zone TinyAuth signs in with its own Pocket ID client against
	// the single issuer; restore verification proves the restored custody and
	// client read-only and never issues a new secret.
	if err := settleTinyAuthZoneClients(ctx, o.workspaceRoot, definition, identityAction == "realization"); err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	upArgs, err := o.reconcileUpArgs(ctx, composePath, environment, definition)
	if err != nil {
		return localevidence.OwnerRuntimeBinding{}, err
	}
	// Identity completion either realizes or verifies the exact PocketID OIDC
	// client and its private env override. Reconcile Compose once more so
	// TinyAuth runs with that bound credential before completion can succeed.
	if _, err := o.runner.Run(ctx, upArgs, filepath.Dir(composePath), environment); err != nil {
		return localevidence.OwnerRuntimeBinding{}, fmt.Errorf("local TinyAuth PocketID binding did not complete: %w", err)
	}
	return pocketidruntime.Complete(ctx, o.workspaceRoot, "stackkit-basement-core", definition, binding)
}

func (o *osBasementCoreOperations) VerifyProject(ctx context.Context, project BasementCoreProject) (BasementCoreVerifyObservation, error) {
	var bindingErr error
	project.Definition, bindingErr = bindKopiaApplicationHostPaths(ctx, o.workspaceRoot, project.SiteRef, project.NodeRef, project.Definition)
	if bindingErr != nil {
		return BasementCoreVerifyObservation{}, bindingErr
	}
	if err := o.ready(ctx); err != nil {
		return BasementCoreVerifyObservation{}, err
	}
	if _, ok := basementCoreProjectProfile(project); !ok {
		return BasementCoreVerifyObservation{}, errors.New("Basement core operations do not support the selected local profile")
	}
	if _, err := localevidence.LoadBasementRuntimeCustody(o.workspaceRoot); err != nil {
		return BasementCoreVerifyObservation{}, fmt.Errorf("verify local Basement runtime custody before observation: %w", err)
	}
	composePath := filepath.Join(o.workspaceRoot, ".stackkit", "runtime", "basement-core", "compose.yaml")
	content, err := readStablePrivateBasementRuntimeFile(o.workspaceRoot, composePath)
	if err != nil {
		return BasementCoreVerifyObservation{}, fmt.Errorf("verify Basement core Compose authority: %w", err)
	}
	if !bytes.Equal(content, project.Definition) {
		return BasementCoreVerifyObservation{}, basementCoreObservationDrift(
			project.ProjectRef, "runtime-compose-changed", nil,
		)
	}
	return o.observeProject(ctx, project, composePath)
}

// observeProject is the shared post-authority half of Verify: the pinned
// service set through docker compose ps, every governed direct probe, and the
// PocketID owner binding. Callers first prove that composePath holds the
// authorized definition.
func (o *osBasementCoreOperations) observeProject(ctx context.Context, project BasementCoreProject, composePath string) (BasementCoreVerifyObservation, error) {
	environment, err := o.environment()
	if err != nil {
		return BasementCoreVerifyObservation{}, err
	}
	raw, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "ps"), filepath.Dir(composePath), environment)
	if ctx.Err() != nil {
		return BasementCoreVerifyObservation{}, ctx.Err()
	}
	if err != nil {
		if isBasementCoreContextTermination(err) {
			return BasementCoreVerifyObservation{}, err
		}
		var processErr *basementCoreProcessError
		if errors.As(err, &processErr) {
			return BasementCoreVerifyObservation{}, fmt.Errorf("%w (%s)", errBasementCoreStatusUnavailable, processErr)
		}
		return BasementCoreVerifyObservation{}, errBasementCoreStatusUnavailable
	}
	expectedServices := project.Services
	if basementCoreJoined(o.workspaceRoot) {
		expectedServices = joinedBasementCoreServices(expectedServices)
	}
	services, err := parseBasementCoreComposeStatus(raw, expectedServices)
	if err != nil {
		if errors.Is(err, errBasementCoreStatusUnavailable) {
			return BasementCoreVerifyObservation{}, err
		}
		return BasementCoreVerifyObservation{}, basementCoreObservationDrift(
			project.ProjectRef, "runtime-service-set-changed", err,
		)
	}
	probes := make([]BasementCoreProbeObservation, 0, len(project.Health))
	probeFailures := make([]error, 0)
	failedRequirementIDs := make([]string, 0)
	for _, expectation := range project.Health {
		// Container health is proven by the exact pinned Compose service
		// observation above; HTTP and TCP contracts require direct probes.
		if expectation.Kind != "contract" && expectation.Kind != "container" {
			if err := o.prober.Probe(ctx, expectation); err != nil {
				if isBasementCoreContextTermination(err) {
					return BasementCoreVerifyObservation{}, err
				}
				// Keep probing: one broken contract must not hide the state of
				// the remaining ones, so the drift names every failing probe.
				probeFailures = append(probeFailures, fmt.Errorf("%s: %w", expectation.RequirementID, err))
				failedRequirementIDs = append(failedRequirementIDs, expectation.RequirementID)
				continue
			}
		}
		probes = append(probes, BasementCoreProbeObservation{
			RequirementID: expectation.RequirementID, Status: "healthy",
		})
	}
	if len(probeFailures) != 0 {
		joined := errors.Join(probeFailures...)
		return BasementCoreVerifyObservation{}, basementCoreObservationDrift(
			project.ProjectRef, "runtime-health-changed",
			newBasementCoreBoundedDiagnostic(joined, "unhealthy health contracts: "+strings.Join(failedRequirementIDs, ", ")),
		)
	}
	binding, err := o.ownerIdentity.Verify(ctx)
	if err != nil {
		return BasementCoreVerifyObservation{}, fmt.Errorf("local PocketID owner verification did not complete: %w", err)
	}
	return BasementCoreVerifyObservation{
		ProjectRef: project.ProjectRef, ArtifactDigest: project.ArtifactDigest,
		OwnerRef: binding.OwnerRef, PocketIDSubject: binding.PocketIDSubject,
		OwnerBindingDigest: localevidence.OwnerRuntimeBindingDigest(binding),
		Status:             "ready", Services: services, Probes: probes, Joined: len(expectedServices) != len(project.Services),
	}, nil
}

func basementCoreProjectProfile(project BasementCoreProject) (closedLocalCoreExecutionProfile, bool) {
	moduleRef := project.ModuleRef
	if moduleRef == "" {
		moduleRef = basementCoreLiteModuleRef
	}
	return basementClosedLocalCoreExecutionProfileForModule(moduleRef)
}

func readStablePrivateBasementRuntimeFile(workspaceRoot, absolutePath string) ([]byte, error) {
	before, err := os.Lstat(absolutePath)
	if err != nil {
		return nil, fmt.Errorf("inspect Basement runtime file before read: %w", err)
	}
	if err := requirePrivateBasementRuntimeFile(absolutePath, before); err != nil {
		return nil, err
	}
	root, err := confinedfs.Open(workspaceRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	transaction, err := root.BeginTransaction()
	if err != nil {
		return nil, err
	}
	defer func() { _ = transaction.Close() }()
	relative, err := filepath.Rel(workspaceRoot, absolutePath)
	if err != nil {
		return nil, errors.New("Basement runtime file is outside the workspace")
	}
	content, info, err := transaction.ReadStable(filepath.ToSlash(relative))
	if err != nil {
		return nil, err
	}
	if len(content) > basementCoreProcessOutputLimit {
		return nil, errors.New("Basement runtime file exceeds the bounded size")
	}
	if !os.SameFile(before, info) {
		return nil, errors.New("Basement runtime file changed between authority check and stable read")
	}
	if err := requirePrivateBasementRuntimeFile(absolutePath, info); err != nil {
		return nil, err
	}
	return content, nil
}

func isBasementCoreContextTermination(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (o *osBasementCoreOperations) ready(ctx context.Context) error {
	if ctx == nil {
		return errors.New("Basement core operations require a context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o == nil || o.workspaceRoot == "" || o.runner == nil || o.prober == nil || o.ownerIdentity == nil {
		return errors.New("Basement core operations are not initialized")
	}
	return nil
}

func (o *osBasementCoreOperations) environment() ([]string, error) {
	return localevidence.ComposeInterpolationEnvironment(o.workspaceRoot)
}

func basementCoreComposeArgs(composePath, operation string) []string {
	prefix := []string{"compose", "--project-name", "stackkit-basement-core", "-f", composePath}
	switch operation {
	case "up":
		return append(prefix, "up", "-d", "--wait", "--wait-timeout", "600")
	case "recreate-server":
		return append(prefix, basementCoreRecreateServerArgs...)
	case "down":
		return append(prefix, basementCoreDownArgs...)
	case "hash-lan-dns":
		return append(prefix, basementCoreHashLANDNSArgs...)
	case "reload-lan-dns":
		return append(prefix, basementCoreReloadLANDNSArgs...)
	case "remove-retired-zones":
		return append(prefix, basementCoreRemoveRetiredZonesArgs...)
	}
	return append(prefix, "ps", "--all", "--format", "json")
}

var (
	basementCoreHashLANDNSArgs   = []string{"config", "--hash", "lan-dns"}
	basementCoreReloadLANDNSArgs = []string{"up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", "lan-dns"}
	// basementCoreRemoveRetiredZonesArgs runs only after the project's
	// orphans are proven to be retired owned-zone TinyAuth containers.
	basementCoreRemoveRetiredZonesArgs  = []string{"up", "-d", "--remove-orphans", "--wait", "--wait-timeout", "600"}
	basementCoreBrowserCARecreatePrefix = []string{"up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", "router", "tinyauth"}
	basementCoreZoneServicePattern      = regexp.MustCompile(`^stackkit-tinyauth-[0-9a-f]{16}$`)
)

// basementCoreBrowserCARecreateArgs recreates the router and every TinyAuth
// of the definition (primary, then the owned zones in order).
func basementCoreBrowserCARecreateArgs(composePath string, definition []byte) []string {
	args := append([]string{"compose", "--project-name", "stackkit-basement-core", "-f", composePath}, basementCoreBrowserCARecreatePrefix...)
	for _, contract := range architecturev2renderer.BasementCoreZoneServiceContracts(definition) {
		args = append(args, contract.Ref)
	}
	return args
}

// validBrowserCARecreateArgs admits the router/TinyAuth recreation with any
// strictly ordered set of owned-zone TinyAuth services.
func validBrowserCARecreateArgs(args []string) bool {
	if len(args) < len(basementCoreBrowserCARecreatePrefix) || !slices.Equal(args[:len(basementCoreBrowserCARecreatePrefix)], basementCoreBrowserCARecreatePrefix) {
		return false
	}
	zones := args[len(basementCoreBrowserCARecreatePrefix):]
	for index, zone := range zones {
		if !basementCoreZoneServicePattern.MatchString(zone) || (index > 0 && zones[index-1] >= zone) {
			return false
		}
	}
	return true
}

// reconcileUpArgs selects the reconciling `up`. Retired owned-zone TinyAuth
// containers (a zone the definition no longer declares) are removed with
// --remove-orphans; any other undeclared container fails closed, so orphan
// removal never reaches a container this core does not govern. The retired
// zone's data volume is kept (data deletion is a separate step).
func (o *osBasementCoreOperations) reconcileUpArgs(ctx context.Context, composePath string, environment []string, definition []byte) ([]string, error) {
	raw, err := o.runner.Run(ctx, basementCoreComposeArgs(composePath, "ps"), filepath.Dir(composePath), environment)
	if err != nil {
		return nil, fmt.Errorf("list the Basement core containers before reconciling: %w", err)
	}
	var declared struct {
		Services map[string]any `yaml:"services"`
	}
	if err := yaml.Unmarshal(definition, &declared); err != nil || len(declared.Services) == 0 {
		return nil, errors.New("the Basement core definition declares no services")
	}
	services, err := basementCoreComposeServices(raw)
	if err != nil {
		return nil, fmt.Errorf("read the Basement core containers before reconciling: %w", err)
	}
	retired := false
	for _, service := range services {
		if _, ok := declared.Services[service]; ok {
			continue
		}
		if !basementCoreZoneServicePattern.MatchString(service) {
			return nil, fmt.Errorf("Basement core project contains the undeclared component %q; reconciliation refuses orphan cleanup", service)
		}
		retired = true
	}
	if retired {
		return basementCoreComposeArgs(composePath, "remove-retired-zones"), nil
	}
	return basementCoreComposeArgs(composePath, "up"), nil
}

// basementCoreComposeServices are the service names of a compose ps listing
// (a JSON array or JSON lines). Empty output is an empty project; any
// malformed or truncated listing, or a row without a service name, fails
// closed so orphan cleanup is never authorized on a partial view.
func basementCoreComposeServices(raw []byte) ([]string, error) {
	data := bytes.TrimSpace(raw)
	var rows []basementCoreComposePS
	if len(data) > 0 && data[0] == '[' {
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, errBasementCoreStatusUnavailable
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var row basementCoreComposePS
			if err := decoder.Decode(&row); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, errBasementCoreStatusUnavailable
			}
			rows = append(rows, row)
		}
	}
	services := make([]string, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Service) == "" {
			return nil, errBasementCoreStatusUnavailable
		}
		services = append(services, row.Service)
	}
	return services, nil
}

// basementCoreDownArgs removes the project's containers and networks. It never
// carries --volumes or --remove-orphans: data deletion is a separate,
// identity-checked step and an undeclared container is refused beforehand.
var basementCoreDownArgs = []string{"down", "--timeout", "60"}

var basementCoreRecreateServerArgs = []string{
	"up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", architecturev2renderer.StackKitServerComponentRef,
}

type osBasementCoreProcessRunner struct{}

type basementCoreProcessError struct {
	output string
	cause  error
}

func (err *basementCoreProcessError) Error() string {
	return fmt.Sprintf("docker-compose-exit; output=%q", err.output)
}

func (err *basementCoreProcessError) Unwrap() error { return err.cause }

func boundedBasementCoreProcessDiagnostic(output []byte) string {
	value := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' || (r >= 32 && r <= 126) {
			return r
		}
		return '?'
	}, string(output))
	value = rollout.Redact(strings.TrimSpace(value))
	if len(value) > 512 {
		value = value[:512] + "..."
	}
	return value
}

func (osBasementCoreProcessRunner) Run(ctx context.Context, args []string, directory string, environment []string) ([]byte, error) {
	operation := 5
	if validOwnApplicationBackupArgs(ownApplicationHomeCore, args, directory) {
		operation = 7
	} else if len(args) < 6 || args[0] != "compose" || args[1] != "--project-name" ||
		args[2] != "stackkit-basement-core" || args[3] != "-f" ||
		filepath.Clean(args[4]) != args[4] || filepath.Base(args[4]) != "compose.yaml" ||
		filepath.Dir(args[4]) != directory ||
		(!slices.Equal(args[5:], []string{"up", "-d", "--wait", "--wait-timeout", "600"}) &&
			!slices.Equal(args[5:], []string{"ps", "--all", "--format", "json"}) &&
			!slices.Equal(args[5:], basementCoreRecreateServerArgs) &&
			!slices.Equal(args[5:], basementCoreDownArgs) &&
			!slices.Equal(args[5:], []string{"up", "-d", "--no-deps", "--force-recreate", "--wait", "--wait-timeout", "600", "step-ca"}) &&
			!slices.Equal(args[5:], []string{"stop", "--timeout", "60", "router"}) &&
			!slices.Equal(args[5:], basementCoreHashLANDNSArgs) &&
			!slices.Equal(args[5:], basementCoreReloadLANDNSArgs) &&
			!slices.Equal(args[5:], basementCoreRemoveRetiredZonesArgs) &&
			!slices.Equal(args[5:], ownApplicationBackupUpArgs) &&
			!validBrowserCARecreateArgs(args[5:])) {
		return nil, &basementCoreProcessError{output: "closed-contract-rejected", cause: errors.New("invalid process contract")}
	}
	executable, err := exec.LookPath("docker")
	if err != nil {
		return nil, &basementCoreProcessError{output: "docker-not-found", cause: err}
	}
	var admission *fullLocalComposeDocument
	if args[operation] == "up" {
		admission, err = admitFullLocalCompose(ctx, args[4], args[2])
		if err != nil {
			return nil, err
		}
	}
	command := exec.CommandContext(ctx, executable, fullLocalComposeUpArgs(args, operation)...)
	command.Dir = directory
	command.Env = append([]string(nil), environment...)
	output := &basementCoreBoundedBuffer{remaining: basementCoreProcessOutputLimit}
	diagnostic := output
	if args[operation] == "ps" || args[operation] == "config" {
		// Keep warnings out of the result. Expose only Write so os/exec cannot
		// bypass its byte limit via the embedded bytes.Buffer.ReadFrom.
		diagnostic = &basementCoreBoundedBuffer{remaining: basementCoreProcessOutputLimit}
		command.Stdout = struct{ io.Writer }{output}
		command.Stderr = struct{ io.Writer }{diagnostic}
	} else {
		command.Stdout, command.Stderr = output, output
	}
	var runErr error
	if err := command.Run(); err != nil {
		runErr = &basementCoreProcessError{output: boundedBasementCoreProcessDiagnostic(diagnostic.Bytes()), cause: err}
	} else if output.exceeded || diagnostic.exceeded {
		runErr = &basementCoreProcessError{output: "output-exceeded", cause: errors.New("bounded process output exceeded")}
	}
	if err := finishFullLocalCompose(ctx, admission, runErr); err != nil {
		return nil, err
	}
	return append([]byte(nil), output.Bytes()...), nil
}

type basementCoreBoundedBuffer struct {
	bytes.Buffer
	remaining int
	exceeded  bool
}

func (b *basementCoreBoundedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	if len(value) > b.remaining {
		value = value[:b.remaining]
		b.exceeded = true
	}
	b.remaining -= len(value)
	_, _ = b.Buffer.Write(value)
	return original, nil
}

type basementCoreComposePS struct {
	Service string `json:"Service"`
	Image   string `json:"Image"`
	State   string `json:"State"`
	Health  string `json:"Health"`
}

const basementCoreStatusPending = "runtime-status"

// Docker Compose reports the state and health separately. A stopped service
// already proves a difference even when its health check has no result.
func knownBasementCoreStatus(state, health string, healthRequired bool) bool {
	switch state {
	case "paused", "restarting", "removing", "dead", "created", "exited":
		return true
	case "running":
		switch health {
		case "":
			return !healthRequired
		case "healthy", "unhealthy", "starting":
			return true
		}
	}
	return false
}

func parseBasementCoreComposeStatus(raw []byte, expected []BasementCoreServiceExpectation) ([]BasementCoreServiceObservation, error) {
	result, pending, err := inspectBasementCoreComposeStatus(raw, expected)
	if err != nil {
		return nil, err
	}
	if slices.Contains(pending, basementCoreStatusPending) {
		return nil, errBasementCoreStatusUnavailable
	}
	if len(pending) != 0 {
		return nil, errors.New("Docker Compose status does not prove every pinned Basement core service")
	}
	return result, nil
}

func inspectBasementCoreComposeStatus(raw []byte, expected []BasementCoreServiceExpectation) ([]BasementCoreServiceObservation, []string, error) {
	data := bytes.TrimSpace(raw)
	if len(data) == 0 {
		return nil, nil, errBasementCoreStatusUnavailable
	}
	var rows []basementCoreComposePS
	if data[0] == '[' {
		if err := json.Unmarshal(data, &rows); err != nil {
			return nil, nil, errBasementCoreStatusUnavailable
		}
	} else {
		decoder := json.NewDecoder(bytes.NewReader(data))
		for {
			var row basementCoreComposePS
			if err := decoder.Decode(&row); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				return nil, nil, errBasementCoreStatusUnavailable
			}
			rows = append(rows, row)
		}
	}
	// Validate the full observation before counting services. An explicit []
	// proves an empty project. Missing identity data cannot prove a change.
	for _, row := range rows {
		if strings.TrimSpace(row.Service) == "" || strings.TrimSpace(row.Image) == "" {
			return nil, nil, errBasementCoreStatusUnavailable
		}
	}
	if len(rows) != len(expected) {
		return nil, nil, errors.New("Docker Compose status does not contain the exact Basement core service set")
	}
	expectedByRef := make(map[string]BasementCoreServiceExpectation, len(expected))
	for _, service := range expected {
		expectedByRef[service.Ref] = service
	}
	result := make([]BasementCoreServiceObservation, 0, len(rows))
	pending := make([]string, 0, len(rows))
	for _, row := range rows {
		want, ok := expectedByRef[row.Service]
		wantImage := want.ImageRef + "@" + want.ImageDigest
		health := strings.ToLower(strings.TrimSpace(row.Health))
		if !ok || row.Image != wantImage {
			return nil, nil, errors.New("Docker Compose status differs from the pinned Basement core service set")
		}
		delete(expectedByRef, row.Service)
		// Cloud readiness waits on pending observations. A point-in-time
		// verification must distinguish incomplete status from a known fault.
		state := strings.ToLower(row.State)
		if !knownBasementCoreStatus(state, health, want.HealthRequired) {
			pending = append(pending, basementCoreStatusPending)
			continue
		}
		if state != "running" || (want.HealthRequired && health != "healthy") || (!want.HealthRequired && health != "") {
			pending = append(pending, "service:"+want.Ref)
			continue
		}
		observedHealth := "not-configured"
		if want.HealthRequired {
			observedHealth = "healthy"
		}
		result = append(result, BasementCoreServiceObservation{
			Ref: want.Ref, ImageRef: want.ImageRef, ImageDigest: want.ImageDigest,
			Status: "running", Health: observedHealth,
		})
	}
	if len(expectedByRef) != 0 {
		return nil, nil, errors.New("Docker Compose status omitted a Basement core service")
	}
	return result, pending, nil
}

type osBasementCoreProber struct{}

func (osBasementCoreProber) Probe(ctx context.Context, expectation BasementCoreHealthExpectation) error {
	if expectation.Kind == "http" && expectation.Port == 8080 {
		return probeCoreRouter(ctx, expectation, routerdiagnostics.ReadHome)
	}
	return probeLocalCoreEndpoint(ctx, expectation)
}

// probeCoreRouter reads the two health resources of a core router whose API
// listens on container loopback.
func probeCoreRouter(ctx context.Context, expectation BasementCoreHealthExpectation, read func(context.Context, string) ([]byte, error)) error {
	if len(expectation.ExpectedStatuses) != 1 || expectation.ExpectedStatuses[0] != 200 || (expectation.Path != routerdiagnostics.HomePing && expectation.Path != routerdiagnostics.HomeMCPRoute) {
		return errors.New("unadmitted core router health probe")
	}
	_, err := read(ctx, expectation.Path)
	return err
}

func probeLocalCoreEndpoint(ctx context.Context, expectation BasementCoreHealthExpectation) error {
	timeout := 30 * time.Second
	if expectation.Kind == "tcp" {
		dialer := net.Dialer{Timeout: timeout}
		connection, err := dialer.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", expectation.Port))
		if err != nil {
			return err
		}
		return connection.Close()
	}
	if expectation.Kind != "http" {
		return errors.New("unsupported core health kind")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", expectation.Port, expectation.Path), nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if !slices.Contains(expectation.ExpectedStatuses, response.StatusCode) {
		return errors.New("unexpected local health status")
	}
	return nil
}

var (
	_ BasementCoreOperations    = (*osBasementCoreOperations)(nil)
	_ basementCoreProcessRunner = osBasementCoreProcessRunner{}
	_ basementCoreProber        = osBasementCoreProber{}
	_ basementOwnerIdentity     = localBasementOwnerIdentity{}
)

// Realize and Verify complete the core's owner identity in its own Pocket
// ID, or, on a joined server, check the Authority's client is bound.
func (i localBasementOwnerIdentity) Realize(ctx context.Context) (localevidence.OwnerRuntimeBinding, error) {
	if i.workspaceRoot != "" && basementCoreJoined(i.workspaceRoot) {
		return joinedBasementOwnerIdentity(i.workspaceRoot)
	}
	result, err := i.service.Realize(ctx)
	return result.Binding, err
}

func (i localBasementOwnerIdentity) Verify(ctx context.Context) (localevidence.OwnerRuntimeBinding, error) {
	if i.workspaceRoot != "" && basementCoreJoined(i.workspaceRoot) {
		return joinedBasementOwnerIdentity(i.workspaceRoot)
	}
	return i.service.Verify(ctx)
}

// ensureTinyAuthZoneClients registers the Pocket ID client of every owned-zone
// TinyAuth the rendered core carries (platform-ko3uj5 slice 4).
func settleTinyAuthZoneClients(ctx context.Context, workspaceRoot string, definition []byte, realize bool) error {
	clients := architecturev2renderer.BasementCoreTinyAuthZoneClients(definition)
	if len(clients) == 0 {
		return nil
	}
	service, err := localowner.NewService(workspaceRoot)
	if err != nil {
		return err
	}
	for _, client := range clients {
		request := localowner.TinyAuthZoneClientRequest{ClientID: client.ClientID, CallbackURL: client.CallbackURL, SecretFile: client.SecretFile}
		if realize {
			err = service.EnsureTinyAuthZoneClient(ctx, request)
		} else {
			err = service.VerifyTinyAuthZoneClient(ctx, request)
		}
		if err != nil {
			return fmt.Errorf("settle the %s Pocket ID client: %w", client.ClientID, err)
		}
	}
	return nil
}
