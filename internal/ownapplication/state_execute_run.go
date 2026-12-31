package ownapplication

import (
	"context"
	"errors"
	"fmt"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// admitImages binds the exact image of a create, update or render and, when an
// update brings identity evidence, admits the image under the saved trust.
func (x *execution) admitImages(ctx context.Context) error {
	if x.req.Action != "create" && x.req.Action != "update" && x.req.Action != "render" {
		return nil
	}
	if err := x.resolveImages(ctx); err != nil {
		return err
	}
	if err := x.bundle.Validate(); err != nil {
		return err
	}
	var updateTrust *ImageIdentityTrust
	if x.req.Action == "update" {
		imageChanged := !ownApplicationSameImages(x.current.Bundle.Application, x.bundle.Application) || x.current.Bundle.ResolvedImage != x.bundle.ResolvedImage
		var err error
		updateTrust, err = updateImageTrust(x.workspace, x.req.ImageIdentity, x.current, imageChanged)
		if err != nil {
			return err
		}
	}
	if x.req.ImageIdentity == nil {
		return nil
	}
	if x.bundle.Application.IsProject() || len(applicationVolumes(x.bundle)) != 0 || x.bundle.Application.HasVolume() {
		return errors.New("image identity admission covers one stateless one-container image change; this application declares a project or a volume")
	}
	trust := *updateTrust
	receipt, e := admitImageIdentity(ctx, *x.req.ImageIdentity, trust, x.req.Name, x.req.OperationID, x.bundle.Application.Image, x.bundle.ResolvedImage, admittedImage(x.current.Bundle, x.current.Revision))
	if e != nil {
		return e
	}
	x.identityTrustDigest = trust.Digest()
	x.admittedIdentity = &receipt
	return nil
}

func (x *execution) resolveImages(ctx context.Context) error {
	if x.bundle.Application.IsProject() {
		return resolveProjectImages(ctx, &x.bundle, x.req, x.current.Bundle)
	}
	if x.req.Action == "render" {
		_, d, _ := contract.SplitImage(x.bundle.Application.Image)
		if d == "" {
			return errors.New("offline render requires a digest-pinned image; use create/update dry review to resolve a tag")
		}
		x.bundle.ResolvedImage = x.bundle.Application.Image
		return nil
	}
	if x.req.DryRun {
		if x.req.ResolvedImage != "" {
			return errors.New("dry review resolves its own registry digest; do not supply resolved-image")
		}
		var err error
		x.bundle.ResolvedImage, err = nativehost.ResolveOwnApplicationImage(ctx, x.bundle.Application.Image)
		return err
	}
	_, d, _ := contract.SplitImage(x.bundle.Application.Image)
	if d != "" {
		if x.req.ResolvedImage != "" && x.req.ResolvedImage != x.bundle.Application.Image {
			return errors.New("resolved-image differs from desired digest")
		}
		x.bundle.ResolvedImage = x.bundle.Application.Image
	} else {
		x.bundle.ResolvedImage = x.req.ResolvedImage
	}
	if x.bundle.ResolvedImage == "" {
		return errors.New("tagged execution requires the resolved-image from the reviewed registry manifest")
	}
	return nil
}

// bindFirewall binds the static rules a firewalled application runs under.
func (x *execution) bindFirewall(ctx context.Context) error {
	if !x.bundle.Application.Firewalled() {
		return nil
	}
	if x.current.Operation.Firewall != nil {
		x.rulesetDigest = x.current.Operation.Firewall.RulesetDigest
	}
	if x.req.Action == "create" || x.req.Action == "update" || x.req.Action == "render" || x.req.Action == "start" || x.req.Action == "restart" {
		allowlist := make([]ownappfirewall.AllowTarget, 0, len(x.bundle.Application.EgressAllowlist))
		for _, target := range x.bundle.Application.EgressAllowlist {
			allowlist = append(allowlist, ownappfirewall.AllowTarget{Host: target.Host, Port: target.Port, Protocol: target.Protocol})
		}
		guard, e := observeFirewall(ctx, "stackkit-"+x.bundle.Application.WorkloadRef()+"-"+x.installation.NodeRef+"_private", x.bundle.Application.OutboundEnabled(), allowlist...)
		if e != nil {
			return e
		}
		if x.req.Action != "render" {
			// The home answers for Internet access before custody records the
			// action, so a refusal here leaves nothing behind.
			if e = guard.AdmitEgress(ctx, x.workspace); e != nil {
				return e
			}
		}
		if x.bundle.Application.IsProject() {
			if guard.Policy, e = guard.Policy.WithMembers(serviceNames(x.bundle.Application)); e != nil {
				return e
			}
		}
		x.rulesetDigest = guard.Policy.Digest()
	}
	x.out.FirewallRulesetDigest = x.rulesetDigest
	x.policyDigest = ownappfirewall.DefinitionDigest()
	if x.bundle.Application.IsProject() {
		x.policyDigest = ownappfirewall.ProjectDefinitionDigest()
	}
	x.out.FirewallPolicyDigest = x.policyDigest
	x.out.NetworkNotice = firewallNotice(x.bundle.Application)
	return nil
}

// review fills the reviewed record, route and backup scope and digests the
// exact action the owner approves.
func (x *execution) review() {
	x.reviewRoutes()
	x.out.ReviewDigest = x.reviewDigest()
	if x.admittedIdentity != nil {
		x.admittedIdentity.ReviewDigest = x.out.ReviewDigest
	}
	x.out.Record = x.current
	x.out.Record.Bundle = x.bundle
	if x.admittedIdentity != nil {
		x.out.Record.Admission = x.admittedIdentity
	}
	x.out.BackupVolumes = append(x.out.BackupVolumes, applicationVolumes(x.bundle)...)
}

func (x *execution) reviewDigest() string {
	if x.bundle.Application.IsProject() {
		return hash(struct {
			FirewallPolicy string
			StaticRuleset  string
			PriorFirewall  *ownappfirewall.Receipt
			Request        any
			Revision       string
			ImageTrust     string
			Installation   contract.Installation
			ResolvedImages map[string]string
		}{x.policyDigest, x.rulesetDigest, x.current.Operation.Firewall, x.input, x.current.Revision, x.identityTrustDigest, x.installation, x.bundle.ResolvedImages})
	}
	return hash(struct {
		FirewallPolicy string
		StaticRuleset  string
		PriorFirewall  *ownappfirewall.Receipt
		Request        any
		Revision       string
		ImageTrust     string
		Installation   contract.Installation
		ResolvedImage  string
	}{x.policyDigest, x.rulesetDigest, x.current.Operation.Firewall, x.input, x.current.Revision, x.identityTrustDigest, x.installation, x.bundle.ResolvedImage})
}

func (x *execution) render() error {
	compose, err := nativehost.RenderOwnApplication(x.bundle)
	x.out.Compose = string(compose)
	x.out.Outcome = "reviewed"
	return err
}

// run observes the application or carries out the reviewed mutation.
func (x *execution) run(ctx context.Context) error {
	runtime, err := nativehost.NewOwnApplicationRuntime(x.workspace)
	if err != nil {
		return err
	}
	x.runtime = runtime
	runtime.ExpectFirewallRuleset(x.rulesetDigest)
	if !Mutating(x.req.Action) {
		return x.observe(ctx)
	}
	if x.req.ReviewDigest != x.out.ReviewDigest {
		return errors.New("review digest is stale or differs from the exact action, document, installation or current revision")
	}
	if err := x.admitAbsent(ctx); err != nil {
		return err
	}
	if x.replacesImage() || x.req.Action == "start" || x.req.Action == "restart" {
		if err := nativehost.AdmitHostProtection(ctx, x.bundle.Application); err != nil {
			return err
		}
	}
	if err := x.admitRuntimeImage(ctx); err != nil {
		return err
	}
	if err := x.recordPending(); err != nil {
		return err
	}
	if err := x.dispatch(ctx); err != nil {
		return err
	}
	return x.settle(ctx)
}

func (x *execution) observe(ctx context.Context) error {
	var err error
	x.out.Observation, err = x.runtime.Read(ctx, x.bundle, x.req.Action == "logs")
	if err != nil && x.req.Action == "status" {
		x.out.ObservationError = "runtime observation unavailable; signed desired state is not evidence of runtime health"
		x.out.Outcome = "observation_unavailable"
		return nil
	}
	x.out.Outcome = "observed"
	return err
}

// replacesImage reports an action that installs an image.
func (x *execution) replacesImage() bool {
	return x.req.Action == "create" || x.req.Action == "update" || x.req.Action == "rollback"
}

func (x *execution) admitRuntimeImage(ctx context.Context) error {
	if !x.replacesImage() {
		if x.absent && (x.req.Action == "start" || x.req.Action == "restart") {
			return x.restoreImages(ctx)
		}
		return nil
	}
	x.keepAdmittedImages()
	var err error
	if x.bundle, err = x.runtime.AdmitImage(ctx, x.bundle); err != nil {
		return err
	}
	if x.admittedIdentity != nil {
		x.admittedIdentity.ImageID = x.bundle.ImageID
		x.admittedIdentity.BundleRevision = hash(x.bundle)
	}
	return nil
}

// keepAdmittedImages names the local image of every service whose approved
// image stays, so a tag update and its way back fetch only the image that
// changes. Any other replacement imports every image again.
func (x *execution) keepAdmittedImages() {
	if x.bundle.Application.APIVersion != contract.APIVersionV5 || (x.req.ImageTag == "" && x.req.Action != "rollback") {
		return
	}
	x.bundle.ImageIDs = map[string]string{}
	for service, resolved := range x.bundle.ResolvedImages {
		if id := x.current.Bundle.ImageIDs[service]; id != "" && x.current.Bundle.ResolvedImages[service] == resolved {
			x.bundle.ImageIDs[service] = id
		}
	}
}

func (x *execution) recordPending() error {
	x.next = x.current
	x.next.Bundle = x.bundle
	// Keep the exact old recipe in signed write-ahead custody across interrupted
	// network replacement, so a new reconciliation can finish exact teardown.
	if x.exists && x.current.TransitionFrom == nil && x.replacesImage() && x.changesFirewalled(x.current.Bundle) {
		prior := x.current.Bundle
		x.next.TransitionFrom = &prior
	}
	if x.req.Action == "create" {
		x.next.Generation = createdGeneration(x.current.Generation, x.req.OperationID)
		// A create starts a new generation: the previous generation's image
		// custody belongs to the removed record and never carries into it.
		clearPreviousImageCustody(&x.next)
	}
	x.next.Revision = hash(x.bundle)
	advanceImageCustody(x.current, &x.next, x.bundle, x.req.Action, x.admittedIdentity)
	x.next.Operation = Operation{ID: x.req.OperationID, Action: x.req.Action, RequestDigest: x.requestDigest, ReviewDigest: x.req.ReviewDigest, Status: "pending", At: time.Now().UTC()}
	x.next.Operation.Firewall = x.current.Operation.Firewall
	// Write-ahead custody prevents a crashed or failed call being replayed as
	// an unobserved success. Status retains the exact pending image and action.
	x.state.Applications[x.req.Name] = x.next
	return save(x.workspace, x.state)
}

// createdGeneration is the generation a create of this operation starts after
// the generation the record had before, "" for a name without a record.
func createdGeneration(prior, operation string) string {
	return hash(struct{ Prior, ID string }{prior, operation})
}

// changesFirewalled reports a replacement that has to tear down the network of
// the old bundle first.
func (x *execution) changesFirewalled(old contract.Bundle) bool {
	return old.Application.Firewalled() || old.Application.Firewalled() != x.bundle.Application.Firewalled()
}

// pendingOperation marks a failed runtime step after write-ahead custody.
func pendingOperation(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w; inspect status before a new reviewed operation: %w", ErrPending, err)
}

func (x *execution) dispatch(ctx context.Context) error {
	switch x.req.Action {
	case "create", "update", "rollback":
		return x.replace(ctx)
	case "start", "restart":
		return pendingOperation(x.power(ctx))
	case "stop", "remove":
		controlled := x.bundle
		if x.next.TransitionFrom != nil {
			controlled = *x.next.TransitionFrom
		}
		if x.absent {
			if err := x.runtime.ReconcilePendingTeardown(ctx, controlled); err != nil {
				return pendingOperation(err)
			}
		}
		return pendingOperation(x.runtime.Control(ctx, controlled, x.req.Action, x.req.DeleteData, x.current.Generation))
	}
	return nil
}

func (x *execution) replace(ctx context.Context) error {
	old := x.current.Bundle
	if x.next.TransitionFrom != nil {
		old = *x.next.TransitionFrom
	}
	if x.exists && x.changesFirewalled(old) {
		if err := x.teardown(ctx, old); err != nil {
			return err
		}
	}
	// Old teardown must still be able to verify the old custody-backed recipe.
	// Rotate secrets only after its exact container/network has been removed.
	for key, value := range x.req.SecretMaterial {
		if err := localevidence.StoreEncryptedLocalIssuedSecret(x.workspace, x.bundle.Application.ExpectedSecretRef(key), []byte(value)); err != nil {
			return errors.New("own application secret custody write pending")
		}
	}
	if err := x.makeSecrets(); err != nil {
		return err
	}
	if err := x.runtime.Apply(ctx, x.bundle); err != nil {
		return pendingOperation(err)
	}
	if receipt := x.runtime.FirewallReceipt(); receipt != nil {
		x.next.Operation.Firewall = receipt
		x.next.Operation.FirewallAction = "applied"
	} else if x.current.Bundle.Application.Firewalled() {
		x.next.Operation.FirewallAction = "removed"
	}
	return nil
}

func (x *execution) teardown(ctx context.Context, old contract.Bundle) error {
	if x.current.Operation.Status == "pending" || x.absent {
		// A reviewed reconciliation may rebuild the signed scrubbed recipe;
		// a crashed prior prepare need not have left a complete runtime file.
		if err := x.runtime.ReconcilePendingTeardown(ctx, old); err != nil {
			return err
		}
	}
	if err := x.runtime.Control(ctx, old, "remove", false, x.current.Generation); err != nil {
		return pendingOperation(err)
	}
	x.next.TransitionFrom = nil
	x.state.Applications[x.req.Name] = x.next
	return pendingOperation(save(x.workspace, x.state))
}

func (x *execution) power(ctx context.Context) error {
	if x.req.Action == "restart" && !x.absent {
		if interruptedStart(x.current) {
			// The interrupted start can have stopped before its files were
			// complete; its exact recipe is written again before the stop.
			if err := x.runtime.ReconcilePendingTeardown(ctx, x.bundle); err != nil {
				return err
			}
		}
		if err := x.runtime.Control(ctx, x.bundle, "stop", false, x.current.Generation); err != nil {
			return err
		}
	}
	if err := x.runtime.Apply(ctx, x.bundle); err != nil {
		return err
	}
	if receipt := x.runtime.FirewallReceipt(); receipt != nil {
		x.next.Operation.Firewall = receipt
		x.next.Operation.FirewallAction = "applied"
	}
	return nil
}

// settle records the observed effect as the succeeded operation.
func (x *execution) settle(ctx context.Context) error {
	switch x.req.Action {
	case "create", "update", "rollback", "start", "restart":
		x.next.State = "running"
	case "stop":
		x.next = stoppedRecord(x.next)
	case "remove":
		if err := x.settleRemoval(ctx); err != nil {
			return err
		}
	}
	x.next.TransitionFrom = nil
	x.next.Operation.Status = "succeeded"
	x.next.Operation.At = time.Now().UTC()
	x.state.Applications[x.req.Name] = x.next
	if err := save(x.workspace, x.state); err != nil {
		return err
	}
	x.out.Record = x.next
	x.out.Outcome = executedOutcome(x.req.Action)
	return nil
}

func (x *execution) settleRemoval(ctx context.Context) error {
	if x.bundle.Application.Firewalled() {
		x.next.Operation.FirewallAction = "removed"
	}
	x.next.SecretsKept = x.req.KeepSecrets
	if !x.req.KeepSecrets {
		for _, ref := range x.bundle.Application.SecretRefList() {
			if err := localevidence.RemoveLocalIssuedSecret(x.workspace, ref); err != nil {
				return errors.New("own application secret removal pending")
			}
		}
	}
	x.next.State = "removed"
	if x.req.DeleteData && x.next.Checkpoint != nil {
		// Deleting the data deletes its retained checkpoint copy as well.
		if err := dropCheckpoint(ctx, x.workspace, x.next.Bundle, *x.next.Checkpoint); err != nil {
			return errors.New("own application checkpoint removal pending: " + err.Error())
		}
		x.next.Checkpoint = nil
	}
	if x.req.DeleteData {
		if x.next.Bundle.Application.IsProject() {
			services := append([]contract.Service(nil), x.next.Bundle.Application.Services...)
			for index := range services {
				services[index].Volume, services[index].Volumes = nil, nil
			}
			x.next.Bundle.Application.Services = services
		} else {
			x.next.Bundle.Application.Volume = nil
		}
		x.next.Revision = hash(x.next.Bundle)
	}
	return nil
}
