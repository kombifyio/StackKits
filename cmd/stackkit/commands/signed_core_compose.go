package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"time"

	"github.com/kombifyio/stackkits/internal/architecturev2"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/generationartifact"
	"github.com/kombifyio/stackkits/internal/hostpreflight"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/opentofu"
)

// lastSignedCore writes the core definition of the last Apply this home
// completed, as the owner signed it, to a file in a private directory the caller
// removes, and names the core it belongs to. The result carries the owner's
// signature and binds the retained files by their hash, so a missing or changed
// one is an error, never another source. It also reports whether a later Apply
// was broken off.
func lastSignedCore(ctx context.Context, workspace, nodeRef string) (core hostpreflight.PriorCore, brokenOff bool, err error) {
	fail := func(err error) (hostpreflight.PriorCore, bool, error) { return hostpreflight.PriorCore{}, false, err }
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = root.Close() }()
	journal, err := architecturev2.NewProductApplyFileJournal(root.Name())
	if err != nil {
		return fail(err)
	}
	defer func() { _ = journal.Close() }()
	digest, brokenOff, err := journal.LastCompleteApply(ctx)
	if err != nil {
		return fail(err)
	}
	record, _, _, err := readNewestSignedApplyWhere(root.Name(), root, func(candidate architecturev2.RetainedApplyRecord) bool {
		return digest == "" || candidate.RequestDigest() == digest
	})
	if err != nil {
		return fail(err)
	}
	if digest == "" {
		// Only the time of the results is left to go by.
		if err := journal.RequireLastComplete(ctx, record, time.Now()); err != nil {
			return fail(err)
		}
		if brokenOff, err = journal.ApplyUnfinishedSince(ctx, record.AppliedAt); err != nil {
			return fail(err)
		}
	}
	apply, err := journal.LoadRetainedApply(ctx, record)
	if err != nil {
		return fail(err)
	}
	moduleRef, compose, err := retainedCoreCompose(apply, nodeRef)
	if err != nil {
		return fail(err)
	}
	runtimeDir, project, _ := nativehost.NativeComposeProject(moduleRef)
	directory, err := os.MkdirTemp("", "stackkit-signed-core-")
	if err != nil {
		return fail(err)
	}
	file := filepath.Join(directory, "compose.yaml")
	if err := os.WriteFile(file, compose, 0o600); err != nil {
		return fail(errors.Join(err, os.RemoveAll(directory)))
	}
	return hostpreflight.PriorCore{ComposePath: file, Runtime: runtimeDir, Project: project}, brokenOff, nil
}

// retainedCoreCompose returns the core module the Apply ran on the node with its
// definition: the Compose artifact itself or the payload its OpenTofu root writes.
func retainedCoreCompose(apply architecturev2.RetainedApply, nodeRef string) (moduleRef string, compose []byte, err error) {
	for _, artifact := range apply.Artifacts() {
		if _, _, core := nativehost.NativeComposeProject(artifact.ModuleRef); !core || artifact.OwnerKind != "render-instance" ||
			artifact.ExecutionClass != generationartifact.ApplyExecutionClassExecutable || !slices.Equal(artifact.NodeRefs, []string{nodeRef}) {
			continue
		}
		content := artifact.Content
		switch {
		case artifact.Kind == "compose":
		case path.Base(artifact.OutputRef) == opentofu.ConfigFile:
			if content, err = architecturev2renderer.ExtractComposePayload(content); err != nil {
				return "", nil, fmt.Errorf("read the core of the last signed Apply: %w", err)
			}
		default:
			continue
		}
		if compose != nil {
			return "", nil, errors.New("the last signed Apply names more than one core for this server")
		}
		moduleRef, compose = artifact.ModuleRef, content
	}
	if len(compose) == 0 {
		return "", nil, errors.New("the last signed Apply names no core for this server")
	}
	return moduleRef, compose, nil
}
