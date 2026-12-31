package ownapplication

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/runtimeexecutor/nativehost"
)

// execution carries one own-application request through its ordered phases:
// admission of the intent, image resolution, review and, for an approved
// mutation, write-ahead custody, runtime effect and settlement. out is what
// the caller receives at whichever phase the request ends.
type execution struct {
	workspace    string
	installation contract.Installation
	req          Request
	// input is the request without its execution-only fields; both digests
	// cover it.
	input         Request
	requestDigest string

	state          State
	current        Record
	exists         bool
	bundle         contract.Bundle
	routingChanged bool
	// absent marks a change of an application this server has no container of.
	absent bool

	admittedIdentity    *ImageAdmission
	identityTrustDigest string
	policyDigest        string
	rulesetDigest       string

	runtime *nativehost.OwnApplicationRuntime
	next    Record
	out     Result
}

func execute(ctx context.Context, workspace string, i contract.Installation, req Request) (Result, error) {
	x := &execution{workspace: workspace, installation: i, req: req}
	x.out = Result{NetworkNotice: "this application cannot make outbound connections", APIVersion: "stackkit.own-application-result/v1", Action: x.req.Action, DryRun: x.req.DryRun, BackupVolumes: []string{}}
	if err := x.load(); err != nil {
		return x.out, err
	}
	if x.repeatsOperation() {
		err := x.replay()
		return x.out, err
	}
	if err := x.admitIntent(); err != nil {
		return x.out, err
	}
	if err := x.admitImages(ctx); err != nil {
		return x.out, err
	}
	if err := x.bindFirewall(ctx); err != nil {
		return x.out, err
	}
	x.review()
	if req.DryRun || req.Action == "render" {
		err := x.render()
		return x.out, err
	}
	err := x.run(ctx)
	return x.out, err
}

func (x *execution) load() error {
	s, err := Load(x.workspace)
	if err != nil {
		return err
	}
	x.state = s
	x.current, x.exists = s.Applications[x.req.Name]
	x.input = x.req
	x.input.OperationID = ""
	x.input.ReviewDigest = ""
	x.input.DryRun = false
	x.input.OwnerApproved = false
	x.input.ResolvedImage = ""
	x.input.ResolvedImages = nil
	x.requestDigest = hash(x.input)
	return nil
}

// repeatsOperation reports a mutation whose operation ID custody already holds.
func (x *execution) repeatsOperation() bool {
	return x.exists && Mutating(x.req.Action) && !x.req.DryRun && x.current.Operation.ID == x.req.OperationID
}

func (x *execution) replay() error {
	if x.current.Operation.RequestDigest != x.requestDigest || x.current.Operation.ReviewDigest != x.req.ReviewDigest {
		return errors.New("operation ID already belongs to a different request")
	}
	if x.current.Operation.Status != "succeeded" {
		return errors.New("operation outcome is uncertain; inspect status before a new reviewed operation")
	}
	x.out.Record = x.current
	x.out.Outcome = executedOutcome(x.req.Action)
	if x.current.Bundle.Application.Firewalled() {
		x.out.NetworkNotice = firewallNotice(x.current.Bundle.Application)
		if x.current.Operation.Firewall != nil {
			x.out.FirewallPolicyDigest = x.current.Operation.Firewall.PolicyDigest
		}
	}
	return nil
}

// admitIntent derives the desired bundle and refuses an action the recorded
// application, its placement or its retained data does not allow.
func (x *execution) admitIntent() error {
	if err := x.admitCanary(); err != nil {
		return err
	}
	x.selectExposure()
	if err := x.desiredBundle(); err != nil {
		return err
	}
	if err := x.admitPresence(); err != nil {
		return err
	}
	if err := x.admitPlacement(); err != nil {
		return err
	}
	if err := x.admitPowerChange(); err != nil {
		return err
	}
	if x.req.Action == "update" {
		if err := x.admitUpdate(); err != nil {
			return err
		}
	}
	if x.req.Action == "rollback" {
		if err := x.restorePrevious(); err != nil {
			return err
		}
	}
	if err := x.bundle.Validate(); err != nil {
		return err
	}
	return x.admitDataChange()
}

func (x *execution) admitCanary() error {
	if x.req.Canary == nil {
		return nil
	}
	if !x.exists || x.current.State == "removed" {
		return errors.New("own application is absent")
	}
	return validateReverseState(x.current, *x.req.Admission, *x.req.Canary, x.req.Name, x.req.OperationID)
}

func (x *execution) selectExposure() {
	switch {
	case x.req.Application != nil && !x.req.Application.Protected():
		// Without a sign-in nobody who opens the application is identified,
		// so it answers on the home network only.
		x.installation.Exposure = "local-only"
	case x.req.Application == nil && x.exists:
		// Only a reviewed document takes over a new reach of the home.
		x.installation.Exposure = x.current.Bundle.Installation.Exposure
	}
}

func (x *execution) desiredBundle() error {
	x.bundle = x.current.Bundle
	if x.req.Application != nil {
		if x.req.Action != "create" && x.req.Action != "update" && x.req.Action != "render" {
			return errors.New("document is only admitted for create, update or render")
		}
		if x.req.Application.Name != x.req.Name {
			return errors.New("name differs from desired document")
		}
		x.bundle = contract.Bundle{APIVersion: contract.BundleVersion, Application: *x.req.Application, Installation: x.installation}
	}
	return nil
}

func (x *execution) admitPresence() error {
	if x.req.Action == "create" {
		return x.admitCreate()
	}
	if x.req.Action != "render" && (!x.exists || (x.current.State == "removed" && x.req.Action != "status" && x.req.Action != "remove")) {
		return errors.New("own application is absent")
	}
	return nil
}

func (x *execution) admitCreate() error {
	if x.req.Application == nil {
		return errors.New("create requires a desired-state document")
	}
	if x.exists && x.current.State != "removed" && !(x.current.Operation.Status == "pending" && reflect.DeepEqual(x.current.Bundle.Application, x.bundle.Application)) {
		return errors.New("application exists; use update")
	}
	if x.exists {
		if err := admitRetainedData(x.current.Bundle.Application, x.bundle.Application); err != nil {
			return err
		}
	}
	if !x.exists && len(x.state.Applications) >= 32 {
		return errors.New("at most 32 own application records per installation")
	}
	return nil
}

func (x *execution) admitPlacement() error {
	x.routingChanged = x.exists && !reflect.DeepEqual(x.current.Bundle.Installation, x.installation)
	if x.exists && (x.current.Bundle.Installation.SiteRef != x.installation.SiteRef || x.current.Bundle.Installation.NodeRef != x.installation.NodeRef) {
		return errors.New("own application belongs to a different installation node")
	}
	if x.routingChanged && (x.req.Action == "rollback" || x.req.Action == "start" || x.req.Action == "restart") {
		return errors.New("routing authority changed; first review an update document using the current hostname")
	}
	return nil
}

// Start and restart run the exact signed bundle again: its admitted local
// image, network grant and, for a firewalled application, freshly observed
// host rules through the firewall watcher. They never change intent beyond
// the power state and never settle an uncertain change; only a start or restart
// that did not finish is made again.
func (x *execution) admitPowerChange() error {
	if x.req.Action != "start" && x.req.Action != "restart" {
		return nil
	}
	if (x.current.Operation.Status != "succeeded" || x.current.TransitionFrom != nil) && !interruptedStart(x.current) {
		return errors.New("an own application operation is pending; inspect status and reconcile it with a reviewed update, rollback, stop or remove")
	}
	if x.req.Action == "start" && x.current.State != "stopped" {
		return errors.New("start needs a stopped own application; restart a running one")
	}
	if x.req.Action == "restart" && x.current.State != "running" {
		return errors.New("restart needs a running own application; start a stopped one")
	}
	return nil
}

func (x *execution) admitUpdate() error {
	if x.req.Application == nil {
		return errors.New("update requires the next desired-state document")
	}
	prior, err := x.mutablePrior()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(prior, x.bundle.Application) {
		return errors.New("update changes only image, document version, outboundInternet, egressAllowlist and integrationOptions; other application fields, the service set and the service order are immutable")
	}
	if x.updateChangesNothing() {
		return errors.New("update requires a changed image, version, outboundInternet, egressAllowlist, integrationOptions, published ports or secret rotation")
	}
	return nil
}

// mutablePrior is the recorded application with every field an update may
// change taken from the desired one; any remaining difference is immutable.
func (x *execution) mutablePrior() (contract.Application, error) {
	prior, next := x.current.Bundle.Application, x.bundle.Application
	if next.IsProject() || prior.IsProject() {
		if next.APIVersion != prior.APIVersion && (next.APIVersion == contract.APIVersionV5 || prior.APIVersion == contract.APIVersionV5) {
			return prior, errors.New("update does not change a document to or from homelab.own-application/v5; remove the application with its data kept, then create it with the new document")
		}
		if next.APIVersion != prior.APIVersion {
			return prior, errors.New("update does not change between the one-container and the project form")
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
	if x.routingChanged {
		prior.Hostname = next.Hostname
		// Every further address moves to the new domain under its own label.
		prior.Routes = slices.Clone(prior.Routes)
		_, domain, _ := strings.Cut(next.Hostname, ".")
		for index := range prior.Routes {
			prior.Routes[index].Hostname = prior.Routes[index].Label() + "." + domain
		}
	}
	return prior, nil
}

func (x *execution) updateChangesNothing() bool {
	if x.bundle.Application.Firewalled() || x.current.Operation.Status == "pending" || x.current.State == "stopped" || x.routingChanged || len(x.req.SecretMaterial) != 0 {
		return false
	}
	current, desired := x.current.Bundle.Application, x.bundle.Application
	return ownApplicationSameImages(current, desired) &&
		reflect.DeepEqual(current.OutboundInternet, desired.OutboundInternet) &&
		slices.Equal(current.EgressAllowlist, desired.EgressAllowlist) &&
		ownApplicationSameIntegrationOptions(current.IntegrationOptions, desired.IntegrationOptions) &&
		current.APIVersion == desired.APIVersion &&
		len(current.PublishedPorts) == len(desired.PublishedPorts)
}

// restorePrevious turns the bundle back to the previous successful image.
func (x *execution) restorePrevious() error {
	if x.bundle.Application.IsProject() {
		return x.restorePreviousProject()
	}
	if x.current.PreviousResolvedImage == "" {
		return errors.New("no previous successful image reference")
	}
	x.bundle.Application.Image = x.current.PreviousImage
	// Rollback always revokes the additive v2 grant; re-enabling needs a new
	// reviewed v2 update, never an old image or old kit implicitly granting it.
	// An adopted application keeps the grant and its published ports: the
	// adoption review granted them to the application the original already
	// was, not to one image of it.
	if !x.bundle.Application.IsAdopted() {
		x.bundle.Application.APIVersion = contract.APIVersion
		x.bundle.Application.OutboundInternet = nil
		x.bundle.Application.EgressAllowlist = nil
	}
	x.bundle.ResolvedImage = x.current.PreviousResolvedImage
	x.bundle.ImageID = ""
	return nil
}

func (x *execution) restorePreviousProject() error {
	if len(x.current.PreviousResolvedImages) == 0 {
		return errors.New("no previous successful image reference")
	}
	previous := x.current.PreviousImages
	services := append([]contract.Service(nil), x.bundle.Application.Services...)
	for index := range services {
		image, ok := previous[services[index].Name]
		if !ok {
			return errors.New("no previous successful image reference")
		}
		services[index].Image = image
	}
	x.bundle.Application.Services = services
	// As for one container: a rollback revokes the outbound grant, which only a
	// new reviewed update gives again.
	x.bundle.Application.OutboundInternet = nil
	x.bundle.Application.EgressAllowlist = nil
	x.bundle.ResolvedImages = maps.Clone(x.current.PreviousResolvedImages)
	x.bundle.ResolvedImage = ""
	x.bundle.ImageID = ""
	x.bundle.ImageIDs = nil
	return nil
}

func (x *execution) admitDataChange() error {
	if x.req.Action == "remove" && x.req.DeleteData && checkpointBlocks(x.current.Checkpoint) {
		// A kept checkpoint is the only intact data; an unfinished one belongs
		// to a running update. Neither is deleted as a side effect of removal.
		return errors.New("the data checkpoint of " + x.current.Checkpoint.OperationID + " is " + x.current.Checkpoint.State + "; restore it (--action rollback --checkpoint) or discard it (--action discard-checkpoint) before removing the data")
	}
	if x.req.KeepSecrets && !x.bundle.Application.HasVolume() {
		return errors.New("keep-secrets requires a retained named volume")
	}
	generated := x.bundle.Application.GeneratedSlots()
	for key := range x.bundle.Application.SecretSlots() {
		if _, made := generated[key]; made {
			if x.req.SecretMaterial[key] != "" {
				return errors.New("the node makes the secret " + key + " itself; leave it out of the private secret input")
			}
			continue
		}
		if (x.req.Action == "create" || x.req.Action == "update") && x.req.SecretMaterial[key] == "" && (!x.exists || x.current.State == "removed" && !x.current.SecretsKept) {
			return errors.New("create requires private secret input for each declared own-application secret")
		}
	}
	if x.req.Application == nil {
		return nil
	}
	if err := admitAddresses(x.state, x.bundle.Application); err != nil {
		return err
	}
	return refuseSecretText(x.bundle.Application, x.req.SecretMaterial)
}
