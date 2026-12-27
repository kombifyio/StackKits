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
	descriptor, err := architecturev2renderer.ParseVaultwardenWorkloadBundle(deployment.Bundle)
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

// immichAddOnAPIKeyRef returns the custody ref of the add-on's API key slot
// after validating that the deployment is a governed Immich add-on.
func immichAddOnAPIKeyRef(deployment nativehost.SelectedPaaSWorkloadDeployment) (string, error) {
	switch deployment.ModuleRef {
	case "stackkits-immich-kiosk-runtime":
		if _, err := architecturev2renderer.ParseImmichKioskWorkloadBundle(deployment.Bundle); err != nil {
			return "", err
		}
	case "stackkits-immich-power-tools-runtime":
		if _, err := architecturev2renderer.ParseImmichPowerToolsWorkloadBundle(deployment.Bundle); err != nil {
			return "", err
		}
	default:
		return "", errors.New("the Immich add-on API key belongs only to the Immich kiosk and power tools add-ons")
	}
	bundle, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(deployment.Bundle)
	if err != nil {
		return "", err
	}
	ref := bundle.SecretRefs["immich-api-key"]
	if ref == "" {
		return "", errors.New("the Immich add-on declares no API key slot")
	}
	return ref, nil
}

// executeImmichAddOnAPIKey signs in as the Immich owner, issues a key named
// after the add-on workload (replacing an earlier one) and custodies it under
// the add-on's secret slot. The key reaches the add-on on its next apply.
func executeImmichAddOnAPIKey(ctx context.Context, client *http.Client, immichURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	ref, err := immichAddOnAPIKeyRef(deployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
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
	issued, issueErr := appsetup.IssueImmichAddOnAPIKey(ctx, client, immichURL, credentials.Email, credentials.Password, "stackkits-"+deployment.WorkloadRef, appsetup.ImmichAllPermissions())
	if issueErr != nil {
		return nativeOwnerSetupObservation{}, issueErr
	}
	secret := []byte(issued.Secret)
	defer clear(secret)
	if err := localevidence.StoreLocalIssuedSecret(workspace, ref, secret); err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("custody the issued Immich API key: %w", err)
	}
	return nativeOwnerSetupObservation{
		AccountRef: issued.KeyID, Initialized: true, AdminLoginVerified: true,
		Preparation: "immich-api-key-issued",
	}, nil
}
