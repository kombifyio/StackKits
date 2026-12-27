package ownapplication

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
	"github.com/kombifyio/stackkits/internal/ownappfirewall"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

func execute(ctx context.Context, workspace string, i contract.Installation, req Request) (Result, error) {
	out := Result{NetworkNotice: "this application cannot make outbound connections", APIVersion: "stackkit.own-application-result/v1", Action: req.Action, DryRun: req.DryRun, BackupVolumes: []string{}}
	s, err := Load(workspace)
	if err != nil {
		return out, err
	}
	current, exists := s.Applications[req.Name]
	input := req
	input.OperationID = ""
	input.ReviewDigest = ""
	input.DryRun = false
	input.OwnerApproved = false
	input.ResolvedImage = ""
	input.ResolvedImages = nil
	requestDigest := hash(input)
	if exists && Mutating(req.Action) && !req.DryRun && current.Operation.ID == req.OperationID {
		if current.Operation.RequestDigest != requestDigest || current.Operation.ReviewDigest != req.ReviewDigest {
			return out, errors.New("operation ID already belongs to a different request")
		}
		if current.Operation.Status == "succeeded" {
			out.Record = current
			out.Outcome = executedOutcome(req.Action)
			if current.Bundle.Application.Firewalled() {
				out.NetworkNotice = firewallNotice(current.Bundle.Application)
				if current.Operation.Firewall != nil {
					out.FirewallPolicyDigest = current.Operation.Firewall.PolicyDigest
				}
			}
			return out, nil
		}
		return out, errors.New("operation outcome is uncertain; inspect status before a new reviewed operation")
	}
	if req.Canary != nil {
		if !exists || current.State == "removed" {
			return out, errors.New("own application is absent")
		}
		if err := validateReverseState(current, *req.Admission, *req.Canary, req.Name, req.OperationID); err != nil {
			return out, err
		}
	}
	switch {
	case req.Application != nil && !req.Application.Protected():
		// Without a sign-in nobody who opens the application is identified,
		// so it answers on the home network only.
		i.Exposure = "local-only"
	case req.Application == nil && exists:
		// Only a reviewed document takes over a new reach of the home.
		i.Exposure = current.Bundle.Installation.Exposure
	}
	b := current.Bundle
	if req.Application != nil {
		if req.Action != "create" && req.Action != "update" && req.Action != "render" {
			return out, errors.New("document is only admitted for create, update or render")
		}
		if req.Application.Name != req.Name {
			return out, errors.New("name differs from desired document")
		}
		b = contract.Bundle{APIVersion: contract.BundleVersion, Application: *req.Application, Installation: i}
	}
	if req.Action == "create" {
		if req.Application == nil {
			return out, errors.New("create requires a desired-state document")
		}
		if exists && current.State != "removed" && !(current.Operation.Status == "pending" && reflect.DeepEqual(current.Bundle.Application, b.Application)) {
			return out, errors.New("application exists; use update")
		}
		if exists && current.Bundle.Application.Volume != nil && !reflect.DeepEqual(current.Bundle.Application.Volume, b.Application.Volume) {
			return out, errors.New("retained data must keep its original mount path")
		}
		if exists && current.Bundle.Application.IsProject() && ownApplicationVolumesDiffer(current.Bundle.Application, b.Application) {
			return out, errors.New("retained data must keep its original mount path")
		}
		if !exists && len(s.Applications) >= 32 {
			return out, errors.New("at most 32 own application records per installation")
		}
	} else if req.Action != "render" && (!exists || (current.State == "removed" && req.Action != "status" && req.Action != "remove")) {
		return out, errors.New("own application is absent")
	}
	routingChanged := exists && !reflect.DeepEqual(current.Bundle.Installation, i)
	if exists && (current.Bundle.Installation.SiteRef != i.SiteRef || current.Bundle.Installation.NodeRef != i.NodeRef) {
		return out, errors.New("own application belongs to a different installation node")
	}
	if routingChanged && (req.Action == "rollback" || req.Action == "start" || req.Action == "restart") {
		return out, errors.New("routing authority changed; first review an update document using the current hostname")
	}
	// Start and restart run the exact signed bundle again: its admitted local
	// image, network grant and, for a firewalled application, freshly observed
	// host rules through the firewall watcher. They never change intent beyond
	// the power state and never settle an uncertain operation.
	if req.Action == "start" || req.Action == "restart" {
		if current.Operation.Status != "succeeded" || current.TransitionFrom != nil {
			return out, errors.New("an own application operation is pending; inspect status and reconcile it with a reviewed update, rollback, stop or remove")
		}
		if req.Action == "start" && current.State != "stopped" {
			return out, errors.New("start needs a stopped own application; restart a running one")
		}
		if req.Action == "restart" && current.State != "running" {
			return out, errors.New("restart needs a running own application; start a stopped one")
		}
	}

	if req.Action == "update" {
		if req.Application == nil {
			return out, errors.New("update requires the next desired-state document")
		}
		prior, next := current.Bundle.Application, b.Application
		if next.IsProject() || prior.IsProject() {
			if next.APIVersion != prior.APIVersion {
				return out, errors.New("update does not change between the one-container and the project form")
			}
			// A project changes only the image of the services it declares.
			prior.Services = append([]contract.Service(nil), prior.Services...)
			images := ownApplicationServiceImages(next)
			for index := range prior.Services {
				prior.Services[index].Image = images[prior.Services[index].Name]
			}
		} else {
			prior.Image = next.Image
		}
		// v2 adds only the outbound and egressAllowlist fields. No other authority becomes mutable.
		prior.APIVersion = next.APIVersion
		prior.OutboundInternet = next.OutboundInternet
		prior.EgressAllowlist = next.EgressAllowlist
		prior.IntegrationOptions = next.IntegrationOptions
		if prior.IsAdopted() && next.IsAdopted() && len(next.PublishedPorts) == 0 {
			// An adopted application may give up its published host ports (for
			// example to turn outbound off); it never adds or changes one.
			prior.PublishedPorts = nil
		}
		if routingChanged {
			prior.Hostname = next.Hostname
		}
		if !reflect.DeepEqual(prior, next) {
			return out, errors.New("update changes only image, document version, outboundInternet, egressAllowlist and integrationOptions; other application fields, the service set and the service order are immutable")
		}
		if !b.Application.Firewalled() && current.Operation.Status != "pending" && current.State != "stopped" && !routingChanged && ownApplicationSameImages(current.Bundle.Application, b.Application) && reflect.DeepEqual(current.Bundle.Application.OutboundInternet, b.Application.OutboundInternet) && slices.Equal(current.Bundle.Application.EgressAllowlist, b.Application.EgressAllowlist) && ownApplicationSameIntegrationOptions(current.Bundle.Application.IntegrationOptions, b.Application.IntegrationOptions) && current.Bundle.Application.APIVersion == b.Application.APIVersion && len(current.Bundle.Application.PublishedPorts) == len(b.Application.PublishedPorts) && len(req.SecretMaterial) == 0 {
			return out, errors.New("update requires a changed image, version, outboundInternet, egressAllowlist, integrationOptions, published ports or secret rotation")
		}
	}
	if req.Action == "rollback" {
		if b.Application.IsProject() {
			if len(current.PreviousResolvedImages) == 0 {
				return out, errors.New("no previous successful image reference")
			}
			previous := current.PreviousImages
			services := append([]contract.Service(nil), b.Application.Services...)
			for index := range services {
				image, ok := previous[services[index].Name]
				if !ok {
					return out, errors.New("no previous successful image reference")
				}
				services[index].Image = image
			}
			b.Application.Services = services
			b.ResolvedImages = maps.Clone(current.PreviousResolvedImages)
			b.ResolvedImage = ""
			b.ImageID = ""
			b.ImageIDs = nil
		} else {
			if current.PreviousResolvedImage == "" {
				return out, errors.New("no previous successful image reference")
			}
			b.Application.Image = current.PreviousImage
			// Rollback always revokes the additive v2 grant; re-enabling needs a new
			// reviewed v2 update, never an old image or old kit implicitly granting it.
			// An adopted application keeps the grant and its published ports: the
			// adoption review granted them to the application the original already
			// was, not to one image of it.
			if !b.Application.IsAdopted() {
				b.Application.APIVersion = contract.APIVersion
				b.Application.OutboundInternet = nil
				b.Application.EgressAllowlist = nil
			}
			b.ResolvedImage = current.PreviousResolvedImage
			b.ImageID = ""
		}
	}
	if err = b.Validate(); err != nil {
		return out, err
	}
	if req.Action == "remove" && req.DeleteData && checkpointBlocks(current.Checkpoint) {
		// A kept checkpoint is the only intact data; an unfinished one belongs
		// to a running update. Neither is deleted as a side effect of removal.
		return out, errors.New("the data checkpoint of " + current.Checkpoint.OperationID + " is " + current.Checkpoint.State + "; restore it (--action rollback --checkpoint) or discard it (--action discard-checkpoint) before removing the data")
	}
	if req.KeepSecrets && !b.Application.HasVolume() {
		return out, errors.New("keep-secrets requires a retained named volume")
	}
	for key := range b.Application.SecretSlots() {
		if (req.Action == "create" || req.Action == "update") && req.SecretMaterial[key] == "" && (!exists || current.State == "removed" && !current.SecretsKept) {
			return out, errors.New("create requires private secret input for each declared own-application secret")
		}
	}
	var admittedIdentity *ImageAdmission
	identityTrustDigest := ""
	if req.Action == "create" || req.Action == "update" || req.Action == "render" {
		if b.Application.IsProject() {
			if err = resolveProjectImages(ctx, &b, req); err != nil {
				return out, err
			}
		} else if req.Action == "render" {
			_, d, _ := contract.SplitImage(b.Application.Image)
			if d == "" {
				return out, errors.New("offline render requires a digest-pinned image; use create/update dry review to resolve a tag")
			}
			b.ResolvedImage = b.Application.Image
		} else if req.DryRun {
			if req.ResolvedImage != "" {
				return out, errors.New("dry review resolves its own registry digest; do not supply resolved-image")
			}
			b.ResolvedImage, err = nativehost.ResolveOwnApplicationImage(ctx, b.Application.Image)
		} else {
			_, d, _ := contract.SplitImage(b.Application.Image)
			if d != "" {
				if req.ResolvedImage != "" && req.ResolvedImage != b.Application.Image {
					return out, errors.New("resolved-image differs from desired digest")
				}
				b.ResolvedImage = b.Application.Image
			} else {
				b.ResolvedImage = req.ResolvedImage
			}
			if b.ResolvedImage == "" {
				return out, errors.New("tagged execution requires the resolved-image from the reviewed registry manifest")
			}
		}
		if err != nil {
			return out, err
		}
		if err = b.Validate(); err != nil {
			return out, err
		}
		var updateTrust *ImageIdentityTrust
		if req.Action == "update" {
			imageChanged := !ownApplicationSameImages(current.Bundle.Application, b.Application) || current.Bundle.ResolvedImage != b.ResolvedImage
			updateTrust, err = updateImageTrust(workspace, req.ImageIdentity, current, imageChanged)
			if err != nil {
				return out, err
			}
		}
		if req.ImageIdentity != nil {
			if b.Application.IsProject() || len(applicationVolumes(b)) != 0 || b.Application.HasVolume() {
				return out, errors.New("image identity admission covers one stateless one-container image change; this application declares a project or a volume")
			}
			trust := *updateTrust
			receipt, e := admitImageIdentity(ctx, *req.ImageIdentity, trust, req.Name, req.OperationID, b.Application.Image, b.ResolvedImage, admittedImage(current.Bundle, current.Revision))
			if e != nil {
				return out, e
			}
			identityTrustDigest = trust.Digest()
			admittedIdentity = &receipt
		}
	}
	policyDigest, rulesetDigest := "", ""
	if b.Application.Firewalled() {
		if current.Operation.Firewall != nil {
			rulesetDigest = current.Operation.Firewall.RulesetDigest
		}
		if req.Action == "create" || req.Action == "update" || req.Action == "render" || req.Action == "start" || req.Action == "restart" {
			allowlist := make([]ownappfirewall.AllowTarget, 0, len(b.Application.EgressAllowlist))
			for _, target := range b.Application.EgressAllowlist {
				allowlist = append(allowlist, ownappfirewall.AllowTarget{Host: target.Host, Port: target.Port, Protocol: target.Protocol})
			}
			guard, e := observeFirewall(ctx, "stackkit-"+b.Application.WorkloadRef()+"-"+i.NodeRef+"_private", b.Application.OutboundEnabled(), allowlist...)
			if e != nil {
				return out, e
			}
			rulesetDigest = guard.Policy.Digest()
		}
		out.FirewallRulesetDigest = rulesetDigest
		policyDigest = ownappfirewall.DefinitionDigest()
		out.FirewallPolicyDigest = policyDigest
		out.NetworkNotice = firewallNotice(b.Application)
	}
	if !b.Application.Protected() {
		out.NetworkNotice += "; without a sign-in it answers on the home network only, also when the homelab opens away from home"
	}
	if b.Application.IsProject() {
		out.ReviewDigest = hash(struct {
			FirewallPolicy string
			StaticRuleset  string
			PriorFirewall  *ownappfirewall.Receipt
			Request        any
			Revision       string
			ImageTrust     string
			Installation   contract.Installation
			ResolvedImages map[string]string
		}{policyDigest, rulesetDigest, current.Operation.Firewall, input, current.Revision, identityTrustDigest, i, b.ResolvedImages})
	} else {
		out.ReviewDigest = hash(struct {
			FirewallPolicy string
			StaticRuleset  string
			PriorFirewall  *ownappfirewall.Receipt
			Request        any
			Revision       string
			ImageTrust     string
			Installation   contract.Installation
			ResolvedImage  string
		}{policyDigest, rulesetDigest, current.Operation.Firewall, input, current.Revision, identityTrustDigest, i, b.ResolvedImage})
	}
	if admittedIdentity != nil {
		admittedIdentity.ReviewDigest = out.ReviewDigest
	}
	out.Record = current
	out.Record.Bundle = b
	if admittedIdentity != nil {
		out.Record.Admission = admittedIdentity
	}
	route := architecturev2renderer.OwnApplicationAccessRoute(b)
	out.Route = &route
	if b.Application.IsProject() {
		for _, s := range b.Application.Services {
			if s.Volume != nil {
				out.BackupVolumes = append(out.BackupVolumes, localbackuppolicy.StandaloneComposeVolumeName(b.Application.WorkloadRef(), i.NodeRef, s.Name, "data"))
			}
		}
	} else if b.Application.Volume != nil {
		out.BackupVolumes = []string{localbackuppolicy.StandaloneComposeVolumeName(b.Application.WorkloadRef(), i.NodeRef, "app", "data")}
	}
	if req.DryRun || req.Action == "render" {
		compose, err := nativehost.RenderOwnApplication(b)
		out.Compose = string(compose)
		out.Outcome = "reviewed"
		return out, err
	}
	runtime, err := nativehost.NewOwnApplicationRuntime(workspace)
	if err != nil {
		return out, err
	}
	runtime.ExpectFirewallRuleset(rulesetDigest)
	if !Mutating(req.Action) {
		out.Observation, err = runtime.Read(ctx, b, req.Action == "logs")
		if err != nil && req.Action == "status" {
			out.ObservationError = "runtime observation unavailable; signed desired state is not evidence of runtime health"
			out.Outcome = "observation_unavailable"
			return out, nil
		}
		out.Outcome = "observed"
		return out, err
	}
	if req.ReviewDigest != out.ReviewDigest {
		return out, errors.New("review digest is stale or differs from the exact action, document, installation or current revision")
	}
	if req.Action == "create" || req.Action == "update" || req.Action == "rollback" {
		if b, err = runtime.AdmitImage(ctx, b); err != nil {
			return out, err
		}
		if admittedIdentity != nil {
			admittedIdentity.ImageID = b.ImageID
			admittedIdentity.BundleRevision = hash(b)
		}
	}
	next := current
	next.Bundle = b
	// Keep the exact old recipe in signed write-ahead custody across interrupted
	// network replacement, so a new reconciliation can finish exact teardown.
	if exists && current.TransitionFrom == nil && (req.Action == "create" || req.Action == "update" || req.Action == "rollback") && (current.Bundle.Application.Firewalled() || current.Bundle.Application.Firewalled() != b.Application.Firewalled()) {
		prior := current.Bundle
		next.TransitionFrom = &prior
	}
	if req.Action == "create" {
		next.Generation = hash(struct{ Prior, ID string }{current.Generation, req.OperationID})
		// A create starts a new generation: the previous generation's image
		// custody belongs to the removed record and never carries into it.
		clearPreviousImageCustody(&next)
	}
	next.Revision = hash(b)
	advanceImageCustody(current, &next, b, req.Action, admittedIdentity)
	next.Operation = Operation{ID: req.OperationID, Action: req.Action, RequestDigest: requestDigest, ReviewDigest: req.ReviewDigest, Status: "pending", At: time.Now().UTC()}
	next.Operation.Firewall = current.Operation.Firewall
	// Write-ahead custody prevents a crashed or failed call being replayed as
	// an unobserved success. Status retains the exact pending image and action.
	s.Applications[req.Name] = next
	if err = save(workspace, s); err != nil {
		return out, err
	}
	switch req.Action {
	case "create", "update", "rollback":
		old := current.Bundle
		if next.TransitionFrom != nil {
			old = *next.TransitionFrom
		}
		if exists && (old.Application.Firewalled() || old.Application.Firewalled() != b.Application.Firewalled()) {
			if current.Operation.Status == "pending" {
				// A reviewed reconciliation may rebuild the signed scrubbed recipe;
				// a crashed prior prepare need not have left a complete runtime file.
				if err = runtime.ReconcilePendingTeardown(ctx, old); err != nil {
					return out, err
				}
			}
			err = runtime.Control(ctx, old, "remove", false, current.Generation)
			if err == nil {
				next.TransitionFrom = nil
				s.Applications[req.Name] = next
				err = save(workspace, s)
			}
		}
		if err == nil {
			// Old teardown must still be able to verify the old custody-backed recipe.
			// Rotate secrets only after its exact container/network has been removed.
			for key, value := range req.SecretMaterial {
				if err = localevidence.StoreEncryptedLocalIssuedSecret(workspace, b.Application.ExpectedSecretRef(key), []byte(value)); err != nil {
					return out, errors.New("own application secret custody write pending")
				}
			}

			err = runtime.Apply(ctx, b)
		}
		if err == nil {
			if receipt := runtime.FirewallReceipt(); receipt != nil {
				next.Operation.Firewall = receipt
				next.Operation.FirewallAction = "applied"
			} else if current.Bundle.Application.Firewalled() {
				next.Operation.FirewallAction = "removed"
			}
		}
	case "start", "restart":
		if req.Action == "restart" {
			err = runtime.Control(ctx, b, "stop", false, current.Generation)
		}
		if err == nil {
			err = runtime.Apply(ctx, b)
		}
		if err == nil {
			if receipt := runtime.FirewallReceipt(); receipt != nil {
				next.Operation.Firewall = receipt
				next.Operation.FirewallAction = "applied"
			}
		}
	case "stop", "remove":
		controlled := b
		if next.TransitionFrom != nil {
			controlled = *next.TransitionFrom
		}
		err = runtime.Control(ctx, controlled, req.Action, req.DeleteData, current.Generation)
	}
	if err != nil {
		return out, fmt.Errorf("%w; inspect status before a new reviewed operation: %w", ErrPending, err)
	}
	switch req.Action {
	case "create":
		next.State = "running"
	case "update", "rollback", "start", "restart":
		next.State = "running"
	case "stop":
		next = stoppedRecord(next)
	case "remove":
		if b.Application.Firewalled() {
			next.Operation.FirewallAction = "removed"
		}
		next.SecretsKept = req.KeepSecrets
		if !req.KeepSecrets {
			for _, ref := range b.Application.SecretRefList() {
				if err = localevidence.RemoveLocalIssuedSecret(workspace, ref); err != nil {
					return out, errors.New("own application secret removal pending")
				}
			}
		}
		next.State = "removed"
		if req.DeleteData && next.Checkpoint != nil {
			// Deleting the data deletes its retained checkpoint copy as well.
			if err = dropCheckpoint(ctx, workspace, next.Bundle, *next.Checkpoint); err != nil {
				return out, errors.New("own application checkpoint removal pending: " + err.Error())
			}
			next.Checkpoint = nil
		}
		if req.DeleteData {
			if next.Bundle.Application.IsProject() {
				services := append([]contract.Service(nil), next.Bundle.Application.Services...)
				for index := range services {
					services[index].Volume = nil
				}
				next.Bundle.Application.Services = services
			} else {
				next.Bundle.Application.Volume = nil
			}
			next.Revision = hash(next.Bundle)
		}
	}
	next.TransitionFrom = nil
	next.Operation.Status = "succeeded"
	next.Operation.At = time.Now().UTC()
	s.Applications[req.Name] = next
	if err = save(workspace, s); err != nil {
		return out, err
	}
	out.Record = next
	out.Outcome = executedOutcome(req.Action)
	return out, nil
}
