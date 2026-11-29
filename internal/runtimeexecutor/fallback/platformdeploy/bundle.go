package platformdeploy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/kombifyio/stackkits/internal/deploymentcontract"
)

// ApplyBundleResilient executes every independent StackKit-owned application
// and preserves partial success. Adapter/application failures become component
// results; cancellation remains a fatal orchestration boundary.
func ApplyBundleResilient(ctx context.Context, adapter Adapter, bundle deploymentcontract.BundleManifest) (BundleResult, error) {
	var result BundleResult
	apps := deployableApps(bundle)
	if readiness, ok := adapter.(ReadinessChecker); ok {
		if err := readiness.WaitReady(ctx); err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			for _, app := range apps {
				result.Failures = append(result.Failures, componentFailure(app, bundle.Platform, "adapter-readiness", err, false))
			}
			return result, nil
		}
	}

	for _, app := range apps {
		app.ApplyDefaults(bundle.Platform)
		ref, err := adapter.ApplyCompose(ctx, app)
		if err != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			identityCommitted := strings.TrimSpace(ref.ExternalID) != ""
			var uncertain *DeploymentIdentityUncertainError
			identityUncertain := errors.As(err, &uncertain)
			if identityCommitted {
				// The adapter already created or adopted a durable platform
				// identity. Retain it for reconciliation and never fan this
				// component out to a second adapter or Compose fallback.
				result.Refs = append(result.Refs, ref)
			}
			failure := componentFailure(app, bundle.Platform, "apply", err, identityCommitted || identityUncertain)
			if identityUncertain {
				failure.Retryable = false
			}
			result.Failures = append(result.Failures, failure)
			continue
		}

		observed, observeErr := observeDeployments(ctx, adapter, []deploymentcontract.DeploymentRef{ref})
		if len(observed) > 0 {
			ref = observed[0]
		}
		result.Refs = append(result.Refs, ref)
		if observeErr != nil {
			if ctx.Err() != nil {
				return result, ctx.Err()
			}
			result.Failures = append(result.Failures, componentFailure(app, bundle.Platform, "observe", observeErr, true))
		}
	}
	return result, nil
}

func deployableApps(bundle deploymentcontract.BundleManifest) []deploymentcontract.AppManifest {
	apps := make([]deploymentcontract.AppManifest, 0, len(bundle.SystemApps)+len(bundle.Apps))
	for _, systemApp := range bundle.SystemApps {
		apps = append(apps, systemApp.AppManifest)
	}
	for _, app := range bundle.Apps {
		if deploymentcontract.IsStackKitOwnedApp(app) {
			apps = append(apps, app)
		}
	}
	return apps
}

func componentFailure(app deploymentcontract.AppManifest, platform, stage string, err error, identityCommitted bool) ComponentFailure {
	return ComponentFailure{
		AppName: app.Name, Platform: firstNonEmptyPlatform(app.ManagedBy, app.Platform, platform),
		Stage: stage, Message: err.Error(), IdentityCommitted: identityCommitted, Retryable: true,
	}
}

func firstNonEmptyPlatform(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return "none"
}

// StandaloneFallbackBundle selects only components that have no committed
// platform identity. It is safe to execute after a preferred adapter failed.
func StandaloneFallbackBundle(bundle deploymentcontract.BundleManifest, failures []ComponentFailure) deploymentcontract.BundleManifest {
	wanted := map[string]bool{}
	for _, failure := range failures {
		if !failure.IdentityCommitted {
			wanted[failure.AppName] = true
		}
	}
	fallback := deploymentcontract.BundleManifest{
		Version: bundle.Version, Platform: "none",
		Fallback:  deploymentcontract.FallbackManifest{Enabled: true, Mode: "standalone-compose"},
		Bootstrap: bundle.Bootstrap,
	}
	for _, systemApp := range bundle.SystemApps {
		if !wanted[systemApp.Name] {
			continue
		}
		systemApp.Platform, systemApp.ManagedBy = "none", "standalone-compose"
		fallback.SystemApps = append(fallback.SystemApps, systemApp)
	}
	for _, app := range bundle.Apps {
		if !wanted[app.Name] || !deploymentcontract.IsStackKitOwnedApp(app) {
			continue
		}
		app.Platform, app.ManagedBy = "none", "standalone-compose"
		fallback.Apps = append(fallback.Apps, app)
	}
	return fallback
}

func observeDeployments(ctx context.Context, adapter Adapter, refs []deploymentcontract.DeploymentRef) ([]deploymentcontract.DeploymentRef, error) {
	if observer, ok := adapter.(DeploymentBatchObserver); ok {
		observed, err := observer.ObserveDeployments(ctx, refs)
		if err != nil {
			return observed, fmt.Errorf("observe platform app starts: %w", err)
		}
		return observed, nil
	}
	observer, ok := adapter.(DeploymentObserver)
	if !ok {
		return refs, nil
	}
	observed := make([]deploymentcontract.DeploymentRef, 0, len(refs))
	for _, ref := range refs {
		next, err := observer.ObserveDeployment(ctx, ref)
		if err != nil {
			return append(observed, ref), fmt.Errorf("observe platform app %q: %w", ref.AppName, err)
		}
		observed = append(observed, next)
	}
	return observed, nil
}
