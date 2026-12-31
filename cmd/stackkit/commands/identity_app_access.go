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
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/agentsurface"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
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
	appAccessNotChecked       appAccessRefusal = "app_not_checked"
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
			reason = appAccessNotChecked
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
	// Decrypting the certificate authority's key takes about 0.3 seconds on a
	// home server, and this command never uses it.
	localevidence.TrustSignedStepCAKeyFit()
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
		return answer, appAccessNotChecked
	}
	err = withAppliedApp(ctx, root, func(current appliedHome) bool {
		return current.account() == account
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
			WhileUnchanged:   app.whileUnchanged,
		}
		if request.Owner, err = app.owner(); err != nil {
			return err
		}
		switch app.moduleRef {
		case "stackkits-nextcloud-runtime":
			if request.Nextcloud, err = nativehost.NewStandaloneComposeNextcloud(ctx, app.workspace, app.deployment); err != nil {
				return appAccessNotChecked
			}
		case "stackkits-opencloud-runtime":
			if request.OpenCloud, err = nativehost.NewStandaloneComposeOpenCloud(ctx, app.workspace, app.deployment); err != nil {
				return appAccessNotChecked
			}
		case "stackkits-papra-runtime":
			descriptor, err := parsePrivateSetupBundle("papra", app.deployment.Bundle)
			if err != nil {
				return appAccessNotChecked
			}
			request.RouteOrigin = privateRouteOrigin(descriptor)
		}
		access, err := appsetup.EnsureNodeAppAccess(ctx, request)
		var refusal appAccessRefusal
		switch {
		case errors.As(err, &refusal):
			return refusal
		case errors.Is(err, appsetup.ErrNodeAppUnsupported):
			return appAccessNotSupported
		case errors.Is(err, appsetup.ErrNodeAppOwnerMissing):
			return appAccessOwnerNotSetUp
		case ctx.Err() != nil:
			return appAccessNotChecked
		case errors.Is(err, appsetup.ErrNodeAppNotReady):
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
	// whileUnchanged runs an action that leaves something behind, in the
	// application or in custody.
	whileUnchanged func(act func() error) error
}

// appliedHome is what the last Apply its owner signed put on this server. It
// needs no plan resolution, which takes many seconds on every question, and it
// stays true while the setup file or the hardware moves on without an Apply.
type appliedHome struct {
	retainedApplyAuthority
	bindingDigest string
}

func (h appliedHome) account() string { return h.binding.PocketIDSubject }

// inspectAppliedHome verifies the signed Apply, its generated files, its owner
// and the sign-in binding.
func inspectAppliedHome(ctx context.Context, root string) (appliedHome, error) {
	last, err := loadRetainedApplyAuthority(ctx, root, false)
	if errors.Is(err, errModernLifecycleUnsupported) {
		return appliedHome{}, appAccessNotSupported
	}
	if err != nil {
		return appliedHome{}, appAccessNotChecked
	}
	if err := requireNoLaterChange(ctx, last); err != nil {
		return appliedHome{}, err
	}
	owner, err := localowner.NewService(last.workspace)
	if err != nil {
		return appliedHome{}, appAccessNotChecked
	}
	binding, err := owner.Verify(ctx)
	digest := localevidence.OwnerRuntimeBindingDigest(last.binding)
	if err != nil || localevidence.OwnerRuntimeBindingDigest(binding) != digest {
		return appliedHome{}, appAccessNotChecked
	}
	return appliedHome{retainedApplyAuthority: last, bindingDigest: digest}, nil
}

// requireNoLaterChange refuses while an update, a removal or a restore is
// about to change this server, and after an Apply without its own signed
// result, which left a state nobody stated. It asks in this order, so a change
// that ends between the two is seen by the second. It reads only local files.
func requireNoLaterChange(ctx context.Context, last retainedApplyAuthority) error {
	if lifecyclemutation.RequireIdle(last.workspace) != nil {
		return appAccessNotChecked
	}
	journal, err := architecturev2.NewProductApplyFileJournal(last.workspace)
	if err != nil {
		return appAccessNotChecked
	}
	changed, err := journal.ChangedSince(ctx, last.retained.apply.RetainedApplyRecord)
	if errors.Join(err, journal.Close()) != nil || changed {
		return appAccessNotChecked
	}
	return nil
}

// requireInUse refuses an application its owner removed or stopped after the
// Apply that ran it.
func (h appliedHome) requireInUse(workload string) error {
	_, removed, err := nativehost.ReadRetiredApplicationRuntime(h.workspace, h.retained.apply.RequestDigest(), workload)
	switch {
	case err != nil:
		return appAccessNotChecked
	case removed:
		return appAccessNotInstalled
	}
	if workload == "marketplace" {
		began, complete, err := nativehost.MarketplaceRemoval(h.workspace, h.retained.apply.RequestDigest())
		switch {
		case err != nil || began && !complete:
			return appAccessNotChecked
		case began:
			return appAccessNotInstalled
		}
	}
	stopped, err := servicecontrol.WorkloadStoppedByOwner(h.workspace, workload)
	switch {
	case err != nil:
		return appAccessNotChecked
	case stopped:
		return appAccessNotReady
	}
	return nil
}

// stands reads the last signed Apply again and refuses when it is another one
// or the application was removed or stopped meanwhile.
func (h appliedHome) stands(ctx context.Context, root, workload string) error {
	latest, err := inspectAppliedHome(ctx, root)
	if err != nil {
		return err
	}
	if latest.receiptHash != h.receiptHash || latest.bindingDigest != h.bindingDigest || latest.retained.apply.ResultHash != h.retained.apply.ResultHash {
		return appAccessNotChecked
	}
	if err := latest.requireInUse(workload); err != nil {
		return err
	}
	// Verifying the sign-in asked over the network, and an Apply that was still
	// planning may have begun meanwhile.
	return requireNoLaterChange(ctx, latest.retainedApplyAuthority)
}

// whileUnchanged runs act under the lifecycle lock, after the home was looked
// at again. No Apply, update, removal or backup runs meanwhile, so nothing is
// written for an application that is just going away.
func (h appliedHome) whileUnchanged(ctx context.Context, root, workload string, act func() error) error {
	refusal := error(appAccessNotChecked)
	_ = withLifecycleMutation(h.workspace, "identity agent-link app-access", func() error {
		if refusal = h.stands(ctx, root, workload); refusal == nil {
			refusal = act()
		}
		return refusal
	})
	return refusal
}

// withAppliedApp runs use against an application this node's owner applied and
// withholds its result when the installation changed meanwhile. Its errors are
// appAccessRefusal values.
func withAppliedApp(ctx context.Context, root string, admit func(appliedHome) bool, useCase, alternative string, use func(appliedApp) error) error {
	current, err := inspectAppliedHome(ctx, root)
	if err != nil {
		return err
	}
	if !admit(current) {
		return appAccessNotLinked
	}
	plan, err := retainedResolvedPlanBytes(current.retained.apply)
	if err != nil {
		return appAccessNotChecked
	}
	workload, moduleRef, err := appliedAppWorkload(plan, useCase, alternative)
	if err != nil {
		return err
	}
	if err := current.requireInUse(workload); err != nil {
		return err
	}
	app := appliedApp{workspace: current.workspace, moduleRef: moduleRef}
	app.whileUnchanged = func(act func() error) error { return current.whileUnchanged(ctx, root, workload, act) }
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
		if app.deployment, err = current.deployment(ctx, workload, moduleRef); err != nil {
			return err
		}
		err = nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, current.workspace, app.deployment, run)
	}
	switch {
	case refusal != nil:
		return refusal
	case errors.Is(err, nativehost.ErrApplicationNotRunning):
		return appAccessNotReady
	case err != nil:
		return appAccessNotChecked
	}
	// Nothing asks the application any more after this last look.
	return current.stands(ctx, root, workload)
}

// deployment is the application exactly as the last Apply ran it on this
// server. Its errors are appAccessRefusal values.
func (h appliedHome) deployment(ctx context.Context, workload, moduleRef string) (nativehost.SelectedPaaSWorkloadDeployment, error) {
	none := nativehost.SelectedPaaSWorkloadDeployment{}
	custody, err := h.retained.custody(ctx, h.workspace)
	if err != nil {
		return none, appAccessNotChecked
	}
	owner := h.retained.owner.Binding
	deployments, err := nativehost.AppliedStandaloneComposeWorkloads(custody.Request(), nativehost.LocalTargetBinding{
		SiteRef: owner.SiteRef, NodeRef: owner.NodeRef, ExecutionChannelRef: owner.ChannelRef,
	})
	if err != nil {
		return none, appAccessNotChecked
	}
	for _, deployment := range deployments {
		signed := h.retained.workload(workload, deployment.InstanceRef)
		if deployment.WorkloadRef != workload || deployment.ModuleRef != moduleRef || signed == nil ||
			signed.RuntimeOwnerRef != deployment.RuntimeAdapter.ID ||
			!slices.Contains(signed.Artifacts, architecturev2.AppliedArtifactIdentity{Ref: deployment.ArtifactRef, Digest: deployment.ArtifactDigest}) {
			continue
		}
		for _, target := range custody.Requirements().RuntimeInstances {
			if target.InstanceRef == deployment.InstanceRef && target.WorkloadRef == workload && target.RuntimeAdapter != nil {
				deployment.RuntimeAdapterCapabilities = slices.Clone(target.RuntimeAdapter.Capabilities)
				return deployment, nil
			}
		}
	}
	// The application runs under another manager, for example Coolify.
	return none, appAccessNotSupported
}

func withAppliedMarketplace(ctx context.Context, current appliedHome, use func(nativehost.MarketplaceAccess) error) error {
	request, err := current.retained.marketplaceRequest(ctx, current.workspace)
	if err != nil {
		return err
	}
	owner := current.retained.owner.Binding
	document, err := nativeBackupMarketplaceInstallationDocument(request, nativehost.LocalTargetBinding{
		SiteRef: owner.SiteRef, NodeRef: owner.NodeRef, ExecutionChannelRef: owner.ChannelRef,
	})
	if err != nil {
		return err
	}
	return nativehost.WithMarketplaceAccess(ctx, current.workspace, document, use)
}

// appliedAppWorkload finds the applied workload that runs one alternative of a
// use case. A companion has its own workload: Paperless-ngx is documents, which
// belongs to files.
func appliedAppWorkload(plan []byte, useCase, alternative string) (workload, moduleRef string, err error) {
	var applied struct {
		Workloads []struct {
			ID          string `json:"id"`
			Alternative struct {
				ID        string `json:"id"`
				ModuleRef string `json:"moduleRef"`
			} `json:"alternative"`
		} `json:"workloads"`
	}
	if json.Unmarshal(plan, &applied) != nil {
		return "", "", appAccessNotChecked
	}
	selected, modules := map[string]string{}, map[string]string{}
	for _, entry := range applied.Workloads {
		selected[entry.ID], modules[entry.ID] = entry.Alternative.ID, entry.Alternative.ModuleRef
	}
	groups, err := architecturev2.GroupSelectedApplications(selected)
	if err != nil {
		return "", "", appAccessNotChecked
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
