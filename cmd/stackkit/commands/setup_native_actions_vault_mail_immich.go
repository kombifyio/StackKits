package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/localowner"
	"github.com/kombifyio/stackkits/internal/pocketid"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type vaultOwnerCredentials struct {
	Email        string `json:"email"`
	SMTPHost     string `json:"smtpHost"`
	SMTPPort     int    `json:"smtpPort"`
	SMTPFrom     string `json:"smtpFrom"`
	SMTPUser     string `json:"smtpUser"`
	SMTPPassword string `json:"smtpPassword"`
	SMTPTLS      string `json:"smtpTls"`
}

// inviteVaultOwner invites the owner into the vault, or reads the existing
// account back, and keeps its sign-in link current. It holds no password, so
// repeating it changes nothing that is already right.
func inviteVaultOwner(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, credentials vaultOwnerCredentials, confirmManualRecovery bool) (observation nativeOwnerSetupObservation, returnErr error) {
	ownerIdentity, err := localowner.NewService(workspace)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	emailVerification, err := ownerIdentity.ConfigureOwnerEmailVerification(ctx, credentials.Email, pocketid.SMTPConfiguration{
		Host: credentials.SMTPHost, Port: credentials.SMTPPort, From: credentials.SMTPFrom,
		User: credentials.SMTPUser, Password: credentials.SMTPPassword, TLS: credentials.SMTPTLS,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	descriptor, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-vaultwarden-runtime", deployment.Bundle)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	adminToken, err := localevidence.ResolveLocalSecretMaterial(workspace, descriptor.AdminTokenRef)
	if err != nil {
		return nativeOwnerSetupObservation{}, errors.New("resolve the owner-custodied Vaultwarden admin token before setup")
	}
	defer clear(adminToken)
	observed, err := appsetup.BootstrapVaultwardenOwner(ctx, client, baseURL, appsetup.VaultwardenOwnerRequest{
		Email: credentials.Email, AdminToken: adminToken, ExpectedVersion: release,
		SSOIdentifier:       emailVerification.SSOIdentifier,
		ReconcileInvitation: vaultOwnerInvitationCheckpoint(workspace, deployment, confirmManualRecovery),
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() {
		if cleanupErr := observed.Cleanup(context.Background(), client, baseURL); cleanupErr != nil {
			observation = nativeOwnerSetupObservation{}
			returnErr = errors.Join(returnErr, cleanupErr)
		}
	}()
	if !observed.AdminLoginVerified || observed.Version != release || observed.UserID == "" || observed.Preparation == "" {
		return nativeOwnerSetupObservation{}, errors.New("Vaultwarden did not verify the admitted administrator invitation state")
	}
	return nativeOwnerSetupObservation{
		AccountRef: observed.UserID, AdminLoginVerified: true, Preparation: observed.Preparation,
		EmailVerification: emailVerification.Status,
	}, nil
}

func vaultOwnerInvitationCheckpoint(workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, confirmManualRecovery bool) func(context.Context, func(context.Context) (string, error), func(context.Context) error) error {
	return func(ctx context.Context, observe func(context.Context) (string, error), invite func(context.Context) error) error {
		store := applicationlifecycle.Store{Workspace: workspace}
		_, err := store.ReconcileCheckpointedSetup(ctx, applicationlifecycle.CheckpointedSetupRequest{
			Scope:                 nativeOwnerCheckpointScope(deployment, applicationlifecycle.VaultOwnerInviteActionRef, "local-owner"),
			ConfirmManualRecovery: confirmManualRecovery,
			Observe: func(ctx context.Context) (applicationlifecycle.RemoteSetupObservation, error) {
				account, err := observe(ctx)
				kind := applicationlifecycle.RemoteStatePresent
				if account == "" {
					kind = applicationlifecycle.RemoteStateAbsent
				}
				return applicationlifecycle.RemoteSetupObservation{Kind: kind, AccountRef: account}, err
			},
			Mutate: func(ctx context.Context) (applicationlifecycle.RemoteMutationResult, error) {
				err := invite(ctx)
				var refused *appsetup.VaultwardenInvitationHTTPError
				if errors.As(err, &refused) {
					switch refused.Status {
					case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
						err = errors.Join(applicationlifecycle.ErrSetupMutationRejected, err)
					}
				}
				return applicationlifecycle.RemoteMutationResult{}, err
			},
		})
		return err
	}
}

// executeRoundcubeMailboxSetup stores the owner's IMAP and SMTP endpoints on
// the Mail workload's persistent mailbox volume (never the password), then
// verifies a real login through Roundcube's own form. A failed login restores
// the previously active endpoints, so a typo never replaces a working setup.
func executeRoundcubeMailboxSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	var credentials struct {
		IMAPHost     string `json:"imapHost"`
		IMAPPort     int    `json:"imapPort"`
		IMAPSecurity string `json:"imapSecurity"`
		SMTPHost     string `json:"smtpHost"`
		SMTPPort     int    `json:"smtpPort"`
		SMTPSecurity string `json:"smtpSecurity"`
		Username     string `json:"username"`
		Password     string `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	imap, err := appsetup.ResolveRoundcubeMailboxEndpoint("IMAP", credentials.IMAPHost, credentials.IMAPPort, credentials.IMAPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtp, err := appsetup.ResolveRoundcubeMailboxEndpoint("SMTP", credentials.SMTPHost, credentials.SMTPPort, credentials.SMTPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if err := nativehost.ConfigureStandaloneComposeRoundcubeMailbox(ctx, workspace, deployment, imap.URI(), smtp.URI()); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observed, err := appsetup.VerifyRoundcubeMailboxLogin(ctx, client, baseURL, appsetup.RoundcubeMailboxLoginRequest{
		IMAP: imap, Username: credentials.Username, Password: credentials.Password, ExpectedRelease: release,
	})
	if err != nil {
		if revertErr := nativehost.RevertStandaloneComposeRoundcubeMailbox(context.WithoutCancel(ctx), workspace, deployment); revertErr != nil {
			return nativeOwnerSetupObservation{}, errors.Join(err, fmt.Errorf("restore the previous mailbox endpoints: %w", revertErr))
		}
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Mail is set up: IMAP %s, SMTP %s. Device setup: see the mail-client guide.", imap.URI(), smtp.URI())
	return nativeOwnerSetupObservation{AccountRef: observed.MailboxRef, Initialized: true, AdminLoginVerified: true}, nil
}

// executeSnappyMailMailboxSetup stores the owner's IMAP and SMTP servers as
// the SnappyMail domain of the mailbox address on the Mail workload's
// persistent data volume (never the password), then verifies a real login
// through SnappyMail's own login API. A failed login restores the previous
// domain, so a typo never replaces a working setup.
func executeSnappyMailMailboxSetup(ctx context.Context, client *http.Client, baseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	if _, err := parsePrivateSetupBundle("snappymail", deployment.Bundle); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	var credentials struct {
		IMAPHost     string `json:"imapHost"`
		IMAPPort     int    `json:"imapPort"`
		IMAPSecurity string `json:"imapSecurity"`
		SMTPHost     string `json:"smtpHost"`
		SMTPPort     int    `json:"smtpPort"`
		SMTPSecurity string `json:"smtpSecurity"`
		Email        string `json:"email"`
		Password     string `json:"password"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	domain, err := appsetup.SnappyMailMailboxDomain(credentials.Email)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	imap, err := appsetup.ResolveRoundcubeMailboxEndpoint("IMAP", credentials.IMAPHost, credentials.IMAPPort, credentials.IMAPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtp, err := appsetup.ResolveRoundcubeMailboxEndpoint("SMTP", credentials.SMTPHost, credentials.SMTPPort, credentials.SMTPSecurity)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	imapServer, err := nativehost.SnappyMailServerFrom(imap.Host, imap.Port, imap.Security)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	smtpServer, err := nativehost.SnappyMailServerFrom(smtp.Host, smtp.Port, smtp.Security)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if err := nativehost.ConfigureStandaloneComposeSnappyMailDomain(ctx, workspace, deployment, domain, imapServer, smtpServer); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observed, err := appsetup.VerifySnappyMailMailboxLogin(ctx, client, baseURL, appsetup.SnappyMailMailboxLoginRequest{
		IMAP: imap, Email: credentials.Email, Password: credentials.Password, ExpectedRelease: release,
	})
	if err != nil {
		if revertErr := nativehost.RevertStandaloneComposeSnappyMailDomain(context.WithoutCancel(ctx), workspace, deployment); revertErr != nil {
			return nativeOwnerSetupObservation{}, errors.Join(err, fmt.Errorf("restore the previous mail servers: %w", revertErr))
		}
		return nativeOwnerSetupObservation{}, err
	}
	printInfo("Mail is set up for %s in SnappyMail: IMAP %s, SMTP %s.", domain, imap.URI(), smtp.URI())
	return nativeOwnerSetupObservation{AccountRef: observed.MailboxRef, Initialized: true, AdminLoginVerified: true}, nil
}

// immichAddOnAPIKeyAction issues the Immich API key of an Immich add-on
// (kiosk, power tools). Its HTTP target is the applied photos workload.
const immichAddOnAPIKeyAction = "immich-add-on-api-key" // #nosec G101 -- This is an action identifier, not an API key.

// Use the Photos owner for the named add-on. Only an explicit rotation may
// revoke a deployed key. Apply remains the only path that delivers a new key.
func executeImmichAddOnAPIKey(ctx context.Context, client *http.Client, immichURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	slot, err := nativehost.ImmichAddOnCredential(workspace, deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	if !slot.Pending() && !slot.CanStage() {
		return nativeOwnerSetupObservation{}, errors.New("the Immich add-on cannot rotate an externally managed credential")
	}
	var credentials struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"displayName"`
	}
	if err := readNativeSetupCredentialJSON(workspace, options.credentialsFile, &credentials); err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	defer func() { credentials.Password = "" }()
	return reconcileImmichAddOnKey(ctx, client, immichURL, workspace, credentials.Email, credentials.Password, "stackkits-"+deployment.WorkloadRef, slot, options.rotateImmichKey)
}

func reconcileImmichAddOnKey(ctx context.Context, client *http.Client, immichURL, workspace, email, password, keyName string, slot localevidence.IssuedSecretSlot, rotate bool) (nativeOwnerSetupObservation, error) {
	// Plan changes re-run setup. A retry may also arrive between a remote
	// issuance and the successful setup receipt. Preserve any working key.
	id, issuedBefore := slot.ActiveIssuance()
	if slot.Pending() {
		id = slot.PendingIssuanceID()
	}
	// A rotating owner can recover a lost response by the same signed ID
	// even after the previous value has stopped working. Every readback,
	// including adoption of an older value, must prove the key itself.
	if slot.Pending() || issuedBefore && (!rotate || id == "") {
		material, err := slot.ForIssuerReadback(workspace)
		if err != nil {
			return nativeOwnerSetupObservation{}, err
		}
		actual, proofErr := appsetup.ImmichAddOnKeyID(ctx, client, immichURL, keyName, material)
		clear(material)
		if proofErr != nil {
			if !rotate || proofErr.Code != appsetup.ImmichAddOnKeyRejected {
				return nativeOwnerSetupObservation{}, proofErr
			}
			// A rejected pending value still has a signed issuer ID. An old
			// active value without one may only be replaced if the owner
			// listing confirms the name is free. Never guess its identity.
			return provisionImmichAddOnKey(ctx, client, immichURL, workspace, email, password, keyName, slot, id, id != "")
		}
		if id != "" && actual != id {
			return nativeOwnerSetupObservation{}, errors.New("the stored Immich add-on key does not match the recorded resource. Inspect the ID and name in Immich before requesting rotation")
		}
		observed, readErr := appsetup.ConfirmImmichAddOnAPIKey(ctx, client, immichURL, email, password, keyName, actual)
		if readErr != nil {
			return nativeOwnerSetupObservation{}, readErr
		}
		if id == "" {
			id = observed.KeyID
			slot, err = slot.BindActiveIssuance(workspace, id)
			if err != nil {
				return nativeOwnerSetupObservation{}, err
			}
		}
		if !rotate || slot.Pending() {
			return immichCredentialObservation(observed.KeyID), nil
		}
	}
	return provisionImmichAddOnKey(ctx, client, immichURL, workspace, email, password, keyName, slot, id, rotate)
}

func provisionImmichAddOnKey(ctx context.Context, client *http.Client, immichURL, workspace, email, password, keyName string, slot localevidence.IssuedSecretSlot, id string, rotate bool) (nativeOwnerSetupObservation, error) {
	issued, issueErr := appsetup.ProvisionImmichAddOnAPIKey(ctx, client, immichURL, email, password, keyName, id, rotate)
	if issueErr != nil && issued.Secret == "" {
		return nativeOwnerSetupObservation{}, issueErr
	}
	secret := []byte(issued.Secret)
	defer clear(secret)
	var stageErr error
	if slot.Pending() {
		stageErr = slot.ReplaceRejectedPending(workspace, id, issued.KeyID, secret)
	} else {
		stageErr = slot.Stage(workspace, issued.KeyID, secret)
	}
	if stageErr != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("custody the issued Immich API key: %w", stageErr)
	}
	if issueErr != nil {
		// Logout failed after issuance. The owner sees the failure, and a
		// retry can verify the staged value without another rotation.
		return nativeOwnerSetupObservation{}, issueErr
	}
	return immichCredentialObservation(issued.KeyID), nil
}

func immichCredentialObservation(id string) nativeOwnerSetupObservation {
	return nativeOwnerSetupObservation{
		AccountRef: id, Initialized: true, AdminLoginVerified: true,
		Preparation: "immich-api-key-issued",
	}
}
