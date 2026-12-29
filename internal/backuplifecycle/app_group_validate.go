package backuplifecycle

import (
	"errors"
	"reflect"
)

func ValidateAppGroups(groups []AppGroupControl) error {
	seen := map[string]bool{}
	for _, g := range groups {
		if err := validateGroupBinding(g, seen); err != nil {
			return err
		}
		if err := validateGroupOriginal(g); err != nil {
			return err
		}
		lineage := groupLineage{operations: map[string]bool{}}
		for i := range g.Effects {
			if err := validateGroupEffect(g, i, &lineage); err != nil {
				return err
			}
		}
		if g.Closed && !AppGroupRestored(g) {
			return errors.New("app-group closed before power restoration")
		}
	}
	return nil
}

// validateGroupBinding admits one exact custody per physical project; seen
// carries the projects of the groups before it.
func validateGroupBinding(g AppGroupControl, seen map[string]bool) error {
	b := g.Binding
	if !groupSHA.MatchString(b.CustodyDigest) || !groupSHA256Digest.MatchString(b.AppliedRequestDigest) {
		return errors.New("group lacks exact applied request/custody preimage")
	}
	if g.Version != 2 || !validGroupIdentities(b) || !validGroupPlacement(b) || seen[b.PhysicalProject] {
		return errors.New("invalid or repeated app-group custody")
	}
	seen[b.PhysicalProject] = true
	for _, d := range []string{b.SourceDigest, b.QualificationDigest, b.InstallationDigest, b.BindingDigest, b.RecipeDigest, b.EffectiveInputDigest} {
		if !groupSHA.MatchString(d) {
			return errors.New("app-group digest is unbound")
		}
	}
	return nil
}
func validGroupIdentities(b AppGroupBinding) bool {
	return groupProjectName.MatchString(b.LogicalProject) && groupID.MatchString(b.ManagerID) && groupID.MatchString(b.GroupID) &&
		ValidateSnapshotOperationID(b.JournalOperationID) && groupID.MatchString(b.NativeJournalOperationID) &&
		groupSHA256Digest.MatchString(b.PolicySourceDigest) && groupSHA.MatchString(b.ManagerContainerID) && groupPinnedImage.MatchString(b.ManagerImage)
}
func validGroupPlacement(b AppGroupBinding) bool {
	return b.OwnerRef != "" && b.SiteRef != "" && b.NodeRef != "" && b.AppID >= 1 &&
		b.PhysicalProject == b.LogicalProject+"__user" && b.AppURN == b.LogicalProject+":_user"
}

// validateGroupOriginal requires a complete G0 whose containers share one power
// state.
func validateGroupOriginal(g AppGroupControl) error {
	if err := validateGroupGeneration(g, g.Original, false); err != nil {
		return err
	}
	if g.Original.Absent || g.Original.Partial || len(g.Original.Containers) == 0 {
		return errors.New("app-group requires original exact containers")
	}
	for _, c := range g.Original.Containers {
		if c.WasRunning != g.InitialRunning() {
			return errors.New("mixed app-group power remains unqualified")
		}
	}
	return nil
}

// groupLineage is the chain of native operations proven so far: each one names
// its predecessor and none appears twice.
type groupLineage struct {
	operations map[string]bool
	previous   string
}

func (l *groupLineage) extend(operation string) {
	l.operations[operation] = true
	l.previous = operation
}

func validateGroupEffect(g AppGroupControl, i int, lineage *groupLineage) error {
	e := g.Effects[i]
	prefix := g
	prefix.Effects = g.Effects[:i]
	if !groupActionAllowed(prefix, e.Action) {
		return errors.New("app-group action order changed")
	}
	if !g.InitialRunning() {
		return errors.New("initially stopped group must not actuate")
	}
	if err := validateGroupEffectPhase(e); err != nil {
		return err
	}
	if i > 0 && !groupEffectSettled(g.Effects[i-1]) {
		return ErrControlUnresolved
	}
	switch e.State {
	case ControlNegativeAdopted, ControlFailed:
		return validateGroupNegativeEffect(g, i, lineage)
	case ControlAdopted, ControlObserved:
		return validateGroupPositiveEffect(g, i, lineage)
	}
	return nil
}

// validateGroupEffectPhase checks that an effect holds exactly the handle,
// receipt, negative proof and generation its phase requires.
func validateGroupEffectPhase(e AppGroupEffect) error {
	settled, negative := false, false
	switch e.State {
	case ControlPreparing, ControlPrepared, ControlDispatched:
	case ControlAdopted, ControlObserved:
		settled = true
	case ControlNegativeAdopted, ControlFailed:
		negative = true
	default:
		return errors.New("invalid app-group effect phase")
	}
	if e.State == ControlPreparing {
		if e.Handle != "" {
			return errors.New("preparing group has a handle")
		}
	} else if e.Handle == "" && !(e.Negative != nil && e.Negative.Kind == "undispatched") {
		return errors.New("app-group lost its exact handle")
	}
	if settled != (e.Receipt != nil) || negative != (e.Negative != nil) || (settled || negative) != (e.Generation != nil) {
		return errors.New("app-group receipt/generation differs from phase")
	}
	return nil
}
func validateGroupNegativeEffect(g AppGroupControl, i int, lineage *groupLineage) error {
	e := g.Effects[i]
	n := e.Negative
	if !groupSHA.MatchString(n.WitnessDigest) || !groupSHA.MatchString(n.PreviousCustodyDigest) || n.Reason == "" {
		return errors.New("negative group proof incomplete")
	}
	if n.Kind == "undispatched" {
		if err := validateGroupUndispatched(g, i); err != nil {
			return err
		}
	} else if err := validateGroupNativeNegative(*n, lineage); err != nil {
		return err
	}
	prefix := g
	prefix.Effects = g.Effects[:i]
	if n.NoNativeActuation {
		if !reflect.DeepEqual(*e.Generation, prefix.Current()) {
			return errors.New("no-actuation proof changed preceding exact graph")
		}
	} else if !e.Generation.Absent && !e.Generation.Partial {
		return errors.New("closed failure needs explicit partial graph")
	}
	return validateGroupGeneration(g, *e.Generation, e.Generation.Absent)
}

// validateGroupUndispatched binds the witness to the signed journal exactly as
// it was before the dispatch that never happened.
func validateGroupUndispatched(g AppGroupControl, i int) error {
	n := g.Effects[i].Negative
	proof := CloneAppGroups([]AppGroupControl{g})[0]
	proof.Effects = proof.Effects[:i+1]
	proof.Effects[i].State = n.DispatchPhase
	proof.Effects[i].Negative = nil
	proof.Effects[i].Generation = nil
	if (n.DispatchPhase != ControlPreparing && n.DispatchPhase != ControlPrepared) || n.WitnessDigest != AppGroupDigest(proof) {
		return errors.New("negative pre-dispatch witness differs from original signed intent")
	}
	if !n.NoNativeActuation || n.Phase != "pre-dispatch" || n.OperationID != "" || n.RequestDigest != "" || n.PredecessorOperationID != "" || n.ComposeExit != nil {
		return errors.New("invalid undispatched proof")
	}
	return nil
}
func validateGroupNativeNegative(n AppGroupNegative, lineage *groupLineage) error {
	if !groupID.MatchString(n.OperationID) || lineage.operations[n.OperationID] || n.PredecessorOperationID != lineage.previous || !groupSHA.MatchString(n.RequestDigest) {
		return errors.New("negative native lineage changed")
	}
	switch n.Kind {
	case "never-claimed":
		if n.Phase != "admission" || n.Reason != "NEVER_CLAIMED" || !n.NoNativeActuation || n.ComposeExit != nil {
			return errors.New("invalid native non-claim proof")
		}
	case "command":
		if err := validateGroupCommandFailure(n); err != nil {
			return err
		}
	default:
		return errors.New("unknown negative witness kind")
	}
	lineage.extend(n.OperationID)
	return nil
}
func validateGroupCommandFailure(n AppGroupNegative) error {
	switch n.Phase {
	case "preparation":
		if !n.NoNativeActuation || n.ComposeExit != nil {
			return errors.New("invalid native preparation proof")
		}
	case "child-closed":
		if n.NoNativeActuation || n.ComposeExit == nil || *n.ComposeExit == 0 {
			return errors.New("invalid closed-child failure")
		}
	default:
		return errors.New("unknown command failure phase")
	}
	return nil
}
func validateGroupPositiveEffect(g AppGroupControl, i int, lineage *groupLineage) error {
	e := g.Effects[i]
	if e.Generation.Partial {
		return errors.New("positive terminal actuation cannot adopt partial graph")
	}
	r := e.Receipt
	if !groupID.MatchString(r.OperationID) || r.PredecessorOperationID != lineage.previous || lineage.operations[r.OperationID] || !groupSHA.MatchString(r.RequestDigest) || !groupSHA.MatchString(r.WitnessDigest) || r.ComposeExit != 0 || !groupSHA.MatchString(r.PreviousCustodyDigest) {
		return errors.New("app-group native receipt lineage invalid")
	}
	lineage.extend(r.OperationID)
	if err := validateGroupGeneration(g, *e.Generation, !controlStarts(e.Action)); err != nil {
		return err
	}
	if controlStarts(e.Action) {
		return validateGroupSuccessor(g, i)
	}
	return nil
}

// validateGroupSuccessor requires that a START produced running containers no
// earlier generation knew.
func validateGroupSuccessor(g AppGroupControl, i int) error {
	priorIDs := map[string]bool{}
	for _, c := range g.Original.Containers {
		priorIDs[c.ID] = true
	}
	for _, prior := range g.Effects[:i] {
		if prior.Generation == nil {
			continue
		}
		for _, c := range prior.Generation.Containers {
			priorIDs[c.ID] = true
		}
	}
	for _, c := range g.Effects[i].Generation.Containers {
		if !c.WasRunning || priorIDs[c.ID] {
			return errors.New("START requires a running authorized successor generation")
		}
	}
	return nil
}

func validateGroupGeneration(g AppGroupControl, current AppGroupGeneration, absent bool) error {
	if current.Absent != absent || absent && (len(current.Containers) != 0 || current.Partial) || len(current.Volumes) == 0 {
		return errors.New("app-group presence or volume identity changed")
	}
	volumes, err := groupGenerationVolumes(g, current)
	if err != nil {
		return err
	}
	if absent {
		if len(current.ConfigDigests) != 0 {
			return errors.New("absent generation retains runtime config")
		}
		return nil
	}
	return validateGroupComponents(g, current, volumes)
}

// validateGroupComponents compares a present generation container by container
// with the original recipe.
func validateGroupComponents(g AppGroupControl, current AppGroupGeneration, volumes map[string]AppGroupVolume) error {
	anchor := map[string]SnapshotQuiescedContainer{}
	for _, c := range g.Original.Containers {
		anchor[c.ComponentRef] = c
	}
	seen := map[string]bool{}
	ids := map[string]bool{}
	for _, c := range current.Containers {
		if !groupSHA.MatchString(current.ConfigDigests[c.ComponentRef]) || current.ConfigDigests[c.ComponentRef] != g.Original.ConfigDigests[c.ComponentRef] {
			return errors.New("app-group config digest changed")
		}
		if seen[c.ComponentRef] || ids[c.ID] || !validGroupContainer(g.Binding, c) {
			return errors.New("app-group container graph is incomplete")
		}
		seen[c.ComponentRef] = true
		ids[c.ID] = true
		if old, ok := anchor[c.ComponentRef]; ok && !sameGroupRecipe(old, c) {
			return errors.New("successor graph differs from original recipe or mounts")
		}
		if err := validateGroupMounts(c, volumes); err != nil {
			return err
		}
	}
	return validateGroupCoverage(current, anchor, seen)
}

// groupGenerationVolumes returns the generation's external volumes by name;
// they never change from one generation to the next.
func groupGenerationVolumes(g AppGroupControl, current AppGroupGeneration) (map[string]AppGroupVolume, error) {
	volumes := map[string]AppGroupVolume{}
	for _, v := range current.Volumes {
		if !groupVolumeName.MatchString(v.Name) || v.Mountpoint != "/var/lib/docker/volumes/"+v.Name+"/_data" || v.Driver != "local" || !groupSHA.MatchString(v.IdentityDigest) || volumes[v.Name].Name != "" {
			return nil, errors.New("invalid exact external volume identity")
		}
		volumes[v.Name] = v
	}
	if len(g.Original.Volumes) > 0 && !reflect.DeepEqual(current.Volumes, g.Original.Volumes) {
		return nil, errors.New("external volume identity changed across group generation")
	}
	return volumes, nil
}
func validGroupContainer(b AppGroupBinding, c SnapshotQuiescedContainer) bool {
	return groupSHA.MatchString(c.ID) && c.ComponentRef != "" && c.ComposeProject == b.PhysicalProject && c.ComposeService == c.ComponentRef &&
		c.WorkloadRef != "" && c.SiteRef == b.SiteRef && c.NodeRef == b.NodeRef && groupPinnedImage.MatchString(c.Image)
}

// sameGroupRecipe compares two containers apart from the identity and power
// state a recreation changes.
func sameGroupRecipe(a, b SnapshotQuiescedContainer) bool {
	a.ID = ""
	b.ID = ""
	a.Name = ""
	b.Name = ""
	a.WasRunning = false
	b.WasRunning = false
	return reflect.DeepEqual(a, b)
}
func validateGroupMounts(c SnapshotQuiescedContainer, volumes map[string]AppGroupVolume) error {
	for _, m := range c.Mounts {
		if m.Type != "volume" || volumes[m.Name].Name == "" || m.Source != volumes[m.Name].Mountpoint || m.Destination == "" {
			return errors.New("app-group mount is outside exact external volumes")
		}
	}
	return nil
}

// validateGroupCoverage compares the components seen with the original set; an
// empty anchor means the original itself is being validated.
func validateGroupCoverage(current AppGroupGeneration, anchor map[string]SnapshotQuiescedContainer, seen map[string]bool) error {
	if len(anchor) > 0 {
		for name := range seen {
			if _, ok := anchor[name]; !ok {
				return errors.New("successor has an unauthorized component")
			}
		}
	}
	if len(current.ConfigDigests) != len(seen) {
		return errors.New("app-group config coverage incomplete")
	}
	if len(anchor) > 0 && len(seen) != len(anchor) && !current.Partial {
		return errors.New("successor component set changed")
	}
	return nil
}
