package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kombifyio/stackkits/internal/applicationlifecycle"
	"github.com/kombifyio/stackkits/internal/appsetup"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

type nextcloudEuroOfficeSetup struct {
	NextcloudDeployment nativehost.SelectedPaaSWorkloadDeployment
	NextcloudOrigin     string
	DocumentServerURL   string
	JWTSecretRef        string
}

// nextcloudAppliedEuroOffice resolves and validates the paired applied
// `files=nextcloud` and `files-office=euro-office` deployments from the exact
// same signed Plan and Apply receipt.
func nextcloudAppliedEuroOffice(authority nativeV2AppliedAuthority, office nativehost.SelectedPaaSWorkloadDeployment) (*nextcloudEuroOfficeSetup, error) {
	officeDesc, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-euro-office-runtime", office.Bundle)
	if err != nil {
		return nil, err
	}
	officeDelivery, err := architecturev2renderer.ParseApplicationDeliveryWorkloadBundle(office.Bundle)
	if err != nil {
		return nil, err
	}
	peerJoined := false
	for _, component := range officeDelivery.Components {
		if component.ID != "euro-office" {
			continue
		}
		for _, peer := range component.PeerNetworks {
			if peer.WorkloadRef == "files" && peer.NetworkRef == "nextcloud-internal" {
				peerJoined = true
			}
		}
	}
	if !peerJoined {
		return nil, errors.New("the applied Euro-Office workload does not join Nextcloud's internal peer network; regenerate and apply before setup")
	}

	nextcloudDeployment, err := nativeAppliedWorkloadDeployment(authority, "files")
	if err != nil {
		return nil, fmt.Errorf("Euro-Office setup requires the applied Nextcloud Files workload: %w", err)
	}
	if nextcloudDeployment.ModuleRef != "stackkits-nextcloud-runtime" {
		return nil, fmt.Errorf("Euro-Office connects only to Nextcloud (files=nextcloud); applied files module is %s", nextcloudDeployment.ModuleRef)
	}
	if nextcloudDeployment.SiteRef != office.SiteRef || nextcloudDeployment.NodeRef != office.NodeRef || nextcloudDeployment.RuntimeAdapter.ID != office.RuntimeAdapter.ID {
		return nil, errors.New("Euro-Office setup requires Nextcloud and Euro-Office on the same node and runtime adapter")
	}
	nextcloudDesc, err := architecturev2renderer.ParseWorkloadBundleByModule("stackkits-nextcloud-runtime", nextcloudDeployment.Bundle)
	if err != nil {
		return nil, err
	}
	officeOrigin, err := routeDescriptorHTTPSOrigin(officeDesc.Route, "Euro-Office")
	if err != nil {
		return nil, err
	}
	nextcloudOrigin, err := routeDescriptorHTTPSOrigin(nextcloudDesc.Route, "Nextcloud")
	if err != nil {
		return nil, err
	}
	return &nextcloudEuroOfficeSetup{
		NextcloudDeployment: nextcloudDeployment,
		NextcloudOrigin:     nextcloudOrigin,
		DocumentServerURL:   officeOrigin + "/",
		JWTSecretRef:        officeDesc.JWTSecretRef,
	}, nil
}

func executeNextcloudEuroOfficeSetup(ctx context.Context, client *http.Client, officeBaseURL, workspace string, deployment nativehost.SelectedPaaSWorkloadDeployment, release string, options nativeSetupOptions) (nativeOwnerSetupObservation, error) {
	if options.nextcloudEuroOffice == nil {
		return nativeOwnerSetupObservation{}, errors.New("Euro-Office setup requires the paired applied Nextcloud workload")
	}
	paired := options.nextcloudEuroOffice
	jwtSecret, err := localevidence.ResolveLocalSecretMaterial(workspace, paired.JWTSecretRef)
	if err != nil {
		return nativeOwnerSetupObservation{}, errors.New("Euro-Office custodied JWT secret is unavailable")
	}
	defer clear(jwtSecret)

	// 1. Live pre-flight against the admitted Euro-Office container over loopback.
	if _, err := appsetup.VerifyEuroOfficeDocumentServer(ctx, client, officeBaseURL, release, jwtSecret); err != nil {
		return nativeOwnerSetupObservation{}, err
	}

	// 2. Capture Nextcloud container custody before setup and run closed occ wiring.
	beforeCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, workspace, paired.NextcloudDeployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("observe Nextcloud container custody before setup: %w", err)
	}
	ncHost, err := nativehost.NewStandaloneComposeNextcloud(ctx, workspace, paired.NextcloudDeployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}
	observed, err := appsetup.SetupNextcloudEuroOffice(ctx, ncHost, appsetup.NextcloudEuroOfficeRequest{
		DocumentServerURL:             paired.DocumentServerURL,
		NextcloudOrigin:               paired.NextcloudOrigin,
		ExpectedNextcloudRelease:      paired.NextcloudDeployment.Release,
		ExpectedDocumentServerVersion: release,
		JWTSecret:                     jwtSecret,
		BootstrapWait:                 60 * time.Second,
		BootstrapPollInterval:         2 * time.Second,
	})
	if err != nil {
		return nativeOwnerSetupObservation{}, err
	}

	// 3. Re-verify Nextcloud container identity did not drift during setup.
	afterCustody, err := nativehost.ObserveStandaloneComposeContainerCustody(ctx, workspace, paired.NextcloudDeployment)
	if err != nil {
		return nativeOwnerSetupObservation{}, fmt.Errorf("verify Nextcloud container custody after setup: %w", err)
	}
	if beforeCustody["nextcloud"] == "" || beforeCustody["nextcloud"] != afterCustody["nextcloud"] {
		return nativeOwnerSetupObservation{}, errors.New("Nextcloud container identity changed during Euro-Office connector setup")
	}

	return nativeOwnerSetupObservation{
		AccountRef:         "connector:eurooffice",
		Initialized:        true,
		AdminLoginVerified: false,
		OnboardingComplete: true,
		Preparation:        applicationlifecycle.NextcloudEuroOfficePreparation,
		NextcloudEuroOffice: &applicationlifecycle.NextcloudEuroOfficeObservation{
			NextcloudWorkloadRef:    "files",
			NextcloudArtifactDigest: paired.NextcloudDeployment.ArtifactDigest,
			ConnectorAppID:          observed.ConnectorAppID,
			ConnectorVersion:        observed.ConnectorVersion,
			DocumentServerURL:       observed.DocumentServerURL,
			DocumentServerInternal:  observed.DocumentServerInternal,
			StorageURL:              observed.StorageURL,
			JWTHeader:               observed.JWTHeader,
			DocumentServerVersion:   observed.DocumentServerVersion,
			InstalledFresh:          observed.InstalledFresh,
			ExistingPreserved:       observed.ExistingPreserved,
			ConnectionCheckVerified: observed.ConnectionCheckVerified,
		},
	}, nil
}

func routeDescriptorHost(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) string {
	host := strings.TrimSpace(route.Host)
	if host == "" {
		return ""
	}
	if route.Port != 0 && route.Port != 443 {
		return host + ":" + strconv.Itoa(route.Port)
	}
	return host
}

func routeDescriptorHTTPSOrigin(route architecturev2renderer.ApplicationDeliveryRouteDescriptor, label string) (string, error) {
	host := routeDescriptorHost(route)
	if route.Protocol != "https" || host == "" {
		return "", fmt.Errorf("%s requires a declared HTTPS delivery route", label)
	}
	return "https://" + host, nil
}
