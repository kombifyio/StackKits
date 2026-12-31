package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/kombifyio/stackkits/internal/agentsurface"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/spf13/cobra"
)

const nodeAppAccessSchema = "kombify.node-app-access.v1"

// appAccessRefusal is the machine-readable reason the paired host gets instead
// of an access.
type appAccessRefusal string

const (
	appAccessRequestInvalid   appAccessRefusal = "request_invalid"
	appAccessNotLinked        appAccessRefusal = "access_not_linked"
	appAccessNotInstalled     appAccessRefusal = "app_not_installed"
	appAccessNotSupported     appAccessRefusal = "app_not_supported"
	appAccessNotReady         appAccessRefusal = "app_not_ready"
	appAccessOwnerNotSetUp    appAccessRefusal = "owner_not_set_up"
	appAccessCredentialFailed appAccessRefusal = "credential_not_created" // #nosec G101 -- A refusal code, not a credential.
)

func (r appAccessRefusal) Error() string { return "application access refused: " + string(r) }

type nodeAppAccessAnswer struct {
	SchemaVersion string            `json:"schemaVersion"`
	UseCase       string            `json:"useCase"`
	Alternative   string            `json:"alternative"`
	Origin        string            `json:"origin"`
	Auth          nodeAppAnswerAuth `json:"auth"`
	Credential    string            `json:"credential"`
	// Household is what the use case declares: "closed", or "owner-shared" for an
	// application the owner may share with the household.
	Household string `json:"household"`
	// Installation is what the owner's decision is tied to. It is empty for a
	// closed application.
	Installation string `json:"installation"`
}

// nodeAppAnswerAuth carries every field, also those a kind does not use.
type nodeAppAnswerAuth struct {
	Kind       string `json:"kind"`
	HeaderName string `json:"headerName"`
	Prefix     string `json:"prefix"`
	Username   string `json:"username"`
}

// runIdentityAppAccess tells the paired host connector where one installed
// application listens right now and gives it a dedicated, limited credential.
// The loopback port changes with every container start, so nothing is written
// to a file. The answer goes to a private pipe and to nothing else.
func runIdentityAppAccess(cmd *cobra.Command, _ []string) error {
	if !answersOnPrivatePipe(cmd) {
		return errors.New("application access is answered on a private pipe only")
	}
	var request struct {
		ServerID    string `json:"serverId"`
		UseCase     string `json:"useCase"`
		Alternative string `json:"alternative"`
	}
	refuse := func(err error) error {
		var reason appAccessRefusal
		if !errors.As(err, &reason) {
			reason = appAccessNotReady
		}
		_ = json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]string{
			"schemaVersion": nodeAppAccessSchema, "useCase": request.UseCase, "alternative": request.Alternative, "refusal": string(reason),
		})
		return reason
	}
	decoder := json.NewDecoder(io.LimitReader(cmd.InOrStdin(), 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF ||
		request.ServerID == "" || request.UseCase == "" || request.Alternative == "" {
		return refuse(appAccessRequestInvalid)
	}
	root := getWorkDir()
	account, linked := photoFactsAccount(root, request.ServerID)
	if !linked {
		return refuse(appAccessNotLinked)
	}
	// Issuing takes several calls and each one admits the container again.
	ctx, cancel := context.WithTimeout(cmd.Context(), 40*time.Second)
	defer cancel()
	answer, err := readAppAccess(ctx, root, account, request.UseCase, request.Alternative, cmd.ErrOrStderr())
	if err != nil {
		return refuse(err)
	}
	// The link may have been removed while the credential was read.
	if still, linked := photoFactsAccount(root, request.ServerID); !linked || still != account {
		return refuse(appAccessNotLinked)
	}
	return json.NewEncoder(cmd.OutOrStdout()).Encode(answer)
}

// answersOnPrivatePipe reports whether standard output is a pipe that belongs to
// this account and that only it can read, as the paired host opens it. A terminal, a file, a device or
// a socket could keep or show the credential.
func answersOnPrivatePipe(cmd *cobra.Command) bool {
	out, ok := cmd.OutOrStdout().(*os.File)
	if !ok {
		return false
	}
	info, err := out.Stat()
	return err == nil && info.Mode().Type() == os.ModeNamedPipe && info.Mode().Perm()&0o077 == 0 && ownedByThisAccount(info)
}

// readAppAccess returns the declared access to one applied application, with a
// credential issued or checked for this call. notes takes one line without
// values when the credential works but does not see everything yet.
func readAppAccess(ctx context.Context, root, account, useCase, alternative string, notes io.Writer) (nodeAppAccessAnswer, error) {
	answer := nodeAppAccessAnswer{SchemaVersion: nodeAppAccessSchema, UseCase: useCase, Alternative: alternative}
	confirmed, err := identity.ConfirmedHomeAgentRights(root)
	if err != nil {
		return answer, appAccessNotReady
	}
	err = withAppliedApp(ctx, root, func(current *nativeV2AppliedAuthority) bool {
		return current.Lineage.PocketIDSubject == account
	}, useCase, alternative, func(app appliedApp) error {
		// The credential carries what the Owner confirmed in the Hub, never what a
		// later release would add to it.
		permissions, allowed := confirmed.Within(useCase+"/"+alternative, identity.HomeAgentAppRight{Credential: app.declared.Credential, Permissions: app.declared.Permissions})
		if !allowed {
			return appAccessNotLinked
		}
		request := appsetup.NodeAppAccessRequest{
			Workspace: app.workspace, ModuleRef: app.moduleRef, Client: app.Client, Origin: app.Origin,
			Permissions: permissions, OwnerSubject: account, IssueCoolifyKey: app.IssueKey,
			NameInstallation: app.declared.Household == agentsurface.HouseholdOwnerShared,
		}
		if request.Owner, err = app.owner(); err != nil {
			return err
		}
		switch app.moduleRef {
		case "stackkits-nextcloud-runtime":
			if request.Nextcloud, err = nativehost.NewStandaloneComposeNextcloud(ctx, app.workspace, app.deployment); err != nil {
				return appAccessNotReady
			}
		case "stackkits-opencloud-runtime":
			if request.OpenCloud, err = nativehost.NewStandaloneComposeOpenCloud(ctx, app.workspace, app.deployment); err != nil {
				return appAccessNotReady
			}
		case "stackkits-papra-runtime":
			descriptor, err := parsePrivateSetupBundle("papra", app.deployment.Bundle)
			if err != nil {
				return appAccessNotReady
			}
			request.RouteOrigin = privateRouteOrigin(descriptor)
		}
		access, err := appsetup.EnsureNodeAppAccess(ctx, request)
		switch {
		case errors.Is(err, appsetup.ErrNodeAppUnsupported):
			return appAccessNotSupported
		case errors.Is(err, appsetup.ErrNodeAppOwnerMissing):
			return appAccessOwnerNotSetUp
		case errors.Is(err, appsetup.ErrNodeAppNotReady), ctx.Err() != nil:
			return appAccessNotReady
		case err != nil:
			if errors.Is(err, appsetup.ErrNodeAppAccountTaken) && notes != nil {
				_, _ = fmt.Fprintln(notes, err)
			}
			return appAccessCredentialFailed
		}
		if access.Incomplete && notes != nil {
			_, _ = fmt.Fprintln(notes, "The application access works, but it could not be given a view of everything the owner has yet; the next request tries again.")
		}
		answer.Origin, answer.Auth, answer.Credential = app.Origin, nodeAppAnswerAuth(app.declared.Auth), access.Secret
		answer.Auth.Username, answer.Household = access.Username, app.declared.Household
		answer.Installation = access.Installation
		return nil
	})
	if err != nil {
		return nodeAppAccessAnswer{}, err
	}
	return answer, nil
}

// appliedApp is one applied application on its verified loopback address, for
// the duration of one call.
type appliedApp struct {
	nativehost.MarketplaceAccess
	workspace, moduleRef string
	declared             agentsurface.NodeAccess
	deployment           nativehost.SelectedPaaSWorkloadDeployment
}

// withAppliedApp runs use against an application this node's owner applied and
// withholds its result when the installation changed meanwhile. Its errors are
// appAccessRefusal values.
func withAppliedApp(ctx context.Context, root string, admit func(*nativeV2AppliedAuthority) bool, useCase, alternative string, use func(appliedApp) error) error {
	chosen := chooseAppliedSources(root)
	current, err := inspectNativeV2AppliedAuthority(ctx, root, specFile)
	if err != nil {
		return appAccessNotReady
	}
	// The inspection takes seconds and records its sources at the end. A setup
	// file or Inventory written meanwhile is not the one it resolved.
	if chosen.known && chosen != inspectedSources(current) {
		return appAccessNotReady
	}
	if !admit(&current) {
		return appAccessNotLinked
	}
	owner, err := localowner.NewService(current.WorkspaceRoot)
	if err != nil {
		return appAccessNotReady
	}
	binding, err := owner.Verify(ctx)
	if err != nil || binding.OwnerRef != current.OwnerRef || binding.PocketIDSubject != current.Lineage.PocketIDSubject ||
		localevidence.OwnerRuntimeBindingDigest(binding) != current.Lineage.OwnerBindingDigest {
		return appAccessNotReady
	}
	workload, moduleRef, err := appliedAppWorkload(current.Plan, useCase, alternative)
	if err != nil {
		return err
	}
	app := appliedApp{workspace: current.WorkspaceRoot, moduleRef: moduleRef}
	var declared bool
	if app.declared, declared, err = agentsurface.DeclaredNodeAccess(useCase, alternative); err != nil || !declared {
		return appAccessNotSupported
	}
	// A refusal of use stands. Every other failure is an application this node
	// cannot reach or verify right now.
	var refusal error
	run := func(client *http.Client, origin string) error {
		app.Client, app.Origin = client, origin
		refusal = use(app)
		return refusal
	}
	if workload == "marketplace" {
		err = withAppliedMarketplace(ctx, current, func(access nativehost.MarketplaceAccess) error {
			app.IssueKey = access.IssueKey
			return run(access.Client, access.Origin)
		})
	} else {
		app.deployment, err = nativeAppliedWorkloadDeployment(current, workload)
		if err != nil || app.deployment.ModuleRef != moduleRef || app.deployment.SiteRef != current.Owner.Binding.SiteRef ||
			app.deployment.NodeRef != current.Owner.Binding.NodeRef || app.deployment.ExecutionChannelRef != current.Owner.Binding.ChannelRef {
			return appAccessNotReady
		}
		if app.deployment.RuntimeAdapter.ID != "standalone-compose" {
			return appAccessNotSupported
		}
		err = nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, current.WorkspaceRoot, app.deployment, run)
	}
	if refusal != nil {
		return refusal
	}
	if err != nil {
		return appAccessNotReady
	}
	if err := appliedAuthorityStands(ctx, root, chosen, current); err != nil {
		return appAccessNotReady
	}
	return nil
}

// appliedSources are the setup file and the Inventory a lookup starts from.
type appliedSources struct {
	// known is false when they could not be read or lie outside the workspace.
	known, inventory         bool
	specPath, specDigest     string
	inventoryPath, invDigest string
}

// chooseAppliedSources selects and reads both files as every lookup does.
func chooseAppliedSources(root string) appliedSources {
	held, err := confinedfs.Open(root)
	if err != nil {
		return appliedSources{}
	}
	defer func() { _ = held.Close() }()
	transaction, err := held.BeginTransaction()
	if err != nil {
		return appliedSources{}
	}
	defer func() { _ = transaction.Close() }()
	specPath, specDigest := snapshotWorkspaceSpecDigest(held.Name(), specFile, transaction)
	present, inventoryPath, inventoryDigest, err := snapshotWorkspaceInventoryDigest(held.Name(), transaction)
	return appliedSources{
		known: err == nil && specDigest != "", specPath: specPath, specDigest: specDigest,
		inventory: present, inventoryPath: inventoryPath, invDigest: inventoryDigest,
	}
}

func inspectedSources(current nativeV2AppliedAuthority) appliedSources {
	return appliedSources{
		known: current.InventorySnapshotted && current.SpecDigest != "", specPath: current.SpecRelPath, specDigest: current.SpecDigest,
		inventory: current.InventoryPresent, inventoryPath: current.InventoryRelPath, invDigest: current.InventoryDigest,
	}
}

// appliedAuthorityStands reports whether the installation is still the one
// current describes. Unchanged files prove it without resolving the plan a
// second time, because the assistant waits for every answer; anything unclear
// is decided by a complete inspection.
func appliedAuthorityStands(ctx context.Context, root string, chosen appliedSources, current nativeV2AppliedAuthority) error {
	unchanged := func() error {
		held, err := confinedfs.Open(current.WorkspaceRoot)
		if err != nil {
			return err
		}
		defer func() { _ = held.Close() }()
		transaction, err := held.BeginTransaction()
		if err != nil {
			return err
		}
		defer func() { _ = transaction.Close() }()
		return verifyNativeV2AppliedAuthorityUnchanged(ctx, transaction, current, nativeV2InspectionOptions{requireApply: true})
	}
	if latest := chooseAppliedSources(root); chosen.known && latest.known {
		if latest != chosen {
			return errors.New("the setup of this server changed")
		}
		if unchanged() == nil {
			return nil
		}
	}
	latest, err := inspectNativeV2AppliedAuthority(ctx, root, specFile)
	if err != nil {
		return err
	}
	if latest.Plan.Binding() != current.Plan.Binding() || latest.Lineage != current.Lineage {
		return errors.New("the applied installation changed")
	}
	return nil
}

func withAppliedMarketplace(ctx context.Context, current nativeV2AppliedAuthority, use func(nativehost.MarketplaceAccess) error) error {
	request, err := loadArchitectureV2AppliedRuntimeRequest(ctx, current.WorkspaceRoot, current.Plan, current.Manifest)
	if err != nil {
		return err
	}
	document, err := nativeBackupMarketplaceInstallationDocument(request, nativehost.LocalTargetBinding{
		SiteRef: current.Owner.Binding.SiteRef, NodeRef: current.Owner.Binding.NodeRef, ExecutionChannelRef: current.Owner.Binding.ChannelRef,
	})
	if err != nil {
		return err
	}
	return nativehost.WithMarketplaceAccess(ctx, current.WorkspaceRoot, document, use)
}

// appliedAppWorkload finds the applied workload that runs one alternative of a
// use case. A companion has its own workload: Paperless-ngx is documents, which
// belongs to files.
func appliedAppWorkload(plan generationartifact.VerifiedPlan, useCase, alternative string) (workload, moduleRef string, err error) {
	var applied struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ID        string `json:"id"`
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
		} `json:"workloads"`
	}
	if json.Unmarshal(plan.Canonical(), &applied) != nil {
		return "", "", appAccessNotReady
	}
	selected, modules := map[string]string{}, map[string]string{}
	for _, entry := range applied.Workloads {
		selected[entry.ID], modules[entry.ID] = entry.Alternative.ID, entry.Alternative.ModuleRef
	}
	groups, err := architecturev2.GroupSelectedApplications(selected)
	if err != nil {
		return "", "", appAccessNotReady
	}
	for id, choice := range groups[useCase] {
		if choice == alternative {
			return id, modules[id], nil
		}
	}
	return "", "", appAccessNotInstalled
}

// owner reads the administrator the application was set up with. It issues the
// dedicated credential and never leaves this process.
func (a appliedApp) owner() (appsetup.NodeAppOwner, error) {
	action, supported := appsetup.NodeAppOwnerAction(a.moduleRef)
	if !supported {
		return appsetup.NodeAppOwner{}, appAccessNotSupported
	}
	if action == "" {
		return appsetup.NodeAppOwner{}, nil
	}
	if ref, err := custodiedOwnerPasswordRef(a.deployment, action); err == nil {
		password, err := localevidence.ResolveLocalSecretMaterial(a.workspace, ref)
		if err != nil {
			return appsetup.NodeAppOwner{}, appAccessOwnerNotSetUp
		}
		defer clear(password)
		return appsetup.NodeAppOwner{Username: "owner", Password: string(password)}, nil
	}
	adapter, err := nativeApplicationSetupAdapter(a.deployment)
	if err != nil {
		return appsetup.NodeAppOwner{}, appAccessNotSupported
	}
	setup, ok := appsetup.DescribeNativeAction(action, adapter)
	if !ok || setup.CredentialsFile == "" {
		return appsetup.NodeAppOwner{}, appAccessNotSupported
	}
	if _, err := os.Lstat(filepath.Join(a.workspace, setup.CredentialsFile)); errors.Is(err, os.ErrNotExist) {
		return appsetup.NodeAppOwner{}, appAccessOwnerNotSetUp
	}
	var credentials struct {
		Username    string `json:"username"`
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if readNativeSetupCredentialJSON(a.workspace, setup.CredentialsFile, &credentials) != nil {
		return appsetup.NodeAppOwner{}, appAccessCredentialFailed
	}
	return appsetup.NodeAppOwner{Username: credentials.Username, Email: credentials.Email, Password: credentials.Password}, nil
}
