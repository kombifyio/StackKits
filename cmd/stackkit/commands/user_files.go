package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kombifyio/stackkits/cmd/stackkit/user"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/identity"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/resolvedplan"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type nativeFilesHouseholdProvisioner struct{}

func (nativeFilesHouseholdProvisioner) EnsureFilesAccount(ctx context.Context, workspace string, member localowner.HouseholdUser) (account user.FilesAccount, returnErr error) {
	err := withLifecycleMutation(workspace, "user files ensure", func() error {
		observed, err := ensureNativeFilesHouseholdAccount(ctx, workspace, member)
		account = observed
		return err
	})
	return account, err
}

func (nativeFilesHouseholdProvisioner) RevealFilesCredential(ctx context.Context, workspace string, member localowner.HouseholdUser) (material []byte, returnErr error) {
	err := withLifecycleMutation(workspace, "user files credential", func() error {
		account, err := ensureNativeFilesHouseholdAccount(ctx, workspace, member)
		if err != nil {
			return err
		}
		if !account.Selected {
			return errors.New("the current Plan does not select Cloudreve Files")
		}
		ref, err := appsetup.CloudreveHouseholdCredentialRef(member.Username, member.Email)
		if err != nil {
			return err
		}
		material, err = localevidence.ResolveLocalSecretMaterial(workspace, ref)
		if err != nil {
			return errors.New("the Files household credential is not available in valid local-owner custody")
		}
		return nil
	})
	if err != nil {
		clear(material)
		return nil, err
	}
	return material, nil
}

// RevokeFilesAccess disables the removed Pocket ID subject's Nextcloud account
// when `files=nextcloud` is applied on this node, ending active Nextcloud web,
// OCS and WebDAV sessions before Pocket ID user deletion. Callers already hold
// the node lifecycle mutation lock via liveHousehold.
func (nativeFilesHouseholdProvisioner) RevokeFilesAccess(ctx context.Context, workspace, subject string) ([]identity.HomeRevokedArtifact, error) {
	authority, err := inspectNativeV2OwnerSetupAuthority(ctx, workspace, specFile)
	if err != nil {
		if errors.Is(err, errNativeV2ClosureUnavailable) && !stackSpecPresent(workspace) {
			return nil, nil
		}
		return nil, fmt.Errorf("inspect applied workload authority before revoking Files sessions: %w", err)
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(authority.Plan.Canonical())
	if err != nil {
		return nil, err
	}
	contracts, err := applicationlifecycle.ContractsFromResolvedPlan(plan)
	if err != nil {
		return nil, err
	}
	hasFiles := false
	for i := range contracts {
		if contracts[i].WorkloadRef == "files" {
			hasFiles = true
			break
		}
	}
	if !hasFiles {
		return nil, nil
	}
	deployment, err := nativeAppliedWorkloadDeployment(authority, "files")
	if err != nil {
		return nil, fmt.Errorf("resolve applied Files workload before revoking sessions: %w", err)
	}
	if deployment.ModuleRef != "stackkits-nextcloud-runtime" {
		return nil, nil
	}
	beforeCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, authority.WorkspaceRoot, deployment)
	if err != nil {
		return nil, fmt.Errorf("observe Nextcloud container custody before user revocation: %w", err)
	}
	ncHost, err := nativehost.NewStandaloneComposeNextcloud(ctx, authority.WorkspaceRoot, deployment)
	if err != nil {
		return nil, err
	}
	result, err := appsetup.RevokeNextcloudUser(ctx, ncHost, subject)
	if err != nil {
		return nil, err
	}
	afterCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, authority.WorkspaceRoot, deployment)
	if err != nil {
		return nil, fmt.Errorf("verify Nextcloud container custody after user revocation: %w", err)
	}
	if beforeCustody["nextcloud"] == "" || beforeCustody["nextcloud"] != afterCustody["nextcloud"] {
		return nil, errors.New("Nextcloud container identity changed during user revocation")
	}
	artifact := identity.HomeRevokedArtifact{ID: "nextcloud-account"}
	switch {
	case !result.Present:
		artifact.Status = "not-present"
		artifact.Detail = "removed member had no Nextcloud account"
	case result.AlreadyDisabled:
		artifact.Status = "disabled"
		artifact.Detail = "Nextcloud account was already disabled"
	default:
		artifact.Status = "disabled"
		artifact.Detail = "Nextcloud user disabled and active web, OCS and WebDAV sessions invalidated"
	}
	return []identity.HomeRevokedArtifact{artifact}, nil
}

func ensureNativeFilesHouseholdAccount(ctx context.Context, workspace string, member localowner.HouseholdUser) (user.FilesAccount, error) {
	authority, err := inspectNativeV2AppliedAuthority(ctx, workspace, specFile)
	if err != nil {
		return user.FilesAccount{}, err
	}
	plan, err := resolvedplan.DecodeCanonicalPlan(authority.Plan.Canonical())
	if err != nil {
		return user.FilesAccount{}, err
	}
	contracts, err := applicationlifecycle.ContractsFromResolvedPlan(plan)
	if err != nil {
		return user.FilesAccount{}, err
	}
	var files *applicationlifecycle.Contract
	for i := range contracts {
		if contracts[i].WorkloadRef == "files" {
			candidate := contracts[i]
			files = &candidate
			break
		}
	}
	if files == nil {
		return user.FilesAccount{Selected: false}, nil
	}
	setup := architectureV2SetupInput(plan, *files, nil)
	deployment, err := nativeAppliedWorkloadDeployment(authority, "files")
	if err != nil {
		return user.FilesAccount{}, err
	}
	required, err := requiresCloudreveAccount(setup, deployment.ModuleRef, deployment.Bundle)
	if err != nil || !required {
		return user.FilesAccount{}, err
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return user.FilesAccount{}, err
	}
	description, supported := appsetup.DescribeNativeAction(setup.ActionRefs[0], adapter)
	if !supported {
		return user.FilesAccount{}, errors.New("the selected runtime adapter cannot provision app-local Files accounts")
	}
	if !appsetup.CloudreveReleaseAdmitted(deployment.Release) {
		return user.FilesAccount{}, errors.New("the applied Files version is outside the household provisioner contract")
	}

	ownerCredentials, err := readFilesOwnerCredentials(authority.WorkspaceRoot, description.CredentialsFile)
	if err != nil {
		return user.FilesAccount{}, err
	}
	defer func() { ownerCredentials.Password = "" }()
	if strings.TrimSpace(ownerCredentials.Email) == "" || strings.TrimSpace(ownerCredentials.Password) == "" {
		return user.FilesAccount{}, errors.New("the Files owner credential is unavailable for household provisioning")
	}

	ref, err := appsetup.CloudreveHouseholdCredentialRef(member.Username, member.Email)
	if err != nil {
		return user.FilesAccount{}, err
	}
	if err := localevidence.MaterializeLocalSecret(authority.WorkspaceRoot, ref); err != nil {
		return user.FilesAccount{}, fmt.Errorf("establish Files household credential custody: %w", err)
	}
	material, err := localevidence.ResolveLocalSecretMaterial(authority.WorkspaceRoot, ref)
	if err != nil {
		return user.FilesAccount{}, errors.New("the Files household credential custody is invalid")
	}
	defer clear(material)
	householdPassword := string(material)
	defer func() { householdPassword = "" }()

	var observed appsetup.CloudreveHouseholdResult
	err = adapter.WithHTTP(ctx, authority.WorkspaceRoot, deployment, func(client *http.Client, baseURL string) error {
		result, setupErr := appsetup.EnsureCloudreveHouseholdUser(ctx, client, baseURL, appsetup.CloudreveHouseholdRequest{
			OwnerEmail: ownerCredentials.Email, OwnerPassword: ownerCredentials.Password,
			Email: member.Email, Nickname: member.Username, Password: householdPassword,
			ExpectedVersion: deployment.Release,
		})
		observed = result
		return setupErr
	})
	if err != nil {
		return user.FilesAccount{}, err
	}
	if observed.UserID == "" || !strings.EqualFold(observed.Email, strings.TrimSpace(member.Email)) || observed.Nickname != strings.TrimSpace(member.Username) || observed.GroupID != 2 {
		return user.FilesAccount{}, errors.New("Cloudreve did not verify the exact non-admin household identity")
	}
	if member.Subject != "" {
		if err := keepFilesSignIn(ctx, authority.WorkspaceRoot, deployment, member.Subject, observed.Email, householdPassword); err != nil {
			printWarning("the Files account is ready, but its page will ask this person to sign in: %v", err)
		}
	}
	return user.FilesAccount{Selected: true, AccountRef: observed.UserID, Email: observed.Email}, nil
}

// requiresCloudreveAccount distinguishes app-local provisioning from native
// Pocket ID sign-in. An invitation alone cannot prove a Nextcloud session.
func requiresCloudreveAccount(setup applicationlifecycle.SetupInput, moduleRef string, bundle []byte) (bool, error) {
	if setup.Policy != "on-demand" || len(setup.ActionRefs) != 1 {
		return false, errors.New("the selected Files workload has no supported account setup")
	}
	switch {
	case setup.ActionRefs[0] == "cloudreve-owner-bootstrap" && moduleRef == "stackkits-cloudreve-runtime":
		return true, nil
	case setup.ActionRefs[0] == appsetup.NextcloudOwnerLoginAction && moduleRef == "stackkits-nextcloud-runtime":
		if _, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-nextcloud-runtime", bundle); err != nil {
			return false, fmt.Errorf("verify Nextcloud sign-in bundle: %w", err)
		}
		return false, nil
	default:
		return false, errors.New("the selected Files setup does not match a supported account provider")
	}
}
