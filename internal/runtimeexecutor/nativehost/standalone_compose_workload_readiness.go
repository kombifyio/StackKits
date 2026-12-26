package nativehost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"
)

func (o *osStandaloneComposeWorkloadOperations) waitForApplicationTCP(ctx context.Context, project standaloneComposeProject) error {
	if project.bundle.ServicePort <= 0 {
		return errors.New("standalone unrouted command-health workload requires a declared TCP service port")
	}
	portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
	if err != nil {
		return fmt.Errorf("standalone Docker Compose TCP readiness port observation failed: %w", err)
	}
	address, err := standaloneComposeLoopbackAddress(portRaw)
	if err != nil {
		return err
	}
	for {
		probeErr := o.probeTCP(ctx, address)
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("standalone TCP application readiness interrupted: %w", errors.Join(err, probeErr))
		}
		if probeErr == nil {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone TCP application readiness did not complete: %w", errors.Join(ctx.Err(), probeErr))
		case <-timer.C:
		}
	}
}

func (o *osStandaloneComposeWorkloadOperations) waitForApplicationHTTP(ctx context.Context, project standaloneComposeProject) error {
	portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
	if err != nil {
		return fmt.Errorf("standalone Docker Compose readiness port observation failed: %w", err)
	}
	address, err := standaloneComposeLoopbackAddress(portRaw)
	if err != nil {
		return err
	}
	expectedStatuses := selectedPaaSExpectedHTTPStatusesForModule(project.bundle.ModuleRef)
	for {
		status, probeErr := o.prober.Probe(ctx, "http://"+address+project.entry.HealthPath, standaloneComposeProbeHeader(project.bundle.ModuleRef))
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("standalone application readiness interrupted: %w", errors.Join(err, probeErr))
		}
		if probeErr == nil && slices.Contains(expectedStatuses, status) {
			return o.recordOriginBackend(ctx, project, address)
		}
		if probeErr == nil {
			probeErr = fmt.Errorf("application returned HTTP status %d", status)
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("standalone application readiness did not complete: %w", errors.Join(ctx.Err(), probeErr))
		case <-timer.C:
		}
	}
}

// observeReadyWorkload is used only by Verify. Ordinary inventory and backup
// observations keep their immediate readback behavior. The existing readiness
// owner polls Compose status without invoking a runtime action or completion.
func (o *osStandaloneComposeWorkloadOperations) observeReadyWorkload(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (SelectedPaaSWorkloadObservation, error) {
	observation, err := o.ObserveWorkload(ctx, deployment)
	var starting *standaloneComposeStartingError
	if !errors.As(err, &starting) {
		return observation, err
	}
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.waitForComponentReadiness(ctx, project, func(statuses map[string]standaloneComposePS) (bool, error) {
		if err := o.verifyPersisted(project); err != nil {
			return false, err
		}
		if o.classifiesStandaloneComposeDrift() {
			if err := classifyStandaloneComposeStatus(project, statuses, o.originServes(project.bundle.Route)); err != nil {
				return false, err
			}
		}
		if err := validateStandaloneComposeRouteReadback(statuses[project.bundle.EntryComponent], project.bundle.Route, o.originServes(project.bundle.Route)); err != nil {
			return false, err
		}
		// The strict observer validates the entire authorized graph and its pins
		// before classifying starting. Apply keeps its broader startup semantics.
		_, err := observeStandaloneComposeComponents(project.bundle.Components, statuses)
		var starting *standaloneComposeStartingError
		if errors.As(err, &starting) {
			return false, nil
		}
		return err == nil, err
	}); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	return o.ObserveWorkload(ctx, deployment)
}

func (o *osStandaloneComposeWorkloadOperations) ObserveWorkload(
	ctx context.Context,
	deployment SelectedPaaSWorkloadDeployment,
) (SelectedPaaSWorkloadObservation, error) {
	// Inspection uses existing signed custody. In particular, backup repeats
	// this while identity services may be stopped; it must not register clients,
	// rotate secrets, or reconcile IdP policy as a side effect of readback.
	project, err := o.prepareWithIdentityMutation(ctx, deployment, false)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	if err := o.verifyPersisted(project); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	return o.observePreparedWorkload(ctx, deployment, project)
}

func (o *osStandaloneComposeWorkloadOperations) observePreparedWorkload(ctx context.Context, deployment SelectedPaaSWorkloadDeployment, project standaloneComposeProject) (SelectedPaaSWorkloadObservation, error) {
	var statuses map[string]standaloneComposePS
	if o.classifiesStandaloneComposeDrift() {
		// Classify the readback first: only a complete status that proves a
		// difference becomes drift; everything the strict checks below would
		// reject without proof stays an unavailable observation.
		read, err := o.readStandaloneComposeVerifyStatus(ctx, project)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		if err := classifyStandaloneComposeStatus(project, read, o.originServes(project.bundle.Route)); err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		statuses = read
	} else {
		raw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "ps"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose status observation failed: %w", err)
		}
		statuses, err = parseStandaloneComposeStatuses(raw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
	}
	if err := validateStandaloneComposeRouteReadback(
		statuses[project.bundle.EntryComponent],
		project.bundle.Route,
		o.originServes(project.bundle.Route),
	); err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	components, err := observeStandaloneComposeComponents(project.bundle.Components, statuses)
	if err != nil {
		return SelectedPaaSWorkloadObservation{}, err
	}
	entry := project.entry
	status := 0
	method := ""
	healthPath := ""
	if entry.HealthKind == "http" {
		portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose route port observation failed: %w", err)
		}
		address, err := standaloneComposeLoopbackAddress(portRaw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		status, err = o.prober.Probe(ctx, "http://"+address+entry.HealthPath, standaloneComposeProbeHeader(project.bundle.ModuleRef))
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone workload route health probe failed: %w", err)
		}
		method = "GET"
		healthPath = entry.HealthPath
	} else if project.bundle.Route.ID == "" && entry.HealthKind == "command" {
		if project.bundle.ServicePort <= 0 {
			return SelectedPaaSWorkloadObservation{}, errors.New("standalone unrouted command-health workload requires a declared TCP service port")
		}
		portRaw, err := o.runner.Run(ctx, standaloneComposeArgs(project, "port"), project.directory)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone Docker Compose TCP service port observation failed: %w", err)
		}
		address, err := standaloneComposeLoopbackAddress(portRaw)
		if err != nil {
			return SelectedPaaSWorkloadObservation{}, err
		}
		if err := o.probeTCP(ctx, address); err != nil {
			return SelectedPaaSWorkloadObservation{}, fmt.Errorf("standalone workload TCP health probe failed: %w", err)
		}
		method = "TCP"
	}
	workloadStatus := "running"
	for _, component := range components {
		if component.Status == "degraded" {
			workloadStatus = "degraded"
			break
		}
	}
	return SelectedPaaSWorkloadObservation{
		WorkloadRef: deployment.WorkloadRef, Release: deployment.Release,
		InstanceRef: deployment.InstanceRef, ArtifactDigest: deployment.ArtifactDigest,
		Status: workloadStatus, Components: components,
		Route: SelectedPaaSRouteObservation{
			RouteRef: deployment.Route.ID, ServiceRef: deployment.Route.ServiceRef,
			ModuleRef: deployment.Route.ModuleRef, Exposure: deployment.Route.Exposure,
			Protocol: deployment.Route.Protocol, UpstreamProtocol: deployment.Route.UpstreamProtocol,
			HealthGateRef: deployment.Route.HealthGateRef, BackendPoolRef: deployment.Route.BackendPoolRef,
			Host: deployment.Route.Host, RoutePath: deployment.Route.Path,
			Port: deployment.Route.Port, TargetPort: deployment.Route.TargetPort,
			TLSRequired: deployment.Route.TLSRequired, TLSMode: deployment.Route.TLSMode,
			TLSMinVersion: deployment.Route.TLSMinVersion,
			TLSProfileRef: deployment.Route.TLSProfileRef, TLSIssuerRef: deployment.Route.TLSIssuerRef,
			TLSOwnerCapabilityRef: deployment.Route.TLSOwnerCapabilityRef,
			Method:                method, Path: healthPath, Status: "healthy", HTTPStatus: status,
		},
	}, nil
}

func (o *osStandaloneComposeWorkloadOperations) probeTCP(ctx context.Context, address string) error {
	if o != nil && o.tcpProber != nil {
		return o.tcpProber(ctx, address)
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	return conn.Close()
}

func (o *osStandaloneComposeWorkloadOperations) ValidateWorkloadObservation(
	deployment SelectedPaaSWorkloadDeployment,
	observation SelectedPaaSWorkloadObservation,
) error {
	return ValidateSelectedPaaSWorkloadObservation(deployment, observation)
}
