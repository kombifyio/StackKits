package ownapplication

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"sort"

	contract "github.com/kombifyio/stackkits/contracts/ownapplication"
	"github.com/kombifyio/stackkits/internal/accessgatetable"
	"github.com/kombifyio/stackkits/internal/architecturev2renderer"
	"github.com/kombifyio/stackkits/internal/confinedfs"
	"github.com/kombifyio/stackkits/internal/localbackuppolicy"
	"github.com/kombifyio/stackkits/internal/localevidence"
)

func hash(v any) string {
	raw, _ := json.Marshal(v)
	s := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(s[:])
}
func signingBytes(s State) []byte {
	s.Signature = localevidence.OwnerLifecycleMutationSignature{}
	raw, _ := json.Marshal(s)
	return raw
}
func loadSigned(workspace string) (State, error) {
	empty := State{APIVersion: stateVersion, Applications: map[string]Record{}}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return empty, err
	}
	defer t.Close()
	raw, _, err := t.ReadStableBounded(statePath, 1<<20)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return empty, err
	}
	var s State
	if json.Unmarshal(raw, &s) != nil || s.APIVersion != stateVersion || s.Applications == nil {
		return empty, errors.New("own application custody is malformed")
	}
	authority, err := localevidence.LoadHomeAuthorityPublic(workspace)
	if err != nil {
		return empty, err
	}
	if err = authority.VerifyLifecycleMutation(signingBytes(s), s.Signature); err != nil {
		return empty, err
	}
	return s, nil
}
func validateRecord(name string, r Record) error {
	if r.TransitionFrom != nil && (r.Operation.Status != "pending" || r.TransitionFrom.Validate() != nil || r.TransitionFrom.Application.Name != name || r.TransitionFrom.Installation.SiteRef != r.Bundle.Installation.SiteRef || r.TransitionFrom.Installation.NodeRef != r.Bundle.Installation.NodeRef) {
		return errors.New("invalid own application network transition custody")
	}

	if r.Operation.Status != "pending" && r.Operation.Status != "succeeded" {
		return errors.New("invalid own application operation state")
	}
	switch r.State {
	case "", "running", "stopped", "removed":
	default:
		return errors.New("invalid own application state")
	}
	if r.PreviousResolvedImage != "" && !r.Bundle.Application.IsProject() {
		prior := r.Bundle
		prior.Application.Image = r.PreviousImage
		prior.ResolvedImage = r.PreviousResolvedImage
		if prior.Validate() != nil {
			return errors.New("invalid previous image custody")
		}
	}
	if len(r.PreviousResolvedImages) != 0 && r.Bundle.Application.IsProject() {
		prior := r.Bundle
		services := append([]contract.Service(nil), prior.Application.Services...)
		for i := range services {
			previous, ok := r.PreviousImages[services[i].Name]
			if !ok {
				return errors.New("invalid previous image custody")
			}
			services[i].Image = previous
		}
		prior.Application.Services = services
		prior.ResolvedImages = r.PreviousResolvedImages
		prior.ResolvedImage = ""
		prior.ImageID = ""
		prior.ImageIDs = nil
		if prior.Validate() != nil {
			return errors.New("invalid previous image custody")
		}
	}
	if name != r.Bundle.Application.Name || r.Bundle.Validate() != nil || !r.Bundle.ImagesResolved() || r.Revision != hash(r.Bundle) || !regexp.MustCompile(`^sha256:[a-f0-9]{64}$`).MatchString(r.Generation) {
		return errors.New("own application custody differs from its admitted bundle")
	}
	if r.Admission != nil {
		if r.Bundle.Application.IsProject() || r.Admission.Validate() != nil || r.Admission.Name != name || r.Admission.Resolved != r.Bundle.ResolvedImage ||
			r.Admission.ReviewDigest == "" || (r.Operation.Action == "update" && r.Admission.OperationID != r.Operation.ID) ||
			(r.Admission.ImageID != "" && r.Bundle.ImageID != "" && r.Admission.ImageID != r.Bundle.ImageID) {
			return errors.New("invalid admitted image identity custody")
		}
	}
	if r.PreviousAdmission != nil {
		if r.Bundle.Application.IsProject() || r.PreviousAdmission.Validate() != nil || r.PreviousAdmission.Name != name || r.PreviousResolvedImage == "" || r.PreviousAdmission.Resolved != r.PreviousResolvedImage {
			return errors.New("invalid previous admitted image identity custody")
		}
	}
	return nil
}
func Load(workspace string) (State, error) {
	s, e := loadSigned(workspace)
	if e != nil {
		return s, e
	}
	for name, r := range s.Applications {
		if e = validateRecord(name, r); e != nil {
			return State{}, e
		}
	}
	return s, nil
}

func save(workspace string, s State) error {
	for name, record := range s.Applications {
		if err := validateRecord(name, record); err != nil {
			return fmt.Errorf("own application %s custody is inconsistent: %w", name, err)
		}
	}
	sig, err := localevidence.SignOwnerLifecycleMutation(workspace, signingBytes(s))
	if err != nil {
		return err
	}
	s.Signature = sig
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New("own application custody exceeds its bound")
	}
	root, err := confinedfs.Open(workspace)
	if err != nil {
		return err
	}
	defer root.Close()
	t, err := root.BeginTransaction()
	if err != nil {
		return err
	}
	if err = t.MkdirAll(".stackkit/own-applications", 0700); err != nil {
		t.Close()
		return err
	}
	t.Close()
	view, err := root.View(".")
	if err != nil {
		return err
	}
	_, err = view.WriteAtomic0600(statePath, raw)
	return err
}

// AccessTable extends only the server's already admitted table. Invalid or
// unsigned custody fails closed; names cannot replace an existing route.
func AccessTable(workspace string, base accessgatetable.Table) (accessgatetable.Table, error) {
	s, err := loadSigned(workspace)
	if err != nil {
		return base, err
	}
	base.Routes = append([]accessgatetable.Route(nil), base.Routes...)
	names := make([]string, 0, len(s.Applications))
	for name := range s.Applications {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		r := s.Applications[name]
		if validateRecord(name, r) != nil {
			continue
		}
		if r.State == "removed" || r.State == "stopped" || r.Operation.Status != "succeeded" {
			continue
		}
		// An application with one address already taken stays closed as a whole.
		routes := architecturev2renderer.OwnApplicationAccessRoutes(r.Bundle)
		if slices.ContainsFunc(base.Routes, func(existing accessgatetable.Route) bool {
			return slices.ContainsFunc(routes, func(route accessgatetable.Route) bool {
				return existing.Host == route.Host || existing.ID == route.ID
			})
		}) {
			continue
		}
		base.Routes = append(base.Routes, routes...)
	}
	return base, base.Validate()
}

// unsettledInBackup reports an application whose last change did not finish. Its
// containers and volumes may be of the old or of the new definition, so the
// backup leaves it out until that is settled; UnsettledBackupApplications names
// it. The rest of the home stays protected.
func unsettledInBackup(r Record) bool { return r.Operation.Status != "succeeded" }

// UnsettledBackupApplications are the applications with data that the backup
// leaves out because their last change did not finish.
func UnsettledBackupApplications(workspace string) ([]string, error) {
	s, err := Load(workspace)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for name, r := range s.Applications {
		if r.Bundle.Application.HasVolume() && unsettledInBackup(r) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// ExtendBackupPolicy adds the data of the owner's own applications.
func ExtendBackupPolicy(workspace string, p localbackuppolicy.Policy) (localbackuppolicy.Policy, error) {
	s, err := Load(workspace)
	if err != nil {
		return p, err
	}
	source := p.SourceProjection()
	changed := false
	for _, r := range s.Applications {
		if !r.Bundle.Application.HasVolume() || unsettledInBackup(r) {
			continue
		}
		if err = RequireBackupCoverage(p); err != nil {
			return p, err
		}
		if r.Bundle.Installation.SiteRef != p.Target.SiteRef || r.Bundle.Installation.NodeRef != p.Target.NodeRef {
			return p, errors.New("own application backup targets a different node")
		}
		volumes, runtimes, err := architecturev2renderer.OwnApplicationBackup(r.Bundle)
		if err != nil {
			return p, err
		}
		if r.Bundle.Application.Firewalled() {
			if r.Operation.Firewall == nil {
				return p, errors.New("own application backup has no signed firewall receipt")
			}
			for n := range runtimes {
				runtimes[n].FirewallRulesetDigest = r.Operation.Firewall.RulesetDigest
			}
		}
		source.ApplicationVolumes = append(source.ApplicationVolumes, volumes...)
		if r.State == "removed" {
			for n := range runtimes {
				runtimes[n].Retained = true
			}
		}
		source.ApplicationRuntimes = append(source.ApplicationRuntimes, runtimes...)
		changed = true
	}
	if !changed {
		return p, nil
	}
	extended, err := localbackuppolicy.GovernedSourceWithApplicationVolumesAndRuntimesForCoreModule(source.CoreModuleRef, source.ApplicationVolumes, source.ApplicationRuntimes)
	if err != nil {
		return p, err
	}
	extended, err = extended.WithMarketplaceServices(source.MarketplaceServices)
	if err != nil {
		return p, err
	}
	p.Source = extended
	return p, nil
}

// BackupVolumeNames are the data volumes ExtendBackupPolicy selects: those of
// every running or stopped application, and of every removed one whose data
// the owner kept, except the unsettled ones.
func BackupVolumeNames(workspace string) ([]string, error) {
	s, err := Load(workspace)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, r := range s.Applications {
		if !r.Bundle.Application.HasVolume() || unsettledInBackup(r) {
			continue
		}
		volumes, _, err := architecturev2renderer.OwnApplicationBackup(r.Bundle)
		if err != nil {
			return nil, err
		}
		for _, volume := range volumes {
			names = append(names, volume.VolumeName)
		}
	}
	slices.Sort(names)
	return names, nil
}

// RequireBackupCoverage preserves the installation's existing coverage grant;
// own application data never silently widens a paid or owner-selected policy.
func RequireBackupCoverage(p localbackuppolicy.Policy) error {
	if len(p.DataClasses) > 0 && !slices.Contains(p.DataClasses, "user-content") {
		return errors.New("an own application volume requires existing user-content backup coverage")
	}
	return nil
}
