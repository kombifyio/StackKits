package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kombifyio/stackkits/internal/applicationimport"
	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/applicationrelease"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownapplication"
	"github.com/kombifyio/stackkits/internal/restoreactivation"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/servicecontrol"
)

// vaultImportStart is how long the vault may take to answer with the copied
// data: its first start brings an older database up to date.
const vaultImportStart = 3 * time.Minute

// runVaultImport runs one phase of --into vault: the data of an existing
// Vaultwarden container replaces the installed, still empty vault.
func runVaultImport(cmd *cobra.Command, phase string, req ownapplication.AdoptionRequest) error {
	ctx, wd := commandContext(cmd), getWorkDir()
	var authority nativeV2AppliedAuthority
	// Standard output carries only the result, whatever setup and backup report.
	defer func(previous bool) { machineOutputCommandActive = previous }(machineOutputCommandActive)
	machineOutputCommandActive = true
	hooks := ownapplication.VaultHooks{
		Target: func(ctx context.Context) (target ownapplication.VaultTarget, err error) {
			if authority, err = inspectNativeV2AppliedAuthority(ctx, wd, specFile); err != nil {
				return target, fmt.Errorf("an import requires an installed and verified Direct Compose node: %w", err)
			}
			return vaultImportTarget(wd, authority)
		},
		OwnerRegistered: func(ctx context.Context) error { return requireRegisteredVaultOwner(ctx, wd, authority) },
	}
	if phase == "plan" || phase == "adopt" || phase == "verify" {
		var err error
		if authority, err = inspectNativeV2AppliedAuthority(ctx, wd, specFile); err != nil {
			return fmt.Errorf("an import requires an installed and verified Direct Compose node: %w", err)
		}
		if req.HelperImage, err = ownAdoptionHelperImage(authority); err != nil {
			return err
		}
	}
	result, err := ownapplication.AdoptIntoVault(ctx, wd, req, hooks)
	if err == nil && (result.Outcome == "adopted" || result.Outcome == "restored") {
		// The account behind the owner's address changed, so its setup evidence
		// is read again. The import itself does not depend on it.
		if setupErr := refreshVaultSetup(ctx, wd); setupErr != nil {
			result.Notice += " The vault's setup result is not up to date yet; run `stackkit setup vault --owner-approve`."
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the vault's setup was not repeated: %v\n", setupErr)
		}
	}
	if err == nil && result.Outcome == "adopted" {
		backup, backupErr := backUpVaultImport(ctx, wd, req.OperationID)
		result.Target.Backup = &backup
		if backup.State != "succeeded" {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "the backup after the import did not finish: %v\n", backupErr)
			result.Notice += " The backup after the import did not finish; run `stackkit backup run`. Until one succeeded, the original cannot be released."
		}
	}
	if result.APIVersion != "" {
		err = errors.Join(err, json.NewEncoder(cmd.OutOrStdout()).Encode(result))
	}
	return err
}

// vaultImportTarget describes the installed vault from the applied Plan, or
// says why it cannot take the data now.
func vaultImportTarget(wd string, authority nativeV2AppliedAuthority) (ownapplication.VaultTarget, error) {
	refuse := func(code, reason string) (ownapplication.VaultTarget, error) {
		return ownapplication.VaultTarget{}, ownapplication.VaultRefusal{Code: code, Reason: reason}
	}
	const vault = applicationimport.VaultWorkload
	if _, adopted, err := (applicationlifecycle.Store{Workspace: wd}).AdoptionBinding(vault); err != nil {
		return ownapplication.VaultTarget{}, err
	} else if adopted {
		return refuse("refused_target_not_installed", "this homelab's vault is an adopted container, not one StackKits installed")
	}
	deployment, err := nativeAppliedWorkloadDeployment(authority, vault)
	if err != nil {
		return refuse("refused_target_not_installed", "the vault use case is not installed on this server: "+err.Error())
	}
	if _, err = architecturev2renderer.ParseWorkloadBundleByModule("stackkits-vaultwarden-runtime", deployment.Bundle); err != nil {
		return refuse("refused_target_not_installed", "the installed vault is not Vaultwarden")
	}
	if stopped, err := servicecontrol.WorkloadStoppedByOwner(wd, vault); err != nil {
		return ownapplication.VaultTarget{}, err
	} else if stopped {
		return refuse("refused_target_busy", "the installed vault is stopped; start it first")
	}
	if open, found, err := applicationrelease.OpenFor(wd, vault); err != nil {
		return ownapplication.VaultTarget{}, err
	} else if found {
		return refuse("refused_target_busy", "the vault's release change "+open.OperationID+" is not finished")
	}
	owner := strings.TrimSpace(authority.Owner.PocketID.Email)
	if owner == "" {
		return refuse("refused_source_owner_missing", "this homelab's owner has no e-mail address")
	}
	release, err := restoreactivation.DeriveApplicationReleaseAuthority(wd, authority.Plan, authority.Manifest, authority.Lineage, "import-vault", vault)
	if err != nil {
		return ownapplication.VaultTarget{}, err
	}
	if len(release.VolumeDetails) != 1 {
		return refuse("refused_target_not_installed", "the installed vault does not keep its data in exactly one volume")
	}
	volume := release.VolumeDetails[0]
	policy, err := ownApplicationBackupPolicy(authority)
	if err != nil {
		return ownapplication.VaultTarget{}, err
	}
	sources, err := policy.SnapshotSources()
	if err != nil {
		return ownapplication.VaultTarget{}, err
	}
	if !ownapplication.BackupCovers(policy.Source.ManagedVolumeNames, sources, volume.LiveName) {
		return refuse("refused_backup_coverage", "this homelab's backup does not cover the installed vault; include its data first")
	}
	return ownapplication.VaultTarget{
		SiteRef: deployment.SiteRef, NodeRef: deployment.NodeRef, InstanceRef: deployment.InstanceRef, Release: deployment.Release,
		ComposeProject: volume.ComposeProject, ComponentRef: volume.ComponentRef, LogicalName: volume.LogicalName, LiveVolume: volume.LiveName,
		PlanHash: release.PlanHash, OwnerEmail: owner,
	}, nil
}

// requireRegisteredVaultOwner runs the owner invitation step of the setup as a
// pure check: the vault answers with its release, and the owner's account is
// registered. It can invite nobody.
func requireRegisteredVaultOwner(ctx context.Context, wd string, authority nativeV2AppliedAuthority) error {
	deployment, err := nativeAppliedWorkloadDeployment(authority, applicationimport.VaultWorkload)
	if err != nil {
		return err
	}
	descriptor, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-vaultwarden-runtime", deployment.Bundle)
	if err != nil {
		return err
	}
	adminToken, err := localevidence.ResolveLocalSecretMaterial(wd, descriptor.AdminTokenRef)
	if err != nil {
		return errors.New("resolve the owner-custodied Vaultwarden admin token")
	}
	defer clear(adminToken)
	return withRunningVault(ctx, wd, deployment, func(client *http.Client, baseURL string) error {
		return observeRegisteredVaultOwner(ctx, client, baseURL, authority.Owner.PocketID.Email, adminToken, deployment.Release)
	})
}

// withRunningVault runs a read-only check against the vault once its containers
// are healthy. Their health check asks the vault's own /alive address, which
// reads the database, so it also waits for a brought-up-to-date database.
func withRunningVault(ctx context.Context, wd string, deployment nativehost.SelectedPaaSWorkloadDeployment, check func(*http.Client, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, vaultImportStart)
	defer cancel()
	for {
		err := nativehost.WithStandaloneComposeReadOnlyHTTP(ctx, wd, deployment, check)
		if !errors.Is(err, nativehost.ErrApplicationNotRunning) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(2 * time.Second):
		}
	}
}

func observeRegisteredVaultOwner(ctx context.Context, client *http.Client, baseURL, email string, adminToken []byte, release string) error {
	observed, err := appsetup.BootstrapVaultwardenOwner(ctx, client, baseURL, appsetup.VaultwardenOwnerRequest{
		Email: email, AdminToken: adminToken, ExpectedVersion: release,
		ReconcileInvitation: func(ctx context.Context, observe func(context.Context) (string, error), _ func(context.Context) error) error {
			account, err := observe(ctx)
			if err == nil && account == "" {
				err = errors.New("the vault has no account of this homelab's owner")
			}
			return err
		},
	})
	if err != nil {
		return err
	}
	if err = observed.Cleanup(context.WithoutCancel(ctx), client, baseURL); err != nil {
		return err
	}
	if observed.Preparation != "owner-registered" {
		return errors.New("the vault reports the owner as " + observed.Preparation)
	}
	return nil
}

// refreshVaultSetup repeats the owner invitation setup, which reads the present
// account back and stores it as the setup result.
func refreshVaultSetup(ctx context.Context, wd string) error {
	authority, err := inspectNativeV2AppliedAuthority(ctx, wd, specFile)
	if err != nil {
		return err
	}
	credentials, known := automaticOwnerCredentials(applicationlifecycle.VaultOwnerInviteActionRef, authority.Owner.PocketID)
	if !known {
		return errors.New("the vault's setup needs its credentials file")
	}
	deployment, err := nativeAppliedWorkloadDeployment(authority, applicationimport.VaultWorkload)
	if err != nil {
		return err
	}
	adapter, err := nativeApplicationSetupAdapter(deployment)
	if err != nil {
		return err
	}
	description, _ := appsetup.DescribeNativeAction(applicationlifecycle.VaultOwnerInviteActionRef, adapter)
	if err = ensureAutomaticSetupCredentials(wd, description.CredentialsFile, credentials); err != nil {
		return err
	}
	if err = withRunningVault(ctx, wd, deployment, func(*http.Client, string) error { return nil }); err != nil {
		return err
	}
	wait := automaticOwnerSetupLockWait
	return waitForNodeWriter(ctx, applicationimport.VaultWorkload, &wait, func() error {
		_, err := executeNativeSetup(ctx, wd, applicationimport.VaultWorkload, nativeSetupOptions{credentialsFile: description.CredentialsFile, ownerApproved: true})
		return err
	})
}

// backUpVaultImport runs one ordinary backup, so the imported vault is covered
// before the original may go. Its failure never undoes the import.
func backUpVaultImport(ctx context.Context, wd, operation string) (ownapplication.ImportBackup, error) {
	backup, err := ownapplication.VaultImportBackup(ctx, wd)
	if err != nil || backup.State == "succeeded" {
		return backup, err
	}
	run := &cobra.Command{}
	run.SetContext(ctx)
	run.SetOut(io.Discard)
	run.SetErr(io.Discard)
	id := "import-vault-" + operation
	runErr := runNativeV2BackupRequest(run, nativeV2BackupRun, nativeV2BackupRequest{OperationID: id})
	backup, err = ownapplication.VaultImportBackup(ctx, wd)
	if err = errors.Join(runErr, err); backup.State != "succeeded" {
		backup = ownapplication.ImportBackup{State: "failed", OperationID: id}
	}
	return backup, err
}
