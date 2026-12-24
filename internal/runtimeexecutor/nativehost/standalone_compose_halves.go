package nativehost

import "context"

// NativeWorkloadCompose is one standalone workload's Compose project as
// PrepareWorkloadCompose persists it before `docker compose up`: the project name, the
// runtime directory .stackkit/runtime/applications/<project>/, the exact
// compose.yaml bytes, and the private .env beside it. The OpenTofu wrapper
// root (ADR-0045 Stage 1) embeds Compose and references EnvFile; it never
// reads the .env content.
type NativeWorkloadCompose struct {
	ProjectName string
	Directory   string
	Compose     []byte
	EnvFile     string
	// Wait reports whether `up` waits for health. It does not
	// when a component may run degraded.
	Wait    bool
	project standaloneComposeProject
}

// NativeWorkloadComposeOperations is the standalone Compose owner around
// `docker compose up`. The OpenTofu executor runs the preparation, applies the
// wrapper root, which runs `up`, and runs the completion and observation. This
// owner has no Apply of its own.
type NativeWorkloadComposeOperations interface {
	SelectedPaaSWorkloadObserver
	SelectedPaaSWorkloadObservationValidator
	PrepareWorkloadCompose(context.Context, SelectedPaaSWorkloadDeployment) (NativeWorkloadCompose, error)
	// WorkloadComposeStopped reports a prepared project that does not run: a
	// long-running component has no container, or its container has ended.
	WorkloadComposeStopped(context.Context, NativeWorkloadCompose) (bool, error)
	CompleteWorkloadCompose(context.Context, NativeWorkloadCompose) error
}
