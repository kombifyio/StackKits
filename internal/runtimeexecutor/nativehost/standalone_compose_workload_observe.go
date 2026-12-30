package nativehost

import (
	"context"
	"errors"
	"fmt"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/originca"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

func standaloneComposeContainerIdentities(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
	requireIDs bool,
) (map[string]string, error) {
	if missing := standaloneComposeMissingComponents(components, statuses); missing != "" {
		return nil, fmt.Errorf("standalone Compose components %s have no container in the project", missing)
	}
	if len(statuses) != len(components) {
		return nil, errors.New("standalone Compose service set differs from the authorized component graph")
	}
	identities := make(map[string]string, len(components))
	seenComponents := make(map[string]struct{}, len(components))
	seenIDs := make(map[string]string, len(components))
	for _, component := range components {
		if _, duplicate := seenComponents[component.ID]; duplicate {
			return nil, fmt.Errorf("standalone Compose component %q occurs more than once in the authorized graph", component.ID)
		}
		seenComponents[component.ID] = struct{}{}
		status, exists := statuses[component.ID]
		if !exists || status.Image != composeComponentImage(component) {
			return nil, fmt.Errorf("standalone Compose component %q differs from its pinned image", component.ID)
		}
		if requireIDs && strings.TrimSpace(status.ID) == "" {
			return nil, fmt.Errorf("standalone Compose component %q has no exact container identity", component.ID)
		}
		if status.ID != "" {
			if previous, duplicate := seenIDs[status.ID]; duplicate {
				return nil, fmt.Errorf("standalone Compose components %q and %q share a container identity", previous, component.ID)
			}
			seenIDs[status.ID] = component.ID
		}
		identities[component.ID] = status.ID
	}
	return identities, nil
}

func observeStandaloneComposeComponents(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
) ([]SelectedPaaSComponentObservation, error) {
	return observeStandaloneComposeComponentsWithIdentity(components, statuses, false)
}

func observeStandaloneComposeComponentsWithIdentity(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	statuses map[string]standaloneComposePS,
	requireIDs bool,
) ([]SelectedPaaSComponentObservation, error) {
	if _, err := standaloneComposeContainerIdentities(components, statuses, requireIDs); err != nil {
		return nil, err
	}
	result := make([]SelectedPaaSComponentObservation, len(components))
	var starting *standaloneComposeStartingError
	for index, component := range components {
		status, exists := statuses[component.ID]
		if !exists {
			return nil, fmt.Errorf("standalone Compose component %q is absent from status readback", component.ID)
		}
		observation := SelectedPaaSComponentObservation{ID: component.ID, ImageDigest: component.ImageDigest}
		if component.Lifecycle == "one-shot" {
			if status.State != "exited" || status.ExitCode != 0 {
				if component.HealthFailure != "degraded" {
					return nil, fmt.Errorf("standalone Compose one-shot component %q did not complete", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			observation.Status, observation.Health = "completed", "completed"
		} else {
			if status.State != "running" {
				if component.HealthFailure != "degraded" {
					return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			if len(component.HealthCommand) > 0 {
				if status.Health != "healthy" {
					if component.HealthFailure != "degraded" {
						if status.Health == "starting" {
							starting = &standaloneComposeStartingError{component: component.ID}
							continue
						}
						return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
					}
					observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
					observation.Reason = standaloneComposeDegradedReason(status)
					result[index] = observation
					continue
				}
			} else if status.Health != "" && status.Health != "healthy" {
				if component.HealthFailure != "degraded" {
					if status.Health == "starting" {
						starting = &standaloneComposeStartingError{component: component.ID}
						continue
					}
					return nil, fmt.Errorf("standalone Compose daemon component %q is not healthy", component.ID)
				}
				observation.Status, observation.Health = "degraded", standaloneComposeObservedHealth(status)
				observation.Reason = standaloneComposeDegradedReason(status)
				result[index] = observation
				continue
			}
			observation.Status, observation.Health = "running", "healthy"
		}
		result[index] = observation
	}
	if starting != nil {
		return nil, starting
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func standaloneComposeObservedHealth(status standaloneComposePS) string {
	if status.Health != "" {
		return status.Health
	}
	return "unavailable"
}

func standaloneComposeDegradedReason(status standaloneComposePS) string {
	if status.State != "running" {
		return "container-state-" + normalizedComposeDiagnostic(status.State)
	}
	return "container-health-" + normalizedComposeDiagnostic(standaloneComposeObservedHealth(status))
}

func normalizedComposeDiagnostic(value string) string {
	switch value {
	case "created", "exited", "paused", "restarting", "running", "starting", "unhealthy", "unavailable":
		return value
	default:
		return "unknown"
	}
}

func standaloneComposeLoopbackAddress(raw []byte) (string, error) {
	value := strings.TrimSpace(string(raw))
	host, port, err := net.SplitHostPort(value)
	if err != nil || (host != "127.0.0.1" && host != "::1") {
		return "", errors.New("standalone Compose route is not bound to loopback")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return "", errors.New("standalone Compose route has an invalid loopback port")
	}
	return net.JoinHostPort(host, port), nil
}

type osStandaloneComposeHTTPProber struct{}

// standaloneComposeProbeHeader makes the probe of Home Assistant ask as the
// router does for a person's browser. Home Assistant answers a direct request
// also when it no longer trusts the router and refuses everyone who comes
// through it. The router itself cannot be asked: without a session the Access
// Gate answers in Home Assistant's place. The address is one nobody has.
func standaloneComposeProbeHeader(moduleRef string) http.Header {
	if moduleRef != homeAssistantWorkloadModuleRef {
		return nil
	}
	return http.Header{"X-Forwarded-For": {"192.0.2.1"}}
}

func (osStandaloneComposeHTTPProber) Probe(ctx context.Context, target string, header http.Header) (int, error) {
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	return probeWithTransport(ctx, transport, target, header)
}

func probeWithTransport(ctx context.Context, transport *http.Transport, target string, header http.Header) (int, error) {
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, err
	}
	for name, values := range header {
		request.Header[name] = values
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode, nil
}

func standaloneComposeComponent(
	components []architecturev2renderer.ApplicationDeliveryComponentDescriptor,
	id string,
) (architecturev2renderer.ApplicationDeliveryComponentDescriptor, bool) {
	for _, component := range components {
		if component.ID == id {
			return component, true
		}
	}
	return architecturev2renderer.ApplicationDeliveryComponentDescriptor{}, false
}

var _ NativeWorkloadComposeOperations = (*osStandaloneComposeWorkloadOperations)(nil)

// originServes reports whether a certificate the router already holds serves
// a TLS route's host, so the route names no ACME resolver: an installed origin
// certificate, or on a Home core the serving public-names certificate of a
// public identity origin, which a step-ca leaf ordered for the exact host
// would otherwise shadow whenever the router's Docker provider loads first.
func (o *osStandaloneComposeWorkloadOperations) originServes(route architecturev2renderer.ApplicationDeliveryRouteDescriptor) bool {
	// A joined Cloud core serves its routes with ACME only; it never holds
	// an origin certificate (Modern design §6.2).
	if o.preview || !route.TLSRequired || route.Host == "" || route.CoreModuleRef == cloudJoinedCoreModuleRef {
		return false
	}
	return originca.Covers(o.workspaceRoot, route.Host) ||
		standaloneComposeHomeCore(route.CoreModuleRef) && localevidence.PublicRouterCertificateCovers(o.workspaceRoot, route.Host)
}
