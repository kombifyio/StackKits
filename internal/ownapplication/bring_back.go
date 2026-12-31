package ownapplication

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/lifecyclemutation"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// BroughtBack is one own application that is recorded as running and had no
// container on this server. Err is nil once it runs again.
type BroughtBack struct {
	Name string
	Err  error
}

// BringBack starts every own application again that the signed record names as
// running and of which this server has no container. That is the state after
// the home came back from its backup: records, secrets and data are there,
// images and containers are not. Each one runs from the exact images of its
// record, on its data. Applications the owner stopped or removed stay so.
//
// One that cannot start hides no other. Its record keeps naming it as running,
// so the next call tries again. installation is asked only when there is one to
// start.
func BringBack(ctx context.Context, workspace string, installation func() (contract.Installation, error)) ([]BroughtBack, error) {
	state, err := Load(workspace)
	if err != nil {
		return nil, err
	}
	var results []BroughtBack
	for _, name := range slices.Sorted(maps.Keys(state.Applications)) {
		record := state.Applications[name]
		if !recordedRunning(record) {
			continue
		}
		if !interruptedStart(record) {
			absent, err := applicationAbsent(ctx, workspace, record.Bundle)
			if err != nil {
				results = append(results, BroughtBack{Name: name, Err: err})
				continue
			}
			if !absent {
				continue
			}
		}
		here, err := installation()
		if err == nil {
			err = bringBack(ctx, workspace, here, name)
		}
		results = append(results, BroughtBack{Name: name, Err: err})
	}
	return results, ctx.Err()
}

func bringBack(ctx context.Context, workspace string, installation contract.Installation, name string) error {
	return lifecyclemutation.WithIdleMutation(workspace, lifecyclemutation.JoinRequest{}, func() error {
		clearInterruptedTrial(ctx, workspace)
		// The start the owner approved is the one in the record. Nothing about
		// the application changes, so its own review is what this start repeats.
		req := Request{Action: "restart", Name: name}
		review := req
		review.DryRun = true
		reviewed, err := execute(ctx, workspace, installation, review)
		if err != nil {
			return err
		}
		req.OperationID = "bring-back-" + strconv.FormatInt(time.Now().UTC().UnixMilli(), 36)
		req.ReviewDigest, req.OwnerApproved = reviewed.ReviewDigest, true
		_, err = execute(ctx, workspace, installation, req)
		return err
	})
}

// recordedRunning reports an application whose record says it runs and whose
// last change is finished.
func recordedRunning(r Record) bool {
	return r.State == "running" && (r.Operation.Status == "succeeded" && r.TransitionFrom == nil || interruptedStart(r))
}

// interruptedStart reports a start or restart that did not finish. It changes
// nothing about the application, so it can simply be made again.
func interruptedStart(r Record) bool {
	return r.Operation.Status == "pending" && r.TransitionFrom == nil && (r.Operation.Action == "start" || r.Operation.Action == "restart")
}

func applicationAbsent(ctx context.Context, workspace string, b contract.Bundle) (bool, error) {
	return nativehost.OwnApplicationAbsent(ctx, workspace, localbackuppolicy.StandaloneComposeProjectName(b.Application.WorkloadRef(), b.Installation.NodeRef))
}

// admitAbsent notices that this server has no container of the application. A
// start then fetches the images again by their recorded digests, and a stop or
// removal writes the recipe again it is checked against.
//
// Nothing starts without the data: an empty application in the place of the
// real one would look like a loss, and the next backup would keep it.
func (x *execution) admitAbsent(ctx context.Context) error {
	if !x.exists || x.req.Action == "create" {
		return nil
	}
	absent, err := applicationAbsent(ctx, x.workspace, x.current.Bundle)
	if err != nil || !absent {
		return err
	}
	x.absent = true
	if x.current.State != "running" && x.current.State != "stopped" || x.req.Action == "stop" || x.req.Action == "remove" {
		return nil
	}
	missing, err := x.runtime.MissingVolumes(ctx, applicationVolumes(x.current.Bundle))
	if err != nil {
		return err
	}
	if len(missing) != 0 {
		return fmt.Errorf("the data of the application is not on this server (%s); restore it from a backup first, or remove the application", strings.Join(missing, ", "))
	}
	return nil
}

// restoreImages brings the recorded images back for an absent application. The
// engine of another server can name the same image by another local ID, so the
// record follows it.
func (x *execution) restoreImages(ctx context.Context) error {
	bundle, err := x.runtime.RestoreImages(ctx, x.bundle)
	if err != nil {
		return err
	}
	x.bundle = bundle
	if x.current.Admission != nil && x.current.Admission.ImageID != "" {
		admission := *x.current.Admission
		admission.ImageID, admission.BundleRevision = bundle.ImageID, hash(bundle)
		x.current.Admission = &admission
	}
	return nil
}
